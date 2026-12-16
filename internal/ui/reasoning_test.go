package ui_test

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestReasoningBlock(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("inspect")
	d.key(tea.KeyEnter, 0)
	d.event(agent.State{Phase: agent.ActivityGenerating})
	d.hides("reasoning")
	d.event(agent.ReasoningProgress{Text: "private ", Tokens: 2, Budget: 8})
	d.shows("reasoning", "2/8 tok", "ctrl+r")
	d.hides("private")
	d.key('r', tea.ModCtrl)
	d.shows("private")
	d.event(agent.ReasoningProgress{Text: "thought", Tokens: 4, Budget: 8})
	d.shows("4/8 tok", "private thought")
	d.key('r', tea.ModCtrl)
	d.hides("private thought", "2/8 tok")
	d.event(agent.TextDelta{Text: "Public answer"})
	d.event(agent.Done{Reason: agent.ModelFinished})
	d.shows("Public answer")
	d.key('r', tea.ModCtrl)
	d.shows("private thought")
	d.typeText("next turn")
	d.key(tea.KeyEnter, 0)
	d.hides("private thought")
	d.key('r', tea.ModCtrl)
	d.hides("private thought")
	d.event(agent.ReasoningProgress{Text: "new thought", Tokens: 3, Budget: 8})
	d.shows("3/8 tok")
	d.hides("new thought")
	d.key('r', tea.ModCtrl)
	d.shows("new thought")
	d.hides("private thought")
}

func TestReasoningOverrunRemovesOnlyRejectedProse(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("inspect")
	d.key(tea.KeyEnter, 0)
	d.event(agent.State{Phase: agent.ActivityGenerating})
	d.event(agent.TextDelta{Text: "Earlier accepted prose"})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "read", Arguments: `{"path":"sample.go"}`}})
	d.event(agent.ToolDone{CallID: "one", Summary: "1 line", Outcome: core.ToolSucceeded})
	d.event(agent.State{Phase: agent.ActivityGenerating})
	d.event(agent.TextDelta{Text: "Rejected prose"})
	d.shows("Rejected prose")
	d.event(agent.ReasoningProgress{Text: "private draft", Tokens: 6, Budget: 4})
	d.event(agent.Trace{Kind: "stop", Text: "reasoning overrun: 6 tokens with budget 4"})
	d.event(agent.State{Phase: agent.ActivityIdle})
	d.event(agent.Done{Reason: agent.ReasoningOverrun})
	d.shows("Earlier accepted prose", "✓ read  sample.go", "stop: reasoning overrun")
	d.hides("Rejected prose", "private draft")
}
