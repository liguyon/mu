package ui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestInspectionKeyboardAndResize(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), &rejectingAgent{}, FooterInfo{}, nil)
	key := func(code rune, mod tea.KeyMod) { m.Update(tea.KeyPressMsg{Code: code, Mod: mod}) }
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 6})
	key(tea.KeyF6, 0)
	if m.inspection.selected != nil {
		t.Fatal("focused without a visible tool")
	}
	m.Update(tea.PasteMsg{Content: "draft"})
	first := core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo 🐈é\necho \u001b[31m\necho last"}`}
	m.Update(agent.ToolCall{Call: first, Description: agent.DescribeToolCall("", first)})
	b := m.transcript.calls[first.ID]
	for range 8 {
		m.transcript.recordTrace("info", "between calls")
	}
	m.Update(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "read"}, Description: "read notes"})
	last := m.transcript.calls["two"]
	key(tea.KeyF6, 0)
	if m.inspection.selected != last || m.View().Cursor != nil {
		t.Fatal("transcript focus did not select the first visible tool")
	}
	key(tea.KeyTab, 0)
	if m.inspection.selected != last {
		t.Fatal("Tab went past the last tool")
	}
	key(tea.KeyTab, tea.ModShift)
	if m.inspection.selected != b {
		t.Fatal("Shift+Tab did not stop at the first tool")
	}
	before, _ := m.transcript.viewport(m.geometry().transcriptRows)
	key(tea.KeyEnter, 0)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "echo 🐈é\necho \\x1b[31m") {
		t.Fatalf("detail lost the command's line breaks or escaped controls: %q", view)
	}
	m.Update(agent.ToolDone{CallID: "one", Summary: "exit 0", Counted: true, RetainedTokens: 25, ArtifactID: "a1"})
	if m.inspection.selected != b {
		t.Fatal("result replaced the selection")
	}
	key(tea.KeyPgDown, 0)
	if view := m.View().Content; !strings.Contains(view, "Retained tokens 25") {
		t.Fatalf("detail paging lost the live result: %q", view)
	}
	m.Update(tea.WindowSizeMsg{Width: 1, Height: 1})
	view := m.View()
	if !view.AltScreen || ansi.StringWidth(view.Content) != 1 || strings.Contains(view.Content, "\n") {
		t.Fatalf("one-cell detail view = %q", view.Content)
	}
	key(tea.KeyDown, 0)
	if m.View().Content == view.Content {
		t.Fatal("the one-row detail body did not scroll")
	}
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 6})
	key(tea.KeyEsc, 0)
	after, _ := m.transcript.viewport(m.geometry().transcriptRows)
	if m.inspection.open || m.inspection.selected != b || after != before {
		t.Fatalf("detail return did not restore selection and viewport: %d → %d", before, after)
	}
	key(tea.KeyEsc, 0)
	if m.inspection.selected != nil || m.View().Cursor == nil || string(m.input.text) != "draft" {
		t.Fatal("second Escape did not restore draft input")
	}
}

func TestInspectionApprovalAndSessionReplacement(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), &rejectingAgent{}, FooterInfo{}, nil)
	m.interaction = &runningTurn{}
	m.Update(agent.UserRecorded{Display: "run a tool"})
	call := core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo first\necho second"}`}
	m.Update(agent.ToolCall{Call: call, Description: agent.DescribeToolCall("", call)})
	for _, key := range []rune{tea.KeyF6, tea.KeyEnter} {
		m.Update(tea.KeyPressMsg{Code: key})
	}
	reply := make(chan agent.Answer, 1)
	m.Update(agent.Ask{Kind: agent.Approval, Call: call, Reply: reply})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	if m.inspection.selected != nil || !strings.Contains(m.View().Content, "needs approval") {
		t.Fatal("approval did not take priority over inspection")
	}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if len(reply) != 1 || m.transcript.approvalBlock != nil {
		t.Fatal("approval did not receive its input and collapse the preview")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	if m.inspection.selected == nil {
		t.Fatal("running turn could not reenter focus")
	}
	m.applySession(agent.SessionView{}, "", false)
	if m.inspection.selected != nil {
		t.Fatal("session replacement retained the selection")
	}
}

func TestCompactToolRowWidths(t *testing.T) {
	t.Parallel()
	b := block{toolName: "bash", status: "✓", target: "echo 🐈é\necho \x1b[31m", result: "exit 0"}
	for width := 1; width <= 45; width++ {
		row := b.compactToolRow(width)
		if ansi.StringWidth(row) > width || !strings.Contains(row, "✓") || strings.ContainsAny(row, "\n\x1b") {
			t.Fatalf("width %d: compact row = %q", width, row)
		}
	}
	wide := b.compactToolRow(45)
	if !strings.HasSuffix(wide, "exit 0") || ansi.StringWidth(wide) != 44 ||
		!strings.Contains(wide, "🐈é echo \\x1b[31m") {
		t.Fatalf("wide row lost alignment or text: %q", wide)
	}
	if narrow := b.compactToolRow(20); strings.Contains(narrow, "exit 0") || !strings.Contains(narrow, "🐈é") {
		t.Fatalf("narrow row lost the preview: %q", narrow)
	}
	b.result, b.status = "permission refused\nextra details", "✗"
	if narrow := b.compactToolRow(18); strings.Contains(narrow, "echo") || !strings.HasSuffix(narrow, "permiss…") {
		t.Fatalf("narrow row lost the informative outcome: %q", narrow)
	}
}

func TestCompactToolViewportOffsets(t *testing.T) {
	t.Parallel()
	tr := transcript{width: 36}
	tr.addUser("prompt")
	call := core.ToolCall{ID: "first", Name: "bash", Arguments: `{"command":"echo first\necho last"}`}
	tr.recordCall(call, agent.DescribeToolCall("", call))
	tr.recordCall(core.ToolCall{ID: "next", Name: "read"}, "read notes")
	tr.recordTrace("info", "after")
	check := func() {
		t.Helper()
		all := tr.visibleRows(tr.total)
		for top := range all {
			tr.top = top
			if got := tr.visibleRows(1); !slices.Equal(got, all[top:top+1]) {
				t.Fatalf("row at offset %d = %v, want %v", top, got, all[top:top+1])
			}
		}
	}
	check()
	if tr.total != 7 || tr.blocks[3].offset != tr.blocks[2].offset+1 {
		t.Fatalf("unexpected compact offsets: %v", tr.visibleRows(tr.total))
	}
	tr.expandApproval(call, "echo first\necho last")
	tr.showPreview = false
	check()
	tr.resize(11)
	check()
	tr.recordResult(agent.ToolDone{CallID: call.ID, Summary: "exit 0"})
	tr.follow = false
	check()
	if tr.blocks[3].offset != tr.blocks[2].offset+1 {
		t.Fatal("approval collapse did not restore adjacency")
	}
	tr.toggleGroup(tr.exchanges[0])
	check()
	if tr.total != 5 || len(tr.blocks[2].rows) != 0 || len(tr.blocks[3].rows) != 0 {
		t.Fatalf("hidden calls added rows or gaps: %v", tr.visibleRows(tr.total))
	}
}
