package ui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

type turnPreparer interface {
	PrepareTurn(context.Context) (func(agent.Input) error, error)
}

type turnAdmission struct {
	cancel  context.CancelFunc
	input   agent.Input
	draft   string
	changed bool
}

func (*turnAdmission) interactionState() {}

func (op *turnAdmission) observeDraft(draft []rune) {
	op.changed = op.changed || string(draft) != op.draft
}

type turnAdmissionResult struct {
	owner *turnAdmission
	start func(agent.Input) error
	err   error
}

func (m *model) submitTurn(input agent.Input) tea.Cmd {
	preparer, ok := m.agent.(turnPreparer)
	if !ok {
		return m.startTurn(input, m.agent.Submit)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	op := &turnAdmission{cancel: cancel, input: input, draft: string(m.input.text)}
	m.interaction = op
	m.completion = completion{}
	return func() tea.Msg {
		start, err := preparer.PrepareTurn(ctx)
		if ctx.Err() != nil {
			return nil
		}
		return turnAdmissionResult{owner: op, start: start, err: err}
	}
}

func (m *model) finishTurnAdmission(result turnAdmissionResult) tea.Cmd {
	op := result.owner
	if op == nil || m.interaction != op {
		return nil
	}
	defer op.cancel()
	m.interaction = editing{}
	if m.ctx.Err() != nil {
		return nil
	}
	if result.err != nil {
		m.transcript.warn(result.err)
		return nil
	}
	if op.changed || string(m.input.text) != op.draft {
		return nil
	}
	return m.startTurn(op.input, result.start)
}
