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
	"github.com/liguyon/mu/internal/skill"
	"github.com/liguyon/mu/internal/tool"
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

func TestSessionCommandToolSelection(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.shows("Tools: edit")
	for _, tc := range []struct{ command, report string }{
		{"/new --tools glob,read,grep", "Tools: read, grep, glob"},
		{"/new", "Tools: read, grep, glob"},
		{"/new\t--tools all", "Tools: read, edit, write, bash, grep, glob"},
		{"/new --tools none", "Tools: none"},
		{"/new", "Tools: none"},
	} {
		d.model, _ = d.model.Update(tea.PasteMsg{Content: tc.command})
		if tc.command == "/new" {
			d.key(tea.KeyEnter, 0) // Accept the built-in completion.
		}
		cmd := d.key(tea.KeyEnter, 0)
		if cmd == nil {
			t.Fatalf("%q did not schedule an operation: %q", tc.command, d.model.View().Content)
		}
		d.runSessionCommand(cmd)
		d.shows(tc.report)
		if got := strings.Count(d.model.View().Content, "Tools:"); got != 1 {
			t.Errorf("%s left %d tool reports, want 1", tc.command, got)
		}
	}
	if a.newCalls != 5 || len(a.inputs) != 0 {
		t.Errorf("new calls = %d, inputs = %v", a.newCalls, a.inputs)
	}
}

func TestSessionCommandRejectsInvalidToolSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ args, warning string }{
		{"--tools", "usage:"},
		{"--tools --tools", "unknown tool"},
		{"--tools none --tools read", "usage:"},
		{"--tools read extra", "usage:"},
		{"--other read", "usage:"},
		{"--tools=read", "usage:"},
		{"--tools unknown", "unknown tool"},
		{"--tools Read", "unknown tool"},
		{"--tools read,read", "duplicate"},
		{"--tools read,,glob", "empty tool"},
		{"--tools all,read", `"all" must be used alone`},
		{"--tools read,none", `"none" must be used alone`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			t.Parallel()
			d, a := openSessionUI(t)
			draft := "/new " + tc.args
			if _, cmd := d.model.Update(tea.PasteMsg{Content: draft}); cmd != nil {
				t.Fatal("pasting the command scheduled skill lookup")
			}
			if cmd := d.key(tea.KeyEnter, 0); cmd != nil {
				t.Fatal("invalid command scheduled an operation")
			}
			d.shows("warn: "+tc.warning, draft, "Tools: edit")
			d.key(tea.KeyBackspace, 0)
			d.hides(draft)
			if a.newCalls != 0 || len(a.inputs) != 0 || a.current.ID != "original" {
				t.Errorf("invalid command changed the session or submitted input")
			}
		})
	}
}

func TestCommittedSessionWithCleanupError(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	a.cleanupErr = errors.New("closing previous session failed")
	d.typeText("/new --tools grep")
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.shows("Tools: grep", "warn: closing previous session failed", "Session head (core 3)")
	d.hides("Tools: edit")
}

func TestSessionCommandResume(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("current conversation")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "current conversation"})
	d.event(agent.Done{Reason: agent.ModelFinished})

	d.openSessionPicker()
	if cmd := d.key(tea.KeyEscape, 0); cmd != nil {
		t.Fatal("Escape in the session picker returned a command")
	}
	d.hides("first session preview", "second session preview")
	d.openSessionPicker()
	d.key(tea.KeyDown, 0)
	result := d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "second")
	d.shows("[y] yes · [n] no", "Re-prefill cost: 37 tok", "1.5s", "current conversation", "old-model")
	d.hides("saved assistant reply", "resumed-model")
	if cmd := d.key('d', tea.ModCtrl); cmd != nil {
		t.Fatal("Ctrl+D during session confirmation returned a command")
	}
	if cmd := d.key(tea.KeyEscape, 0); cmd != nil || d.agent.interrupts != 0 {
		t.Fatal("Escape in session confirmation returned a command or interrupted")
	}
	d.finishSessionCommand(result)
	d.shows("current conversation", "old-model", "Tools: edit")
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
		"resume:", "resumed-model", "Wq 24.0K", "Tools: glob, read")
	d.hides("current conversation", "old-model", "private raw output", "/resume")
	d.toolRow("✗ read  note.txt", "interrupted before completion")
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
	d.event(agent.UserRecorded{Display: "current conversation"})
	d.event(agent.Done{Reason: agent.ModelFinished})

	d.openSessionPicker()
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.shows("current conversation", "old-model", "wrong session selected: first", "Tools: edit")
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

func TestForkPicker(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	a.current.Events = []core.Event{
		&core.SessionStart{FormatVersion: core.SessionFormatVersion},
		&core.User{Text: "duplicate"},
		&core.Assistant{Content: "answer"},
		(*core.User)(nil),
		&core.User{Text: "duplicate"},
		&core.Trace{Kind: "info", Text: "trace"},
		&core.User{Display: "/guide\t\x1b[2J\u009b漢漢漢\nsecond line", Text: "expanded skill body"},
	}
	d.openForkPicker()
	d.shows("Fork before this message", `› Turn 3 · /guide\t\x1b[2J\u009b漢漢漢`, "Turn 2 · duplicate", "Turn 1 · duplicate")
	d.hides("second line", "expanded skill body", "\x1b[2J")
	view := d.model.View().Content
	if strings.Index(view, "Turn 3") >= strings.Index(view, "Turn 2") ||
		strings.Index(view, "Turn 2") >= strings.Index(view, "Turn 1") {
		t.Errorf("fork rows are out of order in %q", view)
	}

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 20, Height: 1})
	d.shows("› Turn 3 · /guide…")
	d.hides("Fork before", "Turn 2")
	d.key(tea.KeyUp, 0)
	d.shows("› Turn 3")
	d.key(tea.KeyDown, 0)
	d.shows("› Turn 2 · duplic…")
	d.key(tea.KeyDown, 0)
	d.key(tea.KeyDown, 0)
	d.shows("› Turn 1 · duplic…")
	d.key(tea.KeyUp, 0)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 100, Height: 4})
	d.shows("Fork before this message", "› Turn 2 · duplicate")

	a.current.ID = "changed after snapshot"
	a.fork = func(_ context.Context, id string, index int) (agent.SessionOutcome, error) {
		if id != "original" || index != 4 {
			t.Errorf("Fork(%q, %d), want Fork(original, 4)", id, index)
		}
		return agent.SessionOutcome{}, nil
	}
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.hides("Fork before this message")
}

func TestForkCommandDismissal(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("/fork extra")
	if cmd := d.key(tea.KeyEnter, 0); cmd != nil {
		t.Fatal("fork with an argument scheduled a command")
	}
	d.shows("warn: usage: /fork")
	d.key('c', tea.ModCtrl)
	d.openForkPicker()
	d.shows("No user messages to fork before.")
	d.hides("Fork before this message")

	a.current.Events = []core.Event{&core.User{Text: "fork candidate"}}
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEscape}, {Code: 'c', Mod: tea.ModCtrl}} {
		d.openForkPicker()
		d.shows("fork candidate")
		d.key(key.Code, key.Mod)
		d.hides("fork candidate")
		if d.model.View().Cursor == nil || d.agent.interrupts != 0 {
			t.Fatal("dismissing the picker did not restore editing or interrupted the agent")
		}
	}
	d.typeText("start a turn")
	d.key(tea.KeyEnter, 0)
	d.typeText("/fork")
	if cmd := d.key(tea.KeyEnter, 0); cmd != nil || len(a.inputs) != 1 {
		t.Fatal("fork was processed during a turn")
	}
	d.hides("fork candidate")
}

func TestForkSessionOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err                                 error
		name                                string
		committed, cancelBefore, cancelLate bool
	}{
		{name: "committed", committed: true},
		{name: "failed", err: errors.New("publication failed")},
		{name: "cleanup error", committed: true, err: errors.New("closing source failed")},
		{name: "canceled before publication", err: context.Canceled, cancelBefore: true},
		{name: "canceled after publication", committed: true, cancelLate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d, a := openSessionUI(t)
			d.typeText("source transcript")
			d.key(tea.KeyEnter, 0)
			d.event(agent.UserRecorded{Display: "source transcript"})
			d.event(agent.Done{Reason: agent.ModelFinished})
			a.current.Events = []core.Event{&core.User{Text: "retained"}, &core.User{Text: "source transcript"}}
			const provenance = "Forked from session original before turn 2"
			a.fork = func(ctx context.Context, id string, index int) (agent.SessionOutcome, error) {
				if id != "original" || index != 1 {
					t.Errorf("default selection forked before %q event %d", id, index)
				}
				if tc.cancelBefore {
					return agent.SessionOutcome{}, ctx.Err()
				}
				if !tc.committed {
					return agent.SessionOutcome{}, tc.err
				}
				a.current = agent.SessionView{ID: "forked", Model: "fork-model", Wq: 32768, ToolNames: []string{"read"},
					Events: []core.Event{a.current.Events[0], &core.Trace{Kind: "fork", Text: provenance}}}
				return agent.SessionOutcome{Committed: true, View: a.current}, tc.err
			}
			d.openForkPicker()
			cmd := d.key(tea.KeyEnter, 0)
			if tc.cancelBefore {
				d.key('c', tea.ModCtrl)
			}
			result := runCommand(t, cmd)
			if tc.cancelLate {
				d.key('c', tea.ModCtrl)
			}
			d.model, _ = d.model.Update(result)
			if tc.err != nil {
				d.shows("warn: " + tc.err.Error())
			}
			if !tc.committed {
				d.shows("source transcript", "old-model", "Tools: edit")
				d.hides(provenance, "fork-model")
				return
			}
			d.shows("retained", "fork: "+provenance, "fork-model", "Wq 32.0K", "Tools: read")
			d.hides("source transcript", "old-model", "/fork", "[y] yes")
			if d.model.View().Cursor == nil {
				t.Fatal("fork left the composer unfocused")
			}
			d.typeText("next prompt")
			d.key(tea.KeyEnter, 0)
			if len(a.inputs) != 2 || a.inputs[1].Text != "next prompt" {
				t.Errorf("submitted inputs = %+v, want the next prompt from an empty composer", a.inputs)
			}
		})
	}
}

func TestSessionCommandReload(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("keep this conversation")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "keep this conversation"})
	d.event(agent.Done{Reason: agent.ModelFinished})
	a.current.Events = []core.Event{&core.User{Text: "keep this conversation"}}

	d.typeText("/reload")
	d.key(tea.KeyEnter, 0)
	result := d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "reload")
	d.shows("[y] yes · [n] no", "Re-prefill cost: 37 tok", "old-model")
	d.typeText("n")
	d.finishSessionCommand(result)
	d.shows("keep this conversation", "old-model", "Tools: edit")
	d.hides("reload: new snapshot", "Re-prefill cost")

	d.typeText("/reload")
	d.key(tea.KeyEnter, 0)
	result = d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "reload")
	d.typeText("y")
	d.finishSessionCommand(result)
	d.shows("keep this conversation", "reload: new snapshot", "reloaded-model", "Wq 32.0K", "Tools: none")
	d.hides("old-model", "/reload")
	if len(a.inputs) != 1 {
		t.Errorf("submitted inputs = %+v, want only the conversation", a.inputs)
	}
}

type sessionUIAgent struct {
	*fakeAgent
	done       <-chan struct{}
	asks       chan sessionUIAsk
	sessions   []agent.SessionInfo
	cleanupErr error
	fork       func(context.Context, string, int) (agent.SessionOutcome, error)
	current    agent.SessionView
	newCalls   int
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
		current:   agent.SessionView{ID: "original", Model: "old-model", Wq: 16384, ToolNames: []string{"edit"}},
		asks:      make(chan sessionUIAsk, 1),
	}
	m := ui.New(a, ui.FooterInfo{Model: "old-model", Wq: 16384, ToolNames: a.current.ToolNames}, testSkills{
		entries: func() ([]skill.Entry, error) { return []skill.Entry{{Name: "new"}, {Name: "fork"}}, nil },
		body: func(string) (string, string, error) {
			t.Error("session command reached skill lookup")
			return "", "", errors.New("unexpected skill lookup")
		},
	})
	pump := m.Init()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return &uiDriver{t: t, model: m, agent: a.fakeAgent, pump: pump}, a
}

func (a *sessionUIAgent) New(context.Context) (agent.SessionOutcome, error) {
	a.newCalls++
	a.current = agent.SessionView{ID: "fresh", Model: "new-model", Wq: 32768, ToolNames: a.current.ToolNames}
	return agent.SessionOutcome{Committed: true, View: a.current, HeadReport: "Session head (core 3)"}, a.cleanupErr
}

func (a *sessionUIAgent) NewWithSelection(ctx context.Context, selection agent.ToolSelection) (agent.SessionOutcome, error) {
	schemas := tool.NewSelected("", nil, selection).Schemas()
	a.current.ToolNames = make([]string, len(schemas))
	for i, schema := range schemas {
		a.current.ToolNames[i] = schema.Name
	}
	return a.New(ctx)
}

func (a *sessionUIAgent) Sessions(context.Context) ([]agent.SessionInfo, []agent.SessionFailure, error) {
	if a.sessions != nil {
		return a.sessions, nil, nil
	}
	return []agent.SessionInfo{
		{ID: "first", StartedAt: time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC), Model: "first-model", FirstUserLine: "first session preview", PeakTokens: 913},
		{ID: "second", StartedAt: time.Date(2026, 10, 9, 15, 20, 0, 0, time.UTC), Model: "second-model", FirstUserLine: "second session preview", PeakTokens: 827},
	}, nil, nil
}

func (a *sessionUIAgent) Resume(ctx context.Context, id string) (agent.SessionOutcome, error) {
	if id != "second" {
		return agent.SessionOutcome{}, errors.New("wrong session selected: " + id)
	}
	if a.confirm(ctx, id, "Resume") {
		a.current = agent.SessionView{ID: id, Model: "resumed-model", Wq: 24576, ToolNames: []string{"glob", "read"}, Events: []core.Event{
			&core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: "saved-model", W: 32768, Wq: 24576, Ceiling: 24576},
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
		a.current.ToolNames = nil
		a.current.Events = append(slices.Clone(a.current.Events), &core.Trace{Kind: "reload", Text: "new snapshot"})
		return agent.SessionOutcome{Committed: true, View: a.current}, nil
	}
	return agent.SessionOutcome{}, nil
}

func (a *sessionUIAgent) CurrentSession() agent.SessionView { return a.current }

func (a *sessionUIAgent) Fork(ctx context.Context, id string, index int) (agent.SessionOutcome, error) {
	return a.fork(ctx, id, index)
}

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

func (d *uiDriver) openForkPicker() {
	d.t.Helper()
	d.typeText("/fork")
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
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

func TestConfirmationActionRow(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("/reload ")
	result := d.beginSessionConfirmation(a, d.key(tea.KeyEnter, 0), "reload")
	for _, tt := range []struct {
		want  string
		width int
	}{
		{"[y] yes · [n] no", 22},
		{"[y][n]", 8},
		{"yn", 2},
	} {
		d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: tt.width, Height: 1})
		d.shows(tt.want)
	}
	d.typeText("n")
	d.finishSessionCommand(result)
}
