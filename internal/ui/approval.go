package ui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type approval struct {
	reply                 chan<- agent.Answer
	callID                string
	preview               string
	reason                editor
	previewTop            int
	inspecting, inspected bool
	denying               bool
	canAllowAlways        bool
}

func (a *approval) panel(width, height int) ([]string, *tea.Cursor) {
	if a.denying {
		return a.denialPanel(width, height)
	}
	if height == 1 {
		return []string{a.choices(width)}, nil
	}
	return []string{"Allow tool call?", a.choices(width), ""}[:height], nil
}

func (a *approval) choices(width int) string {
	choices, compact, keys := "[y] allow once · [n] deny", "[y][n]", "yn"
	if a.canAllowAlways {
		choices, compact, keys = choices+" · [a] always", compact+"[a]", keys+"a"
	}
	if ansi.StringWidth(choices) <= width {
		return choices
	}
	if len(compact) <= width {
		return compact
	}
	return keys
}

func (a *approval) compactPanel(width, height int) ([]string, *tea.Cursor) {
	switch {
	case a.denying:
		return a.denialPanel(width, height)
	case height == 2:
		return []string{a.previewRow(width), a.choices(width)}, nil
	case a.inspecting:
		return []string{a.previewRow(width)}, nil
	case a.inspected:
		return []string{a.choices(width)}, nil
	default:
		hint := "[Enter] inspect/return · PgUp/PgDn page · [n] deny · Ctrl+C cancel"
		if ansi.StringWidth(hint) > width {
			hint = "↵ inspect · n deny"
		}
		if ansi.StringWidth(hint) > width {
			hint = "↵n"
		}
		return []string{hint}, nil
	}
}

func (a *approval) previewRows(width int) []string {
	text := terminalText(a.preview)
	if width == 1 {
		// Spell out wide graphemes when the terminal cannot display them.
		var narrow strings.Builder
		for text != "" {
			cluster, cells := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
			if cells > width {
				quoted := strconv.QuoteToASCII(cluster)
				narrow.WriteString(quoted[1 : len(quoted)-1])
			} else {
				narrow.WriteString(cluster)
			}
			text = text[len(cluster):]
		}
		text = narrow.String()
	}
	return strings.Split(ansi.Hardwrap(text, width, true), "\n")
}

func (a *approval) previewRow(width int) string {
	rows := a.previewRows(width)
	return rows[min(a.previewTop, len(rows)-1)]
}

func (a *approval) denialPanel(width, height int) ([]string, *tea.Cursor) {
	prefix := ""
	if width >= 3 {
		prefix = "› "
	}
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

func (m *model) onApprovalKey(turn *runningTurn, key tea.KeyPressMsg) {
	prompt := turn.approval
	if prompt.denying {
		switch key.Keystroke() {
		case "enter":
			m.answer(turn, agent.Answer{Reason: string(prompt.reason.text)})
		case "esc":
			prompt.denying = false
			prompt.reason = editor{}
		default:
			prompt.reason.onKey(key)
		}
		return
	}
	if m.height == 1 && prompt.onInspectionKey(key.Keystroke()) {
		return
	}
	switch key.Keystroke() {
	case "y", "a":
		always := key.Keystroke() == "a"
		if (m.height > 1 || prompt.inspected) && (!always || prompt.canAllowAlways) {
			m.answer(turn, agent.Answer{Allow: true, AllowAlways: always})
		}
	case "n":
		prompt.denying = true
	}
}

func (a *approval) onInspectionKey(key string) bool {
	if key == "enter" {
		if a.inspecting {
			a.inspected = true
		}
		a.inspecting = !a.inspecting
		return true
	}
	if !a.inspecting {
		return false
	}
	switch key {
	case "esc":
		a.inspecting = false
	case "n":
		a.inspecting = false
		a.denying = true
	}
	return true
}

func (m *model) activeApproval() *approval {
	if turn, ok := m.interaction.(*runningTurn); ok {
		return turn.approval
	}
	return nil
}

func (m *model) offerApproval(event agent.Ask) {
	turn, ok := m.interaction.(*runningTurn)
	if !ok || turn.canceled || turn.approval != nil {
		return
	}
	preview := approvalPreview(event.Call)
	if strings.TrimSpace(preview) == "" {
		preview = event.Call.Name + " " + event.Call.Arguments
	}
	turn.approval = &approval{
		callID: event.Call.ID, reply: event.Reply, canAllowAlways: event.CanAllowAlways, preview: preview,
	}
	m.transcript.expandApproval(event.Call, preview)
}

func (a *approval) paste(text string) {
	if a.denying {
		a.reason.insert(strings.Join(strings.Fields(text), " "))
	}
}

func (m *model) answer(turn *runningTurn, answer agent.Answer) {
	reply := turn.approval.reply
	m.clearApproval(turn)
	m.activity = "waiting for tool result"
	// The agent gives each prompt its own buffered reply channel.
	reply <- answer
}

func (m *model) clearApproval(turn *runningTurn) {
	if turn.approval != nil {
		m.transcript.collapseApproval(turn.approval.callID)
		turn.approval = nil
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

func (a *approval) pagePreview(direction, width int) {
	last := len(a.previewRows(width)) - 1
	a.previewTop = min(last, max(0, a.previewTop+direction))
}
