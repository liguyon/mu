package ui

import (
	"context"
	"io"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
)

// Startup supplies the model preparation phases to the terminal.
type Startup struct {
	Catalog   func(context.Context) ([]ModelEntry, error)
	WaitReady func(context.Context, string) error
	Check     func(context.Context, string) (PreparedStartup, error)
	Models    []ModelEntry
}

// PreparedStartup carries diagnostics and an asynchronous session activation.
type PreparedStartup struct {
	Activate    func(context.Context) (StartupActivation, error)
	Diagnostics string
}

// StartupActivation holds a session until the UI accepts ownership.
type StartupActivation struct {
	Accepted func()
	Agent    interface {
		Agent
		io.Closer
	}
	Skills SkillSource
	Info   FooterInfo
}

const (
	loadingModel      = "Loading model"
	checkingModel     = "Checking model"
	activatingSession = "Activating session"
	retryModel        = "Ctrl+R to retry"
)

type startupState struct {
	waitReady func(context.Context, string) error
	check     func(context.Context, string) (PreparedStartup, error)
	attempt   *startupAttempt
	id        string
	phase     string
}

type startupAttempt struct {
	ctx     context.Context //nolint:containedctx // One context covers all phases of an attempt.
	cancel  context.CancelFunc
	pending *StartupActivation
	mu      sync.Mutex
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

type activationResult struct {
	owner *startupAttempt
	err   error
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
	m.startup.phase = activatingSession
	owner, activate := result.owner, result.prepared.Activate
	return func() tea.Msg {
		return owner.activate(&m.startupWork, activate)
	}
}

func (a *startupAttempt) activate(work *sync.WaitGroup, activate func(context.Context) (StartupActivation, error)) tea.Msg {
	a.mu.Lock()
	if a.ctx.Err() != nil {
		a.mu.Unlock()
		return nil
	}
	// Register before unlocking so shutdown can cancel the attempt before waiting.
	work.Add(1)
	a.mu.Unlock()
	defer work.Done()

	activated, err := activate(a.ctx)
	a.mu.Lock()
	if a.ctx.Err() == nil && err == nil {
		a.pending = &activated
		a.mu.Unlock()
		return activationResult{owner: a}
	}
	a.mu.Unlock()
	closeActivation(activated)
	return activationResult{owner: a, err: err}
}

func closeActivation(activated StartupActivation) {
	if activated.Agent != nil {
		_ = activated.Agent.Close()
	}
}

func (m *model) finishActivation(result activationResult) tea.Cmd {
	if !m.matchesStartup(result.owner) {
		return nil
	}
	if result.err != nil {
		m.failStartup(result.err)
		return nil
	}
	owner := result.owner
	owner.mu.Lock()
	if owner.ctx.Err() != nil {
		owner.mu.Unlock()
		return nil
	}
	activated := owner.pending
	owner.pending = nil
	owner.mu.Unlock()
	m.stopStartup("")
	m.startup = nil
	m.attachAgent(activated.Agent, activated.Info, activated.Skills)
	if activated.Accepted != nil {
		activated.Accepted()
	}
	return tea.Batch(m.readEvent, m.refreshCompletion())
}

func (m *model) matchesStartup(owner *startupAttempt) bool {
	return m.startup != nil && owner != nil && m.startup.attempt == owner && owner.ctx.Err() == nil
}

func (m *model) stopStartup(phase string) {
	s := m.startup
	if s.attempt != nil {
		owner := s.attempt
		owner.mu.Lock()
		owner.cancel()
		activated := owner.pending
		owner.pending = nil
		owner.mu.Unlock()
		if activated != nil {
			m.startupWork.Go(func() { closeActivation(*activated) })
		}
		s.attempt = nil
	}
	s.phase = phase
}

func (m *model) failStartup(err error) {
	m.stopStartup("Model preparation failed · " + retryModel)
	m.transcript.warn(err)
}
