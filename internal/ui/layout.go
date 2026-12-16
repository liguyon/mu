package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type geometry struct {
	inset, inputWidth, padding    int
	transcriptRows, stateRows     int
	inputRows, footerRows         int
	completion                    completionViewport
	completionHint, completionGap bool
}

type completionViewport struct {
	start, end int
}

const completionKeys = "↑↓ Choose · Tab Insert · Esc Close"

func (v completionViewport) empty() bool { return v.start == v.end }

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
	_, picking := m.interaction.(*modelPicker)
	if picking || m.hasModelStatus() {
		reserve = 0
	}
	footer := m.footer.rowCount(m.width, 2)
	limit := m.height - reserve
	if picking {
		limit -= footer
	}
	g.inputRows = m.promptHeight(g.inputWidth, max(1, limit))
	if g.inputRows+reserve+3+footer <= m.height {
		g.padding = 1
	}
	available := max(0, m.height-g.inputRows-2*g.padding-reserve)
	if label := strings.TrimSpace(m.activityLine()); !picking && available > 0 && label != "" && label != "idle" {
		g.stateRows = 1
	}
	g.footerRows = m.footer.rowCount(m.width, available-g.stateRows)
	g.transcriptRows = m.height - g.inputRows - 2*g.padding - g.stateRows - g.footerRows
	m.allocateCompletion(&g)
	return g
}

func (m *model) allocateCompletion(g *geometry) {
	g.completion = m.completionViewport(g.transcriptRows)
	if g.completion.empty() {
		return
	}
	g.transcriptRows -= g.completion.end - g.completion.start
	// Give any remaining transcript row priority over optional menu spacing.
	if g.padding == 0 && g.transcriptRows > 1 {
		g.completionGap = true
		g.transcriptRows--
	}
	if g.transcriptRows > 1 && ansi.StringWidth(completionKeys) <= g.inputWidth {
		g.completionHint = true
		g.transcriptRows--
	}
}

func (m *model) promptHeight(width, limit int) int {
	if p, ok := m.interaction.(*modelPicker); ok {
		return min(len(p.entries), limit)
	}
	if c := m.activeConfirmation(); c != nil {
		return c.height(width, limit)
	}
	if p, ok := m.interaction.(*sessionPicker); ok {
		return p.height(limit)
	}
	if p, ok := m.interaction.(*forkPicker); ok {
		return min(len(p.messages)+1, limit)
	}
	if m.activeApproval() != nil {
		return min(3, limit)
	}
	return m.input.measure("› ", width, max(1, m.height/3)).height
}

func (m *model) completionViewport(available int) completionViewport {
	menu := &m.completion
	if available <= 0 || menu.dismissed || !m.isEditing() || len(menu.matches) == 0 {
		return completionViewport{}
	}
	total, selected := len(menu.matches), menu.selected
	hasSkills := menu.skillsStart < total
	if hasSkills {
		total++
		if selected >= menu.skillsStart {
			selected++
		}
	}
	count := min(available, 6, total)
	start := max(0, selected-count+1)
	end := start + count
	if hasSkills && end-1 == menu.skillsStart {
		end--
	}
	return completionViewport{start: start, end: end}
}

func (m *model) completionRows(g geometry) []string {
	menu := &m.completion
	viewport := g.completion
	if viewport.empty() {
		return nil
	}
	rows := make([]string, 0, viewport.end-viewport.start)
	style := lipgloss.NewStyle().Width(m.width)
	selectedStyle := lipgloss.NewStyle().Reverse(true).Width(m.width)
	const selectedMarker = "› "
	column := 0
	for _, entry := range menu.matches {
		column = max(column, ansi.StringWidth(selectedMarker+"/"+terminalText(entry.Name))+3)
	}
	width := g.inputWidth
	prefix := strings.Repeat(" ", g.inset)
	for i := viewport.start; i < viewport.end; i++ {
		index := i
		if menu.skillsStart < len(menu.matches) && i >= menu.skillsStart {
			if i == menu.skillsStart {
				heading := prefix + "  " + ansi.Truncate("Skills", max(0, width-2), "")
				rows = append(rows, style.Render(heading))
				continue
			}
			index--
		}
		entry := menu.matches[index]
		marker := "  "
		rowStyle := style
		if index == menu.selected {
			marker, rowStyle = selectedMarker, selectedStyle
		}
		label := marker + "/" + terminalText(entry.Name)
		row := ansi.Truncate(label, width, "")
		description, _, _ := strings.Cut(terminalText(entry.Description), "\n")
		if description != "" && column < width {
			row += strings.Repeat(" ", column-ansi.StringWidth(label))
			row += ansi.Truncate(description, width-column, "")
		}
		rows = append(rows, rowStyle.Render(prefix+row))
	}
	return rows
}

func (m *model) prompt(width, height int) ([]string, *tea.Cursor) {
	if p, ok := m.interaction.(*modelPicker); ok {
		return p.rows(width, height, m.footer.info.ModelID), nil
	}
	if c := m.activeConfirmation(); c != nil {
		return c.rows(width, height), nil
	}
	if p, ok := m.interaction.(*sessionPicker); ok {
		return p.rows(width, height), nil
	}
	if p, ok := m.interaction.(*forkPicker); ok {
		return p.rows(width, height), nil
	}
	if a := m.activeApproval(); a != nil {
		if m.height < 3 {
			return a.compactPanel(width, height)
		}
		return a.panel(width, height)
	}
	rows, cursor := m.input.view("› ", width, height)
	if !m.canEditPrompt() || m.inspection.selected != nil {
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
	if m.inspection.open {
		return m.toolDetailView()
	}
	g := m.geometry()
	rows := make([]string, 0, m.height)
	if g.transcriptRows > 0 {
		rows = append(rows, paintTranscript(m.transcript.visibleRows(g.transcriptRows), m.width, m.theme)...)
		if b := m.inspection.selected; b != nil {
			top, _ := m.transcript.viewport(g.transcriptRows)
			for i := max(0, b.offset-top); i < min(len(rows), b.offset+len(b.rows)-top); i++ {
				rows[i] = m.theme.selected.Width(m.width).Render(rows[i])
			}
		}
		rows = append(rows, make([]string, g.transcriptRows-len(rows))...)
	}
	if g.stateRows > 0 {
		rows = append(rows, fitLine(terminalText(m.activityLine()), m.width))
	}
	rows = append(rows, m.completionRows(g)...)
	if g.completionHint {
		rows = append(rows, strings.Repeat(" ", g.inset)+completionKeys)
	}
	if g.completionGap {
		rows = append(rows, "")
	}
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
	m.stylePromptPanel(rows[panelTop:], g)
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

func (m *model) stylePromptPanel(rows []string, g geometry) {
	if p, ok := m.interaction.(*modelPicker); ok {
		selected := g.padding + p.index - p.viewport(g.inputRows)
		styleInputRows(rows[:selected], m.width, m.theme.input)
		styleInputRows(rows[selected:selected+1], m.width, m.theme.selected)
		styleInputRows(rows[selected+1:], m.width, m.theme.input)
		return
	}
	styleInputRows(rows, m.width, m.theme.input)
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
