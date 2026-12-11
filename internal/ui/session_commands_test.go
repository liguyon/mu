package ui_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestSessionCommandNew(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("previous conversation")
	d.key(tea.KeyEnter, 0)
	d.event(agent.TextDelta{Text: "previous answer"})
	d.event(agent.Done{Reason: agent.ModelFinished})

	d.typeText("/new")
	d.key(tea.KeyEnter, 0)
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.hides("previous conversation", "previous answer", "old-model", "/new")
	d.shows("new-model", "Wq 32.0K", "Session head (core 3)")
	if got := strings.Count(d.model.View().Content, "Session head ("); got != 1 {
		t.Errorf("head report count = %d, want 1", got)
	}
	if got := a.CurrentSession().ID; got != "fresh" {
		t.Errorf("current session = %q, want fresh", got)
	}
	if len(a.inputs) != 1 {
		t.Fatalf("submitted inputs = %+v, want only the previous conversation", a.inputs)
	}
	d.typeText("next conversation")
	d.key(tea.KeyEnter, 0)
	if len(a.inputs) != 2 || a.inputs[1].Text != "next conversation" {
		t.Errorf("submitted inputs = %+v, want the new conversation", a.inputs)
	}
}

func TestSessionCommandResume(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("current conversation")
	d.key(tea.KeyEnter, 0)
	d.event(agent.Done{Reason: agent.ModelFinished})

	d.openSessionPicker()
	if cmd := d.key(tea.KeyEscape, 0); cmd != nil {
		t.Fatal("Escape in the session picker returned a command")
	}
	d.hides("first session preview", "second session preview")
	d.openSessionPicker()
	d.key(tea.KeyDown, 0)
	result := d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "second")
	d.shows("Re-prefill cost: 37 tok", "1.5s", "current conversation", "old-model")
	d.hides("saved assistant reply", "resumed-model")
	if cmd := d.key('d', tea.ModCtrl); cmd != nil {
		t.Fatal("Ctrl+D during session confirmation returned a command")
	}
	if cmd := d.key(tea.KeyEscape, 0); cmd != nil || d.agent.interrupts != 0 {
		t.Fatal("Escape in session confirmation returned a command or interrupted")
	}
	d.finishSessionCommand(result)
	d.shows("current conversation", "old-model")
	d.hides("saved assistant reply", "Re-prefill cost")
	if got := a.CurrentSession().ID; got != "original" {
		t.Errorf("current session after declining = %q, want original", got)
	}

	d.openSessionPicker()
	d.key(tea.KeyDown, 0)
	result = d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "second")
	d.typeText("y")
	d.finishSessionCommand(result)
	d.shows("saved user message", "saved assistant reply", "warn: model changed",
		"resume:", "resumed-model", "Wq 24.0K")
	d.hides("current conversation", "old-model", "private raw output", "/resume")
	d.toolPair("✗ read  note.txt", "interrupted before completion")
	if got := a.CurrentSession().ID; got != "second" {
		t.Errorf("current session after accepting = %q, want second", got)
	}
	if len(a.inputs) != 1 {
		t.Errorf("submitted inputs = %+v, want only the original conversation", a.inputs)
	}
}

func TestSessionCommandResumeFailureKeepsActiveView(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("current conversation")
	d.key(tea.KeyEnter, 0)
	d.event(agent.Done{Reason: agent.ModelFinished})

	d.openSessionPicker()
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.shows("current conversation", "old-model", "wrong session selected: first")
	d.hides("saved assistant reply", "resumed-model", "first session preview")
	if got := a.CurrentSession().ID; got != "original" {
		t.Errorf("current session after failure = %q, want original", got)
	}
}

func TestSessionPickerEscapesPersistedText(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	a.sessions = []agent.SessionInfo{{
		ID: "saved", Model: "model\x1b[31m", FirstUserLine: "preview\t\r\x1b[2J\u009b",
	}}
	d.typeText("/resume")
	d.key(tea.KeyEnter, 0)
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.shows(`model\x1b[31m`, `preview\t\r\x1b[2J\u009b`)
	if view := d.model.View().Content; strings.Contains(view, "\x1b[31m") || strings.Contains(view, "\x1b[2J") {
		t.Errorf("picker emitted a persisted terminal sequence in %q", view)
	}

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 16, Height: 40})
	d.shows(`preview\t\r…`)
}

func TestSessionCommandReload(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("keep this conversation")
	d.key(tea.KeyEnter, 0)
	d.event(agent.Done{Reason: agent.ModelFinished})
	a.current.Events = []core.Event{&core.User{Text: "keep this conversation"}}

	d.typeText("/reload")
	d.key(tea.KeyEnter, 0)
	result := d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "reload")
	d.shows("Re-prefill cost: 37 tok", "old-model")
	d.typeText("n")
	d.finishSessionCommand(result)
	d.shows("keep this conversation", "old-model")
	d.hides("reload: new snapshot", "Re-prefill cost")

	d.typeText("/reload")
	d.key(tea.KeyEnter, 0)
	result = d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "reload")
	d.typeText("y")
	d.finishSessionCommand(result)
	d.shows("keep this conversation", "reload: new snapshot", "reloaded-model", "Wq 32.0K")
	d.hides("old-model", "/reload")
	if len(a.inputs) != 1 {
		t.Errorf("submitted inputs = %+v, want only the conversation", a.inputs)
	}
}

type sessionUIAgent struct {
	*fakeAgent
	done     <-chan struct{}
	asks     chan sessionUIAsk
	sessions []agent.SessionInfo
	current  agent.SessionView
}

type sessionUIAsk struct {
	operation string
	event     agent.Ask
}

func openSessionUI(t *testing.T) (*uiDriver, *sessionUIAgent) {
	t.Helper()
	a := &sessionUIAgent{
		done:      t.Context().Done(),
		fakeAgent: &fakeAgent{events: make(chan agent.Event, 1)},
		current:   agent.SessionView{ID: "original", Model: "old-model", Wq: 16384},
		asks:      make(chan sessionUIAsk, 1),
	}
	m := ui.New(a, ui.FooterInfo{Model: "old-model", Wq: 16384}, nil)
	pump := m.Init()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return &uiDriver{t: t, model: m, agent: a.fakeAgent, pump: pump}, a
}

func (a *sessionUIAgent) New(context.Context) (agent.SessionOutcome, error) {
	a.current = agent.SessionView{ID: "fresh", Model: "new-model", Wq: 32768}
	return agent.SessionOutcome{Committed: true, View: a.current, HeadReport: "Session head (core 3)"}, nil
}

func (a *sessionUIAgent) Sessions(context.Context) ([]agent.SessionInfo, error) {
	if a.sessions != nil {
		return a.sessions, nil
	}
	return []agent.SessionInfo{
		{ID: "first", StartedAt: time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC), Model: "first-model", FirstUserLine: "first session preview", PeakTokens: 913},
		{ID: "second", StartedAt: time.Date(2026, 10, 9, 15, 20, 0, 0, time.UTC), Model: "second-model", FirstUserLine: "second session preview", PeakTokens: 827},
	}, nil
}

func (a *sessionUIAgent) Resume(ctx context.Context, id string) (agent.SessionOutcome, error) {
	if id != "second" {
		return agent.SessionOutcome{}, errors.New("wrong session selected: " + id)
	}
	if a.confirm(ctx, id, "Resume") {
		a.current = agent.SessionView{ID: id, Model: "resumed-model", Wq: 24576, Events: []core.Event{
			&core.SessionStart{Model: "saved-model", W: 32768, Wq: 24576, Ceiling: 24576},
			&core.User{Text: "saved user message"},
			&core.Assistant{Content: "saved assistant reply", ToolCalls: []core.ToolCall{
				{ID: "saved-call", Name: "read", Arguments: `{"path":"note.txt"}`},
			}},
			&core.ToolResult{CallID: "saved-call", Text: "private raw output", Summary: "interrupted before completion", IsError: true},
			&core.Trace{Kind: "warn", Text: "model changed"},
			&core.Trace{Kind: "resume", Text: "replayed records"},
		}}
		return agent.SessionOutcome{Committed: true, View: a.current}, nil
	}
	return agent.SessionOutcome{}, nil
}

func (a *sessionUIAgent) Reload(ctx context.Context) (agent.SessionOutcome, error) {
	if a.confirm(ctx, "reload", "Reload") {
		a.current.Model, a.current.Wq = "reloaded-model", 32768
		a.current.Events = append(slices.Clone(a.current.Events), &core.Trace{Kind: "reload", Text: "new snapshot"})
		return agent.SessionOutcome{Committed: true, View: a.current}, nil
	}
	return agent.SessionOutcome{}, nil
}

func (a *sessionUIAgent) CurrentSession() agent.SessionView { return a.current }

func (a *sessionUIAgent) Close() error { return nil }

func (a *sessionUIAgent) confirm(ctx context.Context, operation, label string) bool {
	reply := make(chan agent.Answer, 1)
	a.asks <- sessionUIAsk{operation: operation, event: agent.Ask{
		Kind: agent.Confirm, Message: label + " session? Re-prefill cost: 37 tok · 1.5s", Reply: reply,
	}}
	select {
	case answer := <-reply:
		return answer.Allow
	case <-ctx.Done():
		return false
	case <-a.done:
		return false
	}
}

func (d *uiDriver) openSessionPicker() {
	d.t.Helper()
	d.typeText("/resume")
	d.key(tea.KeyEnter, 0)
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.shows("2026", "first-model", "first session preview", "913", "second-model", "second session preview", "827")
}

func (d *uiDriver) runSessionCommand(cmd tea.Cmd) {
	d.t.Helper()
	d.model, _ = d.model.Update(runCommand(d.t, cmd))
}

func (d *uiDriver) beginSessionConfirmation(a *sessionUIAgent, cmd tea.Cmd, operation string) <-chan tea.Msg {
	d.t.Helper()
	if cmd == nil {
		d.t.Fatal("UI did not schedule the session operation")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	select {
	case ask := <-a.asks:
		if ask.operation != operation {
			d.t.Fatalf("operation = %q, want %q", ask.operation, operation)
		}
		d.event(ask.event)
	case <-result:
		d.t.Fatal("session operation ended before asking for confirmation")
	case <-time.After(2 * time.Second):
		d.t.Fatal("session operation did not ask for confirmation")
	}
	return result
}

func (d *uiDriver) finishSessionCommand(result <-chan tea.Msg) {
	d.t.Helper()
	select {
	case msg := <-result:
		d.model, _ = d.model.Update(msg)
	case <-time.After(2 * time.Second):
		d.t.Fatal("session operation did not finish after answering confirmation")
	}
}

func TestConfirmationIgnoresExpiredRequest(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("/reload ")
	cmd := d.key(tea.KeyEnter, 0)
	expired := make(chan struct{})
	close(expired)
	reply := make(chan agent.Answer, 1)
	d.event(agent.Ask{
		Kind: agent.Confirm, Done: expired, Reply: reply, Message: "expired confirmation",
	})
	d.typeText("y")
	d.hides("expired confirmation")
	select {
	case answer := <-reply:
		t.Errorf("expired confirmation was answered: %+v", answer)
	default:
	}
	result := d.beginSessionConfirmation(a, cmd, "reload")
	d.typeText("yy")
	d.finishSessionCommand(result)
	d.shows("reloaded-model")
}
