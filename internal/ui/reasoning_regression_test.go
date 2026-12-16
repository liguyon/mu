package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type rejectingAgent struct{ reject bool }

func (*rejectingAgent) Events() <-chan agent.Event { return make(chan agent.Event) }
func (a *rejectingAgent) Submit(agent.Input) error {
	if a.reject {
		return errors.New("busy")
	}
	return nil
}
func (*rejectingAgent) Interrupt() {}

func TestRejectedSubmissionKeepsReasoning(t *testing.T) {
	a := &rejectingAgent{}
	m := newModel(context.Background(), a, FooterInfo{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.transcript.reasoning(agent.ReasoningProgress{Text: "private draft", Tokens: 3, Budget: 8})
	m.transcript.toggleReasoning()
	m.input.insert("retry")
	a.reject = true
	m.submit()
	view := m.View().Content
	if !strings.Contains(view, "private draft") {
		t.Fatalf("rejected submission removed reasoning text from view: %q", view)
	}
	if !strings.Contains(view, "3/8 tok") {
		t.Fatalf("rejected submission removed reasoning block from view: %q", view)
	}
}

func TestReasoningOverrunRemovesEveryRejectedProseBlock(t *testing.T) {
	tr := transcript{width: 100}
	tr.project(agent.State{Phase: agent.ActivityGenerating})
	tr.project(agent.TextDelta{Text: "Earlier accepted prose"})
	tr.project(agent.State{Phase: agent.ActivityGenerating})
	tr.project(agent.TextDelta{Text: "Rejected first"})
	tr.project(agent.ReasoningProgress{Text: "private", Tokens: 6, Budget: 4})
	tr.project(agent.TextDelta{Text: "Rejected second"})
	tr.project(agent.ToolCall{Call: core.ToolCall{ID: "ok", Name: "read", Arguments: `{"path":"accepted tool"}`}})
	tr.project(agent.Trace{Kind: "stop", Text: "reasoning overrun"})
	tr.project(agent.Done{Reason: agent.ReasoningOverrun})
	tr.project(agent.ToolDone{CallID: "ok", Summary: "kept result", Outcome: core.ToolSucceeded})
	lines := tr.visibleRows(100)
	rows := make([]string, len(lines))
	for i, line := range lines {
		rows[i] = line.text
	}
	text := strings.Join(rows, "\n")
	for _, rejected := range []string{"Rejected first", "Rejected second", "private"} {
		if strings.Contains(text, rejected) {
			t.Errorf("overrun transcript retained %q: %s", rejected, text)
		}
	}
	for _, kept := range []string{"Earlier accepted prose", "✓ read  accepted tool", "kept result", "stop: reasoning overrun"} {
		if !strings.Contains(text, kept) {
			t.Errorf("overrun transcript lost %q: %s", kept, text)
		}
	}
}
