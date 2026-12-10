package agent

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"strings"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

type preparedCall struct {
	rejection error
	call      core.ToolCall
	notes     []string
}

type toolCallKey struct {
	name      string
	arguments string
}

type toolLoop struct {
	recent    []toolCallKey
	corrected bool
}

func (l *toolLoop) repetition(call core.ToolCall) string {
	key := toolCallKey{name: call.Name, arguments: call.Arguments}
	args := jsontext.Value(call.Arguments)
	if err := args.Format(jsontext.ReorderRawObjects(true)); err == nil {
		key.arguments = string(args)
	}

	const windowSize = 4
	if len(l.recent) == windowSize {
		copy(l.recent, l.recent[1:])
		l.recent = l.recent[:windowSize-1]
	}
	l.recent = append(l.recent, key)
	n := len(l.recent)
	switch {
	case n >= 3 && key == l.recent[n-2] && key == l.recent[n-3]:
		return "The same tool call was repeated three times in a row. Change your arguments or approach."
	case n == windowSize && key != l.recent[2] && key == l.recent[1] && l.recent[2] == l.recent[0]:
		return "Two distinct tool calls were repeated in an alternating pattern. Change your arguments or approach."
	default:
		return ""
	}
}

func (a *Agent) prepareCalls(raw []core.ToolCall) []preparedCall {
	limit := a.options.ToolCallCap
	calls := make([]preparedCall, 0, len(raw))
	for i, call := range raw {
		prepared := preparedCall{call: call}
		if i >= limit {
			prepared.rejection = fmt.Errorf("tool call limit is %d per assistant response. Retry this call in a batch of at most %d calls", limit, limit)
		} else {
			repaired, notes, err := a.tools.Repair(call)
			prepared.rejection = err
			if err == nil && repaired.Arguments != call.Arguments {
				prepared.call.Arguments = repaired.Arguments
				prepared.notes = notes
			}
		}
		if prepared.rejection != nil {
			prepared.call.Arguments = "{}"
		}
		calls = append(calls, prepared)
	}
	return calls
}

func (a *Agent) processCalls(ctx context.Context, calls []preparedCall, loop *toolLoop) turnStop {
	// Only corrections from earlier responses have been visible to the model.
	correctionSent := loop.corrected
	for i, call := range calls {
		if stop := a.announceCall(call); stop.reason != "" {
			return a.finishPending(calls[i:], stop)
		}
		if stop := a.processCall(ctx, call, loop, correctionSent); stop.reason != "" {
			return a.finishPending(calls[i:], stop)
		}
	}
	return turnStop{}
}

func (a *Agent) processCall(ctx context.Context, prepared preparedCall, loop *toolLoop, correctionSent bool) turnStop {
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	call := prepared.call
	if prepared.rejection != nil {
		message := prepared.rejection.Error()
		return a.recordResult(&core.ToolResult{
			CallID: call.ID, Text: message, Summary: strings.Join(strings.Fields(message), " "), IsError: true,
		})
	}
	if message := loop.repetition(call); message != "" {
		if correctionSent {
			return turnStop{reason: ToolLoop, detail: message}
		}
		loop.corrected = true
		return a.recordResult(&core.ToolResult{
			CallID: call.ID, Text: message, Summary: message, IsError: true,
		})
	}
	if a.policy.Check(call) == Prompt {
		if approved, stop := a.approve(ctx, call); !approved {
			return stop
		}
	}
	a.events <- State{Activity: "running " + call.Name}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	return a.recordOutput(ctx, call.ID, a.tools.Run(ctx, call), true)
}

func (a *Agent) approve(ctx context.Context, call core.ToolCall) (bool, turnStop) {
	policy, ok := a.policy.(permanentApprovalPolicy)
	canSave := ok && policy.CanAllowAlways(call)
	answer := a.askApproval(ctx, call, canSave)
	if ctx.Err() != nil {
		return false, turnStop{reason: UserInterrupt}
	}

	var message string
	switch {
	case !answer.Allow:
		message = "The user denied this tool call. Ask the user how to proceed."
		if answer.Reason != "" {
			message += "\nUser's reason: " + answer.Reason
		}
	case answer.AllowAlways:
		if !canSave {
			message = "Permanent approval is unavailable for this call. Request allow once."
		} else if err := policy.AllowAlways(call); err != nil {
			message = fmt.Sprintf("Could not save permanent approval (%v). Request allow once.", err)
		}
	}
	if ctx.Err() != nil {
		return false, turnStop{reason: UserInterrupt}
	}
	if message == "" {
		return true, turnStop{}
	}
	return false, a.recordOutput(ctx, call.ID, core.ToolOutput{
		Kind: core.ToolOutputOther, Raw: message, Summary: strings.Join(strings.Fields(message), " "), IsError: true,
	}, false)
}

func (a *Agent) askApproval(ctx context.Context, call core.ToolCall, canSave bool) Answer {
	reply := make(chan Answer, 1)
	a.events <- State{Activity: "awaiting approval"}
	select {
	case a.events <- Ask{Kind: Approval, Call: call, Reply: reply, CanAllowAlways: canSave}:
	case <-ctx.Done():
		return Answer{}
	}
	select {
	case answer, ok := <-reply:
		if !ok {
			return Answer{Reason: "approval reply was closed"}
		}
		return answer
	case <-ctx.Done():
		return Answer{}
	}
}

func (a *Agent) recordOutput(ctx context.Context, id string, output core.ToolOutput, executed bool) turnStop {
	source := ctxmgr.ResultSource{FilePath: output.FilePath, FirstLine: output.FirstLine, ExitCode: output.ExitCode}
	switch output.Kind {
	case core.ToolOutputFileRead:
		source.Kind = ctxmgr.FileRead
	case core.ToolOutputCommand:
		source.Kind = ctxmgr.Command
	case core.ToolOutputOther:
		source.Kind = ctxmgr.Other
	}
	preview, artifactID, stop := a.ingest(ctx, output.Raw, source, a.options.Budget.PerResultCap, executed && source.Kind != ctxmgr.FileRead)
	if stop.reason != "" {
		return stop
	}
	return a.recordResult(&core.ToolResult{
		CallID: id, Text: preview.Text, Truncation: preview.Marker, ArtifactID: artifactID,
		Summary: output.Summary, IsError: output.IsError,
	})
}

func (a *Agent) finishPending(calls []preparedCall, stop turnStop) turnStop {
	message := "tool result unavailable because the turn stopped"
	if stop.reason == UserInterrupt {
		message = "interrupted before completion; the command may or may not have run"
	}
	for i, prepared := range calls {
		resultMessage := message
		if i == 0 && stop.reason == ToolLoop {
			resultMessage = stop.detail
		}
		if i > 0 {
			if failure := a.announceCall(prepared); failure.reason != "" && stop.reason != PersistenceError {
				failure.detail = stop.text() + ". " + failure.detail
				stop = failure
			}
		}
		if failure := a.recordResult(&core.ToolResult{
			CallID: prepared.call.ID, Text: resultMessage, Summary: resultMessage, IsError: true,
		}); failure.reason != "" {
			failure.detail = stop.text() + ". " + failure.detail
			return failure
		}
	}
	return stop
}

func (a *Agent) announceCall(prepared preparedCall) turnStop {
	call := prepared.call
	var stop turnStop
	if len(prepared.notes) > 0 {
		notes := strings.Join(strings.Fields(strings.Join(prepared.notes, " · ")), " ")
		trace := Trace{Kind: "repair", Text: fmt.Sprintf("call %q · %s", call.ID, notes)}
		if err := a.log.Append(&core.Trace{Kind: trace.Kind, Text: trace.Text}); err != nil {
			stop = failed(PersistenceError, fmt.Errorf("append repair trace for %q: %w", call.ID, err))
		} else {
			a.events <- trace
		}
	}
	a.events <- ToolCall{CallID: call.ID, Description: a.tools.Describe(call)}
	return stop
}

func (a *Agent) recordResult(result *core.ToolResult) turnStop {
	if result.ArtifactID != "" {
		result.Summary = "@" + result.ArtifactID + " · " + result.Summary
	}
	if err := a.log.Append(result); err != nil {
		return failed(PersistenceError, fmt.Errorf("append tool result for %q: %w", result.CallID, err))
	}
	a.events <- ToolDone{CallID: result.CallID, Summary: result.Summary, IsError: result.IsError}
	return turnStop{}
}
