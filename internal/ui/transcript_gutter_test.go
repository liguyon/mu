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
		"  reasoning 2/10 tok · ctrl+r",
		"• first line",
		"  second line",
		"~ warn: example trace",
	)

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 10, Height: 40})
	checkTranscriptRows(t, d, "• first", "  line", "  second", "  line")
}

func TestAssistantEmphasisAndRoutineStop(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.event(agent.UserRecorded{Display: "request"})
	d.event(agent.TextDelta{Text: "**bold** `*literal*` **/*.go"})
	d.event(agent.TextDelta{Text: "\n* a bullet with *emphasis*\n```go\n"})
	d.event(agent.TextDelta{Text: "**code**\n```"})
	d.event(agent.Trace{Kind: "stop", Text: "completion wording changed", Notice: &core.TraceNotice{Type: core.TraceModelFinished}})
	content := d.model.View().Content
	if !strings.Contains(content, "\x1b[1mbold\x1b[22m") {
		t.Fatalf("bold emphasis missing: %q", content)
	}
	if !strings.Contains(content, "* a bullet with \x1b[1memphasis\x1b[22m") {
		t.Fatalf("bullet or emphasis was mangled: %q", content)
	}
	plain := ansi.Strip(content)
	if !strings.Contains(plain, "*literal*") || !strings.Contains(plain, "**/*.go") {
		t.Fatalf("literal text changed: %q", plain)
	}
	if strings.Contains(content, "\x1b[1mcode\x1b[22m") {
		t.Fatalf("fenced code was styled as emphasis: %q", content)
	}
	if strings.Contains(plain, "stop: completion wording changed") {
		t.Fatalf("routine completion stop was rendered: %q", plain)
	}
	narrow := openUI(t)
	narrow.model, _ = narrow.model.Update(tea.WindowSizeMsg{Width: 12, Height: 20})
	narrow.event(agent.UserRecorded{Display: "request"})
	narrow.event(agent.TextDelta{Text: "**abcdefghijklmnop**"})
	for row := range strings.SplitSeq(narrow.model.View().Content, "\n") {
		if strings.Contains(row, "\x1b[1m") && !strings.Contains(row, "\x1b[22m") {
			t.Errorf("bold style leaked past wrapped row: %q", row)
		}
	}
}

func TestTranscriptGutterAlignsToolStates(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("run a tool")
	d.key(tea.KeyEnter, 0)
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho last"}`}})
	checkTranscriptRows(t, d, "    … bash  echo first echo last", "        └ …")

	reply := make(chan agent.Answer, 1)
	d.event(agent.Ask{
		Kind: agent.Approval, Reply: reply,
		Call: core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho last"}`},
	})
	checkTranscriptRows(t, d, "? bash · needs approval", "    └ echo first", "      echo last")
	d.key('y', 0)
	checkReply(t, reply, agent.Answer{Allow: true})

	d.event(agent.ToolDone{CallID: "one", Summary: "exit 0", Outcome: core.ToolSucceeded})
	d.event(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "read", Arguments: `{"path":"missing.go"}`}})
	d.event(agent.ToolDone{CallID: "two", Summary: "file missing", Outcome: core.ToolFailed})
	checkTranscriptRows(t, d,
		"    ✓ bash  echo first echo last",
		"        └ exit 0",
		"    ✗ read  missing.go",
		"        └ file missing",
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
