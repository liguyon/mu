package ui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func (b *block) projectCall(workspace string, call core.ToolCall) {
	details := agent.DecodeToolCall(workspace, call)
	b.toolName, b.target, b.argumentText = call.Name, details.Target, details.ArgumentText
}

func (b *block) outcomeGlyph() string {
	switch b.outcome {
	case core.ToolSucceeded:
		return "✓"
	case core.ToolFailed:
		return "✗"
	case core.ToolDenied:
		return "⊘"
	default:
		return "…"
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

func (b *block) toolLines(width int) (header, result string) {
	header = b.outcomeGlyph() + " " + terminalText(cmp.Or(b.toolName, "tool"))
	if b.target != "" {
		header += "  " + strings.ReplaceAll(terminalText(b.target), "\n", " ")
	}
	if width >= 11 {
		header = "    " + header
	}
	result = b.toolResultLine()
	switch {
	case width >= 15:
		result = "        └ " + result
	case width >= 4:
		result = "└ " + result
	}
	if width == 1 {
		header = b.outcomeGlyph()
	}
	return fitLine(header, width), fitLine(result, width)
}

func (b *block) toolResultLine() string {
	if b.outcome == "" {
		return "…"
	}
	line, _, _ := strings.Cut(b.result, "\n")
	line = strings.TrimSuffix(line, "\r")
	if b.outcome == core.ToolDenied && line == "" {
		line = "denied"
	}
	if b.truncation != "" {
		switch line {
		case "outline", "partial read":
		case "":
			line = "capped"
		default:
			line += " · capped"
		}
	}
	if b.counted {
		size := strconv.Itoa(b.retainedTokens)
		if b.retainedTokens >= 1000 {
			size = fmt.Sprintf("%.1fk", float64(b.retainedTokens)/1000)
		}
		line += " · " + size + " tok"
	}
	if b.artifact != "" {
		line += " → @" + b.artifact
	}
	return terminalText(line)
}
