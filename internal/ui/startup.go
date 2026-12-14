package ui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Startup supplies the model preparation phases to the terminal.
type Startup struct {
	Catalog   func(context.Context) ([]ModelEntry, error)
	WaitReady func(context.Context, string) error
	Check     func(context.Context, string) (PreparedStartup, error)
	Models    []ModelEntry
}

// PreparedStartup carries diagnostics and a session activation that runs in Update.
type PreparedStartup struct {
	Activate    func(context.Context) (Agent, FooterInfo, SkillSource, error)
	Diagnostics string
}

const (
	loadingModel  = "Loading model"
	checkingModel = "Checking model"
	retryModel    = "Ctrl+R to retry"
)

type startupState struct {
	waitReady func(context.Context, string) error
	check     func(context.Context, string) (PreparedStartup, error)
	attempt   *startupAttempt
	id        string
	phase     string
}

type startupAttempt struct {
	ctx    context.Context //nolint:containedctx // One attempt shares cancellation across both commands.
	cancel context.CancelFunc
}

type beginStartup struct{}

type readinessResult struct {
	owner *startupAttempt
	err   error
}

type startupResult struct {
	owner    *startupAttempt
	err      error
	prepared PreparedStartup
}

func newStartupModel(ctx context.Context, workspace, id string, startup Startup) *model {
	m := newModel(ctx, nil, FooterInfo{Workspace: workspace, Model: oneLineModelText(id)}, nil)
	m.catalog = startup.Catalog
	m.startup = &startupState{waitReady: startup.WaitReady, check: startup.Check, id: id}
	if id == "" {
		m.openModelPicker(startup.Models)
	} else {
		m.startup.phase = loadingModel
	}
	return m
}

// RunStartup starts the terminal before preparing the selected model.
func RunStartup(ctx context.Context, workspace, id string, startup Startup) error {
	ctx, cancel := context.WithCancel(ctx)
	return runModel(newStartupModel(ctx, workspace, id, startup), cancel)
}

func (m *model) beginStartup() tea.Cmd {
	s := m.startup
	if s == nil || s.attempt != nil || s.id == "" || !m.isEditing() {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	owner := &startupAttempt{ctx: ctx, cancel: cancel}
	s.attempt, s.phase = owner, loadingModel
	m.modelStatus = ""
	id, wait := s.id, s.waitReady
	return func() tea.Msg {
		return readinessResult{owner: owner, err: wait(ctx, id)}
	}
}

func (m *model) finishReadiness(result readinessResult) tea.Cmd {
	if !m.matchesStartup(result.owner) {
		return nil
	}
	if result.err != nil {
		m.failStartup(result.err)
		return nil
	}
	s := m.startup
	s.phase = checkingModel
	id, check := s.id, s.check
	return func() tea.Msg {
		prepared, err := check(result.owner.ctx, id)
		return startupResult{owner: result.owner, prepared: prepared, err: err}
	}
}

func (m *model) finishStartup(result startupResult) tea.Cmd {
	if !m.matchesStartup(result.owner) {
		return nil
	}
	for line := range strings.SplitSeq(strings.TrimSpace(result.prepared.Diagnostics), "\n") {
		if line != "" {
			m.transcript.addTrace("warn", line)
		}
	}
	if result.err != nil {
		m.failStartup(result.err)
		return nil
	}
	a, info, skills, err := result.prepared.Activate(result.owner.ctx)
	if err != nil {
		m.failStartup(err)
		return nil
	}
	m.stopStartup("")
	m.startup = nil
	m.attachAgent(a, info, skills)
	return tea.Batch(m.readEvent, m.refreshCompletion())
}

func (m *model) matchesStartup(owner *startupAttempt) bool {
	return m.startup != nil && owner != nil && m.startup.attempt == owner && owner.ctx.Err() == nil
}

func (m *model) stopStartup(phase string) {
	s := m.startup
	if s.attempt != nil {
		s.attempt.cancel()
		s.attempt = nil
	}
	s.phase = phase
}

func (m *model) failStartup(err error) {
	m.stopStartup("Model preparation failed · " + retryModel)
	m.transcript.warn(err)
}
