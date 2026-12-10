package ui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type approval struct {
	reply          chan<- agent.Answer
	callID         string
	reason         editor
	denying        bool
	canAllowAlways bool
}

func (a *approval) panel(width, height int) ([]string, *tea.Cursor) {
	if a.denying {
		return a.denialPanel(width, height)
	}
	choices, compact, keys := "[y] allow once · [n] deny", "[y][n]", "yn"
	if a.canAllowAlways {
		choices, compact, keys = choices+" · [a] always", compact+"[a]", keys+"a"
	}
	if ansi.StringWidth(choices) > width {
		choices = compact
		if len(compact) > width {
			choices = keys
		}
	}
	if height == 1 {
		return []string{choices}, nil
	}
	return []string{"Allow tool call?", choices, ""}[:height], nil
}

func (a *approval) denialPanel(width, height int) ([]string, *tea.Cursor) {
	prefix := ansi.Truncate("› ", width-1, "")
	text := terminalText(string(a.reason.text))
	before := terminalText(string(a.reason.text[:a.reason.cursor]))
	fieldWidth := width - ansi.StringWidth(prefix)
	column := ansi.StringWidth(before)
	// Scroll by whole graphemes so the visible field and cursor use the same origin.
	for column >= fieldWidth && text != "" {
		cluster, cells := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(cluster):]
		column -= cells
	}
	field := prefix + ansi.Truncate(text, fieldWidth, "")
	cursor := tea.NewCursor(ansi.StringWidth(prefix)+max(0, column), 0)
	if height == 1 {
		return []string{field}, cursor
	}
	help := "[Enter] submit · [Esc] back"
	if ansi.StringWidth(help) > width {
		help = "[Enter] [Esc]"
	}
	cursor.Y = 1
	return []string{"Denial reason (optional)", field, help}[:height], cursor
}

func (m *model) onApprovalKey(key tea.KeyPressMsg) {
	prompt := m.approval
	if prompt.denying {
		switch key.Keystroke() {
		case "enter":
			m.answer(agent.Answer{Reason: string(prompt.reason.text)})
		case "esc":
			prompt.denying = false
			prompt.reason = editor{}
		default:
			prompt.reason.onKey(key)
		}
		return
	}
	switch key.Keystroke() {
	case "y":
		m.answer(agent.Answer{Allow: true})
	case "a":
		if prompt.canAllowAlways {
			m.answer(agent.Answer{Allow: true, AllowAlways: true})
		}
	case "n":
		prompt.denying = true
	}
}

func (m *model) answer(answer agent.Answer) {
	reply := m.approval.reply
	m.clearApproval()
	m.activity = "waiting for tool result"
	// The agent gives each prompt its own buffered reply channel.
	reply <- answer
}

func (m *model) clearApproval() {
	if m.approval != nil {
		m.transcript.collapseApproval(m.approval.callID)
		m.approval = nil
		m.transcript.showPreview = false
		m.transcript.follow = true
	}
}

func approvalPreview(call core.ToolCall) string {
	var args map[string]jsontext.Value
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || len(args) == 0 {
		return call.Arguments
	}

	var lines []string
	switch call.Name {
	case "bash":
		lines = append(lines, takeArgument(args, "command"))
	case "edit":
		lines = append(lines, takeArgument(args, "path"))
		diff := diffLines("-", takeArgument(args, "old_string")) + diffLines("+", takeArgument(args, "new_string"))
		lines = append(lines, strings.TrimSuffix(diff, "\n"))
	case "write":
		lines = append(lines, takeArgument(args, "path"), takeArgument(args, "content"))
	}
	var keys []string
	for key := range args {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		lines = append(lines, key+": "+takeArgument(args, key))
	}
	return strings.Join(lines, "\n")
}

func takeArgument(args map[string]jsontext.Value, key string) string {
	raw := args[key]
	delete(args, key)
	if raw.Kind() == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return string(raw)
}

func diffLines(prefix, text string) string {
	if text == "" {
		return ""
	}
	var diff strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		diff.WriteString(prefix)
		diff.WriteString(line)
		diff.WriteByte('\n')
	}
	return diff.String()
}
