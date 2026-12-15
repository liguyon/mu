package ui

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"sort"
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
	prose                   strings.Builder
	kind, text, result      string
	callID                  string
	approvalHeader, preview string
	status                  string
	rows                    []transcriptRow
	index, offset           int
	wrappedBytes, fixedRows int
	overwrote               bool
}

type exchange struct {
	calls []*block
}

type transcript struct {
	exchanges                        []exchange
	calls                            map[string]*block
	workspace                        string
	blocks                           []*block
	reasoningBlock, approvalBlock    *block
	reasoningText                    strings.Builder
	width, top, total                int
	reasoningTokens, reasoningBudget int
	follow, showPreview              bool
	reasoningOpen                    bool
	generationStart                  int
}

func (t *transcript) appendBlock(kind, text string) *block {
	b := &block{kind: kind, text: text, index: len(t.blocks)}
	t.blocks = append(t.blocks, b)
	return b
}

func (t *transcript) addUser(text string) {
	t.resetReasoning()
	clear(t.calls)
	t.exchanges = append(t.exchanges, exchange{})
	t.prepare(t.appendBlock(userKind, text))
	t.generationStart = len(t.blocks)
}

func (t *transcript) resetReasoning() {
	if t.reasoningBlock != nil {
		i := t.reasoningBlock.index
		t.blocks = slices.Delete(t.blocks, i, i+1)
		t.reindex(i)
		t.reasoningBlock = nil
	}
	t.reasoningText.Reset()
	t.reasoningOpen = false
}

func (t *transcript) reasoning(event agent.ReasoningProgress) {
	t.reasoningText.WriteString(event.Text)
	t.reasoningTokens, t.reasoningBudget = event.Tokens, event.Budget
	t.refreshReasoning()
}

func (t *transcript) refreshReasoning() {
	if t.reasoningBlock == nil {
		t.reasoningBlock = t.appendBlock(reasoningKind, "")
	}
	t.reasoningBlock.text = "reasoning " + strconv.Itoa(t.reasoningTokens) + "/" + strconv.Itoa(t.reasoningBudget) + " tok · ctrl+r"
	t.prepare(t.reasoningBlock)
}

func (t *transcript) appendProse(text string, streaming bool) {
	if text == "" {
		return
	}
	last := len(t.blocks) - 1
	var b *block
	if streaming && last >= t.generationStart && t.blocks[last].kind == assistantKind {
		b = t.blocks[last]
	} else {
		b = t.appendBlock(assistantKind, "")
	}
	b.prose.WriteString(text)
	t.prepare(b)
}

func (t *transcript) project(event agent.Event) {
	switch event := event.(type) {
	case agent.UserRecorded:
		t.addUser(event.Display)
	case agent.TextDelta:
		t.appendProse(event.Text, true)
	case agent.ToolCall:
		t.recordCall(event.CallID, event.Description)
	case agent.ToolDone:
		t.recordResult(event.CallID, toolSummary(event), event.IsError || event.Denied)
	case agent.Trace:
		t.recordTrace(event.Kind, event.Text)
	case agent.ReasoningProgress:
		t.reasoning(event)
	case agent.State:
		if event.Activity == "generating" {
			t.generationStart = len(t.blocks)
		}
	case agent.Done:
		if event.Reason == agent.ReasoningOverrun {
			t.discardRejectedProse()
		}
	}
}

func (t *transcript) replay(events []core.Event) {
	retained := make(map[string]int)
	for _, event := range events {
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Kind == "cut" {
			if match := toolCutTrace.FindStringSubmatch(trace.Text); match != nil {
				id, _ := strconv.Unquote(match[1])
				if count, err := strconv.Atoi(match[2]); err == nil {
					retained[id] = count
				}
			}
		}
	}
	for _, event := range events {
		t.replayEvent(event, retained)
	}
}

func (t *transcript) replayEvent(event core.Event, retained map[string]int) {
	switch event := event.(type) {
	case *core.User:
		if event != nil {
			t.addUser(cmp.Or(event.Display, event.Text))
		}
	case *core.Assistant:
		if event != nil {
			t.appendProse(event.Content, false)
			for _, call := range event.ToolCalls {
				t.recordCall(call.ID, agent.DescribeToolCall(t.workspace, call))
			}
		}
	case *core.ToolResult:
		if event != nil {
			t.replayResult(event, retained)
		}
	case *core.Trace:
		if event != nil {
			t.recordTrace(event.Kind, event.Text)
		}
	}
}

// Older sessions keep the original count in the summary and the retained
// count in a separate trace. New results carry their transcript fields.
func (t *transcript) replayResult(result *core.ToolResult, retained map[string]int) {
	event := agent.ToolDone{Summary: result.Display, ArtifactID: result.ArtifactID}
	if result.RetainedTokens != nil {
		event.Counted, event.RetainedTokens = true, *result.RetainedTokens
	}
	if event.Summary == "" {
		event.Summary, event.RetainedTokens, event.Counted = legacyResult(result, retained)
	}
	if event.Summary == "" {
		event.Summary = "tool result"
	}
	t.recordResult(result.CallID, toolSummary(event), result.IsError)
}

func legacyResult(result *core.ToolResult, retained map[string]int) (summary string, tokens int, counted bool) {
	summary = strings.TrimPrefix(result.Summary, "@"+result.ArtifactID+" · ")
	var size string
	switch {
	case result.IsError:
		if match := legacyErrorSize.FindStringSubmatch(summary); match != nil {
			size, summary = match[1], match[2]
		}
	default:
		if match := legacyResultSize.FindStringSubmatch(summary); match != nil {
			summary, size = match[1], match[2]
		}
	}
	if result.Truncation == "" {
		count, err := strconv.Atoi(size)
		return summary, count, err == nil
	}
	tokens, counted = retained[result.CallID]
	switch {
	case strings.HasSuffix(summary, " · outline"):
		summary = "outline"
	case result.ArtifactID == "":
		summary = "partial read"
	case strings.HasPrefix(summary, "exit ") || result.IsError:
		summary, _, _ = strings.Cut(summary, " · ")
		summary += " · capped"
	default:
		summary = "capped"
	}
	return summary, tokens, counted
}

func (t *transcript) discardRejectedProse() {
	start := min(t.generationStart, len(t.blocks))
	t.blocks = append(t.blocks[:start], slices.DeleteFunc(t.blocks[start:], func(b *block) bool {
		return b.kind == assistantKind
	})...)
	t.reindex(start)
	t.reasoningText.Reset()
	t.reasoningOpen = false
	if t.reasoningBlock != nil {
		t.refreshReasoning()
	}
}

func (t *transcript) callBlock(id string) *block {
	b := t.calls[id]
	if b == nil {
		if t.calls == nil {
			t.calls = make(map[string]*block)
		}
		b = t.appendBlock(toolKind, "")
		b.callID = id
		t.calls[id] = b
		if len(t.exchanges) == 0 {
			t.exchanges = append(t.exchanges, exchange{})
		}
		current := &t.exchanges[len(t.exchanges)-1]
		current.calls = append(current.calls, b)
	}
	return b
}

func (t *transcript) recordCall(id, description string) {
	b := t.callBlock(id)
	b.text = description
	t.prepare(b)
}

func (t *transcript) recordResult(id, summary string, failed bool) {
	b := t.calls[id]
	if b == nil {
		return
	}
	t.collapseApproval(id)
	if b.overwrote && failed {
		summary = "overwrote file · " + summary
	}
	b.result, b.status = summary, "✓"
	if failed {
		b.status = "✗"
	}
	t.prepare(b)
	delete(t.calls, id)
}

func (t *transcript) expandApproval(call core.ToolCall, preview string) {
	b := t.callBlock(call.ID)
	if b.text == "" {
		b.text = call.Name
	}
	b.approvalHeader = call.Name + " · needs approval"
	b.preview = preview
	t.approvalBlock, t.showPreview = b, true
	t.prepare(b)
}

func (t *transcript) collapseApproval(id string) {
	if b := t.calls[id]; b != nil && b == t.approvalBlock {
		t.approvalBlock, t.showPreview, t.follow = nil, false, true
		b.approvalHeader, b.preview = "", ""
		t.prepare(b)
	}
}

func toolSummary(event agent.ToolDone) string {
	line, _, _ := strings.Cut(event.Summary, "\n")
	line = strings.TrimSuffix(line, "\r")
	if event.Counted {
		size := strconv.Itoa(event.RetainedTokens)
		if event.RetainedTokens >= 1000 {
			size = fmt.Sprintf("%.1fk", float64(event.RetainedTokens)/1000)
		}
		line += " · " + size + " tok"
	}
	if event.ArtifactID != "" {
		line += " → @" + event.ArtifactID
	}
	return line
}

func (t *transcript) resize(width int) {
	if width == t.width {
		return
	}
	t.width = width
	for _, b := range t.blocks {
		b.rows = nil
		b.wrappedBytes, b.fixedRows = 0, 0
		t.wrap(b)
	}
	t.reindex(0)
}

func (t *transcript) prepare(b *block) {
	oldRows := len(b.rows)
	t.wrap(b)
	if b.index == len(t.blocks)-1 || oldRows != len(b.rows) {
		t.reindex(b.index)
	}
}

// reindex updates only the offsets that can have changed.
func (t *transcript) reindex(start int) {
	offset := 0
	if start > 0 {
		prev := t.blocks[start-1]
		offset = prev.offset + len(prev.rows) + 1
	}
	for i := start; i < len(t.blocks); i++ {
		b := t.blocks[i]
		b.index, b.offset = i, offset
		offset += len(b.rows) + 1
	}
	t.total = max(0, offset-1)
}

func (t *transcript) wrap(b *block) {
	gutter := 0
	if t.width >= 3 {
		gutter = 2
	}
	width := t.width - gutter
	if b.kind == assistantKind {
		b.wrapProse(width, gutter)
		return
	}
	marker, content := b.renderContent(width)
	if b.kind == reasoningKind && t.reasoningOpen {
		body := strings.Split(ansi.Wrap(terminalText(t.reasoningText.String()), width, ""), "\n")
		content = append(content, body...)
	}
	b.rows = appendTranscriptRows(b.rows[:0], content, b.kind, marker, width, gutter)
}

// Explicit line breaks finalize the preceding rows. Only the unfinished
// logical line can change when more prose arrives.
func (b *block) wrapProse(width, gutter int) {
	b.rows = b.rows[:b.fixedRows]
	tail := b.prose.String()[b.wrappedBytes:]
	if end := strings.LastIndexByte(tail, '\n'); end >= 0 {
		b.appendProseRows(tail[:end], width, gutter)
		b.fixedRows = len(b.rows)
		b.wrappedBytes += end + 1
		tail = tail[end+1:]
	}
	b.appendProseRows(tail, width, gutter)
}

func (b *block) appendProseRows(text string, width, gutter int) {
	content := strings.Split(ansi.Wrap(terminalText(text), width, ""), "\n")
	b.rows = appendTranscriptRows(b.rows, content, b.kind, "•", width, gutter)
}

func appendTranscriptRows(rows []transcriptRow, content []string, kind, marker string, width, gutter int) []transcriptRow {
	for _, line := range content {
		line = ansi.Truncate(line, width, "…")
		if gutter != 0 {
			prefix := "  "
			if len(rows) == 0 && marker != "" {
				prefix = marker + " "
			}
			line = prefix + line
		}
		rows = append(rows, transcriptRow{text: line, kind: kind})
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

func (b *block) renderContent(width int) (marker string, rows []string) {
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
	default:
		return "›", strings.Split(ansi.Hardwrap(text, width, true), "\n")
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

func (t *transcript) viewport(rows int) (top, bottom int) {
	lastTop := max(0, t.total-rows)
	switch {
	case t.showPreview && t.approvalBlock != nil:
		top = min(t.approvalBlock.offset, lastTop)
	case t.follow:
		top = lastTop
	default:
		top = min(t.top, lastTop)
	}
	return top, min(top+rows, t.total)
}

func (t *transcript) visibleRows(rows int) []transcriptRow {
	top, bottom := t.viewport(rows)
	if top == bottom {
		return nil
	}
	i := sort.Search(len(t.blocks), func(i int) bool {
		b := t.blocks[i]
		return b.offset+len(b.rows) >= top
	})
	visible := make([]transcriptRow, 0, bottom-top)
	for ; i < len(t.blocks) && top < bottom; i++ {
		b := t.blocks[i]
		end := b.offset + len(b.rows)
		visible = append(visible, b.rows[top-b.offset:min(bottom, end)-b.offset]...)
		top = min(bottom, end)
		if top < bottom {
			visible = append(visible, transcriptRow{})
			top++
		}
	}
	return visible
}

func (t *transcript) page(direction, rows int) {
	top, _ := t.viewport(rows)
	lastTop := max(0, t.total-rows)
	if direction > 0 && top >= lastTop {
		return
	}
	t.top = min(lastTop, max(0, top+direction*rows))
	t.follow = t.top == lastTop
	t.showPreview = false
}

func (t *transcript) startTurn() {
	t.resetReasoning()
	t.generationStart = len(t.blocks)
	t.follow = true
}

func (t *transcript) finishTurn() {
	clear(t.calls)
	t.generationStart = len(t.blocks)
}

func (t *transcript) toggleReasoning() {
	if t.reasoningText.Len() > 0 {
		t.reasoningOpen = !t.reasoningOpen
		t.refreshReasoning()
	}
}

var (
	toolCutTrace     = regexp.MustCompile(`^call ("(?:[^"\\]|\\.)*") · [0-9]+ tok to ([0-9]+) tok · `)
	overwriteTrace   = regexp.MustCompile(`^call ("(?:[^"\\]|\\.)*") · overwrote "`)
	argumentCutTrace = regexp.MustCompile(`^output cut off at [0-9]+ tokens · call "(?:[^"\\]|\\.)*" · raw arguments @`)
	legacyResultSize = regexp.MustCompile(`^(.*) · ([0-9]+) tok(?: · cut(?: · .*)?)?$`)
	legacyErrorSize  = regexp.MustCompile(`^([0-9]+) tok · (?:cut · )?(.*)$`)
)

func (t *transcript) recordTrace(kind, text string) {
	if kind == "cut" && (toolCutTrace.MatchString(text) || argumentCutTrace.MatchString(text)) {
		return
	}
	if kind == "warn" {
		if match := overwriteTrace.FindStringSubmatch(text); match != nil {
			id, _ := strconv.Unquote(match[1])
			if b := t.calls[id]; b != nil {
				b.overwrote = true
				return
			}
		}
	}
	style := traceKind
	if kind == "stats" {
		style = kind
	}
	t.prepare(t.appendBlock(style, kind+": "+text))
}

func (t *transcript) addTrace(kind, text string) {
	t.recordTrace(kind, text)
	t.follow = true
}

func (t *transcript) warn(err error) {
	if err != nil {
		t.addTrace("warn", err.Error())
	}
}

func (t *transcript) replaceSession(events []core.Event, headReport string) {
	*t = transcript{follow: true, width: t.width, workspace: t.workspace}
	if headReport != "" {
		t.addTrace("info", headReport)
	}
	t.replay(events)
	t.finishTurn()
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
