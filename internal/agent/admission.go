package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

type turnModel interface {
	CheckTurn(context.Context) (window int, cold bool, err error)
}

// PrepareTurn checks whether the active session can start a turn. The returned
// function may be used once, while ctx is live and no other operation has intervened.
func (a *Agent) PrepareTurn(ctx context.Context) (func(Input) error, error) {
	return a.prepareTurn(ctx, false)
}

// Submit checks readiness and starts an interactive turn.
func (a *Agent) Submit(input Input) error {
	return a.submitContext(context.Background(), input, false)
}

// SubmitDelegated starts a turn that stops when workspace policy requires approval.
func (a *Agent) SubmitDelegated(input Input) error {
	return a.SubmitDelegatedContext(context.Background(), input)
}

// SubmitDelegatedContext checks readiness with ctx and starts a delegated turn.
// After acceptance, Interrupt controls the running turn.
func (a *Agent) SubmitDelegatedContext(ctx context.Context, input Input) error {
	return a.submitContext(ctx, input, true)
}

func (a *Agent) submitContext(ctx context.Context, input Input, delegated bool) error {
	start, err := a.prepareTurn(ctx, delegated)
	if err != nil {
		return err
	}
	return start(input)
}

func (a *Agent) prepareTurn(parent context.Context, delegated bool) (func(Input) error, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return nil, err
	}
	defer finish()
	a.mu.Lock()
	version := a.admissionVersion
	model, routerBacked := a.model.(turnModel)
	a.mu.Unlock()
	if routerBacked {
		if err := a.checkTurn(ctx, model); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return func(input Input) error {
		return a.startPreparedTurn(parent, version, input, delegated)
	}, nil
}

func (a *Agent) checkTurn(ctx context.Context, model turnModel) error {
	window, cold, err := model.CheckTurn(ctx)
	a.mu.Lock()
	if cold {
		a.lastPrefillRate = 0
		a.options.InitialPrefillRate = 0
	}
	clear(a.foldCounts)
	a.lastCache = core.Timings{}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	events := a.log.Events()
	start, ok := firstStart(events)
	if !ok {
		return errors.New("active session has no start record")
	}
	req := ctxmgr.Compile(events)
	a.applyActiveDefaults(&req, events)
	if err := validateSessionWindow(window, recordedWq(events, start), req.Params.ReasoningBudget); err != nil {
		return fmt.Errorf("validate turn window for model %q: %w", start.Model, err)
	}
	return nil
}

func (a *Agent) startPreparedTurn(parent context.Context, version uint64, input Input, delegated bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := parent.Err(); err != nil {
		return err
	}
	if a.closed || a.lifecycleBusy || a.cancel != nil || a.admissionVersion != version {
		return errors.New("turn preparation is no longer current")
	}
	a.admissionVersion++
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	a.cancel = cancel
	previous := a.notified
	notified := make(chan struct{})
	a.notified = notified
	go a.run(ctx, input, delegated, previous, notified)
	return nil
}
