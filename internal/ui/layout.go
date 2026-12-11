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
	if m.activeApproval() != nil && m.height < 3 {
		g.inputRows = m.height
		return g
	}

	// Reserve the approval header and at least one action row when both
	// can be displayed alongside the controls.
	reserve := 1
	if m.activeApproval() != nil {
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
	if c := m.activeConfirmation(); c != nil {
		return c.height(width, limit)
	}
	if p, ok := m.interaction.(*sessionPicker); ok {
		return p.height(limit)
	}
	if m.activeApproval() != nil {
		return min(3, limit)
	}
	return m.input.measure("› ", width, max(1, m.height/3)).height
}

func (m *model) completionHeight(available int) int {
	if m.completion.dismissed || !m.isEditing() {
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
	style := m.theme.input.Width(m.width)
	selectedStyle := m.theme.selected.Width(m.width)
	const selectedMarker = "› "
	column := 0
	for _, entry := range menu.matches {
		column = max(column, ansi.StringWidth(selectedMarker+"/"+terminalText(entry.Name))+3)
	}
	width := g.inputWidth
	prefix := strings.Repeat(" ", g.inset)
	for i, entry := range menu.matches[start : start+count] {
		marker := "  "
		rowStyle := style
		if start+i == menu.selected {
			marker, rowStyle = selectedMarker, selectedStyle
		}
		label := marker + "/" + terminalText(entry.Name)
		row := ansi.Truncate(label, width, "")
		description, _, _ := strings.Cut(terminalText(entry.Description), "\n")
		if description != "" && column < width {
			row += strings.Repeat(" ", column-ansi.StringWidth(label))
			row += ansi.Truncate(description, width-column, "")
		}
		rows[i] = rowStyle.Render(prefix + row)
	}
	return rows
}

func (m *model) prompt(width, height int) ([]string, *tea.Cursor) {
	if c := m.activeConfirmation(); c != nil {
		return c.rows(width, height), nil
	}
	if p, ok := m.interaction.(*sessionPicker); ok {
		return p.rows(width, height), nil
	}
	if a := m.activeApproval(); a != nil {
		if m.height < 3 {
			return a.compactPanel(width, height)
		}
		return a.panel(width, height)
	}
	rows, cursor := m.input.view("› ", width, height)
	if !m.isEditing() {
		cursor = nil
	}
	return rows, cursor
}

func styleInputRows(rows []string, width int, style lipgloss.Style) {
	style = style.Width(width)
	for i, row := range rows {
		rows[i] = style.Render(ansi.Truncate(row, width, ""))
	}
}

func (m *model) View() tea.View {
	g := m.geometry()
	rows := make([]string, 0, m.height)
	if g.transcriptRows > 0 {
		rows = append(rows, paintTranscript(m.transcript.visibleRows(g.transcriptRows), m.width, m.theme)...)
		rows = append(rows, make([]string, g.transcriptRows-len(rows))...)
	}
	if g.stateRows > 0 {
		activity := m.activity
		if m.activeApproval() != nil {
			activity = "awaiting approval"
		} else if _, ok := m.interaction.(*skillInvocation); ok {
			activity = "loading skill"
		}
		rows = append(rows, fitLine(terminalText(activity), m.width))
	}
	rows = append(rows, m.completionRows(g)...)
	inputTop := len(rows) + g.padding
	input, cursor := m.prompt(g.inputWidth, g.inputRows)
	if g.inset > 0 {
		for i, row := range input {
			input[i] = " " + ansi.Truncate(row, g.inputWidth, "")
		}
	}
	panelTop := len(rows)
	rows = append(rows, make([]string, g.padding)...)
	rows = append(rows, input...)
	rows = append(rows, make([]string, g.padding)...)
	styleInputRows(rows[panelTop:], m.width, m.theme.input)
	rows = append(rows, m.footer.rows(m.width, g.footerRows, m.theme)...)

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

func (m *model) scroll(direction int) {
	g := m.geometry()
	if g.transcriptRows > 0 {
		m.transcript.page(direction, g.transcriptRows)
		return
	}
	if a := m.activeApproval(); a != nil && !a.denying && (g.inputRows == 2 || a.inspecting) {
		a.pagePreview(direction, g.inputWidth)
	}
}
