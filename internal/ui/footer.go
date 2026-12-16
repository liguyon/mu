package ui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

const statusSeparator = " · "

type footer struct {
	branch  string
	info    FooterInfo
	metrics agent.Metrics
}

type branchResult struct {
	name     string
	revision int
}

func (m *model) refreshBranch() tea.Cmd {
	if m.footer.info.Workspace == "" {
		return nil
	}
	m.branchRevision++
	revision, lookup := m.branchRevision, m.lookupBranch
	return func() tea.Msg { return branchResult{name: lookup(), revision: revision} }
}

func workspaceBranch(ctx context.Context, workspace string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = workspace
	out, err := cmd.Output()
	name := strings.TrimSpace(string(out))
	if err != nil || name == "HEAD" {
		return ""
	}
	return name
}

func (f footer) rowCount(width, available int) int {
	return len(f.rows(width, available))
}

func (f footer) rows(width, available int) []string {
	if width < 3 || available < 1 {
		return nil
	}
	contentWidth := width - 2
	primary := f.primary(contentWidth)
	if primary != "" && available == 1 {
		return []string{" " + primary + " "}
	}
	var rows []string
	if primary != "" {
		rows = append(rows, " "+primary+" ")
	}
	if secondary := f.secondary(contentWidth); secondary != "" {
		rows = append(rows, " "+secondary+" ")
	}
	return rows
}

func (f footer) workspace() string {
	if f.info.Workspace == "" {
		return ""
	}
	name := filepath.Base(f.info.Workspace)
	if f.branch != "" {
		name += " (" + f.branch + ")"
	}
	return footerText(name)
}

func footerText(text string) string { return terminalText(strings.ReplaceAll(text, "\n", " ")) }

func (f footer) primary(width int) string {
	workspace, model := f.workspace(), footerText(f.info.Model)
	usage := f.context(width)
	if usage == "" {
		return fitLine(joinStatus(workspace, model), width)
	}
	// Reserve the full context field before fitting the other labels.
	labelWidth := max(0, width-ansi.StringWidth(usage)-ansi.StringWidth(statusSeparator))
	return joinStatus(fitLine(joinStatus(workspace, model), labelWidth), usage)
}

func joinStatus(parts ...string) string {
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, statusSeparator)
}

func (f footer) secondary(width int) string {
	var speeds []string
	t := f.metrics.Timings
	if t.PrefillPerSec > 0 {
		speeds = append(speeds, fmt.Sprintf("↑%.1f t/s", t.PrefillPerSec))
	}
	if t.GenerationPerSec > 0 {
		speeds = append(speeds, fmt.Sprintf("↓%.1f t/s", t.GenerationPerSec))
	}
	var cache, window string
	if total := float64(t.CachedTokens) + float64(t.PrefillTokens); total > 0 {
		cache = fmt.Sprintf("Cache hit %.0f%%", 100*float64(t.CachedTokens)/total)
	}
	if f.info.Wq > 0 {
		window = "Wq " + tokenCount(f.info.Wq)
	}
	line := ""
	for _, field := range []string{strings.Join(speeds, " "), cache, footerText(f.info.Quant), window} {
		if candidate := joinStatus(line, field); ansi.StringWidth(candidate) <= width {
			line = candidate
		}
	}
	return line
}

func usedContext(m agent.Metrics) int {
	if m.UsedContext != nil {
		return *m.UsedContext
	}
	return m.PromptTokens
}

func (f footer) context(width int) string {
	capacity := f.metrics.PromptCap
	if capacity <= 0 {
		return ""
	}
	used := usedContext(f.metrics)
	pair := tokenCount(used) + "/" + tokenCount(capacity)
	labeled := "Context " + pair + " tok"
	full := fmt.Sprintf("%s (%.0f%%)", labeled, float64(used)*100/float64(capacity))
	for _, usage := range []string{full, labeled, pair + " tok"} {
		if ansi.StringWidth(usage) <= width {
			return usage
		}
	}
	return fitLine(pair, width)
}

func tokenCount(n int) string {
	if n < 1024 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fK", float64(n)/1024)
}
