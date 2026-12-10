package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type layout struct {
	cursor                       *tea.Cursor
	transcript, prompt, footer   []string
	transcriptRows, previewStart int
}

func (m *model) layout() layout {
	lines := m.transcript.lines(m.width)
	previewStart := len(lines)
	if m.approval != nil {
		preview := ansi.Hardwrap(terminalText(m.approval.preview), m.width, true)
		lines = append(lines, strings.Split(preview, "\n")...)
	}

	prompt, cursor := m.prompt()
	// Reserve a transcript row whenever possible, including during approval.
	footer := m.footer.rows(m.width, m.height-len(prompt)-1)
	return layout{
		transcript: lines, prompt: prompt, footer: footer, cursor: cursor,
		transcriptRows: m.height - len(prompt) - len(footer), previewStart: previewStart,
	}
}

func (m *model) prompt() ([]string, *tea.Cursor) {
	editorRows := max(1, m.height/3)
	switch {
	case m.approval != nil && m.approval.denying:
		return m.approval.reason.view("reason › ", m.width, editorRows)
	case m.approval != nil:
		const choices = "y allow once · n deny"
		if m.width < ansi.StringWidth(choices) {
			return []string{fitLine("y/n", m.width)}, nil
		}
		return []string{choices}, nil
	case m.busy:
		return []string{fitLine(m.activity, m.width)}, nil
	default:
		prefix := "› "
		if m.width >= 12 {
			prefix = m.activity + " " + prefix
		}
		return m.input.view(prefix, m.width, editorRows)
	}
}

func (m *model) View() tea.View {
	layout := m.layout()
	top, bottom := m.transcript.visible(len(layout.transcript), layout.transcriptRows, layout.previewStart)
	rows := make([]string, layout.transcriptRows-(bottom-top), m.height)
	rows = append(rows, layout.transcript[top:bottom]...)
	rows = append(rows, layout.prompt...)
	rows = append(rows, layout.footer...)
	// Wrapping can leave a grapheme wider than the terminal on its own row.
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, m.width, "")
	}
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen = true
	if layout.cursor != nil {
		layout.cursor.Y += layout.transcriptRows
		view.Cursor = layout.cursor
	}
	return view
}
