package ui

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/core"
)

func (b *block) projectCall(call core.ToolCall, description string) {
	b.toolName = call.Name
	b.target = strings.TrimPrefix(description, call.Name+" ")
	if description == call.Name || call.Name == "" {
		b.target = ""
	}
	b.argumentText = ""
	var args map[string]jsontext.Value
	switch {
	case json.Unmarshal([]byte(call.Arguments), &args) != nil || args == nil:
		b.argumentText = call.Arguments
	case call.Name == "bash":
		var command string
		if args["command"].Kind() == '"' && json.Unmarshal(args["command"], &command) == nil {
			b.target = command
		} else {
			b.argumentText = call.Arguments
		}
	case b.target == "":
		b.argumentText = call.Arguments
	}
}

func savedDenial(summary string) (bool, string) {
	if summary == "denied by you" {
		return true, ""
	}
	if quoted, ok := strings.CutPrefix(summary, "denied by you: "); ok && strings.HasPrefix(quoted, `"`) {
		reason, err := strconv.Unquote(quoted)
		return err == nil, reason
	}
	return false, ""
}

func (b *block) compactToolRow(width int) string {
	status := cmp.Or(b.status, "…")
	if width <= 2 {
		return status
	}

	indent, padding := "", 0
	if width >= 11 {
		indent, padding = " ", 1
	}
	label := indent + status + " "
	name := fitLine(terminalText(cmp.Or(b.toolName, "tool")), min(5, width-padding-ansi.StringWidth(label)))
	label += name
	remaining := width - padding - ansi.StringWidth(label)
	columnPadding := 5 - ansi.StringWidth(name)
	if remaining <= columnPadding+1 {
		return label
	}
	label += strings.Repeat(" ", columnPadding)
	remaining -= columnPadding

	target := strings.ReplaceAll(terminalText(b.target), "\n", " ")
	outcome, _, _ := strings.Cut(b.result, "\n")
	outcome = terminalText(strings.TrimSuffix(outcome, "\r"))
	if b.status == "⊘" {
		outcome = "denied"
	}
	outcomeWidth := ansi.StringWidth(outcome)
	if outcome == "exit 0" && target != "" && ansi.StringWidth(target)+outcomeWidth+2 > remaining {
		outcome, outcomeWidth = "", 0
	}
	if outcome == "" {
		if target == "" {
			return strings.TrimRight(label, " ")
		}
		return label + " " + fitLine(target, remaining-1)
	}

	previewWidth := remaining - outcomeWidth - 2
	if target != "" && previewWidth > 0 {
		label += " " + fitLine(target, previewWidth)
	}
	outcome = fitLine(outcome, remaining-1)
	gap := width - padding - ansi.StringWidth(label) - ansi.StringWidth(outcome)
	return label + strings.Repeat(" ", gap) + outcome
}
