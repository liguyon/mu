package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type layout struct {
	cursor                                         *tea.Cursor
	transcript, state, completions, prompt, footer []string
	transcriptRows, previewStart                   int
}

func (m *model) layout() layout {
	result := m.inputLayout()
	result.transcript = m.transcript.lines(m.width, m.lightBackground)
	result.previewStart = m.transcript.previewStart
	return result
}

func (m *model) inputLayout() layout {
	// Drop the inset when it would leave no room for content.
	inset := min(1, (m.width-1)/2)
	prompt, cursor := m.prompt(m.width-2*inset, max(1, m.height-1))
	if inset > 0 {
		for i, row := range prompt {
			prompt[i] = " " + ansi.Truncate(row, m.width-2*inset, "")
		}
		if cursor != nil {
			cursor.X += inset
		}
	}
	// Keep room for preview, state and footer content before adding padding.
	compactFooter := m.footer.rows(m.width, 2)
	padded := len(prompt)+4+len(compactFooter) <= m.height
	if padded {
		prompt = append(append([]string{""}, prompt...), "")
		if cursor != nil {
			cursor.Y++
		}
	}
	styleInputRows(prompt, m.width, m.lightBackground)
	// Give the transcript or preview a row before adding state and footer rows.
	available := m.height - len(prompt) - 1
	var state []string
	if available > 0 {
		activity := m.activity
		if m.approval != nil {
			activity = "awaiting approval"
		}
		state = []string{fitLine(terminalText(activity), m.width)}
	}
	footer := m.footer.rows(m.width, available-len(state))
	transcriptRows := m.height - len(state) - len(prompt) - len(footer)
	completions := m.completionRows(inset, transcriptRows)
	return layout{
		state: state, completions: completions, prompt: prompt, footer: footer, cursor: cursor,
		transcriptRows: transcriptRows - len(completions),
	}
}

func (m *model) completionRows(inset, available int) []string {
	menu := &m.completion
	const maxRows = 6
	count := min(available, maxRows, len(menu.matches))
	if count <= 0 || menu.dismissed || m.busy || m.operation != "" || m.picker || m.confirmation != nil || m.approval != nil {
		return nil
	}
	start := max(0, menu.selected-count+1)
	rows := make([]string, count)
	style := inputStyle(m.width, m.lightBackground)
	column := 0
	for _, entry := range menu.matches {
		column = max(column, ansi.StringWidth("/"+terminalText(entry.Name))+3)
	}
	width := m.width - 2*inset
	prefix := strings.Repeat(" ", inset)
	for i, entry := range menu.matches[start : start+count] {
		label := "/" + terminalText(entry.Name)
		row := ansi.Truncate(label, width, "")
		description, _, _ := strings.Cut(terminalText(entry.Description), "\n")
		if description != "" && column < width {
			row += strings.Repeat(" ", column-ansi.StringWidth(label))
			row += ansi.Truncate(description, width-column, "")
		}
		rows[i] = style.Reverse(start+i == menu.selected).Render(prefix + row)
	}
	return rows
}

func (m *model) prompt(width, maxRows int) ([]string, *tea.Cursor) {
	switch {
	case m.confirmation != nil:
		message := ansi.Hardwrap(terminalText(m.confirmation.message), width, true)
		rows := strings.Split(message, "\n")
		return append(rows[:min(len(rows), maxRows-1)], "y yes · n no"), nil
	case m.picker:
		return m.pickerRows(width, maxRows), nil
	case m.approval != nil:
		return m.approval.panel(width, min(3, maxRows))
	default:
		rows, cursor := m.input.view("› ", width, max(1, m.height/3))
		if m.busy || m.operation != "" {
			cursor = nil
		}
		return rows, cursor
	}
}

func (m *model) pickerRows(width, maxRows int) []string {
	visible := max(1, maxRows/2)
	start := min(max(0, m.sessionIndex-visible+1), max(0, len(m.sessions)-visible))
	end := min(len(m.sessions), start+visible)
	rows := make([]string, 0, (end-start)*2)
	for i, session := range m.sessions[start:end] {
		marker := "  "
		if start+i == m.sessionIndex {
			marker = "› "
		}
		label := session.StartedAt.Format("2006-01-02 15:04") + " · " + session.Model + " · " + tokenCount(session.PeakTokens) + " tok"
		rows = append(rows, fitLine(marker+label, width), fitLine("  "+session.FirstUserLine, width))
	}
	return rows[:min(len(rows), maxRows)]
}

func styleInputRows(rows []string, width int, lightBackground bool) {
	style := inputStyle(width, lightBackground)
	for i, row := range rows {
		rows[i] = style.Render(ansi.Truncate(row, width, ""))
	}
}

func inputStyle(width int, lightBackground bool) lipgloss.Style {
	bg, fg := lipgloss.ANSIColor(236), lipgloss.ANSIColor(255)
	if lightBackground {
		bg, fg = lipgloss.ANSIColor(254), lipgloss.ANSIColor(234)
	}
	// The editor and transcript already wrapped the text. Inline mode skips rewrapping.
	return lipgloss.NewStyle().Background(bg).Foreground(fg).Inline(true).Width(width)
}

func (m *model) View() tea.View {
	layout := m.layout()
	rows := make([]string, 0, m.height)
	if layout.transcriptRows > 0 {
		top, bottom := m.transcript.visible(len(layout.transcript), layout.transcriptRows, layout.previewStart)
		visible := strings.Join(layout.transcript[top:bottom], "\n")
		placed := lipgloss.PlaceVertical(layout.transcriptRows, lipgloss.Top, visible)
		rows = append(rows, strings.Split(placed, "\n")...)
	}
	rows = append(rows, layout.state...)
	rows = append(rows, layout.completions...)
	rows = append(rows, layout.prompt...)
	rows = append(rows, layout.footer...)
	// Wrapping can leave a grapheme wider than the terminal on its own row.
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, m.width, "")
	}
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen = true
	if layout.cursor != nil {
		layout.cursor.Y += layout.transcriptRows + len(layout.state) + len(layout.completions)
		view.Cursor = layout.cursor
	}
	return view
}
