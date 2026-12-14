package ui

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

type foldAgent interface {
	Fold(context.Context) (agent.FoldReport, error)
}

type foldCommandResult struct {
	err    error
	owner  *runningOperation
	report agent.FoldReport
}

func (m *model) startFold(args string) tea.Cmd {
	if args != "" {
		m.clearPrompt()
		m.transcript.warn(errors.New("usage: /fold"))
		return nil
	}
	folder, ok := m.agent.(foldAgent)
	if !ok {
		m.transcript.warn(errors.New("folding is unavailable"))
		return nil
	}
	return m.startOperation("folding", false, func(ctx context.Context, op *runningOperation) tea.Msg {
		report, err := folder.Fold(ctx)
		return foldCommandResult{owner: op, report: report, err: err}
	})
}

func (m *model) finishFold(result foldCommandResult) {
	if !m.finishOperation(result.owner) {
		return
	}
	if result.err != nil {
		m.transcript.warn(result.err)
		return
	}
	report := result.report
	if report.NoOp != "" {
		m.transcript.addTrace("fold", fmt.Sprintf("prompt %d tokens · target %d · %s", report.After, report.Target, report.NoOp))
		return
	}
	text := fmt.Sprintf("prompt %d → %d tokens · target %d", report.Before, report.After, report.Target)
	if report.After > report.Target {
		text += " · target could not be reached"
	}
	m.transcript.addTrace("fold", text)
}
