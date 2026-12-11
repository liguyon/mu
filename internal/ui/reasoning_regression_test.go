package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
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
	m.width, m.height = 100, 40
	m.transcript.reasoning(agent.ReasoningProgress{Text: "private draft", Tokens: 3, Budget: 8})
	m.transcript.reasoningOpen = true
	m.transcript.refreshReasoning()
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
	tr := transcript{calls: make(map[string]int)}
	tr.add(agent.State{Activity: "generating"})
	tr.add(agent.TextDelta{Text: "Rejected first"})
	tr.add(agent.ReasoningProgress{Text: "private", Tokens: 6, Budget: 4})
	tr.add(agent.TextDelta{Text: "Rejected second"})
	tr.add(agent.ToolCall{CallID: "ok", Description: "accepted tool"})
	tr.add(agent.ToolDone{CallID: "ok", Summary: "kept result"})
	tr.add(agent.Trace{Kind: "stop", Text: "reasoning overrun"})
	tr.add(agent.Done{Reason: agent.ReasoningOverrun})
	lines := tr.lines(100)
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
	for _, kept := range []string{"✓ accepted  tool", "kept result", "stop: reasoning overrun"} {
		if !strings.Contains(text, kept) {
			t.Errorf("overrun transcript lost %q: %s", kept, text)
		}
	}
}
