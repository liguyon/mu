package ui_test

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestTurnTranscript(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("inspect")
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("two lines")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "inspect\ntwo lines"})
	if len(d.agent.inputs) != 1 || d.agent.inputs[0].Text != "inspect\ntwo lines" {
		t.Fatalf("submitted inputs = %+v, want one multiline input", d.agent.inputs)
	}

	d.typeText("queued")
	d.key(tea.KeyEnter, 0)
	d.event(agent.State{Phase: agent.ActivityGenerating})
	d.shows("generating")
	d.event(agent.TextDelta{Text: "Found "})
	d.event(agent.TextDelta{Text: "the cause."})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "read", Arguments: `{"path":"sample.go", "start_line":1,"end_line":3}`}})
	d.event(agent.ToolDone{CallID: "one", Summary: "3 lines", Truncation: "[lines elided]", Counted: true, RetainedTokens: 24, Outcome: core.ToolSucceeded})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "read", Arguments: `{"path":"missing.go"}`}})
	d.event(agent.ToolDone{CallID: "two", Summary: "file missing\nraw output", Outcome: core.ToolFailed})
	d.event(agent.Trace{Kind: "cut", Text: "read one · 24 tok → 20 tok"})
	d.event(agent.Trace{Kind: "warn", Text: "write overwrote notes.txt"})
	d.event(agent.Trace{Kind: "stop", Text: "completion wording changed", Notice: &core.TraceNotice{Type: core.TraceModelFinished}})
	d.shows("inspect", "two lines", "Found the cause.", "cut: read one", "warn: write overwrote notes.txt")
	d.hides("raw output", "queued", "stop: completion wording changed")
	d.toolRow("✓ read  sample.go 1-3", "3 lines · capped")
	d.toolRow("✗ read  missing.go", "file missing")

	d.event(agent.State{Phase: agent.ActivityIdle})
	d.typeText("still busy")
	d.key(tea.KeyEnter, 0)
	if len(d.agent.inputs) != 1 {
		t.Fatalf("submitted inputs before Done = %+v, want only the first input", d.agent.inputs)
	}
	d.event(agent.Done{Reason: agent.ModelFinished})
	d.hides("idle")
	d.typeText("follow up")
	d.key(tea.KeyEnter, 0)
	if len(d.agent.inputs) != 2 || d.agent.inputs[1].Text != "follow up" {
		t.Errorf("submitted inputs = %+v, want a fresh follow-up", d.agent.inputs)
	}
}

func TestApproval(t *testing.T) {
	t.Parallel()
	t.Run("full bash command and allow once", func(t *testing.T) {
		t.Parallel()
		d := openUI(t)
		reply := d.approval("bash", `{"command":"printf '%s\\n' first\nprintf '%s\\n' last"}`)
		d.shows("approval", `printf '%s\n' first`, `printf '%s\n' last`)
		d.typeText("y")
		d.typeText("y")
		d.hides("needs approval", "Allow tool call?")
		d.shows(`first printf '%s\n' last`)
		checkReply(t, reply, agent.Answer{Allow: true})
	})
	t.Run("edit diff and denial reason", func(t *testing.T) {
		t.Parallel()
		d := openUI(t)
		reply := d.approval("edit", `{"path":"sample.go","old_string":"return 1","new_string":"return 2"}`)
		d.shows("sample.go", "-return 1", "+return 2")
		d.typeText("n")
		d.typeText("keep the old value")
		d.key(tea.KeyEnter, 0)
		checkReply(t, reply, agent.Answer{Reason: "keep the old value"})
	})
	t.Run("write preview and empty denial reason", func(t *testing.T) {
		t.Parallel()
		d := openUI(t)
		reply := d.approval("write", `{"path":"sample.txt","content":"first\nsecond"}`)
		d.shows("sample.txt", "first", "second")
		d.typeText("n")
		d.key(tea.KeyEnter, 0)
		checkReply(t, reply, agent.Answer{})
	})
}

func TestAllowAlwaysChoice(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		arguments string
		canSave   bool
	}{
		{name: "single command", arguments: `{"command":"printf %s preview"}`, canSave: true},
		{name: "pipeline", arguments: `{"command":"printf %s preview | cat"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := openUI(t)
			reply := d.approvalWithOptions("bash", tt.arguments, tt.canSave)
			if tt.canSave {
				d.shows("[y] allow once", "[a] always", "[n] deny")
				d.typeText("a")
				checkReply(t, reply, agent.Answer{Allow: true, AllowAlways: true})
				return
			}
			d.hides("[a]")
			d.typeText("a")
			d.typeText("y")
			checkReply(t, reply, agent.Answer{Allow: true})
		})
	}
}

func TestQuitKeys(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	for _, draft := range []string{"", "example prompt"} {
		d.typeText(draft)
		if cmd := d.key(tea.KeyEscape, 0); cmd != nil {
			t.Fatal("Escape at the prompt returned a command")
		}
	}
	d.shows("example prompt")
	if cmd := d.key('d', tea.ModCtrl); cmd != nil {
		t.Fatal("Ctrl+D with a draft returned a command")
	}
	d.key('c', tea.ModCtrl)
	if msg := runCommand(t, d.key('d', tea.ModCtrl)); msg != (tea.QuitMsg{}) {
		t.Errorf("Ctrl+D at an empty idle prompt gave %T, want tea.QuitMsg", msg)
	}
	d = openUI(t)
	d.typeText("/quit")
	d.key(tea.KeyEnter, 0)
	if msg := runCommand(t, d.key(tea.KeyEnter, 0)); msg != (tea.QuitMsg{}) {
		t.Errorf("/quit gave %T, want tea.QuitMsg", msg)
	}
}

func TestApprovalDismissalAndInterrupt(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	reply := d.approval("bash", `{"command":"echo preview"}`)
	for _, key := range []tea.KeyPressMsg{
		{Code: tea.KeyEscape},
		{Code: 'd', Mod: tea.ModCtrl},
	} {
		var cmd tea.Cmd
		d.model, cmd = d.model.Update(key)
		if cmd != nil || d.agent.interrupts != 0 {
			t.Fatalf("%s during approval returned a command or interrupted", key.Keystroke())
		}
	}
	d.typeText("n")
	d.typeText("discarded reason")
	d.key(tea.KeyEscape, 0)
	d.shows("[y] allow once", "echo preview")
	d.typeText("n")
	d.hides("discarded reason")
	d.key('c', tea.ModCtrl)
	d.key('c', tea.ModCtrl)
	if d.agent.interrupts != 1 {
		t.Errorf("Ctrl+C interrupted %d times, want one", d.agent.interrupts)
	}
	select {
	case answer := <-reply:
		t.Errorf("dismissal or interrupt sent an approval answer: %+v", answer)
	default:
	}
	d.event(agent.Done{Reason: agent.UserInterrupt})
	d.hides("idle")
}

func TestCtrlCClearsPrompt(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	if cmd := d.key('c', tea.ModCtrl); cmd != nil {
		t.Fatal("Ctrl+C on an empty prompt returned a command")
	}
	d.typeText("discard first line")
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("discard second line")
	d.key('c', tea.ModCtrl)
	d.hides("discard first line", "discard second line")
	d.key(tea.KeyEnter, 0)
	if len(d.agent.inputs) != 0 || d.agent.interrupts != 0 {
		t.Fatalf("idle Ctrl+C left a submittable draft or interrupted the agent: inputs=%+v interrupts=%d", d.agent.inputs, d.agent.interrupts)
	}
	d.typeText("fresh input")
	d.key(tea.KeyEnter, 0)
	if len(d.agent.inputs) != 1 || d.agent.inputs[0].Text != "fresh input" {
		t.Errorf("submitted inputs = %+v, want only fresh input", d.agent.inputs)
	}
}

func TestInterruptAndQuit(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	reply := d.approval("bash", `{"command":"echo unfinished"}`)
	d.shows("echo unfinished")
	d.key('c', tea.ModCtrl)
	d.key('c', tea.ModCtrl)
	if d.agent.interrupts != 1 {
		t.Fatalf("interrupt calls = %d, want one", d.agent.interrupts)
	}
	d.event(agent.Trace{Kind: "stop", Text: "user interrupt"})
	d.event(agent.State{Phase: agent.ActivityIdle})
	d.event(agent.Done{Reason: agent.UserInterrupt})
	d.hides("needs approval", "Allow tool call?")
	d.shows("… bash  echo unfinished")
	select {
	case answer := <-reply:
		t.Errorf("interrupt sent an approval answer: %+v", answer)
	default:
	}

	d.typeText("/quit")
	d.key(tea.KeyEnter, 0)
	msg := runCommand(t, d.key(tea.KeyEnter, 0))
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Errorf("/quit message = %T, want tea.QuitMsg", msg)
	}
	if len(d.agent.inputs) != 1 {
		t.Errorf("/quit was submitted to the agent: %+v", d.agent.inputs)
	}
}

type fakeAgent struct {
	events     chan agent.Event
	inputs     []agent.Input
	interrupts int
}

func (a *fakeAgent) Events() <-chan agent.Event { return a.events }

func (a *fakeAgent) Submit(input agent.Input) error {
	a.inputs = append(a.inputs, input)
	return nil
}

func (a *fakeAgent) Interrupt() { a.interrupts++ }

type uiDriver struct {
	t     *testing.T
	model tea.Model
	agent *fakeAgent
	pump  tea.Cmd
}

func openUI(t *testing.T) *uiDriver {
	t.Helper()
	return openUIWithFooter(t, ui.FooterInfo{})
}

func openUIWithFooter(t *testing.T, info ui.FooterInfo) *uiDriver {
	t.Helper()
	return openUIWithSkills(t, info, nil)
}

func openUIWithSkills(t *testing.T, info ui.FooterInfo, skills ui.SkillSource) *uiDriver {
	t.Helper()
	a := &fakeAgent{events: make(chan agent.Event, 1)}
	t.Cleanup(func() { close(a.events) })
	m := ui.New(a, info, skills)
	pump := m.Init()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return &uiDriver{t: t, model: m, agent: a, pump: pump}
}

func (d *uiDriver) typeText(s string) {
	d.t.Helper()
	for _, r := range s {
		var cmd tea.Cmd
		d.model, cmd = d.model.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		if cmd != nil {
			d.model, _ = d.model.Update(runCommand(d.t, cmd))
		}
	}
}

func (d *uiDriver) key(code rune, mod tea.KeyMod) tea.Cmd {
	d.t.Helper()
	var cmd tea.Cmd
	d.model, cmd = d.model.Update(tea.KeyPressMsg{Code: code, Mod: mod})
	return cmd
}

func (d *uiDriver) event(event agent.Event) {
	d.t.Helper()
	if d.pump == nil {
		d.t.Fatalf("UI did not schedule an event read for %T", event)
	}
	d.agent.events <- event
	pump := d.pump
	d.pump = nil
	d.applyCommand(pump)
}

func (d *uiDriver) applyCommand(command tea.Cmd) {
	d.t.Helper()
	msg := runCommand(d.t, command)
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, cmd := range batch {
			d.applyCommand(cmd)
		}
		return
	}
	var next tea.Cmd
	d.model, next = d.model.Update(msg)
	if _, ok := msg.(agent.Event); ok {
		d.pump = next
	} else if next != nil {
		d.applyCommand(next)
	}
}

func (d *uiDriver) approval(name, arguments string) <-chan agent.Answer {
	d.t.Helper()
	return d.approvalWithOptions(name, arguments, false)
}

func (d *uiDriver) approvalWithOptions(name, arguments string, canSave bool) <-chan agent.Answer {
	d.t.Helper()
	d.typeText("try a tool")
	d.key(tea.KeyEnter, 0)
	d.event(agent.State{Phase: agent.ActivityAwaitingApproval})
	reply := make(chan agent.Answer, 2)
	d.event(agent.Ask{
		Kind: agent.Approval, Reply: reply,
		Call:           core.ToolCall{ID: "one", Name: name, Arguments: arguments},
		CanAllowAlways: canSave,
	})
	return reply
}

func (d *uiDriver) shows(parts ...string) {
	d.t.Helper()
	content := d.model.View().Content
	for _, part := range parts {
		if !strings.Contains(content, part) {
			d.t.Errorf("view %q does not contain %q", content, part)
		}
	}
}

func (d *uiDriver) hides(parts ...string) {
	d.t.Helper()
	content := d.model.View().Content
	for _, part := range parts {
		if strings.Contains(content, part) {
			d.t.Errorf("view %q still contains %q", content, part)
		}
	}
}

func (d *uiDriver) toolPair(call, result string) {
	d.t.Helper()
	content := d.model.View().Content
	start, end := strings.Index(content, call), strings.Index(content, result)
	if start < 0 || end <= start || strings.Count(content[start:end], "\n") != 1 {
		d.t.Errorf("view %q does not show %q and %q on consecutive lines", content, call, result)
	}
}

func checkReply(t *testing.T, reply <-chan agent.Answer, want agent.Answer) {
	t.Helper()
	select {
	case got := <-reply:
		if got != want {
			t.Errorf("reply = %+v, want %+v", got, want)
		}
	default:
		t.Fatal("UI did not reply to the approval")
	}
	select {
	case extra := <-reply:
		t.Errorf("UI sent an extra approval reply: %+v", extra)
	default:
	}
}

func runCommand(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("UI did not return a command")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	select {
	case msg := <-result:
		return msg
	case <-time.After(2 * time.Second):
		t.Fatal("UI command did not return")
		return nil
	}
}

func (d *uiDriver) toolRow(call, result string) {
	d.t.Helper()
	rows := strings.Split(d.model.View().Content, "\n")
	for i, row := range rows[:len(rows)-1] {
		if strings.Contains(row, call) && strings.HasPrefix(strings.TrimSpace(rows[i+1]), "└ "+result) {
			return
		}
	}
	d.t.Errorf("view %q does not show %q followed by result %q", d.model.View().Content, call, result)
}
