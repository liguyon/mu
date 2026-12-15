package ui_test

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestTranscriptGutterAlignsMessages(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("inspect the project")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "inspect the project"})
	d.event(agent.ReasoningProgress{Tokens: 2, Budget: 10})
	d.event(agent.TextDelta{Text: "first line"})
	d.event(agent.TextDelta{Text: "\nsecond line"})
	d.event(agent.Trace{Kind: "warn", Text: "example trace"})

	checkTranscriptRows(t, d,
		"› inspect the project",
		"",
		"  reasoning 2/10 tok · ctrl+r",
		"",
		"• first line",
		"  second line",
		"",
		"~ warn: example trace",
	)

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 10, Height: 40})
	checkTranscriptRows(t, d, "• first", "  line", "  second", "  line")
}

func TestTranscriptGutterAlignsToolStates(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("run a tool")
	d.key(tea.KeyEnter, 0)
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho last"}`}, Description: "bash echo first"})
	checkTranscriptRows(t, d, " … bash  echo first echo last")

	reply := make(chan agent.Answer, 1)
	d.event(agent.Ask{
		Kind: agent.Approval, Reply: reply,
		Call: core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho last"}`},
	})
	checkTranscriptRows(t, d, "? bash · needs approval", "    └ echo first", "      echo last")
	d.key('y', 0)
	checkReply(t, reply, agent.Answer{Allow: true})

	d.event(agent.ToolDone{CallID: "one", Summary: "exit 0"})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "read"}, Description: "read missing.go"})
	d.event(agent.ToolDone{CallID: "two", Summary: "file missing", IsError: true})
	bash, read := " ✓ bash  echo first echo last", " ✗ read  missing.go"
	checkTranscriptRows(t, d,
		bash+strings.Repeat(" ", 99-ansi.StringWidth(bash)-6)+"exit 0",
		read+strings.Repeat(" ", 99-ansi.StringWidth(read)-12)+"file missing",
	)
}

func checkTranscriptRows(t *testing.T, d *uiDriver, want ...string) {
	t.Helper()
	rows := strings.Split(ansi.Strip(d.model.View().Content), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	content := "\n" + strings.Join(rows, "\n") + "\n"
	if !strings.Contains(content, "\n"+strings.Join(want, "\n")+"\n") {
		t.Errorf("wanted consecutive transcript rows %q, got %q", want, rows)
	}
}
