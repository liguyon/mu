package ui_test

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/ui"
)

func TestFailedSkillLoadKeepsInvocationForRetry(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	attempts := 0
	d := openUIWithSkills(t, ui.FooterInfo{}, testSkills{
		body: func(name string) (string, string, error) {
			if name != "guide" {
				return "", "", errors.New("unexpected skill name")
			}
			attempts++
			if attempts == 1 {
				close(started)
				<-release
				return "", "", errors.New("guide unavailable")
			}
			return "", "Read $ARGUMENTS.", nil
		},
	})
	const invocation = "/guide sample  text"
	d.model, _ = d.model.Update(tea.PasteMsg{Content: invocation})
	cmd := d.key(tea.KeyEnter, 0)
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	awaitSignal(t, started, "skill body lookup")
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 50, Height: 15})
	d.key(tea.KeyEnter, 0)
	d.model, _ = d.model.Update(tea.PasteMsg{Content: "ignored"})
	d.shows("loading skill", invocation)
	release <- struct{}{}
	d.finishSessionCommand(result)
	d.shows("guide unavailable", invocation)
	d.model, _ = d.model.Update(runCommand(t, d.key(tea.KeyEnter, 0)))
	want := agent.Input{Text: "Read sample  text.", Invocation: invocation}
	if len(d.agent.inputs) != 1 || d.agent.inputs[0] != want {
		t.Fatalf("submitted inputs = %+v, want %+v", d.agent.inputs, want)
	}
}

func TestPromptAndDenialEditWholeGraphemes(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"prompt", "denial"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			d := openUI(t)
			var reply <-chan agent.Answer
			if field == "denial" {
				reply = d.approval("bash", `{"command":"echo preview"}`)
				d.typeText("n")
			}
			d.model, _ = d.model.Update(tea.PasteMsg{Content: "漢e\u0301👩‍💻Z"})
			d.key(tea.KeyLeft, 0)
			d.key(tea.KeyBackspace, 0)
			d.key(tea.KeyHome, 0)
			d.key(tea.KeyRight, 0)
			d.key(tea.KeyDelete, 0)
			d.key(tea.KeyEnter, 0)
			if reply == nil {
				if len(d.agent.inputs) != 1 || d.agent.inputs[0].Text != "漢Z" {
					t.Fatalf("submitted inputs = %+v, want 漢Z", d.agent.inputs)
				}
				return
			}
			select {
			case answer := <-reply:
				if answer.Allow || answer.Reason != "漢Z" {
					t.Fatalf("approval reply = %+v, want denial with reason 漢Z", answer)
				}
			default:
				t.Fatal("missing denial reply")
			}
		})
	}
}
