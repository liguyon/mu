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

func TestFooterShowsOnlyKnownMetrics(t *testing.T) {
	d := openUIWithFooter(t, ui.FooterInfo{Model: "Qwen4 35B", Quant: "IQ4_XS", Wq: 32768, PromptCap: 28672})
	status := footerStatus(t, d, 120, "Qwen4 35B", "Context 0/28.0K tok (0%)", "IQ4_XS", "Wq 32.0K")
	for _, stale := range []string{"0.0 t/s", "Cache hit 0%", "|", "█", "░"} {
		if strings.Contains(status, stale) {
			t.Errorf("startup footer contains synthetic/meter value %q: %q", stale, status)
		}
	}
	d.event(agent.Metrics{Timings: core.Timings{PrefillPerSec: 142.5, GenerationPerSec: 38.2, CachedTokens: 7896, PrefillTokens: 504}, PromptTokens: 8400, PromptCap: 28672})
	status = footerStatus(t, d, 120, "↑142.5 t/s", "↓38.2 t/s", "Context 8.2K/28.0K tok (29%)", "Cache hit 94%")
	if strings.Contains(status, "|") {
		t.Errorf("footer contains fold tick: %q", status)
	}
}

func TestFooterOmitsUsageUntilCapacityKnown(t *testing.T) {
	d := openUIWithFooter(t, ui.FooterInfo{Model: "model"})
	status := footerStatus(t, d, 60)
	if strings.Contains(status, "Context") {
		t.Errorf("unknown capacity rendered usage: %q", status)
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
	status := strings.Join(rows[height-2:], "\n")
	for _, part := range parts {
		if !strings.Contains(status, part) {
			t.Errorf("width %d: footer %q lacks %q", width, status, part)
		}
	}
	return status
}
