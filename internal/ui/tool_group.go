package ui

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/liguyon/mu/internal/core"
)

type toolOutcome struct {
	name  string
	count int
}

func (o *toolOutcome) add(name string) {
	if o.count == 0 {
		o.name = name
	} else if o.name != name {
		o.name = ""
	}
	o.count++
}

func (o *toolOutcome) label(status string) string {
	if o.name == "" {
		return status
	}
	return status + " " + toolNoun(o.name, o.count)
}

func (e *exchange) summary(width int) string {
	marker := "▾"
	if e.collapsed {
		marker = "▸"
	}

	counts := make(map[string]int)
	var failed, denied toolOutcome
	for _, call := range e.calls {
		counts[call.toolName]++
		switch call.outcome {
		case core.ToolFailed:
			failed.add(call.toolName)
		case core.ToolDenied:
			denied.add(call.toolName)
		case core.ToolSucceeded:
		}
	}
	total := len(e.calls)
	if failed.count+denied.count > 0 {
		return outcomeSummary(marker, total, failed, denied, width)
	}
	details := make([]string, 0, len(counts))
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		details = append(details, strconv.Itoa(counts[name])+" "+toolNoun(name, counts[name]))
	}
	totalLabel := strconv.Itoa(total) + " " + toolNoun("", total)
	if len(details) != 1 {
		details = append([]string{totalLabel}, details...)
	}
	return fitToolSummary(marker, width, strings.Join(details, statusSeparator), totalLabel, strconv.Itoa(total))
}

func outcomeSummary(marker string, total int, failed, denied toolOutcome, width int) string {
	var details []string
	if failed.count > 0 {
		details = append(details, strconv.Itoa(failed.count)+" "+failed.label("failed"))
	}
	if denied.count > 0 {
		details = append(details, strconv.Itoa(denied.count)+" "+denied.label("denied"))
	}
	outcomes := strings.Join(details, statusSeparator)
	full := outcomes
	if total > failed.count+denied.count {
		full += statusSeparator + strconv.Itoa(total) + " calls total"
	}
	compact, symbol := strconv.Itoa(denied.count)+" denied", "⊘"
	if failed.count > 0 {
		compact, symbol = strconv.Itoa(failed.count)+" failed", "✗"
	}
	return fitToolSummary(marker, width, full, outcomes, details[0], compact, symbol)
}

func fitToolSummary(marker string, width int, summaries ...string) string {
	for _, summary := range summaries {
		row := marker + " " + summary
		if ansi.StringWidth(row) <= width {
			return row
		}
	}
	return ansi.Truncate(marker, width, "")
}

func toolNoun(name string, count int) string {
	name = strings.ReplaceAll(terminalText(name), "\n", " ")
	switch name {
	case "":
		name = "call"
	case "bash":
		name = "shell command"
	case "grep":
		name = "search"
	case "glob":
		name = "file search"
	}
	if count == 1 {
		return name
	}
	if strings.HasSuffix(name, "search") {
		return name + "es"
	}
	return name + "s"
}
