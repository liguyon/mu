package agent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
)

func TestFoldWarningRecovery(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"direct attachment", "startup resume", "interactive resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkFoldWarningRecovery(t, name)
		})
	}
}

func checkFoldWarningRecovery(t *testing.T, entry string) {
	t.Helper()
	const window = 16384
	model := traceTestModel{}
	options := Options{Budget: ctxmgr.NewBudget(window)}
	store := traceTestStore{workspace: t.TempDir()}
	start := func() *core.SessionStart {
		return &core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: "model", Wq: window}
	}
	lifecycle := Lifecycle{
		Store: store,
		Bind:  func(tool.Selection) (Tools, []core.ToolSchema, error) { return nil, nil, nil },
		Probe: func(context.Context, string) (Model, string, string, int, error) {
			return model, "model", "", window, nil
		},
		Build: func(context.Context, string, tool.Selection) (LifecycleBuild, error) {
			return LifecycleBuild{Model: model, Start: start(), Options: options}, nil
		},
	}
	target, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := target.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	for _, event := range []core.Event{
		start(),
		&core.User{Text: "before warning"},
		&core.Trace{Kind: "warn", Text: "No further reductions available", Notice: &core.TraceNotice{Type: core.TraceFoldExhausted}},
		&core.User{Text: "after warning"},
	} {
		if appendErr := target.Append(event); appendErr != nil {
			t.Fatal(appendErr)
		}
	}
	a := openWarningSession(t, entry, model, options, target, lifecycle)
	t.Cleanup(func() {
		if closeErr := a.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	before := len(a.log.Events())
	report := FoldReport{After: 2, Target: 1}
	if stop := a.warnFoldExhausted(report); stop.reason != "" || !a.foldWarned || len(a.log.Events()) != before {
		t.Fatalf("recovered fold warning was repeated, stop=%+v", stop)
	}
	forked, err := a.Fork(t.Context(), target.ID(), 3)
	if err != nil || !forked.Committed || !a.foldWarned {
		t.Fatalf("fork retaining warning committed=%t, warned=%t, err=%v", forked.Committed, a.foldWarned, err)
	}
	forked, err = a.Fork(t.Context(), forked.View.ID, 1)
	if err != nil || !forked.Committed || a.foldWarned {
		t.Fatalf("fork before warning committed=%t, warned=%t, err=%v", forked.Committed, a.foldWarned, err)
	}
	a.foldWarned = true
	fresh, err := a.New(t.Context())
	if err != nil || !fresh.Committed || a.foldWarned {
		t.Fatalf("fresh session committed=%t, warned=%t, err=%v", fresh.Committed, a.foldWarned, err)
	}
}

func openWarningSession(t *testing.T, entry string, model Model, options Options, target SessionHandle, lifecycle Lifecycle) *Agent {
	t.Helper()
	if entry == "direct attachment" {
		a := New(model, target, nil, nil, options)
		a.ConfigureLifecycle(lifecycle, target, "model", "", options.Budget.PromptCap+options.Budget.Reserve)
		return a
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	if entry == "startup resume" {
		a, err := StartResumed(t.Context(), target.ID(), lifecycle, nil, options)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := newAgent(nil, nil, options)
	a.lifecycle = lifecycle
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := a.Resume(ctx, target.ID())
		result <- err
	}()
	select {
	case event := <-a.Events():
		ask, ok := event.(Ask)
		if !ok || ask.Kind != Confirm {
			t.Fatalf("resume event = %#v", event)
		}
		ask.Reply <- Answer{Allow: true}
	case err := <-result:
		t.Fatalf("resume returned before confirmation: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	return a
}

type traceTestStore struct {
	SessionStore
	workspace string
}

func (s traceTestStore) Create() (SessionHandle, error) {
	return wrapTraceSession(session.Create(s.workspace))
}
func (s traceTestStore) Open(id string) (SessionHandle, error) {
	return wrapTraceSession(session.OpenForResume(s.workspace, id))
}
func (s traceTestStore) Fork(ctx context.Context, source SessionHandle, cutoff int, tail ...core.Event) (SessionHandle, error) {
	active, ok := source.(traceTestSession)
	if !ok {
		return nil, errors.New("unexpected trace test session handle")
	}
	return wrapTraceSession(active.Fork(ctx, cutoff, tail...))
}

type traceTestModel struct{ Model }

func (traceTestModel) Render(context.Context, core.Request) (string, error)   { return "", nil }
func (traceTestModel) Tokenize(context.Context, string) ([]core.Piece, error) { return nil, nil }

type traceTestSession struct{ *session.Session }

func (s traceTestSession) ID() string { return filepath.Base(s.Directory()) }

func wrapTraceSession(log *session.Session, err error) (SessionHandle, error) {
	if err != nil {
		return nil, err
	}
	return traceTestSession{log}, nil
}
