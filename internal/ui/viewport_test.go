package ui_test

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestApprovalKeepsEarlierTranscriptVisible(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.event(agent.TextDelta{Text: "Earlier assistant response"})
	d.approval("bash", `{"command":"echo preview\necho next"}`)
	d.shows("Earlier assistant response", "? bash · needs approval", "└ echo preview", "echo next")
}

func TestApprovalPreviewScrollAfterResize(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	var command strings.Builder
	for i := range 12 {
		fmt.Fprintf(&command, "echo line-%02d\\n", i)
	}
	d.approval("bash", `{"command":"`+command.String()+`"}`)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 18, Height: 6})
	d.shows("echo line-00", "[y][n]")
	d.hides("echo line-11")

	for range 6 {
		d.key(tea.KeyPgDown, 0)
	}
	d.shows("echo line-11")
	d.hides("echo line-00")
	for line := range strings.SplitSeq(d.model.View().Content, "\n") {
		if width := ansi.StringWidth(line); width > 18 {
			t.Errorf("line width = %d, want at most 18: %q", width, line)
		}
	}
	for range 6 {
		d.key(tea.KeyPgUp, 0)
	}
	d.shows("echo line-00")
}

func TestInterruptBeforeApprovalArrives(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("try a tool")
	d.key(tea.KeyEnter, 0)
	d.key('c', tea.ModCtrl)
	reply := make(chan agent.Answer, 1)
	d.event(agent.Ask{
		Kind: agent.Approval, Reply: reply,
		Call: core.ToolCall{Name: "bash", Arguments: `{"command":"echo unfinished"}`},
	})
	d.hides("echo unfinished")
	d.typeText("y")
	select {
	case answer := <-reply:
		t.Errorf("interrupt sent an approval answer: %+v", answer)
	default:
	}
	d.event(agent.Done{Reason: agent.UserInterrupt})
}
