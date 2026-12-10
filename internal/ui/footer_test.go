package ui_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestPromptStaysAboveFooter(t *testing.T) {
	t.Parallel()
	d := openUIWithFooter(t, ui.FooterInfo{Workspace: t.TempDir(), Model: "test-model"})
	d.typeText("initial request")
	d.key(tea.KeyEnter, 0)
	d.event(agent.TextDelta{Text: "short reply"})
	d.event(agent.Done{Reason: agent.ModelFinished})
	d.typeText("follow-up draft")
	checkPromptRow(t, d, 40, "follow-up draft")

	for i := range 60 {
		d.event(agent.Trace{Kind: "warn", Text: fmt.Sprintf("transcript line %02d", i)})
	}
	d.shows("transcript line 59")
	d.key(tea.KeyPgUp, 0)
	d.hides("transcript line 59")
	checkPromptRow(t, d, 40, "follow-up draft")

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 70, Height: 20})
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("second draft line")
	checkPromptRow(t, d, 20, "second draft line")
	for range 6 {
		d.key(tea.KeyPgDown, 0)
	}
	d.shows("transcript line 59")
	checkPromptRow(t, d, 20, "second draft line")
}

func checkPromptRow(t *testing.T, d *uiDriver, height int, text string) {
	t.Helper()
	view := d.model.View()
	rows := strings.Split(ansi.Strip(view.Content), "\n")
	if len(rows) != height {
		t.Errorf("rendered rows = %d, want %d", len(rows), height)
		return
	}
	promptRow := height - 4
	if !strings.Contains(rows[promptRow], text) {
		t.Errorf("prompt row = %q, want %q", rows[promptRow], text)
	}
	if view.Cursor == nil || view.Cursor.Y != promptRow {
		t.Errorf("cursor = %+v, want row %d", view.Cursor, promptRow)
	}
	if strings.TrimSpace(rows[height-3]) != "" {
		t.Errorf("want a blank row above the footer, got %q", rows[height-3])
	}
	if !strings.Contains(rows[height-1], "test-model") {
		t.Errorf("want footer status on the last row, got %q", rows[height-1])
	}
}

func TestFooterStatusAlignmentAndNarrowResize(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	d := openUIWithFooter(t, ui.FooterInfo{
		Workspace: workspace, Model: "Qwen4-35B-A3B", Quant: "IQ4_XS", Wq: 32768,
	})
	d.event(agent.Metrics{
		Timings: core.Timings{
			PrefillPerSec: 142.5, GenerationPerSec: 38.2, CachedTokens: 7896, PrefillTokens: 504,
		},
		PromptTokens: 8400, PromptCap: 28672, FoldTrigger: 22118,
	})
	for _, width := range []int{120, 32} {
		d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: 20})
		rows := strings.Split(ansi.Strip(d.model.View().Content), "\n")
		if len(rows) != 20 {
			t.Errorf("width %d: rendered rows = %d, want 20", width, len(rows))
			continue
		}
		checkRowWidths(t, rows, width)
		status := rows[len(rows)-1]
		if !strings.HasPrefix(status, " ") || strings.HasPrefix(status, "  ") ||
			!strings.HasSuffix(status, "Wq 32.0K ") || ansi.StringWidth(status) != width {
			t.Errorf("width %d: want status aligned to both one-column insets, got %q", width, status)
		}
		parts := []string{"8.2K/28.0K (29%)", "Wq 32.0K"}
		if width == 120 {
			parts = append(parts, "↑142.5", "↓38.2", "┃", "hit 94%", "Qwen4-35B-A3B (IQ4_XS)")
			if got, want := strings.TrimRight(rows[len(rows)-2], " "), " "+filepath.Base(workspace); got != want {
				t.Errorf("workspace row = %q, want %q", got, want)
			}
		}
		for _, part := range parts {
			if !strings.Contains(status, part) {
				t.Errorf("width %d: status %q lacks %q", width, status, part)
			}
		}
	}
}

func checkRowWidths(t *testing.T, rows []string, width int) {
	t.Helper()
	for _, row := range rows {
		if columns := ansi.StringWidth(row); columns > width {
			t.Errorf("row uses %d columns in a %d-column terminal: %q", columns, width, row)
		}
	}
}

func TestShortTerminalKeepsApprovalControls(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	reply := d.approval("bash", `{"command":"echo preview"}`)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 80, Height: 2})
	d.shows("approval", "[y] allow once", "[n] deny")
	d.key(tea.KeyPgDown, 0)
	d.shows("echo preview", "[y] allow once", "[n] deny")
	d.typeText("n")
	d.typeText("decline this")
	view := d.model.View()
	rows := strings.Split(ansi.Strip(view.Content), "\n")
	if len(rows) != 2 || !strings.Contains(rows[1], "decline this") || view.Cursor == nil || view.Cursor.Y != 1 {
		t.Errorf("two-row denial view = %q, cursor = %+v", view.Content, view.Cursor)
	}
	d.key(tea.KeyEnter, 0)
	checkReply(t, reply, agent.Answer{Reason: "decline this"})
}

func TestApprovalPanelKeepsSurroundingRows(t *testing.T) {
	t.Parallel()
	d := openUIWithFooter(t, ui.FooterInfo{Model: "test-model", Wq: 32768})
	const width, height = 50, 16
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: height})
	reply := d.approvalWithOptions("bash", `{"command":"echo preview"}`, true)
	before := strings.Split(d.model.View().Content, "\n")
	panelStart := slices.IndexFunc(before, func(row string) bool { return strings.Contains(row, "awaiting approval") }) + 1
	const panelHeight = 5
	if panelStart == 0 || panelStart+panelHeight >= len(before) {
		t.Fatalf("missing state, panel or footer in %q", before)
	}
	d.typeText("n")
	reason := "start " + strings.Repeat("界", width) + " end"
	d.model, _ = d.model.Update(tea.PasteMsg{Content: reason})
	denial := d.model.View()
	after := strings.Split(denial.Content, "\n")
	if len(after) != height || !slices.Equal(before[:panelStart], after[:panelStart]) ||
		!slices.Equal(before[panelStart+panelHeight:], after[panelStart+panelHeight:]) {
		t.Fatalf("surrounding rows moved from %q to %q", before, after)
	}
	for i := panelStart; i < panelStart+panelHeight; i++ {
		for _, row := range []string{before[i], after[i]} {
			if ansi.StringWidth(row) != width || !strings.Contains(row, "48;5;236") {
				t.Errorf("panel row lacks full-width background: %q", row)
			}
		}
	}
	fieldRow := panelStart + 2
	if denial.Cursor == nil || denial.Cursor.Y != fieldRow || denial.Cursor.X >= width-1 ||
		!strings.HasSuffix(strings.TrimSpace(ansi.Strip(after[fieldRow])), "end") {
		t.Fatalf("scrolling field = %q, cursor = %+v", after[fieldRow], denial.Cursor)
	}
	d.key(tea.KeyHome, 0)
	d.shows("start ")
	d.hides(" end")
	d.key(tea.KeyEnter, 0)
	checkReply(t, reply, agent.Answer{Reason: reason})
}
