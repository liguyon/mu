package ui_test

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestToolTranscriptApprovalExpandsAndCollapses(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("run a tool")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "run a tool"})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho last"}`}})
	reply := make(chan agent.Answer, 1)
	d.event(agent.Ask{
		Kind: agent.Approval, Reply: reply,
		Call: core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho last"}`},
	})
	d.toolPair("? bash · needs approval", "└ echo first")
	d.shows("echo last")
	d.hides("bash echo first echo last")

	d.key('y', 0)
	select {
	case answer := <-reply:
		if !answer.Allow {
			t.Fatal("expected approval")
		}
	default:
		t.Fatal("approval answer was not sent")
	}
	d.hides("? bash · needs approval")
	d.shows("bash  echo first echo last")
}

func TestToolTranscriptCompletedRead(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "ok", Name: "read", Arguments: `{"path":"sample.go"}`}})
	d.event(agent.ToolDone{CallID: "ok", Summary: "3 lines", Counted: true, RetainedTokens: 24, Outcome: core.ToolSucceeded})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "bad", Name: "read", Arguments: `{"path":"missing.go"}`}})
	d.event(agent.ToolDone{CallID: "bad", Summary: "file missing", Outcome: core.ToolFailed})
	d.toolRow("✓ read  sample.go", "3 lines")
	d.toolRow("✗ read  missing.go", "file missing")
}

func TestTranscriptFocusLeavesTabCompletionWithPrompt(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "read", Arguments: `{"path":"sample.go"}`}})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "read", Arguments: `{"path":"notes.md"}`}})
	d.typeText("/sta")
	d.key(tea.KeyF6, 0)
	d.key(tea.KeyTab, 0)
	d.key(tea.KeyTab, 0)
	d.key(tea.KeyEnter, 0)
	d.shows("notes.md", "pending")
	d.hides("/sta", "sample.go")
	d.key(tea.KeyEsc, 0)
	d.key(tea.KeyEsc, 0)
	d.key(tea.KeyTab, 0)
	d.shows("› /stats ")
}
