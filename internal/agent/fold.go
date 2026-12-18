package agent

import (
	"context"
	"fmt"
	"slices"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

// FoldReport gives measured prompt counts and the number of committed fold events.
// An After count above Target means no more eligible history could be folded.
type FoldReport struct {
	NoOp   string
	Before int
	After  int
	Target int
	Folds  int
}

type measuredFold struct {
	trace string
	event core.Fold
}

type foldPlan struct {
	request core.Request
	batches []measuredFold
	report  FoldReport
}

// Fold measures and folds the active session while idle.
func (a *Agent) Fold(parent context.Context) (FoldReport, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return FoldReport{}, err
	}
	defer finish()

	events := a.log.Events()
	if historyErr := checkActiveHistory(events); historyErr != nil {
		return FoldReport{}, historyErr
	}
	req := ctxmgr.Compile(events)
	a.applyActiveDefaults(&req, events)
	pieces, err := a.countRequest(ctx, req)
	if err != nil {
		return FoldReport{}, err
	}
	plan, err := a.planFolds(ctx, events, req, pieces)
	if err != nil {
		return FoldReport{}, err
	}
	if err := ctx.Err(); err != nil {
		return FoldReport{}, err
	}
	if err := a.commitFolds(plan, false); err != nil {
		return FoldReport{}, err
	}
	report := plan.report
	if report.Folds == 0 {
		report.NoOp = "no eligible history can be folded"
		if report.After <= report.Target {
			report.NoOp = "already at or below target"
		}
	}
	return report, nil
}

func (a *Agent) planFolds(ctx context.Context, events []core.Event, req core.Request, original []core.Piece) (foldPlan, error) {
	budget := a.options.Budget
	target := config.FoldTarget(budget.PromptCap + budget.Reserve)
	count := len(original)
	plan := foldPlan{request: req, report: FoldReport{Before: count, After: count, Target: target}}
	working := slices.Clone(events)
	meter := ctxmgr.FoldMeter{
		Counts: a.foldCounts, ArtifactPath: a.log.ArtifactPath,
		Pieces: func(text string) ([]core.Piece, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return a.model.Tokenize(ctx, text)
		},
	}
	for plan.report.After > target {
		if err := ctx.Err(); err != nil {
			return foldPlan{}, err
		}
		fold, err := ctxmgr.PlanFold(working, budget, plan.report.After, meter)
		if err != nil {
			return foldPlan{}, err
		}
		if cancelErr := ctx.Err(); cancelErr != nil {
			return foldPlan{}, cancelErr
		}
		if len(fold.Masks) == 0 {
			break
		}
		working = append(working, &fold)
		candidate := ctxmgr.Compile(working)
		a.applyActiveDefaults(&candidate, working)
		pieces, err := a.countRequest(ctx, candidate)
		if err != nil {
			return foldPlan{}, err
		}
		cost := newSuffixTokens(original, pieces)
		trace := fmt.Sprintf("prompt %d → %d tokens · %d tokens re-prefill", plan.report.After, len(pieces), cost)
		if rate := a.lastPrefillRate; validPrefillRate(rate) {
			trace += fmt.Sprintf(" · %.1fs", float64(cost)/rate)
		}
		plan.batches = append(plan.batches, measuredFold{event: fold, trace: trace})
		plan.request, plan.report.After = candidate, len(pieces)
	}
	plan.report.Folds = len(plan.batches)
	return plan, nil
}

func (a *Agent) commitFolds(plan foldPlan, live bool) error {
	for _, batch := range plan.batches {
		if err := a.log.Append(&batch.event); err != nil {
			return fmt.Errorf("append fold: %w", err)
		}
		trace := Trace{Kind: "fold", Text: batch.trace}
		if err := a.log.Append(&core.Trace{Kind: trace.Kind, Text: trace.Text}); err != nil {
			return fmt.Errorf("append fold trace: %w", err)
		}
		if live {
			a.events <- trace
		}
	}
	return nil
}

func (a *Agent) warnFoldExhausted(report FoldReport) turnStop {
	ceiling := a.options.Budget.PromptCap
	if report.After <= report.Target || report.After > ceiling || a.foldWarned {
		return turnStop{}
	}
	if err := a.recordNotice("warn", fmt.Sprintf("fold exhausted; %d tokens of prompt room remain", ceiling-report.After),
		&core.TraceNotice{Type: core.TraceFoldExhausted}); err != nil {
		return failed(PersistenceError, fmt.Errorf("append fold warning: %w", err))
	}
	a.foldWarned = true
	return turnStop{}
}
