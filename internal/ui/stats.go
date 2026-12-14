package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

type statsAgent interface {
	Stats(context.Context, string) (agent.StatsReport, error)
}

type statsCommandResult struct {
	owner  *runningOperation
	report agent.StatsReport
	err    error
}

func (m *model) startStats(path string) tea.Cmd {
	sa, ok := m.agent.(statsAgent)
	if !ok {
		m.transcript.warn(errors.New("stats are unavailable"))
		return nil
	}
	return m.startOperation("", false, func(ctx context.Context, op *runningOperation) tea.Msg {
		report, err := sa.Stats(ctx, path)
		return statsCommandResult{owner: op, report: report, err: err}
	})
}

func (m *model) finishStats(result statsCommandResult) {
	if !m.finishOperation(result.owner) {
		return
	}
	if result.err != nil {
		m.transcript.warn(result.err)
		return
	}
	m.transcript.addTrace("stats", formatStats(result.report))
}

func formatStats(report agent.StatsReport) string {
	var output strings.Builder
	fmt.Fprintf(&output, "head: core %d, schemas %d, user content %d, total %d, cap %d, user allowance %d tokens",
		report.Head.Core, report.Head.Schemas, report.Head.UserContent, report.Head.Total, report.Head.Cap, report.Head.UserAllowance)
	for _, cost := range report.Schemas {
		fmt.Fprintf(&output, "\nschema %s: %d tokens", cost.Name, cost.Tokens)
	}
	for _, cost := range report.SkillIndex {
		fmt.Fprintf(&output, "\nskill index %s: %d tokens", cost.Name, cost.Tokens)
	}
	for _, cost := range report.OversizedSkills {
		fmt.Fprintf(&output, "\noversized skill %s: %d tokens", cost.Name, cost.Tokens)
	}
	fmt.Fprintf(&output, "\nfold: Wq %d, trigger %d, committed %d, exhausted %t",
		report.Wq, report.FoldTrigger, report.FoldCount, report.FoldExhausted)
	for _, item := range report.History {
		fmt.Fprintf(&output, "\nhistory %s %s: %d tokens", item.Role, item.Label, item.Tokens)
	}
	if report.Path != nil {
		fmt.Fprintf(&output, "\npath %s: %d tokens", report.Path.Name, report.Path.Tokens)
	}
	return output.String()
}
