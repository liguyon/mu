package ui

import (
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

const (
	traceKind     = "trace"
	toolKind      = "tool"
	assistantKind = "assistant"
)

var (
	traceStyle = lipgloss.NewStyle().Faint(true)
	userStyle  = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(6))
)

type block struct {
	kind, text, result string
	lines              []string
}

type transcript struct {
	calls               map[string]int
	blocks              []block
	width, top          int
	follow, showPreview bool
}

func (t *transcript) addUser(text string) {
	t.blocks = append(t.blocks, block{text: "› " + text})
}

func (t *transcript) add(event agent.Event) bool {
	switch event := event.(type) {
	case agent.TextDelta:
		if last := len(t.blocks) - 1; last >= 0 && t.blocks[last].kind == assistantKind {
			t.blocks[last].text += event.Text
			t.blocks[last].lines = nil
		} else {
			t.blocks = append(t.blocks, block{kind: assistantKind, text: event.Text})
		}
	case agent.ToolCall:
		t.calls[event.CallID] = len(t.blocks)
		t.blocks = append(t.blocks, block{kind: toolKind, text: event.Description})
	case agent.ToolDone:
		if i, ok := t.calls[event.CallID]; ok {
			t.blocks[i].result = toolSummary(event)
			t.blocks[i].lines = nil
			delete(t.calls, event.CallID)
		}
	case agent.Trace:
		t.blocks = append(t.blocks, block{kind: traceKind, text: event.Kind + ": " + event.Text})
	default:
		return false
	}
	return true
}

func toolSummary(event agent.ToolDone) string {
	line, _, _ := strings.Cut(event.Summary, "\n")
	line = strings.TrimSuffix(line, "\r")
	if event.IsError {
		const maxErrorRunes = 120
		runes := []rune(line)
		if len(runes) > maxErrorRunes {
			line = string(runes[:maxErrorRunes-1]) + "…"
		}
	}
	return line
}

func (t *transcript) lines(width int) []string {
	var lines []string
	for i := range t.blocks {
		b := &t.blocks[i]
		if width != t.width || b.lines == nil {
			b.lines = b.render(width)
		}
		lines = append(lines, b.lines...)
	}
	t.width = width
	return lines
}

func (b block) render(width int) []string {
	text := terminalText(b.text)
	switch b.kind {
	case toolKind:
		result := terminalText(b.result)
		if result == "" {
			result = "…"
		}
		return []string{fitLine(text, width), fitLine("  "+result, width)}
	case traceKind:
		return []string{traceStyle.Render(fitLine(text, width))}
	case assistantKind:
		return strings.Split(ansi.Wrap(text, width, ""), "\n")
	default:
		lines := strings.Split(ansi.Hardwrap(text, width, true), "\n")
		lines[0] = userStyle.Render("›") + strings.TrimPrefix(lines[0], "›")
		return lines
	}
}

func fitLine(text string, width int) string {
	text, _, _ = strings.Cut(text, "\n")
	return ansi.Truncate(text, width, "…")
}

// terminalText keeps terminal controls inert and visible in file and command previews.
func terminalText(text string) string {
	var out strings.Builder
	for _, r := range text {
		if r == '\n' || !unicode.IsControl(r) {
			out.WriteRune(r)
		} else {
			escaped := strconv.QuoteRune(r)
			out.WriteString(escaped[1 : len(escaped)-1])
		}
	}
	return out.String()
}

func (m *model) layout() (transcriptLines, footer []string, previewStart int, cursor *tea.Cursor) {
	transcriptLines = m.transcript.lines(m.width)
	previewStart = len(transcriptLines)
	footer = []string{fitLine(m.activity, m.width)}
	editorRows := min(max(1, m.height/3), m.height-2)
	switch {
	case m.approval != nil:
		lines := ansi.Hardwrap(terminalText(m.approval.preview), m.width, true)
		transcriptLines = append(transcriptLines, strings.Split(lines, "\n")...)
		if m.approval.denying {
			var reason []string
			reason, cursor = m.approval.reason.view("reason › ", m.width, editorRows)
			footer = append(footer, reason...)
		} else if m.height > 2 {
			footer = append(footer, fitLine("y allow once · n deny", m.width))
		}
	case !m.busy:
		var input []string
		input, cursor = m.input.view("› ", m.width, editorRows)
		footer = append(footer, input...)
	}
	return transcriptLines, footer, previewStart, cursor
}

func (t *transcript) visible(total, rows, previewStart int) (top, bottom int) {
	lastTop := max(0, total-rows)
	switch {
	case t.showPreview:
		top = min(previewStart, lastTop)
	case t.follow:
		top = lastTop
	default:
		top = min(t.top, lastTop)
	}
	return top, min(top+rows, total)
}

func (m *model) scroll(direction int) {
	lines, footer, previewStart, _ := m.layout()
	rows := m.height - len(footer)
	top, _ := m.transcript.visible(len(lines), rows, previewStart)
	lastTop := max(0, len(lines)-rows)
	m.transcript.top = min(lastTop, max(0, top+direction*max(1, rows-1)))
	m.transcript.follow = m.transcript.top == lastTop
	m.transcript.showPreview = false
}

func (m *model) View() tea.View {
	lines, footer, previewStart, cursor := m.layout()
	top, bottom := m.transcript.visible(len(lines), m.height-len(footer), previewStart)
	content := strings.Join(append(lines[top:bottom:bottom], footer...), "\n")
	view := tea.NewView(content)
	view.AltScreen = true
	if cursor != nil {
		cursor.Y += bottom - top + 1
		view.Cursor = cursor
	}
	return view
}
