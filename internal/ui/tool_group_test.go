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

func TestToolGroupReplayAndPlacement(t *testing.T) {
	t.Parallel()
	live := transcript{width: 80}
	var saved []core.Event
	user := func(text string) {
		live.project(agent.UserRecorded{Display: text})
		saved = append(saved, &core.User{Text: text})
	}
	batch := func(text string, calls ...core.ToolCall) {
		live.project(agent.TextDelta{Text: text})
		for _, call := range calls {
			live.recordCall(call)
		}
		saved = append(saved, &core.Assistant{Content: text, ToolCalls: calls})
	}
	result := func(event agent.ToolDone) {
		live.project(event)
		saved = append(saved, &core.ToolResult{CallID: event.CallID, Display: event.Summary, Outcome: event.Outcome, DenialReason: event.DenialReason})
	}
	user("first")
	batch("first batch", core.ToolCall{ID: "failure", Name: "read"})
	result(agent.ToolDone{CallID: "failure", Summary: "file missing", Outcome: core.ToolFailed})
	live.project(agent.Trace{Kind: "info", Text: "trying again"})
	saved = append(saved, &core.Trace{Kind: "info", Text: "trying again"})
	batch("second batch", core.ToolCall{ID: "retry", Name: "read"}, core.ToolCall{ID: "denial", Name: "write"},
		core.ToolCall{ID: "pending", Name: "bash"})
	result(agent.ToolDone{CallID: "retry", Summary: "3 lines", Outcome: core.ToolSucceeded})
	result(agent.ToolDone{CallID: "denial", Summary: "denied by you", Outcome: core.ToolDenied})
	live.finishTurn()
	first := live.exchanges[0]
	expanded := live.visibleRows(live.total)
	if got := first.header.rows[0].text; got != "▾ 1 failed read · 1 denied write · 4 calls total" {
		t.Fatalf("expanded summary = %q", got)
	}
	user("second")
	batch("another batch", core.ToolCall{ID: "next", Name: "glob"})
	second := live.exchanges[1]
	if !first.collapsed || second.collapsed {
		t.Fatal("acceptance did not collapse only the preceding exchange")
	}
	live.toggleGroup(first)
	if got := live.visibleRows(live.total); !slices.Equal(got[:len(expanded)], expanded) {
		t.Fatal("expansion did not restore original call placement")
	}
	user("third")
	batch("prose only")
	if first.collapsed || !second.collapsed {
		t.Fatal("acceptance changed an earlier manual choice or left the preceding exchange open")
	}
	live.toggleGroup(first)
	replay := transcript{width: 80}
	replay.replaceSession(saved, "")
	if !slices.Equal(live.visibleRows(live.total), replay.visibleRows(replay.total)) {
		t.Fatal("live defaults and replay differ")
	}
	replay.toggleGroup(replay.exchanges[0])
	replay.toggleGroup(replay.exchanges[1])
	replay.replaceSession(saved, "")
	if !slices.Equal(live.visibleRows(live.total), replay.visibleRows(replay.total)) {
		t.Fatal("session replacement retained manual choices")
	}
}

func TestToolGroupSummaryNarrowWidths(t *testing.T) {
	t.Parallel()
	group := exchange{collapsed: true, calls: []*block{
		{toolName: "read", outcome: core.ToolFailed}, {toolName: "write", outcome: core.ToolDenied}, {toolName: "猫\ntool"},
	}}
	for width := 1; width <= 64; width++ {
		row := group.summary(width)
		if ansi.StringWidth(row) > width || !strings.HasPrefix(row, "▸") || strings.Contains(row, "\n") {
			t.Fatalf("width %d: summary = %q", width, row)
		}
	}
	for width, want := range map[int]string{
		1: "▸", 9: "▸ ✗", 10: "▸ 1 failed", 20: "▸ 1 failed read", 33: "▸ 1 failed read · 1 denied write",
		36: "▸ 1 failed read · 1 denied write",
	} {
		if got := group.summary(width); got != want {
			t.Errorf("width %d: summary = %q, want %q", width, got, want)
		}
	}
}

func TestToolGroupInspection(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), &rejectingAgent{}, FooterInfo{}, nil)
	key := func(code rune, mod tea.KeyMod) { m.Update(tea.KeyPressMsg{Code: code, Mod: mod}) }
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 10})
	tr := &m.transcript
	m.Update(agent.UserRecorded{Display: "first"})
	for range 6 {
		tr.recordTrace("info", "before calls")
	}
	m.Update(agent.ToolCall{Call: core.ToolCall{ID: "one", Name: "read"}})
	first := tr.exchanges[0]
	for range 6 {
		tr.recordTrace("info", "after calls")
	}
	tr.follow, tr.top = false, first.header.offset-2
	key(tea.KeyF6, 0)
	key(tea.KeyEnter, 0)
	if first.collapsed || m.inspection.selected != first.header {
		t.Fatal("F6 missed the first actionable row or Enter collapsed the running exchange")
	}
	m.Update(agent.Done{})
	key(tea.KeyEnter, 0)
	if !first.collapsed || tr.top != first.header.offset-2 || m.inspection.selected != first.header {
		t.Fatal("completed group did not collapse at its previous screen row")
	}
	key(tea.KeyTab, 0)
	if m.inspection.selected != first.header {
		t.Fatal("a hidden call remained actionable")
	}
	key(tea.KeyEnter, 0)
	key(tea.KeyTab, 0)
	key(tea.KeyEnter, 0)
	if !m.inspection.open || m.inspection.selected != first.calls[0] {
		t.Fatal("expanded call details did not open")
	}

	m.Update(agent.UserRecorded{Display: "second"})
	if !first.collapsed || m.inspection.open || m.inspection.selected != first.header {
		t.Fatal("automatic collapse did not return detail selection to the header")
	}
	m.Update(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "write"}})
	second := tr.exchanges[1]
	key(tea.KeyEnter, 0)
	if first.collapsed {
		t.Fatal("the current turn blocked toggling an older exchange")
	}
	key(tea.KeyTab, 0)
	key(tea.KeyTab, 0)
	key(tea.KeyEnter, 0)
	if m.inspection.selected != second.header || second.collapsed {
		t.Fatal("traversal missed the latest header or toggled it while running")
	}
	m.Update(agent.Done{})
	key(tea.KeyTab, tea.ModShift)
	key(tea.KeyTab, 0)
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 12})
	key(tea.KeyEnter, 0)
	rows := m.geometry().transcriptRows
	if !second.collapsed || tr.top != max(0, tr.total-rows) {
		t.Fatal("collapse near the end did not clamp the viewport after resize")
	}
	key(tea.KeyEsc, 0)
	if m.View().Cursor == nil {
		t.Fatal("Escape did not return focus to the prompt")
	}
}
