package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/tool"
)

type preparedCall struct {
	rejection error
	call      core.ToolCall
	notes     []string
}

const approvalExplanation = "The current workspace policy requires approval for this tool call."

type callResult struct {
	record core.ToolResult
	event  ToolDone
}

type toolLoop struct {
	recent    []core.ApprovalCallKey
	corrected bool
}

func (l *toolLoop) repetition(call core.ToolCall) string {
	key := core.ApprovalKey(call)
	const windowSize = core.ApprovalRepetitionWindow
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

func (a *Agent) processCalls(ctx context.Context, calls []preparedCall, state *turnState, assistantIndex int) turnStop {
	// Only corrections from earlier responses have been visible to the model.
	correctionSent := state.toolLoop.corrected
	for i, call := range calls {
		if stop := a.announceCall(call); stop.reason != "" {
			return a.finishPending(calls[i:], stop)
		}
		result, cut, stop := a.processCall(ctx, call, state, correctionSent)
		if stop.reason == ApprovalRequired {
			stop = a.pauseForApproval(stop, call.call, state, assistantIndex, i)
			if stop.reason == ApprovalRequired {
				return stop
			}
		}
		if stop.reason != "" {
			return a.finishPending(calls[i:], stop)
		}
		if stop := a.recordResult(&result.record, result.event); stop.reason != "" {
			return a.finishPending(calls[i:], stop)
		}
		if stop := a.recordToolCut(call.call.ID, cut, result.event); stop.reason != "" {
			return a.finishPending(calls[i+1:], stop)
		}
	}
	return turnStop{}
}

func (a *Agent) processCall(ctx context.Context, prepared preparedCall, state *turnState, correctionSent bool) (callResult, string, turnStop) {
	if ctx.Err() != nil {
		return callResult{}, "", turnStop{reason: UserInterrupt}
	}
	call := prepared.call
	if prepared.rejection != nil {
		message := prepared.rejection.Error()
		return callResult{record: core.ToolResult{
			CallID: call.ID, Text: message, Summary: strings.Join(strings.Fields(message), " "), IsError: true,
		}}, "", turnStop{}
	}
	if message := state.toolLoop.repetition(call); message != "" {
		if correctionSent {
			return callResult{}, "", turnStop{reason: ToolLoop, detail: message}
		}
		state.toolLoop.corrected = true
		return callResult{record: core.ToolResult{
			CallID: call.ID, Text: message, Summary: message, IsError: true,
		}}, "", turnStop{}
	}
	verdict := a.policy.Check(call)
	if verdict == policy.Prompt && state.delegated {
		if ctx.Err() != nil {
			return callResult{}, "", turnStop{reason: UserInterrupt}
		}
		return callResult{}, "", turnStop{reason: ApprovalRequired, detail: approvalExplanation}
	}
	if verdict == policy.Prompt {
		answer, message, stop := a.approve(ctx, call)
		if stop.reason != "" {
			return callResult{}, "", stop
		}
		if message != "" {
			return a.rejectedOutput(ctx, call.ID, answer, message)
		}
	} else if verdict != policy.Allow {
		return a.rejectedOutput(ctx, call.ID, Answer{}, policyProhibition)
	}
	return a.executeCall(ctx, call)
}

func (a *Agent) executeCall(ctx context.Context, call core.ToolCall) (callResult, string, turnStop) {
	a.events <- State{Phase: ActivityRunningTool, ToolName: call.Name}
	if ctx.Err() != nil {
		return callResult{}, "", turnStop{reason: UserInterrupt}
	}
	return a.prepareOutput(ctx, call.ID, a.tools.Run(ctx, call), true)
}

const policyProhibition = "The current workspace policy prohibits this tool call."

func denialMessage(reason string) string {
	message := "The user denied this tool call. Ask the user how to proceed."
	if reason != "" {
		message += "\nUser's reason: " + reason
	}
	return message
}

func (a *Agent) rejectedOutput(ctx context.Context, id string, answer Answer, message string) (callResult, string, turnStop) {
	result, cut, stop := a.prepareOutput(ctx, id, core.ToolOutput{
		Kind: core.ToolOutputOther, Raw: message, Summary: message, IsError: true,
	}, false)
	if !answer.Allow {
		result.event.Outcome = core.ToolDenied
		result.event.DenialReason = answer.Reason
	}
	return result, cut, stop
}

func (a *Agent) approve(ctx context.Context, call core.ToolCall) (Answer, string, turnStop) {
	policy, ok := a.policy.(policy.PermanentApproval)
	canSave := ok && policy.CanAllowAlways(call)
	answer := a.askApproval(ctx, call, canSave)
	if ctx.Err() != nil {
		return Answer{}, "", turnStop{reason: UserInterrupt}
	}

	var message string
	switch {
	case !answer.Allow:
		message = denialMessage(answer.Reason)
	case answer.AllowAlways:
		if !canSave {
			message = "Permanent approval is unavailable for this call. Request allow once."
		} else if err := policy.AllowAlways(call); err != nil {
			message = fmt.Sprintf("Could not save permanent approval (%v). Request allow once.", err)
		}
	}
	if ctx.Err() != nil {
		return Answer{}, "", turnStop{reason: UserInterrupt}
	}
	return answer, message, turnStop{}
}

func (a *Agent) askApproval(ctx context.Context, call core.ToolCall, canSave bool) Answer {
	reply := make(chan Answer, 1)
	a.events <- State{Phase: ActivityAwaitingApproval}
	select {
	case a.events <- Ask{Kind: Approval, Done: ctx.Done(), Call: call, Reply: reply, CanAllowAlways: canSave}:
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

func (a *Agent) prepareOutput(ctx context.Context, id string, output core.ToolOutput, executed bool) (callResult, string, turnStop) {
	if output.OverwritePath != "" {
		warning := fmt.Sprintf("call %q · overwrote %q", id, output.OverwritePath)
		if err := a.recordNotice("warn", warning, &core.TraceNotice{Type: core.TraceOverwrite, CallID: id, Path: output.OverwritePath}); err != nil {
			return callResult{}, "", failed(PersistenceError, fmt.Errorf("append overwrite warning for %q: %w", id, err))
		}
	}
	source := ctxmgr.ResultSource{FilePath: output.FilePath, FirstLine: output.FirstLine, ExitCode: output.ExitCode, Outline: output.Outline}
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
		return callResult{}, "", stop
	}
	size := fmt.Sprintf("%d tok", preview.OriginalTokens)
	if preview.Marker != "" {
		size += " · cut"
	}
	outcome := summarizeOutcome(output)
	if preview.Outlined {
		outcome += " · outline"
	}
	summary := outcome + " · " + size
	if output.IsError {
		summary = size + " · " + outcome
	}

	result := callResult{record: core.ToolResult{
		CallID: id, Text: preview.Text, Truncation: preview.Marker, ArtifactID: artifactID,
		Summary: summary, IsError: output.IsError,
	}, event: ToolDone{Summary: displayOutcome(output, preview), Counted: true, RetainedTokens: preview.RetainedTokens}}
	if preview.Marker == "" {
		return result, "", turnStop{}
	}
	retrieval := strings.ReplaceAll(strings.ReplaceAll(preview.Retrieval, "\r", "\\r"), "\n", "\\n")
	if source.Kind == ctxmgr.FileRead {
		result.record.Summary += " · " + retrieval
	}
	cut := fmt.Sprintf("call %q · %d tok to %d tok · %s", id, preview.OriginalTokens, preview.RetainedTokens, retrieval)
	return result, cut, turnStop{}
}

func displayOutcome(output core.ToolOutput, preview ctxmgr.Preview) string {
	switch {
	case preview.Outlined:
		return "outline"
	case output.Kind == core.ToolOutputFileRead && preview.Marker != "":
		return "partial read"
	case output.Kind == core.ToolOutputCommand || output.IsError || output.OverwritePath != "":
		outcome := output.Display
		if outcome == "" {
			outcome = strings.Join(strings.Fields(output.Summary), " ")
		}
		if output.OverwritePath != "" {
			outcome = strings.Replace(outcome, "Overwrite file", "Overwrote file", 1)
		}
		return outcome
	case preview.Marker != "":
		return ""
	default:
		return summarizeOutcome(output)
	}
}

func summarizeOutcome(output core.ToolOutput) string {
	summary := strings.Join(strings.Fields(output.Summary), " ")
	if output.Kind == core.ToolOutputCommand && output.ExitCode >= 0 {
		status := fmt.Sprintf("exit %d", output.ExitCode)
		if !strings.Contains(summary, status) {
			summary = status + " · " + summary
		}
	}
	return summary
}

func (a *Agent) finishPending(calls []preparedCall, stop turnStop) turnStop {
	message := "tool result unavailable because the turn stopped"
	if stop.reason == UserInterrupt {
		message = "interrupted before completion; the command may or may not have run"
	}
	firstMessage := message
	if stop.reason == ToolLoop {
		firstMessage = stop.detail
	}
	for i, prepared := range calls {
		resultMessage := message
		if i == 0 {
			resultMessage = firstMessage
		}
		if i > 0 {
			if failure := a.announceCall(prepared); failure.reason != "" && stop.reason != PersistenceError {
				failure.detail = stop.text() + ". " + failure.detail
				stop = failure
			}
		}
		if failure := a.recordResult(&core.ToolResult{
			CallID: prepared.call.ID, Text: resultMessage, Summary: resultMessage, IsError: true,
		}, ToolDone{}); failure.reason != "" {
			failure.detail = stop.text() + ". " + failure.detail
			return failure
		}
	}
	return stop
}

func (a *Agent) recordToolCut(id, cut string, event ToolDone) turnStop {
	if cut != "" {
		if err := a.recordNotice("cut", cut, &core.TraceNotice{Type: core.TraceToolResultCut, CallID: id, RetainedTokens: event.RetainedTokens}); err != nil {
			return failed(PersistenceError, fmt.Errorf("append tool cut trace for %q: %w", id, err))
		}
	}
	return turnStop{}
}

func (a *Agent) announceCall(prepared preparedCall) turnStop {
	call := prepared.call
	var stop turnStop
	if len(prepared.notes) > 0 {
		notes := strings.Join(strings.Fields(strings.Join(prepared.notes, " · ")), " ")
		if err := a.recordTrace("repair", fmt.Sprintf("call %q · %s", call.ID, notes)); err != nil {
			stop = failed(PersistenceError, fmt.Errorf("append repair trace for %q: %w", call.ID, err))
		}
	}
	a.events <- ToolCall{Call: call}
	return stop
}

func (a *Agent) recordResult(result *core.ToolResult, event ToolDone) turnStop {
	event.CallID, event.ArtifactID, event.Truncation = result.CallID, result.ArtifactID, result.Truncation
	if event.Outcome == "" {
		event.Outcome = core.ToolSucceeded
		if result.IsError {
			event.Outcome = core.ToolFailed
		}
	}
	result.Outcome, result.DenialReason = event.Outcome, event.DenialReason
	if !event.Counted {
		event.Summary = result.Summary
	}
	if event.Outcome == core.ToolDenied {
		event.Summary = "denied by you"
		if event.DenialReason != "" {
			event.Summary += ": " + strconv.Quote(event.DenialReason)
		}
	}
	if event.Counted {
		result.Display = event.Summary
		result.RetainedTokens = &event.RetainedTokens
	}
	if result.ArtifactID != "" {
		result.Summary = "@" + result.ArtifactID + " · " + result.Summary
	}
	if err := a.log.Append(result); err != nil {
		return failed(PersistenceError, fmt.Errorf("append tool result for %q: %w", result.CallID, err))
	}
	a.events <- event
	return turnStop{}
}

// DecodeToolCall provides the tool-owned details for presenting a recorded call.
func DecodeToolCall(workspace string, call core.ToolCall) tool.CallDetails {
	return tool.DecodeCallDetails(workspace, call)
}
