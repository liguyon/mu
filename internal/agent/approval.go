package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
)

var (
	// ErrApprovalPending indicates that activation requires a decision for a live token.
	ErrApprovalPending = errors.New("session awaits approval; inspect it with mu run --resume ID --pending")
	// ErrNoPendingApproval indicates that there is no action to review.
	ErrNoPendingApproval = errors.New("session has no pending approval")
	// ErrStaleApproval indicates that the token does not match the live approval.
	ErrStaleApproval = errors.New("token does not match a pending approval in this session")
	// ErrInvalidToolSelection indicates that a resume selection would widen the tools or remove an approved tool.
	ErrInvalidToolSelection = errors.New("invalid resume tool selection")
	// ErrDecisionPersistence indicates that the decision could not be durably appended.
	ErrDecisionPersistence = errors.New("persist approval decision")
	// ErrSessionClose indicates that lifecycle cleanup failed to release session ownership.
	ErrSessionClose = errors.New("close session")
)

// OpenedSessionError carries the session ID for failures after acquiring ownership.
type OpenedSessionError struct {
	Err error
	ID  string
}

func (e *OpenedSessionError) Error() string { return e.Err.Error() }
func (e *OpenedSessionError) Unwrap() error { return e.Err }

// ResumeMode identifies how a resumed session should be activated.
type ResumeMode uint8

const (
	// ResumeTask activates the session for a new task.
	ResumeTask ResumeMode = iota
	// ResumeApprove consumes the matching token and authorizes its call once.
	ResumeApprove
	// ResumeDeny consumes the matching token and records the denial.
	ResumeDeny
)

// ResumeIntent identifies the pending action to decide and the requested tool subset.
type ResumeIntent struct {
	Selection  *ToolSelection
	ApprovalID string
	Reason     string
	Mode       ResumeMode
}

// LookupPending reads a pending action while holding exclusive session ownership.
func LookupPending(store SessionStore, id string) (approval *ApprovalRequirement, result error) {
	target, err := store.Open(id)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := target.Close(); closeErr != nil {
			approval = nil
			result = errors.Join(result, fmt.Errorf("%w: %w", ErrSessionClose, closeErr))
		}
		if result != nil {
			result = &OpenedSessionError{ID: target.ID(), Err: result}
		}
	}()
	pending, err := session.ReadApproval(target.ID(), target.Events())
	if err != nil {
		return nil, err
	}
	if pending == nil {
		return nil, ErrNoPendingApproval
	}
	return approvalRequirement(pending), nil
}

func unavailableWhilePending(events []core.Event) error {
	if len(events) != 0 {
		if trace, ok := events[len(events)-1].(*core.Trace); ok && trace != nil && trace.Approval != nil {
			return fmt.Errorf("%w: %s", ErrApprovalPending, trace.Approval.SessionID)
		}
	}
	return nil
}

func checkActiveHistory(events []core.Event) error {
	if err := unavailableWhilePending(events); err != nil {
		return err
	}
	for i, event := range slices.Backward(events) {
		if assistant, ok := event.(*core.Assistant); ok && assistant != nil {
			if len(interruptedBatch(assistant.ToolCalls, events[i+1:])) != 0 {
				return errors.New("session has incomplete tool results; reopen it to recover the interrupted turn")
			}
			break
		}
	}
	return nil
}

func approvalRequirement(pending *session.PendingApproval) *ApprovalRequirement {
	if pending == nil {
		return nil
	}
	return &ApprovalRequirement{
		Call: pending.Call, ID: pending.Stop.ID, Explanation: approvalExplanation, Tools: pending.Tools,
	}
}

func (a *Agent) pauseForApproval(stop turnStop, call core.ToolCall, state *turnState, assistantIndex, callIndex int) turnStop {
	id, err := core.ApprovalID(a.activeID, assistantIndex, callIndex, call)
	if err != nil {
		return failed(PersistenceError, err)
	}
	record := &core.ApprovalStop{
		ID: id, SessionID: a.activeID, AssistantIndex: assistantIndex, CallIndex: callIndex,
		Iterations: state.iterations, Recent: slices.Clone(state.toolLoop.recent), Corrected: state.toolLoop.corrected,
	}
	preview := append(a.log.Events(), &core.Trace{Kind: "stop", Text: stop.text(), Approval: record})
	pending, err := session.ReadApproval(a.activeID, preview)
	if err != nil {
		return failed(PersistenceError, fmt.Errorf("validate approval stop: %w", err))
	}
	stop.approval = pending
	return stop
}

func (a *Agent) continueApprovedTurn(ctx context.Context, pending *session.PendingApproval, decision core.ApprovalDecision) turnStop {
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	assistant, ok := a.log.Events()[pending.Stop.AssistantIndex].(*core.Assistant)
	if !ok {
		return failed(PersistenceError, errors.New("approval assistant record unavailable"))
	}
	call := pending.Call
	a.events <- ToolCall{Call: call}
	result, cut, stop := a.resolveApprovedCall(ctx, call, decision)
	if stop.reason != "" {
		return stop
	}
	if stop := a.recordResult(&result.record, result.event); stop.reason != "" {
		return stop
	}
	if stop := a.recordToolCut(call.ID, cut, result.event); stop.reason != "" {
		return stop
	}
	for _, skipped := range assistant.ToolCalls[pending.Stop.CallIndex+1:] {
		a.events <- ToolCall{Call: skipped}
		result := skippedAfterApproval(skipped.ID)
		if stop := a.recordResult(&result, ToolDone{}); stop.reason != "" {
			return stop
		}
	}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	return a.continueTurn(ctx, &turnState{
		delegated: true, iterations: pending.Stop.Iterations,
		toolLoop: toolLoop{recent: slices.Clone(pending.Stop.Recent), corrected: pending.Stop.Corrected},
	})
}

func (a *Agent) resolveApprovedCall(ctx context.Context, call core.ToolCall, decision core.ApprovalDecision) (callResult, string, turnStop) {
	verdict := a.policy.Check(call)
	switch {
	case !decision.Allow:
		return a.rejectedOutput(ctx, call.ID, Answer{Reason: decision.Reason}, denialMessage(decision.Reason))
	case verdict == policy.Allow || verdict == policy.Prompt:
		return a.executeCall(ctx, call)
	default:
		return a.rejectedOutput(ctx, call.ID, Answer{}, policyProhibition)
	}
}

func skippedAfterApproval(id string) core.ToolResult {
	const message = "Skipped after an approval pause. Request this call again if it is still needed."
	return failedToolResult(id, message)
}

func failedToolResult(id, message string) core.ToolResult {
	return core.ToolResult{CallID: id, Text: message, Summary: message, IsError: true, Outcome: core.ToolFailed}
}
