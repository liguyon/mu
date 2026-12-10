package ui

import (
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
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
	kind, text, result string
	lines              []string
}

type transcript struct {
	reasoningText                    string
	calls                            map[string]int
	blocks                           []block
	width, top                       int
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
	t.blocks = append(t.blocks, block{kind: userKind, text: "› " + text})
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
	case agent.ReasoningProgress:
		t.reasoning(event)
	default:
		return false
	}
	return true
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
					break
				}
			}
		}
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

func (t *transcript) lines(width int, lightBackground bool) []string {
	var lines []string
	for i := range t.blocks {
		b := &t.blocks[i]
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
	case reasoningKind:
		return strings.Split(traceStyle.Render(ansi.Wrap(text, width, "")), "\n")
	case userKind:
		lines := strings.Split(ansi.Hardwrap(text, width, true), "\n")
		styleInputRows(lines, width, lightBackground)
		return lines
	default:
		return strings.Split(ansi.Wrap(text, width, ""), "\n")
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
	layout := m.layout()
	if layout.transcriptRows == 0 {
		return
	}
	total := len(layout.transcript)
	top, _ := m.transcript.visible(total, layout.transcriptRows, layout.previewStart)
	lastTop := max(0, total-layout.transcriptRows)
	m.transcript.top = min(lastTop, max(0, top+direction*layout.transcriptRows))
	m.transcript.follow = m.transcript.top == lastTop
	m.transcript.showPreview = false
}
