package ui

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"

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

type transcriptRow struct {
	text, kind string
}

type block struct {
	kind, text, result      string
	approvalHeader, preview string
	status                  string
	lines                   []transcriptRow
}

type transcript struct {
	reasoningText                    string
	calls                            map[string]int
	blocks                           []block
	width, top, previewStart         int
	reasoningTokens, reasoningBudget int
	follow, showPreview              bool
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
	t.showPreview = false
	t.follow = true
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

func (t *transcript) lines(width int) []transcriptRow {
	var lines []transcriptRow
	t.previewStart = 0
	for i := range t.blocks {
		if i > 0 {
			lines = append(lines, transcriptRow{})
		}
		b := &t.blocks[i]
		if b.approvalHeader != "" {
			t.previewStart = len(lines)
		}
		if width != t.width || b.lines == nil {
			b.lines = b.wrap(width)
		}
		lines = append(lines, b.lines...)
	}
	t.width = width
	return lines
}

func (b block) wrap(width int) []transcriptRow {
	gutter := 0
	if width >= 3 {
		gutter = 2
	}
	contentWidth := width - gutter
	marker, content := b.renderContent(contentWidth)
	rows := make([]transcriptRow, len(content))
	for i, line := range content {
		line = ansi.Truncate(line, contentWidth, "…")
		if gutter != 0 {
			prefix := "  "
			if i == 0 && marker != "" {
				prefix = marker + " "
			}
			line = prefix + line
		}
		rows[i] = transcriptRow{text: line, kind: b.kind}
	}
	return rows
}

func paintTranscript(lines []transcriptRow, width int, theme theme) []string {
	input := theme.input.Width(width)
	rows := make([]string, len(lines))
	for i, line := range lines {
		switch line.kind {
		case userKind:
			rows[i] = input.Render(line.text)
		case traceKind, reasoningKind, "stats":
			rows[i] = theme.muted.Render(line.text)
		default:
			rows[i] = line.text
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
		if a := m.activeApproval(); a != nil && !a.denying && (g.inputRows == 2 || a.inspecting) {
			last := len(a.previewRows(g.inputWidth)) - 1
			a.previewTop = min(last, max(0, a.previewTop+direction))
		}
		return
	}
	total := len(m.transcript.lines(m.width))
	top, _ := m.transcript.visible(total, g.transcriptRows, m.transcript.previewStart)
	lastTop := max(0, total-g.transcriptRows)
	if direction > 0 && top >= lastTop {
		return
	}
	m.transcript.top = min(lastTop, max(0, top+direction*g.transcriptRows))
	m.transcript.follow = m.transcript.top == lastTop
	m.transcript.showPreview = false
}

func replayCallDescription(call core.ToolCall) string {
	var args struct {
		Path    string `json:"path"`
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(call.Arguments), &args) == nil {
		switch {
		case args.Path != "":
			return call.Name + " " + args.Path
		case args.Command != "":
			return call.Name + " " + args.Command
		}
	}
	return call.Name
}

func removeKind(blocks []block, kind string) []block {
	for i := range blocks {
		if blocks[i].kind == kind {
			return append(blocks[:i], blocks[i+1:]...)
		}
	}
	return blocks
}

func (t *transcript) startTurn(input string, skillInvocation bool) {
	t.closeReasoning()
	t.reasoningText = ""
	t.reasoningTokens, t.reasoningBudget = 0, 0
	t.blocks = removeKind(t.blocks, reasoningKind)
	if !skillInvocation {
		t.addUser(input)
	}
	t.follow = true
}

func (t *transcript) finishTurn() { clear(t.calls) }

func (t *transcript) toggleReasoning() {
	if t.reasoningText != "" {
		t.reasoningOpen = !t.reasoningOpen
		t.refreshReasoning()
	}
}

func (t *transcript) addTrace(kind, text string) {
	t.add(agent.Trace{Kind: kind, Text: text})
	t.follow = true
}

func (t *transcript) warn(err error) {
	if err != nil {
		t.addTrace("warn", err.Error())
	}
}

func (t *transcript) replaceSession(events []core.Event, headReport string) {
	*t = transcript{follow: true, calls: make(map[string]int)}
	if headReport != "" {
		t.addTrace("info", headReport)
	}
	t.replay(events)
}

func (t *transcript) recordReload(events []core.Event) {
	for _, event := range slices.Backward(events) {
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Kind == "reload" {
			t.addTrace(trace.Kind, trace.Text)
			break
		}
	}
	t.follow = true
}
