// Package ui hosts the Bubble Tea terminal interface.
package ui

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

// Agent is the turn facade used by the terminal interface.
type Agent interface {
	Events() <-chan agent.Event
	Submit(agent.Input) error
	Interrupt()
}

type sessionAgent interface {
	New() error
	Sessions() ([]agent.SessionInfo, error)
	Resume(string) error
	Reload() error
	CurrentSession() agent.SessionView
	Close() error
}

type sessionPickerResult struct {
	err      error
	sessions []agent.SessionInfo
}

//nolint:govet // Keep the command result fields named for their lifecycle roles.
type sessionCommandResult struct {
	view      agent.SessionView
	operation string
	err       error
	changed   bool
}

type confirmation struct {
	reply   chan agent.Answer
	message string
}

//nolint:govet // UI state stays grouped by the transitions that own it.
type model struct {
	agent           Agent
	lookupBranch    func() string
	readEvent       tea.Cmd
	approval        *approval
	confirmation    *confirmation
	sessions        []agent.SessionInfo
	sessionIndex    int
	operation       string
	activity        string
	input           editor
	transcript      transcript
	footer          footer
	branchRevision  int
	width, height   int
	busy, canceled  bool
	picker          bool
	quitAfterDone   bool
	quitAfterOp     bool
	lightBackground bool
}

// FooterInfo holds workspace, model and budget metadata supplied at startup.
type FooterInfo struct {
	SkillBody   func(string) (string, string, error)
	Workspace   string
	Model       string
	Quant       string
	Wq          int
	PromptCap   int
	FoldTrigger int
}

// New constructs the terminal model for one agent.
func New(a Agent, info FooterInfo) tea.Model {
	return newModel(context.Background(), a, info)
}

func newModel(ctx context.Context, a Agent, info FooterInfo) *model {
	events := a.Events()
	return &model{
		agent: a, activity: "idle", width: 80, height: 24,
		transcript: transcript{follow: true, calls: make(map[string]int)},
		footer: footer{
			info: info, ascii: asciiMeter(), startup: info.PromptCap > 0,
			metrics: agent.Metrics{PromptCap: info.PromptCap, FoldTrigger: info.FoldTrigger},
		},
		lookupBranch: func() string {
			return workspaceBranch(ctx, info.Workspace)
		},
		readEvent: func() tea.Msg {
			select {
			case event := <-events:
				return event
			case <-ctx.Done():
				return nil
			}
		},
	}
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.readEvent, m.refreshBranch(), tea.RequestBackgroundColor)
}

//nolint:cyclop // Bubble Tea message variants each have a separate transition.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case agent.Event:
		m.onEvent(msg)
		if _, ok := msg.(agent.Done); ok {
			if m.quitAfterDone {
				m.quitAfterDone = false
				return m, tea.Quit
			}
			return m, tea.Batch(m.readEvent, m.refreshBranch())
		}
		return m, m.readEvent
	case branchResult:
		if msg.revision == m.branchRevision {
			m.footer.branch = msg.name
		}
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
	case tea.BackgroundColorMsg:
		m.lightBackground = msg.Color != nil && !msg.IsDark()
	case tea.KeyPressMsg:
		return m, m.onKey(msg)
	case sessionPickerResult:
		m.operation = ""
		switch {
		case msg.err != nil:
			m.warn(msg.err)
		case len(msg.sessions) == 0:
			m.transcript.add(agent.Trace{Kind: "info", Text: "no sessions found"})
		default:
			m.sessions, m.sessionIndex, m.picker = msg.sessions, 0, true
		}
		if m.quitAfterOp {
			m.quitAfterOp = false
			return m, tea.Quit
		}
	case sessionCommandResult:
		m.operation = ""
		m.confirmation = nil
		if msg.err != nil {
			m.warn(msg.err)
		} else if msg.changed && msg.view.ID != "" {
			m.applySession(msg.operation, msg.view)
		}
		if m.quitAfterOp {
			m.quitAfterOp = false
			return m, tea.Quit
		}
	case tea.PasteMsg:
		m.onPaste(msg.Content)
	}
	return m, nil
}

func (m *model) onEvent(event agent.Event) {
	if m.transcript.add(event) {
		return
	}
	switch event := event.(type) {
	case agent.Metrics:
		m.footer.metrics = event
		m.footer.startup = false
	case agent.State:
		m.activity = event.Activity
	case agent.Ask:
		if event.Kind == agent.Confirm && m.operation != "" {
			m.confirmation = &confirmation{reply: event.Reply, message: event.Message}
		} else if m.busy && !m.canceled && event.Kind == agent.Approval {
			m.approval = &approval{
				callID: event.Call.ID, reply: event.Reply, canAllowAlways: event.CanAllowAlways,
			}
			m.transcript.expandApproval(event.Call)
		}
	case agent.Done:
		m.busy, m.canceled = false, false
		m.activity = "idle"
		m.clearApproval()
		clear(m.transcript.calls)
	}
}

//nolint:gocognit,cyclop // Global keys, picker, confirmation and approval have distinct priority.
func (m *model) onKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "esc":
		if m.busy {
			m.quitAfterDone = true
			if !m.canceled {
				m.canceled = true
				m.clearApproval()
				m.agent.Interrupt()
			}
			return nil
		}
		if m.operation != "" {
			m.quitAfterOp = true
			if m.confirmation != nil {
				m.confirmation.reply <- agent.Answer{}
				m.confirmation = nil
			}
			m.agent.Interrupt()
			return nil
		}
		return tea.Quit
	case "pgup":
		m.scroll(-1)
	case "pgdown":
		m.scroll(1)
	case "ctrl+c":
		if m.picker {
			m.picker = false
			m.sessions = nil
			return nil
		}
		if m.confirmation != nil {
			m.confirmation.reply <- agent.Answer{}
			m.confirmation = nil
			return nil
		}
		if m.busy && !m.canceled {
			m.canceled = true
			m.clearApproval()
			m.agent.Interrupt()
		} else if !m.busy {
			m.input = editor{}
		}
	case "ctrl+r":
		if m.approval == nil && m.transcript.reasoningText != "" {
			m.transcript.reasoningOpen = !m.transcript.reasoningOpen
			m.transcript.refreshReasoning()
		}
	default:
		switch {
		case m.confirmation != nil:
			m.onConfirmKey(key)
		case m.picker:
			return m.onPickerKey(key)
		case m.approval != nil:
			m.onApprovalKey(key)
		case !m.busy && m.operation == "":
			return m.onInputKey(key)
		}
	}
	return nil
}

func (m *model) onInputKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "alt+enter":
		m.input.insert("\n")
		return nil
	case "enter":
		return m.submit()
	default:
		m.input.onKey(key)
		return nil
	}
}

func (m *model) onConfirmKey(key tea.KeyPressMsg) {
	var answer agent.Answer
	switch strings.ToLower(key.Text) {
	case "y":
		answer.Allow = true
	case "n":
		answer.Allow = false
	default:
		return
	}
	m.confirmation.reply <- answer
	m.confirmation = nil
}

func (m *model) onPickerKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "up":
		m.sessionIndex = max(0, m.sessionIndex-1)
	case "down":
		m.sessionIndex = min(len(m.sessions)-1, m.sessionIndex+1)
	case "enter":
		if len(m.sessions) == 0 {
			return nil
		}
		id := m.sessions[m.sessionIndex].ID
		m.picker, m.sessions = false, nil
		return m.startSessionOperation("resume", id)
	}
	return nil
}

func (m *model) startSessionOperation(operation, id string) tea.Cmd {
	sa, ok := m.agent.(sessionAgent)
	if !ok {
		m.warn(errors.New("session commands are unavailable"))
		return nil
	}
	m.operation = operation
	m.input = editor{}
	return func() tea.Msg {
		previous := sa.CurrentSession()
		var err error
		switch operation {
		case "new":
			err = sa.New()
		case "resume":
			err = sa.Resume(id)
		case "reload":
			err = sa.Reload()
		}
		result := sessionCommandResult{operation: operation, err: err}
		if err == nil {
			result.view = sa.CurrentSession()
			result.changed = previous.ID != result.view.ID || previous.Model != result.view.Model || previous.Quant != result.view.Quant || previous.Wq != result.view.Wq || previous.PromptCap != result.view.PromptCap || previous.FoldTrigger != result.view.FoldTrigger || len(previous.Events) != len(result.view.Events)
		}
		return result
	}
}

func (m *model) startSessionPicker() tea.Cmd {
	sa, ok := m.agent.(sessionAgent)
	if !ok {
		m.warn(errors.New("session commands are unavailable"))
		return nil
	}
	m.operation = "sessions"
	m.input = editor{}
	return func() tea.Msg {
		sessions, err := sa.Sessions()
		return sessionPickerResult{sessions: sessions, err: err}
	}
}

func (m *model) warn(err error) {
	if err != nil {
		m.transcript.add(agent.Trace{Kind: "warn", Text: err.Error()})
		m.transcript.follow = true
	}
}

func (m *model) applySession(operation string, view agent.SessionView) {
	if operation == "reload" {
		for _, event := range slices.Backward(view.Events) {
			if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Kind == "reload" {
				m.transcript.add(agent.Trace{Kind: trace.Kind, Text: trace.Text})
				break
			}
		}
	} else {
		m.transcript = transcript{follow: true, calls: make(map[string]int)}
		m.transcript.replay(view.Events)
	}
	m.transcript.follow = true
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

func (m *model) submit() tea.Cmd {
	input := string(m.input.text)
	switch strings.TrimSpace(input) {
	case "":
		return nil
	case "/quit":
		return tea.Quit
	case "/new":
		return m.startSessionOperation("new", "")
	case "/resume":
		return m.startSessionPicker()
	case "/reload":
		return m.startSessionOperation("reload", "")
	}

	agentInput := agent.Input{Text: input}
	skillInvocation := false
	if name, args, ok := splitSkillInvocation(input); ok {
		if m.footer.info.SkillBody == nil {
			m.warn(errors.New("skill lookup is unavailable"))
			return nil
		}
		_, body, err := m.footer.info.SkillBody(name)
		if err != nil {
			m.warn(err)
			return nil
		}
		agentInput = agent.Input{
			Text: strings.ReplaceAll(body, "$ARGUMENTS", args), Invocation: input,
		}
		skillInvocation = true
	}

	if err := m.agent.Submit(agentInput); err != nil {
		m.transcript.add(agent.Trace{Kind: "warn", Text: err.Error()})
		m.transcript.follow = true
		return nil
	}
	m.busy = true
	m.transcript.closeReasoning()
	m.transcript.reasoningText = ""
	m.transcript.reasoningTokens, m.transcript.reasoningBudget = 0, 0
	m.transcript.blocks = removeKind(m.transcript.blocks, reasoningKind)
	if !skillInvocation {
		m.transcript.addUser(input)
	}
	m.transcript.follow = true
	m.activity = "generating"
	m.input = editor{}
	return nil
}

func splitSkillInvocation(input string) (name, args string, ok bool) {
	if !strings.HasPrefix(input, "/") {
		return "", "", false
	}
	command := input[1:]
	for i, r := range command {
		if unicode.IsSpace(r) {
			return command[:i], command[i+len(string(r)):], true
		}
	}
	return command, "", true
}

func replayCallDescription(call core.ToolCall) string {
	var args struct {
		Path    string `json:"path"`
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(call.Arguments), &args) == nil {
		switch {
		case args.Path != "":
			return call.Name + " " + args.Path
		case args.Command != "":
			return call.Name + " " + args.Command
		}
	}
	return call.Name
}

func removeKind(blocks []block, kind string) []block {
	for i := range blocks {
		if blocks[i].kind == kind {
			return append(blocks[:i], blocks[i+1:]...)
		}
	}
	return blocks
}

func (m *model) onPaste(text string) {
	switch {
	case !m.busy:
		text = strings.ReplaceAll(text, "\r\n", "\n")
		m.input.insert(strings.ReplaceAll(text, "\r", "\n"))
	case m.approval != nil && m.approval.denying:
		m.approval.reason.insert(strings.Join(strings.Fields(text), " "))
	}
}

// Run starts the terminal interface using the process terminal.
func Run(a Agent, info FooterInfo) error {
	ctx, cancel := context.WithCancel(context.Background())
	_, err := tea.NewProgram(newModel(ctx, a, info), tea.WithContext(ctx)).Run()
	cancel()
	a.Interrupt()
	var closeErr error
	if closer, ok := a.(interface{ Close() error }); ok {
		closeErr = closer.Close()
	}
	return errors.Join(err, closeErr)
}
