package ui

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type sessionAgent interface {
	New(context.Context) (agent.SessionOutcome, error)
	NewWithSelection(context.Context, agent.ToolSelection) (agent.SessionOutcome, error)
	Resume(context.Context, string) (agent.SessionOutcome, error)
	Reload(context.Context) (agent.SessionOutcome, error)
}

type sessionLister interface {
	Sessions(context.Context) ([]agent.SessionInfo, []agent.SessionFailure, error)
}

type forkAgent interface {
	CurrentSession() agent.SessionView
	Fork(context.Context, string, int) (agent.SessionOutcome, error)
}

type sessionAction uint8

const (
	newSession sessionAction = iota
	resumeSession
	reloadSession
)

type sessionPicker struct {
	sessions []agent.SessionInfo
	index    int
}

func (*sessionPicker) interactionState() {}

type sessionPickerResult struct {
	failures []agent.SessionFailure
	err      error
	owner    *runningOperation
	sessions []agent.SessionInfo
}

type forkPicker struct {
	agent    forkAgent
	sourceID string
	messages []forkMessage
	index    int
}

func (*forkPicker) interactionState() {}

type forkMessage struct {
	preview          string
	turn, eventIndex int
}

type forkPickerResult struct {
	err      error
	owner    *runningOperation
	picker   *forkPicker
	failures []agent.SessionFailure
}

type sessionCommandResult struct {
	err     error
	owner   *runningOperation
	outcome agent.SessionOutcome
	reload  bool
}

type confirmation struct {
	reply   chan<- agent.Answer
	message string
}

func (m *model) activeConfirmation() *confirmation {
	if op, ok := m.interaction.(*runningOperation); ok {
		return op.confirmation
	}
	return nil
}

func (m *model) offerConfirmation(event agent.Ask) {
	op, ok := m.interaction.(*runningOperation)
	if ok && op.acceptsConfirmation && !op.canceled && op.confirmation == nil {
		op.confirmation = &confirmation{reply: event.Reply, message: event.Message}
	}
}

func (op *runningOperation) onKey(key tea.KeyPressMsg) {
	if op.confirmation == nil {
		return
	}
	var answer agent.Answer
	switch {
	case strings.EqualFold(key.Text, "y"):
		answer.Allow = true
	case strings.EqualFold(key.Text, "n"), key.Keystroke() == "esc":
	default:
		return
	}
	reply := op.confirmation.reply
	op.confirmation = nil
	op.acceptsConfirmation = false
	// Each request has its own buffered reply channel.
	reply <- answer
}

func (c *confirmation) text(width int) string {
	return ansi.Hardwrap(terminalText(c.message), width, true)
}

func (c *confirmation) height(width, limit int) int {
	return min(limit, strings.Count(c.text(width), "\n")+2)
}

func (c *confirmation) rows(width, height int) []string {
	rows := strings.Split(c.text(width), "\n")
	return append(rows[:min(len(rows), height-1)], actionChoices(width, promptAction{"y", "yes"}, promptAction{"n", "no"}))
}

func (m *model) onPickerKey(p *sessionPicker, key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "esc":
		m.interaction = editing{}
	case "up":
		p.index = max(0, p.index-1)
	case "down":
		p.index = min(len(p.sessions)-1, p.index+1)
	case "enter":
		m.interaction = editing{}
		return m.startSessionOperation(resumeSession, p.sessions[p.index].ID, nil)
	}
	return nil
}

func (p *sessionPicker) height(limit int) int {
	return min(limit, 2*min(len(p.sessions), max(1, limit/2)))
}

func (p *sessionPicker) rows(width, maxRows int) []string {
	visible := max(1, maxRows/2)
	start := min(max(0, p.index-visible+1), max(0, len(p.sessions)-visible))
	end := min(len(p.sessions), start+visible)
	rows := make([]string, 0, (end-start)*2)
	for i, session := range p.sessions[start:end] {
		marker := "  "
		if start+i == p.index {
			marker = "› "
		}
		label := session.StartedAt.Format("2006-01-02 15:04") + " · " + terminalText(session.Model) + " · " + tokenCount(session.PeakTokens) + " tok"
		rows = append(rows, fitLine(marker+label, width), fitLine("  "+terminalText(session.FirstUserLine), width))
	}
	return rows[:min(len(rows), maxRows)]
}

func (m *model) startForkPicker() tea.Cmd {
	fa, ok := m.agent.(forkAgent)
	if !ok {
		m.transcript.warn(errors.New("session commands are unavailable"))
		return nil
	}
	lister, _ := m.agent.(sessionLister)
	return m.startOperation("", false, func(ctx context.Context, op *runningOperation) tea.Msg {
		result := forkPickerResult{owner: op}
		if ctx.Err() != nil {
			return result
		}
		if lister != nil {
			_, result.failures, result.err = lister.Sessions(ctx)
		}
		view := fa.CurrentSession()
		picker := &forkPicker{agent: fa, sourceID: view.ID}
		for i, event := range view.Events {
			user, ok := event.(*core.User)
			if !ok || user == nil {
				continue
			}
			preview := user.Display
			if preview == "" {
				preview = user.Text
			}
			preview, _, _ = strings.Cut(preview, "\n")
			picker.messages = append(picker.messages, forkMessage{
				preview: terminalText(preview), turn: len(picker.messages) + 1, eventIndex: i,
			})
		}
		slices.Reverse(picker.messages)
		result.picker = picker
		return result
	})
}

func (m *model) finishForkPicker(result forkPickerResult) {
	if !m.finishOperation(result.owner) || result.owner.canceled || result.picker == nil {
		return
	}
	m.reportSessionFailures(result.failures)
	m.transcript.warn(result.err)
	if len(result.picker.messages) == 0 {
		m.transcript.addTrace("info", "No user messages to fork before.")
		return
	}
	m.interaction = result.picker
}

func (m *model) onForkPickerKey(p *forkPicker, key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "esc":
		m.interaction = editing{}
	case "up":
		p.index = max(0, p.index-1)
	case "down":
		p.index = min(len(p.messages)-1, p.index+1)
	case "enter":
		eventIndex := p.messages[p.index].eventIndex
		return m.startOperation("", false, func(ctx context.Context, op *runningOperation) tea.Msg {
			outcome, err := p.agent.Fork(ctx, p.sourceID, eventIndex)
			return sessionCommandResult{owner: op, outcome: outcome, err: err}
		})
	}
	return nil
}

func (p *forkPicker) rows(width, height int) []string {
	rows := make([]string, 0, height)
	if height > 1 {
		rows = append(rows, fitLine("Fork before this message", width))
	}
	visible := height - len(rows)
	start := max(0, p.index-visible+1)
	for i, message := range p.messages[start:min(len(p.messages), start+visible)] {
		marker := "  "
		if start+i == p.index {
			marker = "› "
		}
		rows = append(rows, fitLine(fmt.Sprintf("%sTurn %d · %s", marker, message.turn, message.preview), width))
	}
	return rows
}

func (m *model) startNewSession(args string) tea.Cmd {
	if args == "" {
		return m.startSessionOperation(newSession, "", nil)
	}
	next, stop := iter.Pull(strings.FieldsSeq(args))
	defer stop()
	flag, _ := next()
	list, hasList := next()
	_, extra := next()
	if flag != "--tools" || !hasList || extra {
		m.transcript.warn(errors.New("usage: /new [--tools LIST]"))
		return nil
	}
	selection, err := agent.ValidateToolSelection(list)
	if err != nil {
		m.transcript.warn(err)
		return nil
	}
	return m.startSessionOperation(newSession, "", &selection)
}

func (m *model) startSessionOperation(action sessionAction, id string, selection *agent.ToolSelection) tea.Cmd {
	sa, ok := m.agent.(sessionAgent)
	if !ok {
		m.transcript.warn(errors.New("session commands are unavailable"))
		return nil
	}
	return m.startOperation("", action != newSession, func(ctx context.Context, op *runningOperation) tea.Msg {
		result := sessionCommandResult{owner: op, reload: action == reloadSession}
		switch action {
		case newSession:
			if selection == nil {
				result.outcome, result.err = sa.New(ctx)
			} else {
				result.outcome, result.err = sa.NewWithSelection(ctx, *selection)
			}
		case resumeSession:
			result.outcome, result.err = sa.Resume(ctx, id)
		case reloadSession:
			result.outcome, result.err = sa.Reload(ctx)
		}
		return result
	})
}

func (m *model) startSessionPicker() tea.Cmd {
	sa, ok := m.agent.(sessionLister)
	if !ok {
		m.transcript.warn(errors.New("session commands are unavailable"))
		return nil
	}
	return m.startOperation("", false, func(ctx context.Context, op *runningOperation) tea.Msg {
		sessions, failures, err := sa.Sessions(ctx)
		return sessionPickerResult{owner: op, sessions: sessions, failures: failures, err: err}
	})
}

func (m *model) finishSessionPicker(result sessionPickerResult) {
	if !m.finishOperation(result.owner) || result.owner.canceled {
		return
	}
	m.reportSessionFailures(result.failures)
	switch {
	case result.err != nil:
		m.transcript.warn(result.err)
	case len(result.sessions) == 0:
		m.transcript.recordTrace("info", "no sessions found")
	default:
		m.interaction = &sessionPicker{sessions: result.sessions}
	}
}

func (m *model) reportSessionFailures(failures []agent.SessionFailure) {
	for _, failure := range failures {
		m.transcript.warn(fmt.Errorf("session %q: %w", failure.ID, failure.Err))
	}
}

func (m *model) finishSession(result sessionCommandResult) {
	if !m.finishOperation(result.owner) {
		return
	}
	if result.outcome.Committed {
		m.applySession(result.outcome.View, result.outcome.HeadReport, result.reload)
	}
	m.transcript.warn(result.err)
}

func (m *model) applySession(view agent.SessionView, headReport string, reload bool) {
	m.completion = completion{}
	if reload {
		m.transcript.recordReload(view.Events)
	} else {
		m.inspection = inspection{}
		m.transcript.replaceSession(view.Events, headReport)
	}
	m.transcript.reportTools(view.ToolNames)
	m.footer.info.Model, m.footer.info.ModelID = view.Model, view.ModelID
	m.footer.info.Quant, m.footer.info.Wq = view.Quant, view.Wq
	if view.PromptCap > 0 {
		m.footer.info.PromptCap = view.PromptCap
	}
	m.footer.metrics = agent.Metrics{PromptCap: m.footer.info.PromptCap}
}

func (t *transcript) reportTools(names []string) {
	list := "none"
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	t.prepare(t.appendBlock(traceKind, "Tools: "+list))
}
