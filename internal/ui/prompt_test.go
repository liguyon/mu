package ui_test

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/clipperhouse/uax29/v2/graphemes"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/ui"
)

func TestPromptWordShortcuts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, before, after string
		key                 rune
	}{
		{"left inside", "one tw|o", "one |two", tea.KeyLeft},
		{"left at word start", "one |two", "|one two", tea.KeyLeft},
		{"left on whitespace", "one | two", "|one  two", tea.KeyLeft},
		{"left before first word", "  |one", "|  one", tea.KeyLeft},
		{"left at draft start", "|one", "|one", tea.KeyLeft},
		{"left at draft end", "one two|", "one |two", tea.KeyLeft},
		{"right inside", "one tw|o three", "one two |three", tea.KeyRight},
		{"right at word start", "|one two", "one |two", tea.KeyRight},
		{"right on whitespace", "one| two", "one |two", tea.KeyRight},
		{"right before first word", "|  one", "  |one", tea.KeyRight},
		{"right after last word", "|one  ", "one  |", tea.KeyRight},
		{"right at draft end", "one|", "one|", tea.KeyRight},
		{"delete inside", "one tw|o three", "one | three", 'w'},
		{"delete at word start", "one |two three", "one | three", 'w'},
		{"delete on whitespace", "one | two", "| two", 'w'},
		{"delete at draft end", "one two  |", "one |", 'w'},
		{"delete before first word", " | one", " | one", 'w'},
		{"empty left", "|", "|", tea.KeyLeft},
		{"empty right", "|", "|", tea.KeyRight},
		{"empty delete", "|", "|", 'w'},
		{"whitespace left", "  \n\t|", "|  \n\t", tea.KeyLeft},
		{"whitespace right", "|  \n\t", "  \n\t|", tea.KeyRight},
		{"whitespace delete", "  \n\t|", "  \n\t|", 'w'},
		{"multiline left", "one\n\u2003|two", "|one\n\u2003two", tea.KeyLeft},
		{"multiline right", "one|\n\u2003two", "one\n\u2003|two", tea.KeyRight},
		{"multiline delete", "one\n\u2003| two", "| two", 'w'},
		{"path and identifier", "src/|main.go foo-bar", "src/main.go |foo-bar", tea.KeyRight},
		{"identifier deletion", "src/main.go foo-|bar", "src/main.go |", 'w'},
		{"grapheme movement", "one e\u0301|👩‍💻 two", "one |e\u0301👩‍💻 two", tea.KeyLeft},
		{"grapheme deletion", "one e\u0301|👩‍💻 two", "one | two", 'w'},
		{"whitespace grapheme", "one| \u0301two", "one \u0301|two", tea.KeyRight},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			draft := func(marked string) *uiDriver {
				d := openUI(t)
				before, after, _ := strings.Cut(marked, "|")
				d.model, _ = d.model.Update(tea.PasteMsg{Content: before + after})
				clusters := graphemes.FromString(after)
				for clusters.Next() {
					d.key(tea.KeyLeft, 0)
				}
				return d
			}
			d := draft(tt.before)
			d.key(tt.key, tea.ModCtrl)
			got, want := d.model.View(), draft(tt.after).model.View()
			if got.Content != want.Content || got.Cursor.X != want.Cursor.X || got.Cursor.Y != want.Cursor.Y {
				t.Errorf("draft view = %q at (%d, %d), want %q at (%d, %d)",
					got.Content, got.Cursor.X, got.Cursor.Y, want.Content, want.Cursor.X, want.Cursor.Y)
			}
		})
	}
}

func TestPromptWordDeletionRefreshesCompletion(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.model, _ = d.model.Update(tea.PasteMsg{Content: "/ne argument"})
	d.hides("Start a new session")
	d.key('w', tea.ModCtrl)
	d.hides("Start a new session")
	d.key(tea.KeyBackspace, 0)
	d.shows("Start a new session")
	d.key('w', tea.ModCtrl)
	d.hides("Start a new session")
}

func TestPromptWordShortcutsIgnoreDenialReason(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	reply := d.approval("bash", `{"command":"echo preview"}`)
	d.typeText("n")
	d.typeText("one two")
	d.key(tea.KeyLeft, 0)
	for _, key := range []rune{tea.KeyLeft, tea.KeyRight, 'w'} {
		want := d.model.View()
		d.key(key, tea.ModCtrl)
		got := d.model.View()
		if got.Content != want.Content || got.Cursor.X != want.Cursor.X || got.Cursor.Y != want.Cursor.Y {
			t.Errorf("Ctrl+%s changed the denial field", (tea.KeyPressMsg{Code: key}).Keystroke())
		}
	}
	d.key(tea.KeyEnter, 0)
	select {
	case answer := <-reply:
		if answer.Allow || answer.Reason != "one two" {
			t.Errorf("approval reply = %+v, want denial with reason one two", answer)
		}
	default:
		t.Fatal("missing denial reply")
	}
}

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
	loadSkill := func() tea.Cmd {
		t.Helper()
		batch, ok := runCommand(t, d.key(tea.KeyEnter, 0)).(tea.BatchMsg)
		if !ok || len(batch) != 2 {
			t.Fatal("expected skill lookup and activity tick commands")
		}
		return batch[0]
	}
	d.model, _ = d.model.Update(tea.PasteMsg{Content: invocation})
	cmd := loadSkill()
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
	d.model, _ = d.model.Update(runCommand(t, loadSkill()))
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
