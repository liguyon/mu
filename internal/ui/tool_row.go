package ui

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"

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

func (b *block) toolLines(width int) (header, result string) {
	header = cmp.Or(b.status, "…") + " " + terminalText(cmp.Or(b.toolName, "tool"))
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
		header = cmp.Or(b.status, "…")
	}
	return fitLine(header, width), fitLine(result, width)
}

func (b *block) toolResultLine() string {
	if b.status == "" {
		return "…"
	}
	line, _, _ := strings.Cut(b.result, "\n")
	line = strings.TrimSuffix(line, "\r")
	if b.status == "⊘" && line == "" {
		line = "denied"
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
