package ui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

type sessionAgent interface {
	New(context.Context) (agent.SessionOutcome, error)
	Sessions(context.Context) ([]agent.SessionInfo, error)
	Resume(context.Context, string) (agent.SessionOutcome, error)
	Reload(context.Context) (agent.SessionOutcome, error)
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
	err      error
	owner    *runningOperation
	sessions []agent.SessionInfo
}

type sessionCommandResult struct {
	err     error
	owner   *runningOperation
	outcome agent.SessionOutcome
	action  sessionAction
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
	return append(rows[:min(len(rows), height-1)], "y yes · n no")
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
		return m.startSessionOperation(resumeSession, p.sessions[p.index].ID)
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

func (m *model) startSessionOperation(action sessionAction, id string) tea.Cmd {
	sa, ok := m.agent.(sessionAgent)
	if !ok {
		m.transcript.warn(errors.New("session commands are unavailable"))
		return nil
	}
	return m.startOperation(action != newSession, func(ctx context.Context, op *runningOperation) tea.Msg {
		result := sessionCommandResult{owner: op, action: action}
		switch action {
		case newSession:
			result.outcome, result.err = sa.New(ctx)
		case resumeSession:
			result.outcome, result.err = sa.Resume(ctx, id)
		case reloadSession:
			result.outcome, result.err = sa.Reload(ctx)
		}
		return result
	})
}

func (m *model) startSessionPicker() tea.Cmd {
	sa, ok := m.agent.(sessionAgent)
	if !ok {
		m.transcript.warn(errors.New("session commands are unavailable"))
		return nil
	}
	return m.startOperation(false, func(ctx context.Context, op *runningOperation) tea.Msg {
		sessions, err := sa.Sessions(ctx)
		return sessionPickerResult{owner: op, sessions: sessions, err: err}
	})
}

func (m *model) finishSessionPicker(result sessionPickerResult) {
	if !m.finishOperation(result.owner) {
		return
	}
	switch {
	case result.err != nil:
		m.transcript.warn(result.err)
	case result.owner.canceled:
	case len(result.sessions) == 0:
		m.transcript.add(agent.Trace{Kind: "info", Text: "no sessions found"})
	default:
		m.interaction = &sessionPicker{sessions: result.sessions}
	}
}

func (m *model) finishSession(result sessionCommandResult) {
	if !m.finishOperation(result.owner) {
		return
	}
	if result.outcome.Committed {
		m.applySession(result.action, result.outcome.View, result.outcome.HeadReport)
	}
	m.transcript.warn(result.err)
}

func (m *model) applySession(action sessionAction, view agent.SessionView, headReport string) {
	m.completion = completion{}
	if action == reloadSession {
		m.transcript.recordReload(view.Events)
	} else {
		m.transcript.replaceSession(view.Events, headReport)
	}
	m.footer.info.Model, m.footer.info.Quant, m.footer.info.Wq = view.Model, view.Quant, view.Wq
	if view.PromptCap > 0 {
		m.footer.info.PromptCap = view.PromptCap
	}
	if view.FoldTrigger > 0 {
		m.footer.info.FoldTrigger = view.FoldTrigger
	}
	m.footer.metrics = agent.Metrics{PromptCap: m.footer.info.PromptCap, FoldTrigger: m.footer.info.FoldTrigger}
	m.footer.startup = true
}
