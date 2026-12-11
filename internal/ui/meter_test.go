package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestASCIIMeterKeepsFoldTickInPlace(t *testing.T) {
	t.Parallel()
	f := footer{
		info: FooterInfo{Model: "模型", Quant: "IQ4_XS", Wq: 32768},
		metrics: agent.Metrics{
			PromptTokens: 512, PromptCap: 28672, FoldTrigger: 22118,
			Timings: core.Timings{PrefillPerSec: 9.5, GenerationPerSec: 32, PrefillTokens: 512},
		},
		ascii: true,
	}
	const width = 94
	theme := newTheme(false)
	first := ansi.Strip(f.status(width, theme))
	f.metrics.PromptTokens = 22118
	f.metrics.Timings = core.Timings{
		PrefillPerSec: 100.5, GenerationPerSec: 8, CachedTokens: 20000, PrefillTokens: 2118,
	}
	second := ansi.Strip(f.status(width, theme))
	before, _, hasFirstTick := strings.Cut(first, "|")
	after, _, hasSecondTick := strings.Cut(second, "|")
	if !hasFirstTick || !hasSecondTick || ansi.StringWidth(before) != ansi.StringWidth(after) {
		t.Errorf("fold tick moved between %q and %q", first, second)
	}
	if strings.Count(first, "#") >= strings.Count(second, "#") {
		t.Errorf("meter did not fill between %q and %q", first, second)
	}
	if got := ansi.StringWidth(second); got != width || !strings.HasSuffix(second, "Wq 32.0K") {
		t.Errorf("status uses %d cells, want %d with Wq at the right: %q", got, width, second)
	}
}
