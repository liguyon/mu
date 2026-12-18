package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/session"
)

func (intent ResumeIntent) validate(pending *session.PendingApproval) error {
	switch intent.Mode {
	case ResumeTask:
		if pending != nil {
			return fmt.Errorf("%w: %s", ErrApprovalPending, pending.Stop.SessionID)
		}
	case ResumeApprove, ResumeDeny:
		if pending == nil || pending.Stop.ID != intent.ApprovalID {
			return ErrStaleApproval
		}
	default:
		return errors.New("unknown session resume mode")
	}
	return nil
}

//nolint:nilnil // A nil snapshot means the recorded selection remains active.
func narrowedResumeHead(events []core.Event, requested *ToolSelection, pending *session.PendingApproval, mode ResumeMode) (*core.HeadSnapshot, error) {
	if requested == nil {
		return nil, nil
	}
	names := requested.Names()
	req := ctxmgr.Compile(sessionHeadEvents(events, nil))
	current := schemaNames(req.Tools)
	for _, name := range names {
		if !slices.Contains(current, name) {
			return nil, fmt.Errorf("%w: tool %q is outside the recorded selection", ErrInvalidToolSelection, name)
		}
	}
	if mode == ResumeApprove && !slices.Contains(names, pending.Call.Name) {
		return nil, fmt.Errorf("%w: approval requires tool %q", ErrInvalidToolSelection, pending.Call.Name)
	}
	if len(names) == len(current) {
		return nil, nil
	}
	head := latestHeadSnapshot(events)
	start, _ := firstStart(events) // The approval reader validated the start.
	if head.W == 0 {
		head.W = start.W
	}
	if head.Ceiling == 0 {
		head.Ceiling = start.Ceiling
	}
	head.Wq = recordedWq(events, start)
	head.RequestSettings = &core.RequestSettings{Params: req.Params, MaxTokens: req.MaxTokens}
	head.ToolSchemas = make([]core.ToolSchema, 0, len(names))
	for _, schema := range req.Tools {
		if slices.Contains(names, schema.Name) {
			head.ToolSchemas = append(head.ToolSchemas, schema)
		}
	}
	return &head, nil
}

func sessionHeadEvents(events []core.Event, override *core.HeadSnapshot) []core.Event {
	head := []core.Event{events[0]}
	for _, event := range events {
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Head != nil {
			head = append(head, trace)
		}
	}
	if override != nil {
		head = append(head, &core.Trace{Head: override})
	}
	return head
}

//nolint:nilnil // A nil snapshot means no head measurement or update is needed.
func measureResumeHead(ctx context.Context, model Model, lifecycle Lifecycle, head *core.HeadSnapshot) (*core.HeadSnapshot, error) {
	if head == nil {
		return nil, nil
	}
	if lifecycle.MeasureHead == nil {
		return nil, errors.New("measure resume head: unavailable")
	}
	measured, err := lifecycle.MeasureHead(ctx, model, *head)
	if err != nil {
		return nil, fmt.Errorf("measure resume head: %w", err)
	}
	return &measured, nil
}

func commitApprovalDecision(ctx context.Context, target SessionHandle, recorded recordedSession, build LifecycleBuild, head *core.HeadSnapshot, decision core.ApprovalDecision) error {
	if model, ok := build.Model.(turnModel); ok {
		window, _, err := model.CheckTurn(ctx)
		if err != nil {
			return err
		}
		if err := validateTurnWindow(recorded.start.Model, window, recorded.wq, recorded.request.Params.ReasoningBudget); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	writer, ok := target.(interface{ AppendSynced(core.Event) error })
	if !ok {
		return fmt.Errorf("%w: session does not support synced append", ErrDecisionPersistence)
	}
	message := "Delegated tool call denied"
	if decision.Allow {
		message = "Delegated tool call approved once"
	}
	if err := writer.AppendSynced(&core.Trace{Kind: core.ApprovalDecisionTraceKind, Text: message, Head: head, Decision: &decision}); err != nil {
		return fmt.Errorf("%w: %w", ErrDecisionPersistence, err)
	}
	return nil
}
