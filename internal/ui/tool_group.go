package ui

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (e *exchange) summary(width int) string {
	marker := "▾"
	if e.collapsed {
		marker = "▸"
	}
	counts := make(map[string]int)
	failed, denied := 0, 0
	for _, call := range e.calls {
		counts[call.toolName]++
		switch call.status {
		case "✗":
			failed++
		case "⊘":
			denied++
		}
	}
	delete(counts, "")
	types := make([]string, 0, len(counts))
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		types = append(types, strconv.Itoa(counts[name])+" "+strings.ReplaceAll(terminalText(name), "\n", " "))
	}
	var outcomes []string
	if failed > 0 {
		outcomes = append(outcomes, strconv.Itoa(failed)+" failed")
	}
	if denied > 0 {
		outcomes = append(outcomes, strconv.Itoa(denied)+" denied")
	}

	total := marker + " " + strconv.Itoa(len(e.calls))
	noun := "call"
	if len(e.calls) != 1 {
		noun += "s"
	}
	base := total + " tool " + noun
	full := strings.Join(append(append([]string{base}, types...), outcomes...), " · ")
	if ansi.StringWidth(full) <= width {
		return full
	}
	if row := strings.Join(append([]string{base}, outcomes...), " · "); ansi.StringWidth(row) <= width {
		return row
	}
	row := total + " " + noun
	if ansi.StringWidth(row) > width {
		if ansi.StringWidth(total) <= width {
			return total
		}
		return ansi.Truncate(marker, width, "")
	}
	for _, outcome := range outcomes {
		if candidate := row + " · " + outcome; ansi.StringWidth(candidate) <= width {
			row = candidate
		}
	}
	return row
}
