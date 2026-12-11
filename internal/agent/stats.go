package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

// TokenCost is the measured token count for a named schema, skill, or file.
type TokenCost struct {
	Name   string
	Tokens int
}

// HeadStats accounts for the frozen system message and tool schemas.
type HeadStats struct {
	Core          int
	Schemas       int
	UserContent   int
	Total         int
	Cap           int
	UserAllowance int
}

// HistoryCost describes one model-visible history fragment.
type HistoryCost struct {
	Role   core.Role
	Label  string
	Tokens int
}

// StatsReport describes the active session and optionally a workspace file.
//
//nolint:govet // Group diagnostic fields by meaning.
type StatsReport struct {
	Head            HeadStats
	Schemas         []TokenCost
	SkillIndex      []TokenCost
	OversizedSkills []TokenCost
	History         []HistoryCost
	Wq              int
	FoldTrigger     int
	FoldCount       int
	FoldExhausted   bool
	Path            *TokenCost
}

type workspaceFileReader interface {
	ReadWorkspaceFile(string) ([]byte, error)
}

// Stats measures the active session and, if supplied, a workspace file.
//
//nolint:gocognit,cyclop // The report intentionally gathers all measurements from one frozen idle snapshot.
func (a *Agent) Stats(parent context.Context, path string) (StatsReport, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return StatsReport{}, err
	}
	defer finish()

	a.mu.Lock()
	model, log, options := a.model, a.log, a.options
	skillBodies := a.statsSkillBodies
	wq := a.activeWq
	a.mu.Unlock()
	events := log.Events()
	if wq == 0 {
		wq = recordedWindow(events)
	}
	report := StatsReport{Wq: wq, FoldTrigger: config.FoldTrigger(wq)}
	for _, event := range events {
		switch event := event.(type) {
		case *core.Fold:
			report.FoldCount++
		case *core.Trace:
			if event != nil && event.Kind == "warn" && strings.Contains(strings.ToLower(event.Text), "fold exhausted") {
				report.FoldExhausted = true
			}
		}
	}

	snapshot := latestHeadSnapshot(events)
	diagnostics := snapshot.Diagnostics
	if diagnostics == nil {
		diagnostics = &core.HeadDiagnostics{}
		if snapshot.Head != "" {
			pieces, tokenErr := model.Tokenize(ctx, snapshot.Head)
			if tokenErr != nil {
				return StatsReport{}, fmt.Errorf("count recorded head: %w", tokenErr)
			}
			diagnostics.Total, diagnostics.UserContent = len(pieces), len(pieces)
		}
		diagnostics.SkillIndex = recordedSkillIndex(snapshot.Head)
	}
	report.Head = HeadStats{
		Core: diagnostics.Core, Schemas: diagnostics.SchemaTokens,
		UserContent: diagnostics.UserContent, Total: diagnostics.Total,
		Cap:           options.Budget.HeadCap,
		UserAllowance: options.Budget.HeadCap - diagnostics.Core - diagnostics.SchemaTokens,
	}
	report.Schemas = convertCosts(diagnostics.SchemaCosts)
	for _, entry := range diagnostics.SkillIndex {
		pieces, tokenErr := model.Tokenize(ctx, "\n"+entry.Name+": "+entry.Description)
		if tokenErr != nil {
			return StatsReport{}, fmt.Errorf("count skill index %s: %w", entry.Name, tokenErr)
		}
		report.SkillIndex = append(report.SkillIndex, TokenCost{Name: entry.Name, Tokens: len(pieces)})
	}

	if skillBodies != nil {
		bodies, bodyErr := skillBodies()
		if bodyErr != nil {
			return StatsReport{}, fmt.Errorf("list current skills: %w", bodyErr)
		}
		for _, body := range bodies {
			pieces, countErr := model.Tokenize(ctx, body.Text)
			if countErr != nil {
				return StatsReport{}, fmt.Errorf("count skill %s: %w", body.Name, countErr)
			}
			if len(pieces) > options.Budget.PerResultCap {
				report.OversizedSkills = append(report.OversizedSkills, TokenCost{Name: body.Name, Tokens: len(pieces)})
			}
		}
	}

	fragments := ctxmgr.VisibleHistory(events)
	for _, fragment := range fragments {
		pieces, countErr := model.Tokenize(ctx, fragment.Text)
		if countErr != nil {
			return StatsReport{}, fmt.Errorf("count %s: %w", fragment.Label, countErr)
		}
		report.History = append(report.History, HistoryCost{Role: fragment.Role, Label: fragment.Label, Tokens: len(pieces)})
	}
	slices.SortStableFunc(report.History, func(left, right HistoryCost) int {
		return right.Tokens - left.Tokens
	})
	if len(report.History) > 10 {
		report.History = report.History[:10]
	}

	path = strings.TrimSpace(path)
	if path != "" {
		reader, ok := a.tools.(workspaceFileReader)
		if !ok {
			return StatsReport{}, fmt.Errorf("read %q: workspace file lookup is unavailable", path)
		}
		data, readErr := reader.ReadWorkspaceFile(path)
		if readErr != nil {
			return StatsReport{}, fmt.Errorf("read %q: %w", path, readErr)
		}
		pieces, countErr := model.Tokenize(ctx, string(data))
		if countErr != nil {
			return StatsReport{}, fmt.Errorf("count %q: %w", path, countErr)
		}
		report.Path = &TokenCost{Name: path, Tokens: len(pieces)}
	}
	if ctx.Err() != nil {
		return StatsReport{}, ctx.Err()
	}
	return report, nil
}

func convertCosts(costs []core.TokenCost) []TokenCost {
	converted := make([]TokenCost, len(costs))
	for i, cost := range costs {
		converted[i] = TokenCost{Name: cost.Name, Tokens: cost.Tokens}
	}
	return converted
}

func latestHeadSnapshot(events []core.Event) core.HeadSnapshot {
	var snapshot core.HeadSnapshot
	for index, event := range events {
		switch event := event.(type) {
		case *core.SessionStart:
			if index == 0 && event != nil {
				snapshot = event.HeadSnapshot
			}
		case *core.Trace:
			if event != nil && event.Head != nil {
				snapshot = *event.Head
			}
		}
	}
	return snapshot
}

func recordedWindow(events []core.Event) int {
	window := 0
	for index, event := range events {
		if start, ok := event.(*core.SessionStart); index == 0 && ok && start != nil {
			window = start.Wq
		}
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Head != nil && trace.Head.Wq > 0 {
			window = trace.Head.Wq
		}
	}
	return window
}

func recordedSkillIndex(head string) []core.SkillIndexEntry {
	_, section, ok := strings.Cut(head, "# Skills\n")
	if !ok {
		return nil
	}
	lines := strings.Split(section, "\n")
	entries := make([]core.SkillIndexEntry, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		name, description, found := strings.Cut(line, ": ")
		if !found || name == "" {
			continue
		}
		entries = append(entries, core.SkillIndexEntry{Name: name, Description: description})
	}
	return entries
}
