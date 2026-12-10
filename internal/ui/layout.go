package ui

import (
	"image/color"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type layout struct {
	cursor                            *tea.Cursor
	transcript, state, prompt, footer []string
	transcriptRows, previewStart      int
}

func (m *model) layout() layout {
	lines := m.transcript.lines(m.width, m.lightBackground)

	prompt, cursor := m.prompt()
	padding := promptPadding(m.lightBackground, m.width)
	paddingRows := padding.GetVerticalFrameSize()
	// Keep one transcript row visible when deciding whether to pad the live editor.
	if m.approval != nil || len(prompt)+paddingRows+1 > m.height {
		paddingRows = 0
	}
	if paddingRows > 0 {
		pad := lipgloss.NewStyle().Background(promptBackground(m.lightBackground)).Width(m.width).Render(strings.Repeat(" ", m.width))
		prompt = append(append([]string{pad}, prompt...), pad)
		if cursor != nil {
			cursor.Y += padding.GetPaddingTop()
		}
	}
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
	// The prompt's bottom padding already separates the editor from the footer.
	if paddingRows > 0 && len(footer) > 0 && footer[0] == "" {
		footer = footer[1:]
	}
	return layout{
		transcript: lines, state: state, prompt: prompt, footer: footer, cursor: cursor,
		transcriptRows: m.height - len(state) - len(prompt) - len(footer), previewStart: m.transcript.previewStart,
	}
}

func promptPadding(lightBackground bool, width int) lipgloss.Style {
	bg := promptBackground(lightBackground)
	style := lipgloss.NewStyle().Background(bg).PaddingTop(1).PaddingBottom(1)
	return style.Width(max(0, width-style.GetHorizontalFrameSize()))
}

func promptBackground(lightBackground bool) color.Color {
	if lightBackground {
		return lipgloss.ANSIColor(254)
	}
	return lipgloss.ANSIColor(236)
}

func (m *model) prompt() ([]string, *tea.Cursor) {
	editorRows := max(1, m.height/3)
	switch {
	case m.confirmation != nil:
		message := ansi.Hardwrap(terminalText(m.confirmation.message), m.width, true)
		return append(strings.Split(message, "\n"), "y yes · n no"), nil
	case m.picker:
		rows := make([]string, 0, len(m.sessions)*2)
		for i, session := range m.sessions {
			marker := "  "
			if i == m.sessionIndex {
				marker = "› "
			}
			label := session.StartedAt.Format("2006-01-02 15:04") + " · " + session.Model + " · " + tokenCount(session.PeakTokens) + " tok"
			rows = append(rows, fitLine(marker+label, m.width))
			rows = append(rows, fitLine("  "+session.FirstUserLine, m.width))
		}
		return rows, nil
	case m.approval != nil && m.approval.denying:
		return m.approval.reason.view("reason › ", m.width, editorRows)
	case m.approval != nil:
		return approvalChoices(m.width, m.approval.canAllowAlways), nil
	default:
		rows, cursor := m.input.view("› ", m.width, editorRows)
		if m.busy {
			cursor = nil
		}
		styleInputRows(rows, m.width, m.lightBackground)
		return rows, cursor
	}
}

func approvalChoices(width int, canAllowAlways bool) []string {
	choices, compact, keys := "y allow once · n deny", "y/n", "yn"
	if canAllowAlways {
		choices, compact, keys = "y allow once · a allow always · n deny", "y/a/n", "yan"
	}
	if width >= ansi.StringWidth(choices) {
		return []string{choices}
	}
	if width >= len(compact) {
		return []string{compact}
	}
	return strings.Split(ansi.Hardwrap(keys, width, true), "\n")
}

func styleInputRows(rows []string, width int, lightBackground bool) {
	bg, fg := lipgloss.ANSIColor(236), lipgloss.ANSIColor(255)
	if lightBackground {
		bg, fg = lipgloss.ANSIColor(254), lipgloss.ANSIColor(234)
	}
	// The editor and transcript already wrapped the text. Inline mode skips rewrapping.
	style := lipgloss.NewStyle().Background(bg).Foreground(fg).Inline(true).Width(width)
	for i, row := range rows {
		rows[i] = style.Render(ansi.Truncate(row, width, ""))
	}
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
	rows = append(rows, layout.prompt...)
	rows = append(rows, layout.footer...)
	// Wrapping can leave a grapheme wider than the terminal on its own row.
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, m.width, "")
	}
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen = true
	if layout.cursor != nil {
		layout.cursor.Y += layout.transcriptRows + len(layout.state)
		view.Cursor = layout.cursor
	}
	return view
}
