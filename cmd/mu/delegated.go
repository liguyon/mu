package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
)

type delegatedResult struct {
	Outcome     string         `json:"outcome"`
	SessionID   string         `json:"session_id,omitzero"`
	Answer      *string        `json:"answer,omitzero"`
	Truncated   *bool          `json:"truncated,omitzero"`
	ApprovalID  string         `json:"approval_id,omitzero"`
	Action      *core.ToolCall `json:"action,omitzero"`
	Explanation *string        `json:"explanation,omitzero"`
	Reason      string         `json:"reason,omitzero"`
	Tools       []string       `json:"tools,omitzero"`
}

func runDelegated(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	result := delegate(ctx, args, stdin, stderr)
	data, err := json.Marshal(result)
	if err != nil {
		delegatedDiagnostic(stderr, "encode result: %v\n", err)
		result = delegatedFailure(result.SessionID, "internal_error")
		data, err = json.Marshal(result)
		if err != nil {
			delegatedDiagnostic(stderr, "encode failure result: %v\n", err)
			return 1
		}
	}
	data = append(data, '\n')
	n, err := stdout.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		delegatedDiagnostic(stderr, "write result: %v\n", err)
		return 1
	}
	if result.Outcome == "finished" {
		return 0
	}
	return 1
}

func delegate(ctx context.Context, args []string, stdin io.Reader, stderr io.Writer) (result delegatedResult) {
	options, args, err := parseDelegatedOptions(args)
	if err != nil {
		delegatedDiagnostic(stderr, "%v\n", err)
		return delegatedFailure("", "invalid_input")
	}
	task, reason, err := options.task(ctx, args, stdin)
	if err != nil {
		delegatedDiagnostic(stderr, "%v\n", err)
		return delegatedFailure("", reason)
	}

	workspace, err := os.Getwd()
	if err != nil {
		delegatedDiagnostic(stderr, "locate workspace: %v\n", err)
		return delegatedFailure("", "workspace_error")
	}
	id := options.resumeID
	if options.pending {
		approval, lookupErr := agent.LookupPending(workspaceSessionStore{workspace: workspace}, id)
		if lookupErr != nil {
			return delegatedActivationFailure(ctx, lookupErr, stderr)
		}
		return delegatedApproval(id, approval)
	}
	rt, err := options.start(ctx, workspace, stderr)
	if err != nil {
		return delegatedActivationFailure(ctx, err, stderr)
	}

	a := rt.agent
	if id == "" {
		id = a.CurrentSession().ID
	}
	defer func() {
		if closeErr := a.Close(); closeErr != nil {
			delegatedDiagnostic(stderr, "close session: %v\n", closeErr)
			result = delegatedFailure(id, "shutdown_error")
		}
	}()
	if options.intent.Mode == agent.ResumeTask {
		if err := a.SubmitDelegatedContext(ctx, agent.Input{Text: task}); err != nil {
			delegatedDiagnostic(stderr, "submit turn: %v\n", err)
			if ctx.Err() != nil {
				return delegatedFailure(id, "cancelled")
			}
			return delegatedFailure(id, "submit_error")
		}
	}
	return awaitDelegated(ctx, a, id, stderr)
}

func delegatedActivationFailure(ctx context.Context, err error, stderr io.Writer) delegatedResult {
	var id string
	if opened, ok := errors.AsType[*agent.OpenedSessionError](err); ok {
		id = opened.ID
	}
	delegatedDiagnostic(stderr, "activate session: %v\n", err)
	if errors.Is(err, ctx.Err()) {
		return delegatedFailure(id, "cancelled")
	}
	return delegatedFailure(id, delegatedStartupCode(err))
}

func delegatedStartupCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, session.ErrNotFound):
		return "session_not_found"
	case errors.Is(err, session.ErrBusy):
		return "session_busy"
	case errors.Is(err, agent.ErrApprovalPending):
		return "approval_pending"
	case errors.Is(err, agent.ErrNoPendingApproval):
		return "no_pending_approval"
	case errors.Is(err, agent.ErrStaleApproval):
		return "stale_approval"
	case errors.Is(err, agent.ErrInvalidToolSelection):
		return "invalid_tool_selection"
	case errors.Is(err, session.ErrInvalidSession):
		return "invalid_session"
	case errors.Is(err, agent.ErrDecisionPersistence):
		return "persistence_error"
	case errors.Is(err, agent.ErrSessionClose):
		return "shutdown_error"
	default:
		return "startup_error"
	}
}

type delegatedOptions struct {
	resumeID string
	intent   agent.ResumeIntent
	pending  bool
}

func (o delegatedOptions) task(ctx context.Context, args []string, stdin io.Reader) (task, reason string, err error) {
	if !o.pending && o.intent.Mode == agent.ResumeTask {
		task, reason, err = delegatedInput(ctx, args, stdin)
		if err != nil {
			return "", reason, err
		}
	}
	return task, "cancelled", ctx.Err()
}

func (o delegatedOptions) start(ctx context.Context, workspace string, stderr io.Writer) (*startupRuntime, error) {
	if o.resumeID != "" {
		return startResumedRuntimeWithIntent(ctx, workspace, o.resumeID, o.intent)
	}
	selection := tool.AllSelection()
	if o.intent.Selection != nil {
		selection = *o.intent.Selection
	}
	return startRuntimeWithSelection(ctx, workspace, stderr, selection)
}

func parseDelegatedOptions(args []string) (delegatedOptions, []string, error) {
	values := make(map[string]string)
	separated := false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		name := args[0]
		args = args[1:]
		if name == "--" {
			separated = true
			break
		}
		if _, seen := values[name]; seen {
			return delegatedOptions{}, nil, fmt.Errorf("%s may only be specified once", name)
		}
		if name == "--pending" {
			values[name] = ""
			continue
		}
		value, err := delegatedOptionValue(name, args)
		if err != nil {
			return delegatedOptions{}, nil, err
		}
		values[name] = value
		args = args[1:]
	}
	options, err := delegatedOptionModes(values, separated || len(args) != 0)
	return options, args, err
}

func delegatedOptionValue(name string, args []string) (string, error) {
	var expected string
	switch name {
	case "--resume":
		expected = "a session ID"
	case "--approve", "--deny":
		expected = "an approval ID"
	case "--reason":
		expected = "nonblank feedback"
	case "--tools":
		expected = "a tool list"
	default:
		return "", fmt.Errorf("unknown option %q", name)
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return "", fmt.Errorf("%s requires %s", name, expected)
	}
	switch args[0] {
	case "--", "--resume", "--approve", "--deny", "--reason", "--tools", "--pending":
		return "", fmt.Errorf("%s requires %s", name, expected)
	}
	return args[0], nil
}

func delegatedOptionModes(values map[string]string, hasTask bool) (delegatedOptions, error) {
	options, err := delegatedMode(values)
	if err != nil {
		return delegatedOptions{}, err
	}
	if options.pending || options.intent.Mode != agent.ResumeTask {
		if options.resumeID == "" {
			return delegatedOptions{}, errors.New("--pending, --approve, and --deny require --resume")
		}
		if hasTask {
			return delegatedOptions{}, errors.New("--pending, --approve, and --deny accept neither -- nor a task")
		}
	}
	if tools := values["--tools"]; tools != "" {
		if options.pending {
			return delegatedOptions{}, errors.New("--pending does not accept --tools")
		}
		selection, err := tool.ParseSelection(tools)
		if err != nil {
			return delegatedOptions{}, fmt.Errorf("--tools: %w", err)
		}
		options.intent.Selection = &selection
	}
	return options, nil
}

func delegatedMode(values map[string]string) (delegatedOptions, error) {
	_, pending := values["--pending"]
	approve, deny, reason := values["--approve"], values["--deny"], values["--reason"]
	options := delegatedOptions{resumeID: values["--resume"], pending: pending}
	switch {
	case (pending && (approve != "" || deny != "")) || (approve != "" && deny != ""):
		return delegatedOptions{}, errors.New("use only one of --pending, --approve, and --deny")
	case reason != "" && deny == "":
		return delegatedOptions{}, errors.New("--reason requires --deny")
	case approve != "":
		options.intent = agent.ResumeIntent{Mode: agent.ResumeApprove, ApprovalID: approve}
	case deny != "":
		options.intent = agent.ResumeIntent{Mode: agent.ResumeDeny, ApprovalID: deny, Reason: reason}
	default:
		options.intent.Mode = agent.ResumeTask
	}
	return options, nil
}

func delegatedInput(ctx context.Context, args []string, stdin io.Reader) (task, reason string, err error) {
	switch len(args) {
	case 0:
		task, reason, err = readDelegatedTask(ctx, stdin)
		if err != nil {
			return "", reason, err
		}
	case 1:
		task = args[0]
	default:
		return "", "invalid_input", errors.New("expected at most one task argument")
	}
	if strings.TrimSpace(task) == "" {
		return "", "invalid_input", errors.New("task must contain non-whitespace text")
	}
	return task, "", nil
}

func readDelegatedTask(ctx context.Context, stdin io.Reader) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "cancelled", err
	}
	type readResult struct {
		err  error
		text []byte
	}
	ready := make(chan readResult, 1)
	go func() {
		data, err := io.ReadAll(stdin)
		ready <- readResult{err, data}
	}()
	select {
	case <-ctx.Done():
		return "", "cancelled", ctx.Err()
	case read := <-ready:
		if read.err != nil {
			return "", "stdin_error", fmt.Errorf("read task: %w", read.err)
		}
		return string(read.text), "", nil
	}
}

func awaitDelegated(ctx context.Context, a *agent.Agent, id string, stderr io.Writer) delegatedResult {
	var stopTrace string
	var unexpectedAsk, interrupted bool
	cancelled := ctx.Done()
	interrupt := func() {
		if !interrupted {
			a.Interrupt()
			interrupted = true
			cancelled = nil
		}
	}
	for {
		select {
		case <-cancelled:
			interrupt()
		case event := <-a.Events():
			switch event := event.(type) {
			case agent.Ask:
				unexpectedAsk = true
				interrupt()
			case agent.Trace:
				if event.Kind == "stop" {
					stopTrace = event.Text
				}
			case agent.Done:
				return reportDelegatedTerminal(id, event, unexpectedAsk, stopTrace, stderr)
			}
		}
	}
}

func reportDelegatedTerminal(id string, done agent.Done, unexpectedAsk bool, stopTrace string, stderr io.Writer) delegatedResult {
	result := delegatedTerminal(id, done)
	if unexpectedAsk {
		delegatedDiagnostic(stderr, "delegated turn requested interactive input\n")
		result = delegatedFailure(id, "internal_error")
	}
	if result.Outcome == "failed" {
		if stopTrace != "" {
			delegatedDiagnostic(stderr, "%s\n", stopTrace)
		} else {
			delegatedDiagnostic(stderr, "delegated turn failed: %s (%q)\n", result.Reason, done.Reason)
		}
	}
	return result
}

func delegatedTerminal(id string, done agent.Done) delegatedResult {
	if done.Reason == agent.ModelFinished && done.Answer != nil && done.Approval == nil {
		return delegatedResult{Outcome: "finished", SessionID: id, Answer: &done.Answer.Text, Truncated: &done.Answer.Truncated}
	}
	if done.Reason == agent.ApprovalRequired && done.Approval != nil && done.Answer == nil {
		return delegatedApproval(id, done.Approval)
	}
	if done.Answer == nil && done.Approval == nil {
		return delegatedFailure(id, delegatedStopCode(done.Reason))
	}
	return delegatedFailure(id, "internal_error")
}

func delegatedApproval(id string, approval *agent.ApprovalRequirement) delegatedResult {
	return delegatedResult{Outcome: "approval_required", SessionID: id, ApprovalID: approval.ID,
		Action: &approval.Call, Tools: approval.Tools, Explanation: &approval.Explanation}
}

func delegatedFailure(id, reason string) delegatedResult {
	return delegatedResult{Outcome: "failed", SessionID: id, Reason: reason}
}

func delegatedStopCode(reason agent.StopReason) string {
	switch reason {
	case agent.UserInterrupt:
		return "cancelled"
	case agent.IterationCap:
		return "iteration_cap"
	case agent.ContextFull:
		return "context_full"
	case agent.ServerError:
		return "server_error"
	case agent.TokenCountError:
		return "token_count_error"
	case agent.PersistenceError:
		return "persistence_error"
	case agent.ToolLoop:
		return "tool_loop"
	case agent.EmptyResponse:
		return "empty_response"
	case agent.RepeatedTruncation:
		return "repeated_truncation"
	case agent.ReasoningOverrun:
		return "reasoning_overrun"
	case agent.ModelFinished, agent.ApprovalRequired:
		// These reasons require a terminal payload.
	}
	return "internal_error"
}

func delegatedDiagnostic(stderr io.Writer, format string, args ...any) {
	fmt.Fprintf(stderr, format, args...)
}
