package ui

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

const statusSeparator = " · "

var (
	meterFill = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(6))
	meterTick = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(3))
)

type footer struct {
	branch  string
	info    FooterInfo
	metrics agent.Metrics
	ascii   bool
	startup bool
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

func (f footer) rows(width, available int) []string {
	if available < 1 {
		return nil
	}
	status := inset(f.status(max(0, width-2)), width)
	workspace := inset(f.workspace(), width)
	// Use vertical padding when there are two extra rows beyond the
	// minimum transcript row and room for both padding rows.
	if available >= 6 {
		return []string{"", workspace, status, ""}
	}
	var rows []string
	if workspace != "" && available >= 2 {
		rows = append(rows, workspace)
	}
	if status != "" {
		rows = append(rows, status)
	}
	return rows
}

func inset(line string, width int) string {
	if width < 3 || line == "" {
		return ""
	}
	return " " + fitLine(line, width-2) + " "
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

func footerText(text string) string {
	return terminalText(strings.ReplaceAll(text, "\n", " "))
}

func (f footer) status(width int) string {
	speeds, usage, hit := footerMeasurements(f.metrics, f.startup)
	model := f.modelLabel()
	var window string
	if f.info.Wq > 0 {
		window = "Wq " + tokenCount(f.info.Wq)
	}

	right := statusGroup(model, window)
	left := measurementGroup(speeds, "", usage, hit)
	left = f.withMeter(width, left, right, speeds, usage, hit)
	if statusWidth(left, right) > width {
		left = measurementGroup("", "", usage, hit)
	}
	if statusWidth(left, right) > width {
		left = usage
	}
	if statusWidth(left, right) > width {
		modelWidth := width - statusWidth(left, window)
		if left != "" && window == "" {
			modelWidth--
		}
		if window != "" {
			modelWidth -= ansi.StringWidth(statusSeparator)
		}
		right = statusGroup(fitLine(model, max(0, modelWidth)), window)
	}
	if statusWidth(left, right) > width {
		left, right = "", fitLine(right, width)
	}
	if right == "" {
		return left
	}
	return left + strings.Repeat(" ", width-ansi.StringWidth(left)-ansi.StringWidth(right)) + right
}

func (f footer) withMeter(width int, left, right, speeds, usage, hit string) string {
	const meterMax, meterMin, speedColumns = 20, 3, 23
	if usage == "" || ansi.StringWidth(speeds) > speedColumns {
		return left
	}
	// Reserve space for changing measurements so the tick stays put as they update.
	capacity := tokenCount(f.metrics.PromptCap)
	fullUsage := capacity + "/" + capacity + " (100%)"
	reserved := measurementGroup(strings.Repeat(" ", speedColumns), "", fullUsage, "hit 100%")
	room := min(width-statusWidth(reserved, right), width-statusWidth(left, right)) - 1
	if room < meterMin {
		return left
	}
	meter := f.meter(min(room, meterMax))
	if speeds == "" {
		// Keep the meter in place when a completion supplies no speeds.
		return strings.Repeat(" ", speedColumns+ansi.StringWidth(statusSeparator)) + measurementGroup("", meter, usage, hit)
	}
	speeds += strings.Repeat(" ", speedColumns-ansi.StringWidth(speeds))
	return measurementGroup(speeds, meter, usage, hit)
}

func (f footer) modelLabel() string {
	model, quant := footerText(f.info.Model), footerText(f.info.Quant)
	if model != "" && quant != "" {
		return model + " (" + quant + ")"
	}
	return model + quant
}

func footerMeasurements(m agent.Metrics, startup bool) (speeds, usage, hit string) {
	t := m.Timings
	var speedsList []string
	if startup || t.PrefillPerSec > 0 {
		speedsList = append(speedsList, fmt.Sprintf("↑%.1f t/s", t.PrefillPerSec))
	}
	if startup || t.GenerationPerSec > 0 {
		speedsList = append(speedsList, fmt.Sprintf("↓%.1f t/s", t.GenerationPerSec))
	}
	if m.PromptCap > 0 {
		usage = fmt.Sprintf("%s/%s (%.0f%%)", tokenCount(m.PromptTokens), tokenCount(m.PromptCap),
			100*float64(m.PromptTokens)/float64(m.PromptCap))
	}
	if total := float64(t.CachedTokens) + float64(t.PrefillTokens); total > 0 {
		hit = fmt.Sprintf("hit %.0f%%", 100*float64(t.CachedTokens)/total)
	} else if startup {
		hit = "hit 0%"
	}
	return strings.Join(speedsList, " "), usage, hit
}

func tokenCount(n int) string {
	if n < 1024 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fK", float64(n)/1024)
}

func (f footer) meter(width int) string {
	fill, empty, tick := "█", "░", "┃"
	if f.ascii {
		fill, empty, tick = "#", "-", "|"
	}
	capacity := float64(f.metrics.PromptCap)
	filled := min(width, max(0, int(math.Round(float64(f.metrics.PromptTokens)/capacity*float64(width)))))
	span := func(start, end int) string {
		count := max(0, min(filled, end)-start)
		return meterFill.Render(strings.Repeat(fill, count)) +
			traceStyle.Render(strings.Repeat(empty, end-start-count))
	}
	if f.metrics.FoldTrigger <= 0 {
		return span(0, width)
	}
	mark := min(width-1, int(float64(f.metrics.FoldTrigger)/capacity*float64(width)))
	return span(0, mark) + meterTick.Render(tick) + span(mark+1, width)
}

func asciiMeter() bool {
	if os.Getenv("MU_ASCII") == "1" || os.Getenv("TERM") == "dumb" {
		return true
	}
	for _, key := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if value := strings.ToLower(os.Getenv(key)); value != "" {
			if _, encoding, ok := strings.Cut(value, "."); ok {
				encoding, _, _ = strings.Cut(encoding, "@")
				return encoding != "utf8" && encoding != "utf-8"
			}
			return value == "c" || value == "posix"
		}
	}
	return false
}

func statusGroup(left, right string) string {
	if left == "" || right == "" {
		return left + right
	}
	return left + traceStyle.Render(statusSeparator) + right
}

func measurementGroup(speeds, meter, usage, hit string) string {
	return statusGroup(statusGroup(speeds, strings.TrimSpace(meter+" "+usage)), hit)
}

func statusWidth(left, right string) int {
	width := ansi.StringWidth(left) + ansi.StringWidth(right)
	if left != "" && right != "" {
		width++
	}
	return width
}
