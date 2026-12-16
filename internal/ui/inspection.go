package ui

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/liguyon/mu/internal/core"
)

type inspection struct {
	selected *block
	open     bool
	bodyTop  int
	screenY  int
}

func (b *block) actionable() bool {
	return len(b.rows) > 0 && (b.kind == groupKind || b.kind == toolKind)
}

func (m *model) focusTranscript() {
	switch m.interaction.(type) {
	case editing, *runningTurn:
	default:
		return
	}
	t := &m.transcript
	top, bottom := t.viewport(m.geometry().transcriptRows)
	start := sort.Search(len(t.blocks), func(i int) bool { b := t.blocks[i]; return b.offset+len(b.rows) > top })
	for _, b := range t.blocks[start:] {
		if b.offset >= bottom {
			break
		}
		if b.actionable() {
			m.inspection.selected = b
			t.top, t.follow = top, false
			return
		}
	}
}

// Keep the selected row on screen after reflow or transcript updates.
func (m *model) keepSelectionVisible() {
	b := m.inspection.selected
	if b == nil {
		return
	}
	if b.kind == toolKind && b.group.collapsed {
		b = b.group.header
		m.inspection = inspection{selected: b}
	}
	if m.inspection.open {
		return
	}
	rows := m.geometry().transcriptRows
	if rows > 0 {
		top, _ := m.transcript.viewport(rows)
		m.transcript.follow = false
		m.transcript.top = min(b.offset, max(top, b.offset+min(len(b.rows), rows)-rows))
	}
}

func (m *model) onInspectionKey(key string) bool {
	in := &m.inspection
	if m.activeApproval() != nil {
		return false
	}
	if in.selected == nil {
		if key == "f6" {
			m.focusTranscript()
			return true
		}
		return false
	}
	if key == "ctrl+c" {
		m.inspection = inspection{}
		return false
	}
	if in.open {
		m.onToolDetailKey(key)
		return true
	}
	switch key {
	case "f6":
		m.focusTranscript()
	case "esc":
		m.inspection = inspection{}
	case "tab", "shift+tab":
		step := 1
		if key == "shift+tab" {
			step = -1
		}
		for i := in.selected.index + step; i >= 0 && i < len(m.transcript.blocks); i += step {
			if b := m.transcript.blocks[i]; b.actionable() {
				in.selected = b
				break
			}
		}
	case "enter":
		m.inspectSelection()
	}
	return true
}

func (m *model) inspectSelection() {
	in := &m.inspection
	t := &m.transcript
	rows := m.geometry().transcriptRows
	top, _ := t.viewport(rows)
	screenY := in.selected.offset - top
	if in.selected.kind == toolKind {
		in.open, in.bodyTop, in.screenY = true, 0, screenY
		return
	}
	if in.selected.group != t.runningExchange {
		t.toggleGroup(in.selected.group)
		t.top = min(max(0, t.total-rows), max(0, in.selected.offset-screenY))
		t.follow = false
	}
}

func (m *model) onToolDetailKey(key string) {
	in := &m.inspection
	if key == "esc" {
		in.open = false
		m.transcript.top = max(0, in.selected.offset-in.screenY)
		m.transcript.follow = false
		return
	}
	step := 0
	height := m.detailHeight()
	switch key {
	case "up":
		step = -1
	case "down":
		step = 1
	case "pgup":
		step = -height
	case "pgdown":
		step = height
	}
	if step != 0 {
		last := max(0, len(wrapPreview(in.selected.toolDetails(), m.width))-height)
		in.bodyTop = min(last, max(0, min(in.bodyTop, last)+step))
	}
}

func (b *block) toolDetails() string {
	parts := []string{b.target, b.argumentText}
	switch b.outcome {
	case "":
		parts = append(parts, "pending")
	case core.ToolDenied:
		parts = append(parts, "denied by you", b.denialReason)
	case core.ToolSucceeded, core.ToolFailed:
		parts = append(parts, b.result)
	}
	if b.truncation != "" {
		parts = append(parts, "Result capped")
	}
	if b.counted {
		parts = append(parts, "Retained tokens "+strconv.Itoa(b.retainedTokens))
	}
	if b.artifact != "" {
		parts = append(parts, "Artifact @"+b.artifact)
	}
	parts = append(parts, b.overwrite)
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), "\n\n")
}

func (m *model) detailHeight() int {
	switch {
	case m.height >= 3:
		return m.height - 2
	case m.height == 2:
		return 1
	default:
		return m.height
	}
}

func (m *model) toolDetailView() tea.View {
	in := m.inspection
	body := wrapPreview(in.selected.toolDetails(), m.width)
	height := m.detailHeight()
	top := min(in.bodyTop, max(0, len(body)-height))
	rows := make([]string, 0, m.height)
	if m.height >= 2 {
		name := in.selected.toolName
		if name == "" {
			name = "Tool"
		}
		rows = append(rows, m.theme.selected.Width(m.width).Render(fitLine(terminalText(name), m.width)))
	}
	rows = append(rows, body[top:min(top+height, len(body))]...)
	rows = append(rows, make([]string, height-min(height, len(body)-top))...)
	if m.height >= 3 {
		rows = append(rows, m.theme.muted.Render(fitLine("↑/↓ scroll · PgUp/PgDn page · Esc back", m.width)))
	}
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen = true
	return view
}
