package ui_test

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestFooterMetricsFromStartup(t *testing.T) {
	t.Setenv("MU_ASCII", "1")
	d := openUIWithFooter(t, ui.FooterInfo{
		Model: "Qwen4-35B-A3B", Quant: "IQ4_XS",
		Wq: 32768, PromptCap: 28672, FoldTrigger: 22118,
	})
	const wide = 120
	initial := footerStatus(t, d, wide,
		"↑0.0 t/s ↓0.0 t/s", "---------------|----", "0/28.0K (0%)", "hit 0%", "Qwen4-35B-A3B (IQ4_XS)", "Wq 32.0K")
	footerStatus(t, d, 32, "0/28.0K (0%)", "Wq 32.0K")

	d.event(agent.Metrics{
		Timings: core.Timings{
			PrefillPerSec: 142.5, GenerationPerSec: 38.2, CachedTokens: 7896, PrefillTokens: 504,
		},
		PromptTokens: 8400, PromptCap: 28672, FoldTrigger: 22118,
	})
	measured := footerStatus(t, d, wide, "↑142.5 t/s ↓38.2 t/s", "######", "|", "8.2K/28.0K (29%)", "hit 94%")
	before, _, hasInitialTick := strings.Cut(initial, "|")
	after, _, hasMeasuredTick := strings.Cut(measured, "|")
	if hasInitialTick && hasMeasuredTick && ansi.StringWidth(before) != ansi.StringWidth(after) {
		t.Errorf("fold tick moved between %q and %q", initial, measured)
	}
}

func footerStatus(t *testing.T, d *uiDriver, width int, parts ...string) string {
	t.Helper()
	const height = 20
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: height})
	rows := strings.Split(ansi.Strip(d.model.View().Content), "\n")
	if len(rows) != height {
		t.Fatalf("width %d: rendered rows = %d, want %d", width, len(rows), height)
	}
	checkRowWidths(t, rows, width)
	status := rows[height-1]
	for _, part := range parts {
		if !strings.Contains(status, part) {
			t.Errorf("width %d: status %q lacks %q", width, status, part)
		}
	}
	return status
}
