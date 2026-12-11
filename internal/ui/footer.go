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
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

const statusSeparator = " · "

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

func (f footer) rowCount(width, available int) int {
	if width < 3 || available < 1 {
		return 0
	}
	count := 0
	speeds, usage, hit := footerMeasurements(f.metrics, f.startup)
	if speeds != "" || usage != "" || hit != "" || f.modelLabel() != "" || f.info.Wq > 0 {
		count++
	}
	if f.info.Workspace != "" && available >= 2 {
		count++
	}
	return count
}

func (f footer) rows(width, count int, theme theme) []string {
	if count == 0 {
		return nil
	}
	status := inset(f.status(width-2, theme), width)
	if count == 1 && status != "" {
		return []string{status}
	}
	rows := []string{inset(f.workspace(), width)}
	if count == 2 {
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

func (f footer) status(width int, theme theme) string {
	speeds, usage, hit := footerMeasurements(f.metrics, f.startup)
	model := f.modelLabel()
	var window string
	if f.info.Wq > 0 {
		window = "Wq " + tokenCount(f.info.Wq)
	}

	right := theme.statusGroup(model, window)
	left := theme.measurementGroup(speeds, "", usage, hit)
	left = f.withMeter(width, left, right, speeds, usage, hit, theme)
	if statusWidth(left, right) > width {
		left = theme.measurementGroup("", "", usage, hit)
		if left == "" && right == "" {
			return fitLine(speeds, width)
		}
	}
	if statusWidth(left, right) > width {
		left = usage
		if left == "" && right == "" {
			return fitLine(hit, width)
		}
	}
	if statusWidth(left, right) > width {
		modelWidth := width - statusWidth(left, window)
		if left != "" && window == "" {
			modelWidth--
		}
		if window != "" {
			modelWidth -= ansi.StringWidth(statusSeparator)
		}
		right = theme.statusGroup(fitLine(model, max(0, modelWidth)), window)
	}
	if statusWidth(left, right) > width {
		if right == "" {
			return fitLine(left, width)
		}
		left, right = "", fitLine(right, width)
	}
	if right == "" {
		return left
	}
	return left + strings.Repeat(" ", width-ansi.StringWidth(left)-ansi.StringWidth(right)) + right
}

func (f footer) withMeter(width int, left, right, speeds, usage, hit string, theme theme) string {
	const meterMax, meterMin, speedColumns = 20, 3, 23
	if usage == "" || ansi.StringWidth(speeds) > speedColumns {
		return left
	}
	// Reserve space for changing measurements so the tick stays put as they update.
	fullUsage := contextUsage(max(f.info.Wq, f.metrics.PromptCap), f.metrics.PromptCap)
	reserved := theme.measurementGroup(strings.Repeat(" ", speedColumns), "", fullUsage, "hit 100%")
	room := width - statusWidth(reserved, right) - 1
	if room < meterMin {
		return left
	}
	meter := f.meter(min(room, meterMax), theme)
	withMeter := theme.measurementGroup(speeds+strings.Repeat(" ", speedColumns-ansi.StringWidth(speeds)), meter, usage, hit)
	if speeds == "" {
		// Leave room for the speed columns without drawing their separator.
		withMeter = strings.Repeat(" ", speedColumns+ansi.StringWidth(statusSeparator)) + theme.measurementGroup("", meter, usage, hit)
	}
	if statusWidth(withMeter, right) > width {
		return left
	}
	return withMeter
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
		usage = contextUsage(usedContext(m), m.PromptCap)
	}
	if total := float64(t.CachedTokens) + float64(t.PrefillTokens); total > 0 {
		hit = fmt.Sprintf("hit %.0f%%", 100*float64(t.CachedTokens)/total)
	} else if startup {
		hit = "hit 0%"
	}
	return strings.Join(speedsList, " "), usage, hit
}

func usedContext(m agent.Metrics) int {
	if m.UsedContext != nil {
		return *m.UsedContext
	}
	return m.PromptTokens
}

func contextUsage(used, capacity int) string {
	return fmt.Sprintf("%s/%s (%.0f%%)", tokenCount(used), tokenCount(capacity), 100*float64(used)/float64(capacity))
}

func tokenCount(n int) string {
	if n < 1024 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fK", float64(n)/1024)
}

func (f footer) meter(width int, theme theme) string {
	fill, empty, tick := "█", "░", "┃"
	if f.ascii {
		fill, empty, tick = "#", "-", "|"
	}
	capacity := float64(f.metrics.PromptCap)
	filled := int(math.Round(float64(min(f.metrics.PromptCap, max(0, usedContext(f.metrics)))) / capacity * float64(width)))
	span := func(start, end int) string {
		count := max(0, min(filled, end)-start)
		return theme.meterFill.Render(strings.Repeat(fill, count)) +
			theme.muted.Render(strings.Repeat(empty, end-start-count))
	}
	if f.metrics.FoldTrigger <= 0 {
		return span(0, width)
	}
	mark := min(width-1, int(float64(f.metrics.FoldTrigger)/capacity*float64(width)))
	return span(0, mark) + theme.meterTick.Render(tick) + span(mark+1, width)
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

func (theme theme) statusGroup(left, right string) string {
	if left == "" || right == "" {
		return left + right
	}
	return left + theme.muted.Render(statusSeparator) + right
}

func (theme theme) measurementGroup(speeds, meter, usage, hit string) string {
	return theme.statusGroup(theme.statusGroup(speeds, strings.TrimSpace(meter+" "+usage)), hit)
}

func statusWidth(left, right string) int {
	width := ansi.StringWidth(left) + ansi.StringWidth(right)
	if left != "" && right != "" {
		width++
	}
	return width
}
