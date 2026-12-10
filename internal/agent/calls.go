package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func (a *Agent) processCalls(ctx context.Context, calls []core.ToolCall) turnStop {
	for i, call := range calls {
		a.announceCall(call)
		if stop := a.processCall(ctx, call); stop.reason != "" {
			return a.finishPending(calls[i:], stop)
		}
	}
	return turnStop{}
}

func (a *Agent) processCall(ctx context.Context, call core.ToolCall) turnStop {
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	if a.policy.Check(call) == Prompt {
		answer := a.askApproval(ctx, call)
		if ctx.Err() != nil {
			return turnStop{reason: UserInterrupt}
		}
		if !answer.Allow {
			message := "permission denied"
			if answer.Reason != "" {
				message += ": " + answer.Reason
			}
			return a.recordOutput(ctx, call.ID, core.ToolOutput{
				Kind: core.ToolOutputOther, Raw: message, Summary: strings.Join(strings.Fields(message), " "), IsError: true,
			}, false)
		}
	}
	a.events <- State{Activity: "running " + call.Name}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	return a.recordOutput(ctx, call.ID, a.tools.Run(ctx, call), true)
}

func (a *Agent) askApproval(ctx context.Context, call core.ToolCall) Answer {
	reply := make(chan Answer, 1)
	a.events <- State{Activity: "awaiting approval"}
	select {
	case a.events <- Ask{Kind: Approval, Call: call, Reply: reply}:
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

func (a *Agent) finishPending(calls []core.ToolCall, stop turnStop) turnStop {
	message := "tool result unavailable because the turn stopped"
	if stop.reason == UserInterrupt {
		message = "interrupted before completion; the command may or may not have run"
	}
	for i, call := range calls {
		if i > 0 {
			a.announceCall(call)
		}
		if failure := a.recordResult(&core.ToolResult{
			CallID: call.ID, Text: message, Summary: message, IsError: true,
		}); failure.reason != "" {
			failure.detail = stop.text() + ". " + failure.detail
			return failure
		}
	}
	return stop
}

func (a *Agent) announceCall(call core.ToolCall) {
	a.events <- ToolCall{CallID: call.ID, Description: a.tools.Describe(call)}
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
