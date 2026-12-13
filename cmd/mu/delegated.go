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
	Action      *core.ToolCall `json:"action,omitzero"`
	Explanation *string        `json:"explanation,omitzero"`
	Reason      string         `json:"reason,omitzero"`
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
	task, reason, err := delegatedInput(ctx, args, stdin)
	if err == nil {
		err = ctx.Err()
		reason = "cancelled"
	}
	if err != nil {
		delegatedDiagnostic(stderr, "%v\n", err)
		return delegatedFailure("", reason)
	}

	workspace, err := os.Getwd()
	if err != nil {
		delegatedDiagnostic(stderr, "locate workspace: %v\n", err)
		return delegatedFailure("", "workspace_error")
	}
	var rt *startupRuntime
	id := options.resumeID
	if id == "" {
		rt, err = startRuntimeWithSelection(ctx, workspace, stderr, options.selection)
	} else {
		rt, err = startResumedRuntime(ctx, workspace, id)
	}
	if err != nil {
		delegatedDiagnostic(stderr, "activate session: %v\n", err)
		if errors.Is(err, ctx.Err()) {
			return delegatedFailure("", "cancelled")
		}
		return delegatedFailure("", delegatedStartupCode(err))
	}

	a := rt.agent
	id = a.CurrentSession().ID
	defer func() {
		if closeErr := a.Close(); closeErr != nil {
			delegatedDiagnostic(stderr, "close session: %v\n", closeErr)
			result = delegatedFailure(id, "shutdown_error")
		}
	}()
	if err := ctx.Err(); err != nil {
		delegatedDiagnostic(stderr, "%v\n", err)
		return delegatedFailure(id, "cancelled")
	}
	//nolint:contextcheck // SubmitDelegated owns its turn context, which awaitDelegated interrupts.
	if err := a.SubmitDelegated(agent.Input{Text: task}); err != nil {
		delegatedDiagnostic(stderr, "submit turn: %v\n", err)
		return delegatedFailure(id, "submit_error")
	}
	return awaitDelegated(ctx, a, id, stderr)
}

func delegatedStartupCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, session.ErrNotFound):
		return "session_not_found"
	case errors.Is(err, session.ErrBusy):
		return "session_busy"
	default:
		return "startup_error"
	}
}

type delegatedOptions struct {
	resumeID  string
	selection tool.Selection
}

func parseDelegatedOptions(args []string) (delegatedOptions, []string, error) {
	options := delegatedOptions{selection: tool.AllSelection()}
	if len(args) == 0 {
		return options, nil, nil
	}

	option := args[0]
	switch option {
	case "--resume":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" || args[1] == "--" || args[1] == "--tools" {
			return delegatedOptions{}, nil, errors.New("--resume requires a session ID")
		}
		options.resumeID = args[1]
		args = args[2:]
	case "--tools":
		selection, err := parseToolsOption(args)
		if err != nil {
			return delegatedOptions{}, nil, err
		}
		options.selection = selection
		args = args[2:]
	}

	taskArgs, err := delegatedTaskArgs(args, option)
	return options, taskArgs, err
}

func delegatedTaskArgs(args []string, option string) ([]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	switch args[0] {
	case "--":
		return args[1:], nil
	case "--tools", "--resume":
		if args[0] == option {
			return nil, fmt.Errorf("%s may only be specified once", option)
		}
		return nil, errors.New("--resume and --tools are mutually exclusive")
	}
	if strings.HasPrefix(args[0], "-") {
		return nil, fmt.Errorf("unknown option %q", args[0])
	}
	return args, nil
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
		return delegatedResult{Outcome: "approval_required", SessionID: id, Action: &done.Approval.Call, Explanation: &done.Approval.Explanation}
	}
	if done.Answer == nil && done.Approval == nil {
		return delegatedFailure(id, delegatedStopCode(done.Reason))
	}
	return delegatedFailure(id, "internal_error")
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
