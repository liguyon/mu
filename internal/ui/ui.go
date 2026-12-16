// Package ui hosts the Bubble Tea terminal interface.
package ui

import (
	"context"
	"errors"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

// Agent is the turn facade used by the terminal interface.
type Agent interface {
	Events() <-chan agent.Event
	Submit(agent.Input) error
	Interrupt()
}

//nolint:govet // UI state stays grouped by the transitions that own it.
type model struct {
	agent          Agent
	lookupBranch   func() string
	events         <-chan agent.Event
	eventRead      sync.Mutex
	ctx            context.Context //nolint:containedctx // Bubble Tea commands share the program lifetime.
	interaction    interaction
	activity       string
	activityClock  *activityClock
	startup        *startupState
	startupWork    sync.WaitGroup
	catalog        func(context.Context) ([]ModelEntry, error)
	modelStatus    string
	quitting       bool
	skills         SkillSource
	input          editor
	completion     completion
	history        promptHistory
	transcript     transcript
	inspection     inspection
	footer         footer
	branchRevision int
	width, height  int
	theme          theme
}

// FooterInfo holds workspace, model and budget metadata supplied at startup.
type FooterInfo struct {
	Workspace string
	Model     string
	ModelID   string
	Quant     string
	ToolNames []string
	Wq        int
	PromptCap int
}

// New constructs the terminal model for one agent.
func New(a Agent, info FooterInfo, skills SkillSource) tea.Model {
	return newModel(context.Background(), a, info, skills)
}

func newModel(ctx context.Context, a Agent, info FooterInfo, skills SkillSource) *model {
	const initialWidth = 80
	m := &model{
		ctx: ctx, interaction: editing{}, activity: "idle", width: initialWidth, height: 24,
		theme:      newTheme(false),
		transcript: transcript{follow: true, width: initialWidth},
		history:    newPromptHistory(info.Workspace),
		footer:     footer{info: info},
		lookupBranch: func() string {
			return workspaceBranch(ctx, info.Workspace)
		},
	}
	if a != nil {
		m.attachAgent(a, info, skills)
	}
	return m
}

func (m *model) attachAgent(a Agent, info FooterInfo, skills SkillSource) {
	m.agent, m.events, m.skills = a, a.Events(), skills
	m.footer.info = info
	m.transcript.workspace = info.Workspace
	m.footer.metrics = agent.Metrics{PromptCap: info.PromptCap}
	m.transcript.reportTools(info.ToolNames)
}

func (m *model) readEvent() tea.Msg {
	m.eventRead.Lock()
	defer m.eventRead.Unlock()
	if m.ctx.Err() != nil {
		return nil
	}
	select {
	case event, ok := <-m.events:
		if !ok {
			return eventStreamClosed{}
		}
		return event
	case <-m.ctx.Done():
		return nil
	}
}

type eventStreamClosed struct{}

func (m *model) Init() tea.Cmd {
	start := m.readEvent
	if m.startup != nil {
		// Bubble Tea submits the initial view before it starts processing commands.
		start = func() tea.Msg { return beginStartup{} }
	}
	return tea.Batch(start, m.refreshBranch(), tea.RequestBackgroundColor, m.history.load())
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if tick, ok := msg.(activityTick); ok {
		if m.activityClock != nil && tick.clock == m.activityClock {
			return m, m.nextActivityTick()
		}
		return m, nil
	}
	cmd := m.update(msg)
	m.keepSelectionVisible()
	if m.activityLabel() == "idle" {
		m.activityClock = nil
	} else if m.activityClock == nil {
		m.activityClock = &activityClock{start: time.Now()}
		cmd = tea.Batch(cmd, m.nextActivityTick())
	}
	return m, cmd
}

//nolint:cyclop // Bubble Tea message variants each have a separate transition.
func (m *model) update(msg tea.Msg) tea.Cmd {
	if m.quitting {
		return nil
	}
	switch msg := msg.(type) {
	case beginStartup:
		if m.startup != nil && m.startup.phase == loadingModel {
			return m.beginStartup()
		}
	case readinessResult:
		return m.finishReadiness(msg)
	case startupResult:
		return m.finishStartup(msg)
	case activationResult:
		return m.finishActivation(msg)
	case modelCatalogResult:
		return m.finishModelCatalog(msg)
	case modelSwitchResult:
		m.finishModelSwitch(msg)
	case eventStreamClosed:
		return m.quit()
	case agent.Event:
		m.onEvent(msg)
		if _, ok := msg.(agent.Done); ok {
			return tea.Batch(m.readEvent, m.refreshBranch())
		}
		return m.readEvent
	case completionResult:
		m.finishCompletion(msg)
	case skillBodyResult:
		return m.finishSkillInvocation(msg)
	case turnAdmissionResult:
		return m.finishTurnAdmission(msg)
	case historyLoadResult:
		m.history.finishLoad(msg.entries)
		m.transcript.warn(msg.err)
		return m.history.startSave()
	case historySaveResult:
		m.transcript.warn(msg.err)
		return m.history.finishSave(msg.err)
	case branchResult:
		if msg.revision == m.branchRevision {
			m.footer.branch = msg.name
		}
	case tea.WindowSizeMsg:
		width, height := max(1, msg.Width), max(1, msg.Height)
		if a := m.activeApproval(); a != nil && (m.width != width || m.height != height) {
			a.previewTop = 0
			a.inspecting, a.inspected = false, false
		}
		m.width, m.height = width, height
		m.transcript.resize(width)
	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.Color != nil && !msg.IsDark())
	case tea.KeyPressMsg:
		return m.onKey(msg)
	case tea.PasteMsg:
		return m.routeInput(msg)
	case sessionPickerResult:
		m.finishSessionPicker(msg)
	case forkPickerResult:
		m.finishForkPicker(msg)
	case sessionCommandResult:
		m.finishSession(msg)
	case statsCommandResult:
		m.finishStats(msg)
	case foldCommandResult:
		m.finishFold(msg)
	}
	return nil
}

func (m *model) onEvent(event agent.Event) {
	m.transcript.project(event)
	switch event := event.(type) {
	case agent.Metrics:
		m.footer.metrics = event
	case agent.State:
		m.activity = event.Activity
	case agent.Ask:
		select {
		case <-event.Done:
			return
		default:
		}
		switch event.Kind {
		case agent.Confirm:
			m.offerConfirmation(event)
		case agent.Approval:
			m.offerApproval(event)
		}
	case agent.Done:
		if turn, ok := m.interaction.(*runningTurn); ok {
			m.clearApproval(turn)
			m.interaction = editing{}
			m.activity = "idle"
		}
		m.transcript.finishTurn()
	}
}

func (m *model) onKey(key tea.KeyPressMsg) tea.Cmd {
	if picker, ok := m.interaction.(*modelPicker); ok {
		return m.onModelPickerKey(picker, key)
	}
	if lookup, ok := m.interaction.(*modelCatalogLookup); ok && key.Keystroke() == "esc" {
		m.dismissModelCatalog(lookup)
		return m.refreshCompletion()
	}
	if m.onInspectionKey(key.Keystroke()) {
		return nil
	}
	switch key.Keystroke() {
	case "pgup":
		m.scroll(-1)
	case "pgdown":
		m.scroll(1)
	case "ctrl+c":
		if m.startup != nil && (m.startup.attempt != nil || m.startup.phase == loadingModel) {
			m.stopStartup("Model preparation canceled · " + retryModel)
		} else {
			m.interruptInteraction()
		}
	case "ctrl+r":
		if m.startup != nil {
			return m.beginStartup()
		} else if m.activeApproval() == nil {
			m.transcript.toggleReasoning()
		}
	default:
		return m.routeInput(key)
	}
	return nil
}

// Run starts the terminal interface using the process terminal.
func Run(a Agent, info FooterInfo, skills SkillSource) error {
	return run(a, info, skills)
}

func run(a Agent, info FooterInfo, skills SkillSource, options ...tea.ProgramOption) error {
	ctx, cancel := context.WithCancel(context.Background())
	return runModel(newModel(ctx, a, info, skills), cancel, options...)
}

func runModel(m *model, cancel context.CancelFunc, options ...tea.ProgramOption) error {
	_, err := tea.NewProgram(m, append(options, tea.WithContext(m.ctx))...).Run()
	cancel()
	if m.startup != nil {
		m.stopStartup("")
	}
	m.startupWork.Wait()
	if m.agent == nil {
		return errors.Join(err, m.history.flush())
	}
	// Close may drain agent events. First release the UI's outstanding read.
	m.eventRead.Lock()
	defer m.eventRead.Unlock()
	m.agent.Interrupt()
	var closeErr error
	if closer, ok := m.agent.(interface{ Close() error }); ok {
		closeErr = closer.Close()
	}
	return errors.Join(err, closeErr, m.history.flush())
}
