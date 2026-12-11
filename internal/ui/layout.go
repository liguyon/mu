package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type geometry struct {
	inset, inputWidth, padding            int
	transcriptRows, stateRows             int
	completionRows, inputRows, footerRows int
}

func (m *model) geometry() geometry {
	// Drop the inset when it would leave no room for content.
	inset := min(1, (m.width-1)/2)
	g := geometry{inset: inset, inputWidth: m.width - 2*inset}
	if m.approval != nil && m.height < 3 {
		g.inputRows = m.height
		return g
	}

	// Reserve the approval header and at least one action row when both
	// can be displayed alongside the controls.
	reserve := 1
	if m.approval != nil {
		reserve = 2
	}
	g.inputRows = m.promptHeight(g.inputWidth, max(1, m.height-reserve))
	footer := m.footer.rowCount(m.width, 2)
	if g.inputRows+reserve+3+footer <= m.height {
		g.padding = 1
	}
	available := max(0, m.height-g.inputRows-2*g.padding-reserve)
	g.stateRows = min(available, 1)
	g.footerRows = m.footer.rowCount(m.width, available-g.stateRows)
	g.transcriptRows = m.height - g.inputRows - 2*g.padding - g.stateRows - g.footerRows
	g.completionRows = m.completionHeight(g.transcriptRows)
	g.transcriptRows -= g.completionRows
	return g
}

func (m *model) promptHeight(width, limit int) int {
	switch {
	case m.confirmation != nil:
		return min(limit, strings.Count(m.confirmationText(width), "\n")+2)
	case m.picker:
		return min(limit, 2*min(len(m.sessions), max(1, limit/2)))
	case m.approval != nil:
		return min(3, limit)
	default:
		return m.input.measure("› ", width, max(1, m.height/3)).height
	}
}

func (m *model) completionHeight(available int) int {
	if m.completion.dismissed || m.busy || m.operation != "" || m.picker || m.confirmation != nil || m.approval != nil {
		return 0
	}
	return min(available, 6, len(m.completion.matches))
}

func (m *model) completionRows(g geometry) []string {
	menu := &m.completion
	count := g.completionRows
	if count == 0 {
		return nil
	}
	start := max(0, menu.selected-count+1)
	rows := make([]string, count)
	style := inputStyle(m.width, m.lightBackground)
	column := 0
	for _, entry := range menu.matches {
		column = max(column, ansi.StringWidth("/"+terminalText(entry.Name))+3)
	}
	width := g.inputWidth
	prefix := strings.Repeat(" ", g.inset)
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

func (m *model) confirmationText(width int) string {
	return ansi.Hardwrap(terminalText(m.confirmation.message), width, true)
}

func (m *model) prompt(width, height int) ([]string, *tea.Cursor) {
	switch {
	case m.confirmation != nil:
		rows := strings.Split(m.confirmationText(width), "\n")
		return append(rows[:min(len(rows), height-1)], "y yes · n no"), nil
	case m.picker:
		return m.pickerRows(width, height), nil
	case m.approval != nil:
		return m.approval.panel(width, height)
	default:
		rows, cursor := m.input.view("› ", width, height)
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
	g := m.geometry()
	rows := make([]string, 0, m.height)
	if g.transcriptRows > 0 {
		lines := m.transcript.lines(m.width, m.lightBackground)
		top, bottom := m.transcript.visible(len(lines), g.transcriptRows, m.transcript.previewStart)
		rows = append(rows, lines[top:bottom]...)
		rows = append(rows, make([]string, g.transcriptRows-len(rows))...)
	}
	if g.stateRows > 0 {
		activity := m.activity
		if m.approval != nil {
			activity = "awaiting approval"
		}
		rows = append(rows, fitLine(terminalText(activity), m.width))
	}
	rows = append(rows, m.completionRows(g)...)
	inputTop := len(rows) + g.padding
	var input []string
	var cursor *tea.Cursor
	if m.approval != nil && m.height < 3 {
		input, cursor = m.approval.compactPanel(g.inputWidth, g.inputRows)
	} else {
		input, cursor = m.prompt(g.inputWidth, g.inputRows)
	}
	if g.inset > 0 {
		for i, row := range input {
			input[i] = " " + ansi.Truncate(row, g.inputWidth, "")
		}
	}
	panelTop := len(rows)
	rows = append(rows, make([]string, g.padding)...)
	rows = append(rows, input...)
	rows = append(rows, make([]string, g.padding)...)
	styleInputRows(rows[panelTop:], m.width, m.lightBackground)
	rows = append(rows, m.footer.rows(m.width, g.footerRows)...)

	// Wrapping can leave a grapheme wider than the terminal on its own row.
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, m.width, "")
	}
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen = true
	if cursor != nil {
		cursor.X += g.inset
		cursor.Y += inputTop
		view.Cursor = cursor
	}
	return view
}
