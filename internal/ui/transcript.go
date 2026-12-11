package ui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

const (
	traceKind     = "trace"
	toolKind      = "tool"
	assistantKind = "assistant"
	userKind      = "user"
	reasoningKind = "reasoning"
)

var traceStyle = lipgloss.NewStyle().Faint(true)

type block struct {
	kind, text, result      string
	approvalHeader, preview string
	status                  string
	lines                   []string
}

type transcript struct {
	reasoningText                    string
	calls                            map[string]int
	blocks                           []block
	width, top, previewStart         int
	reasoningTokens, reasoningBudget int
	follow, showPreview              bool
	lightBackground                  bool
	reasoningOpen                    bool
	turnStart                        int
}

func (t *transcript) addUser(text string) {
	t.closeReasoning()
	t.reasoningText = ""
	t.reasoningTokens, t.reasoningBudget = 0, 0
	t.blocks = append(t.blocks, block{kind: userKind, text: text})
}

func (t *transcript) closeReasoning() { t.reasoningOpen = false }

func (t *transcript) reasoning(event agent.ReasoningProgress) {
	t.reasoningText += event.Text
	t.reasoningTokens, t.reasoningBudget = event.Tokens, event.Budget
	t.refreshReasoning()
}

func (t *transcript) refreshReasoning() {
	text := "reasoning " + strconv.Itoa(t.reasoningTokens) + "/" + strconv.Itoa(t.reasoningBudget) + " tok · ctrl+r"
	if t.reasoningOpen {
		text += "\n" + t.reasoningText
	}
	for i := range t.blocks {
		if t.blocks[i].kind == reasoningKind {
			t.blocks[i].text, t.blocks[i].lines = text, nil
			return
		}
	}
	t.blocks = append(t.blocks, block{kind: reasoningKind, text: text})
}

func (t *transcript) add(event agent.Event) bool {
	if t.addLifecycle(event) {
		return false
	}
	switch event := event.(type) {
	case agent.UserRecorded:
		t.addUser(event.Display)
	case agent.TextDelta:
		if last := len(t.blocks) - 1; last >= 0 && t.blocks[last].kind == assistantKind {
			t.blocks[last].text += event.Text
			t.blocks[last].lines = nil
		} else {
			t.blocks = append(t.blocks, block{kind: assistantKind, text: event.Text})
		}
	case agent.ToolCall:
		b := t.callBlock(event.CallID)
		b.text, b.lines = event.Description, nil
	case agent.ToolDone:
		if i, ok := t.calls[event.CallID]; ok {
			t.collapseApproval(event.CallID)
			b := &t.blocks[i]
			b.result, b.status, b.lines = toolSummary(event), "✓", nil
			if event.IsError || event.Denied {
				b.status = "✗"
			}
			delete(t.calls, event.CallID)
		}
	case agent.Trace:
		kind := traceKind
		if event.Kind == "stats" {
			kind = "stats"
		}
		t.blocks = append(t.blocks, block{kind: kind, text: event.Kind + ": " + event.Text})
	case agent.ReasoningProgress:
		t.reasoning(event)
	default:
		return false
	}
	return true
}

func (t *transcript) replay(events []core.Event) {
	for _, event := range events {
		t.replayEvent(event)
	}
}

func (t *transcript) replayEvent(event core.Event) {
	switch event := event.(type) {
	case *core.User:
		if event == nil {
			return
		}
		text := event.Display
		if text == "" {
			text = event.Text
		}
		t.addUser(text)
	case *core.Assistant:
		if event == nil {
			return
		}
		if event.Content != "" {
			t.add(agent.TextDelta{Text: event.Content})
		}
		for _, call := range event.ToolCalls {
			t.add(agent.ToolCall{CallID: call.ID, Description: replayCallDescription(call)})
		}
	case *core.ToolResult:
		if event == nil {
			return
		}
		result := agent.ToolDone{CallID: event.CallID, Summary: event.Summary, ArtifactID: event.ArtifactID, IsError: event.IsError}
		if result.Summary == "" {
			result.Summary = "tool result"
		}
		t.add(result)
	case *core.Trace:
		if event != nil {
			t.add(agent.Trace{Kind: event.Kind, Text: event.Text})
		}
	}
}

func (t *transcript) addLifecycle(event agent.Event) bool {
	switch event := event.(type) {
	case agent.State:
		if event.Activity == "generating" {
			t.turnStart = len(t.blocks)
		}
	case agent.Done:
		if event.Reason == agent.ReasoningOverrun {
			for i := len(t.blocks) - 1; i >= t.turnStart; i-- {
				if t.blocks[i].kind == assistantKind {
					t.blocks = append(t.blocks[:i], t.blocks[i+1:]...)
				}
			}
		}
	default:
		return false
	}
	return true
}

func (t *transcript) callBlock(id string) *block {
	i, ok := t.calls[id]
	if !ok {
		i = len(t.blocks)
		t.calls[id] = i
		t.blocks = append(t.blocks, block{kind: toolKind})
	}
	return &t.blocks[i]
}

func (t *transcript) expandApproval(call core.ToolCall, preview string) {
	b := t.callBlock(call.ID)
	if b.text == "" {
		b.text = call.Name
	}
	b.approvalHeader = call.Name + " · needs approval"
	b.preview, b.lines = preview, nil
	t.showPreview = true
}

func (t *transcript) collapseApproval(id string) {
	if i, ok := t.calls[id]; ok {
		b := &t.blocks[i]
		b.approvalHeader, b.preview, b.lines = "", "", nil
	}
}

func toolSummary(event agent.ToolDone) string {
	line, _, _ := strings.Cut(event.Summary, "\n")
	line = strings.TrimSuffix(line, "\r")
	if event.Denied {
		line = "denied by you"
		if event.DenialReason != "" {
			line += ": " + strconv.Quote(event.DenialReason)
		}
	} else if event.Counted {
		size := strconv.Itoa(event.OriginalTokens)
		if event.OriginalTokens >= 1000 {
			size = fmt.Sprintf("%.1fk", float64(event.OriginalTokens)/1000)
		}
		line += " · " + size + " tok"
	}
	if event.ArtifactID != "" {
		line += " → @" + event.ArtifactID
	}
	return line
}

func (t *transcript) lines(width int, lightBackground bool) []string {
	var lines []string
	t.previewStart = 0
	for i := range t.blocks {
		if i > 0 {
			lines = append(lines, "")
		}
		b := &t.blocks[i]
		if b.approvalHeader != "" {
			t.previewStart = len(lines)
		}
		if width != t.width || b.lines == nil || b.kind == userKind && lightBackground != t.lightBackground {
			b.lines = b.render(width, lightBackground)
		}
		lines = append(lines, b.lines...)
	}
	t.width = width
	t.lightBackground = lightBackground
	return lines
}

func (b block) render(width int, lightBackground bool) []string {
	gutter := 0
	if width >= 3 {
		gutter = 2
	}
	contentWidth := width - gutter
	marker, rows := b.renderContent(contentWidth)
	for i := range rows {
		rows[i] = ansi.Truncate(rows[i], contentWidth, "…")
		if gutter != 0 {
			rows[i] = "  " + rows[i]
		}
	}
	if gutter != 0 && marker != "" {
		rows[0] = marker + rows[0][1:]
	}
	switch b.kind {
	case userKind:
		styleInputRows(rows, width, lightBackground)
	case traceKind, reasoningKind, "stats":
		for i := range rows {
			rows[i] = traceStyle.Render(rows[i])
		}
	}
	return rows
}

func (b block) renderContent(width int) (marker string, rows []string) {
	text := terminalText(b.text)
	switch b.kind {
	case toolKind:
		prefix := ""
		const treePrefix = "  └ "
		if width > ansi.StringWidth(treePrefix) {
			prefix = treePrefix
		}
		if b.approvalHeader != "" {
			return "?", renderApproval(b.approvalHeader, b.preview, prefix, width)
		}
		name, args, hasArgs := strings.Cut(text, " ")
		if hasArgs {
			name += "  " + args
		}
		result := terminalText(b.result)
		if b.status == "" {
			result = "…"
		}
		return b.status, []string{fitLine(name, width), fitLine(prefix+result, width)}
	case traceKind:
		return "~", []string{fitLine(text, width)}
	case "stats":
		return "~", strings.Split(ansi.Wrap(text, width, ""), "\n")
	case reasoningKind:
		return "", strings.Split(ansi.Wrap(text, width, ""), "\n")
	case userKind:
		return "›", strings.Split(ansi.Hardwrap(text, width, true), "\n")
	default:
		return "•", strings.Split(ansi.Wrap(text, width, ""), "\n")
	}
}

func renderApproval(header, preview, prefix string, width int) []string {
	indent := strings.Repeat(" ", ansi.StringWidth(prefix))
	lines := strings.Split(ansi.Hardwrap(terminalText(preview), width-len(indent), true), "\n")
	for i := range lines {
		if i == 0 {
			lines[i] = prefix + lines[i]
		} else {
			lines[i] = indent + lines[i]
		}
	}
	return append([]string{fitLine(terminalText(header), width)}, lines...)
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
	g := m.geometry()
	if g.transcriptRows == 0 {
		if a := m.approval; a != nil && !a.denying && (g.inputRows == 2 || a.inspecting) {
			last := len(a.previewRows(g.inputWidth)) - 1
			a.previewTop = min(last, max(0, a.previewTop+direction))
		}
		return
	}
	total := len(m.transcript.lines(m.width, m.lightBackground))
	top, _ := m.transcript.visible(total, g.transcriptRows, m.transcript.previewStart)
	lastTop := max(0, total-g.transcriptRows)
	if direction > 0 && top >= lastTop {
		return
	}
	m.transcript.top = min(lastTop, max(0, top+direction*g.transcriptRows))
	m.transcript.follow = m.transcript.top == lastTop
	m.transcript.showPreview = false
}
