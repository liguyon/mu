package session

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/liguyon/mu/internal/core"
)

// ErrInvalidSession indicates an unsupported format or inconsistent log.
var ErrInvalidSession = errors.New("invalid session")

// PendingApproval holds the prepared call and selection verified against the log.
type PendingApproval struct {
	Tools []string
	Call  core.ToolCall
	Stop  core.ApprovalStop
}

// ReadApproval validates the log format and approval records and resolves the
// live token, if any. The caller must own the session lock.
//
//nolint:cyclop,nilnil // Keep log chronology in one scan. A valid session may have no live approval.
func ReadApproval(sessionID string, events []core.Event) (*PendingApproval, error) {
	tools, err := readInitialApprovalTools(events)
	if err != nil {
		return nil, err
	}
	var calls []core.ToolCall
	assistantIndex := -1
	consumedBatch := false
	for index := 1; index < len(events); index++ {
		switch event := events[index].(type) {
		case *core.Assistant:
			calls = event.ToolCalls
			assistantIndex = index
			consumedBatch = false
		case *core.User:
			consumedBatch = false
		case *core.ToolResult:
			if consumedBatch {
				return nil, fmt.Errorf("%w: unexpected result after consumed approval batch", ErrInvalidSession)
			}
		case *core.Trace:
			switch {
			case event.Approval != nil:
			case isApprovalDecision(event):
				return nil, fmt.Errorf("%w: approval decision at event %d has no preceding pause", ErrInvalidSession, index)
			case event.Head != nil && event.Head.ToolSchemas != nil:
				tools = approvalTools(event.Head.ToolSchemas)
				continue
			default:
				continue
			}
			pending, stopErr := readApprovalStop(sessionID, events[assistantIndex+1:index], assistantIndex, event, tools, calls)
			if stopErr != nil || index == len(events)-1 {
				return pending, stopErr
			}
			index, tools, err = readApprovalDecision(events, index+1, pending, calls[pending.Stop.CallIndex:])
			if err != nil {
				return nil, err
			}
			consumedBatch = true
		}
	}
	return nil, nil
}

func isApprovalDecision(trace *core.Trace) bool {
	return trace != nil && (trace.Decision != nil || trace.Kind == core.ApprovalDecisionTraceKind)
}

func readInitialApprovalTools(events []core.Event) ([]string, error) {
	if len(events) > 0 {
		start, ok := events[0].(*core.SessionStart)
		if ok && start != nil && start.FormatVersion == core.SessionFormatVersion {
			return approvalTools(start.ToolSchemas), nil
		}
	}
	return nil, fmt.Errorf("%w: missing or unsupported session format", ErrInvalidSession)
}

func approvalTools(schemas []core.ToolSchema) []string {
	names := make([]string, len(schemas))
	for i, schema := range schemas {
		names[i] = schema.Name
	}
	return names
}

func readApprovalStop(sessionID string, batch []core.Event, assistantIndex int, trace *core.Trace, tools []string, calls []core.ToolCall) (*PendingApproval, error) {
	stop := trace.Approval
	if trace.Kind != "stop" || trace.Head != nil || trace.Notice != nil || trace.Decision != nil {
		return nil, fmt.Errorf("%w: invalid approval stop trace", ErrInvalidSession)
	}
	if sessionID == "" || stop.SessionID != sessionID || assistantIndex < 0 || stop.AssistantIndex != assistantIndex {
		return nil, fmt.Errorf("%w: approval does not identify this session's latest assistant", ErrInvalidSession)
	}
	if stop.CallIndex < 0 || stop.CallIndex >= len(calls) {
		return nil, fmt.Errorf("%w: approval call index %d is out of range", ErrInvalidSession, stop.CallIndex)
	}
	if err := validateApprovalPrefix(batch, calls, stop.CallIndex); err != nil {
		return nil, err
	}
	call := calls[stop.CallIndex]
	if err := validateApprovalTurn(stop, call, tools); err != nil {
		return nil, err
	}
	record := *stop
	record.Recent = slices.Clone(stop.Recent)
	return &PendingApproval{Stop: record, Call: call, Tools: slices.Clone(tools)}, nil
}

func validateApprovalTurn(stop *core.ApprovalStop, call core.ToolCall, tools []string) error {
	if stop.Iterations < 1 || len(stop.Recent) == 0 || len(stop.Recent) > core.ApprovalRepetitionWindow {
		return fmt.Errorf("%w: invalid approval turn state", ErrInvalidSession)
	}
	if stop.Recent[len(stop.Recent)-1] != core.ApprovalKey(call) {
		return fmt.Errorf("%w: approval repetition window omits the prepared call", ErrInvalidSession)
	}
	if !slices.Contains(tools, call.Name) {
		return fmt.Errorf("%w: approval references inactive tool %q", ErrInvalidSession, call.Name)
	}
	id, err := core.ApprovalID(stop.SessionID, stop.AssistantIndex, stop.CallIndex, call)
	if err != nil || id != stop.ID {
		return fmt.Errorf("%w: approval digest does not match the prepared call", ErrInvalidSession)
	}
	return nil
}

func validateApprovalPrefix(events []core.Event, calls []core.ToolCall, callIndex int) error {
	ids := make(map[string]bool, len(calls))
	for _, call := range calls {
		if call.ID == "" || ids[call.ID] {
			return fmt.Errorf("%w: approval batch contains missing or duplicate call IDs", ErrInvalidSession)
		}
		ids[call.ID] = true
	}
	next := 0
	for _, event := range events {
		if result, ok := event.(*core.ToolResult); ok {
			if next >= callIndex || result.CallID != calls[next].ID {
				return fmt.Errorf("%w: approval result prefix is out of order or the suffix was answered", ErrInvalidSession)
			}
			next++
		} else if !isBatchTrace(event, false) {
			return fmt.Errorf("%w: unexpected event in approval batch", ErrInvalidSession)
		}
	}
	if next != callIndex {
		return fmt.Errorf("%w: approval result prefix is incomplete", ErrInvalidSession)
	}
	return nil
}

func isBatchTrace(event core.Event, stopped bool) bool {
	trace, ok := event.(*core.Trace)
	if !ok || trace.Head != nil || trace.Decision != nil || trace.Approval != nil {
		return false
	}
	switch trace.Kind {
	case "warn", "repair", "cut":
		return true
	case "stop":
		return stopped
	default:
		return false
	}
}

// readApprovalDecision returns the last event inspected so the main scan can
// resume at the next event after the batch. Missing tail results are recoverable.
func readApprovalDecision(events []core.Event, index int, pending *PendingApproval, unanswered []core.ToolCall) (int, []string, error) {
	trace, ok := events[index].(*core.Trace)
	if !ok || trace.Kind != core.ApprovalDecisionTraceKind || trace.Decision == nil ||
		trace.Approval != nil || trace.Notice != nil || trace.Decision.ID != pending.Stop.ID {
		return 0, nil, fmt.Errorf("%w: approval pause is followed by an invalid decision", ErrInvalidSession)
	}
	tools, err := decisionTools(trace, pending)
	if err != nil {
		return 0, nil, err
	}
	for index+1 < len(events) && len(unanswered) > 0 {
		index++
		if result, ok := events[index].(*core.ToolResult); ok && result.CallID == unanswered[0].ID {
			unanswered = unanswered[1:]
		} else if !isBatchTrace(events[index], true) {
			return 0, nil, fmt.Errorf("%w: consumed approval has an invalid result at event %d", ErrInvalidSession, index)
		}
	}
	return index, tools, nil
}

func decisionTools(trace *core.Trace, pending *PendingApproval) ([]string, error) {
	decision := trace.Decision
	if decision.Reason != "" && (decision.Allow || strings.TrimSpace(decision.Reason) == "") {
		return nil, fmt.Errorf("%w: invalid approval decision reason", ErrInvalidSession)
	}
	if trace.Head == nil {
		return pending.Tools, nil
	}
	if trace.Head.ToolSchemas == nil {
		return nil, fmt.Errorf("%w: approval decision head omits the selected tools", ErrInvalidSession)
	}
	tools := approvalTools(trace.Head.ToolSchemas)
	remaining := pending.Tools
	for _, name := range tools {
		index := slices.Index(remaining, name)
		if index < 0 {
			return nil, fmt.Errorf("%w: approval decision has an invalid tool selection", ErrInvalidSession)
		}
		remaining = remaining[index+1:]
	}
	if trace.Decision.Allow && !slices.Contains(tools, pending.Call.Name) {
		return nil, fmt.Errorf("%w: approval decision removed the approved tool", ErrInvalidSession)
	}
	return tools, nil
}
