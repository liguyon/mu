package ui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

type admissionAgent struct {
	checkCtx context.Context //nolint:containedctx // The test observes cancellation of the captured context.
	err      error
	startupTestAgent
}

func (a *admissionAgent) PrepareTurn(ctx context.Context) (func(agent.Input) error, error) {
	a.checkCtx = ctx
	return a.Submit, a.err
}

var admissionEnter = tea.KeyPressMsg{Code: tea.KeyEnter}

func TestTurnAdmissionAcceptsDraft(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		draft string
		want  agent.Input
	}{
		{draft: "draft", want: agent.Input{Text: "draft"}},
		{draft: "/guide target", want: agent.Input{Text: "Read target.", Invocation: "/guide target"}},
	} {
		t.Run(tc.draft, func(t *testing.T) {
			t.Parallel()
			a := &admissionAgent{}
			m := newModel(t.Context(), a, FooterInfo{}, historySkills{})
			m.update(tea.PasteMsg{Content: tc.draft})
			cmd := m.update(admissionEnter)
			if tc.want.Invocation != "" {
				cmd = m.update(cmd())
			}
			if m.activityLabel() != "Checking model" || m.View().Cursor == nil || cmd == nil {
				t.Fatal("model check did not leave an editable composer")
			}
			m.update(admissionEnter)
			m.update(tea.KeyPressMsg{Code: tea.KeyLeft})
			if a.checkCtx != nil || len(a.inputs) != 0 || len(m.history.entries) != 0 || string(m.input.text) != tc.draft {
				t.Fatal("Enter while checking changed the draft or accepted the turn")
			}
			blocks := len(m.transcript.blocks)
			result := cmd()
			m.update(result)
			m.update(result)
			if len(m.transcript.exchanges) != 0 || len(m.transcript.blocks) != blocks {
				t.Fatal("submission added a user row before persistence")
			}
			display := tc.draft
			if tc.want.Invocation != "" {
				display += " · 3 tok"
			}
			m.onEvent(agent.UserRecorded{Display: display})
			if len(m.transcript.exchanges) != 1 || len(m.transcript.blocks) != blocks+1 ||
				m.transcript.blocks[blocks].kind != userKind || m.transcript.blocks[blocks].text != display {
				t.Fatal("recorded input did not create exactly one user row and exchange")
			}
			if !slices.Equal(a.inputs, []agent.Input{tc.want}) || !slices.Equal(m.history.entries, []string{tc.draft}) ||
				len(m.input.text) != 0 || !strings.Contains(m.View().Content, tc.draft) {
				t.Fatalf("approval did not publish exactly one turn: inputs = %v, history = %v", a.inputs, m.history.entries)
			}
		})
	}
}

func TestTurnAdmissionRemembersDraftEdits(t *testing.T) {
	t.Parallel()
	for _, undo := range []bool{false, true} {
		a := &admissionAgent{}
		m := newModel(t.Context(), a, FooterInfo{}, nil)
		m.update(tea.PasteMsg{Content: "draft"})
		result := m.update(admissionEnter)()
		m.update(tea.PasteMsg{Content: "!"})
		want := "draft!"
		if undo {
			m.update(tea.KeyPressMsg{Code: tea.KeyBackspace})
			want = "draft"
		}
		m.update(result)
		if len(a.inputs) != 0 || len(m.history.entries) != 0 || !m.isEditing() || string(m.input.text) != want {
			t.Fatal("admission accepted or changed a draft edited during the model check")
		}
		m.update(m.update(admissionEnter)())
		if !slices.Equal(a.inputs, []agent.Input{{Text: want}}) {
			t.Fatalf("fresh Enter submitted %v, want %q", a.inputs, want)
		}
	}
}

func TestTurnAdmissionDiscardsCanceledResult(t *testing.T) {
	t.Parallel()
	for _, quit := range []bool{false, true} {
		a := &admissionAgent{}
		m := newModel(t.Context(), a, FooterInfo{}, nil)
		m.update(tea.PasteMsg{Content: "draft"})
		result := m.update(admissionEnter)()
		if quit {
			m.update(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
			m.update(tea.PasteMsg{Content: "/quit"})
			if cmd := m.update(admissionEnter); cmd == nil {
				t.Fatal("quit did not return a command")
			}
		} else {
			m.update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
			if string(m.input.text) != "draft" || !m.isEditing() {
				t.Fatal("Ctrl+C did not return to the submitted draft")
			}
		}
		m.update(result)
		if a.checkCtx.Err() == nil || len(a.inputs) != 0 || len(m.history.entries) != 0 {
			t.Fatal("the model check survived cancellation or its result was accepted")
		}
	}
}

func TestTurnAdmissionFailureRetainsDraft(t *testing.T) {
	t.Parallel()
	a := &admissionAgent{err: errors.New("router refused to load")}
	m := newModel(t.Context(), a, FooterInfo{}, nil)
	m.update(tea.PasteMsg{Content: "retry me"})
	m.update(m.update(admissionEnter)())
	if !m.isEditing() || string(m.input.text) != "retry me" || len(a.inputs) != 0 || len(m.history.entries) != 0 ||
		len(m.transcript.exchanges) != 0 || !strings.Contains(m.View().Content, "router refused to load") {
		t.Fatal("readiness failure did not leave an editable draft and diagnostic")
	}
	a.err = nil
	m.update(m.update(admissionEnter)())
	if len(a.inputs) != 1 || a.inputs[0].Text != "retry me" {
		t.Fatalf("retry submitted %v", a.inputs)
	}
}
