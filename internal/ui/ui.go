// Package ui hosts the Bubble Tea terminal interface.
package ui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

// Agent is the turn facade used by the terminal interface.
type Agent interface {
	Events() <-chan agent.Event
	Submit(agent.Input) error
	Interrupt()
}

type model struct {
	agent           Agent
	readEvent       tea.Cmd
	lookupBranch    func() string
	approval        *approval
	activity        string
	input           editor
	transcript      transcript
	footer          footer
	branchRevision  int
	width, height   int
	busy, canceled  bool
	lightBackground bool
}

// FooterInfo holds workspace, model and budget metadata supplied at startup.
type FooterInfo struct {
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

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case agent.Event:
		m.onEvent(msg)
		if _, ok := msg.(agent.Done); ok {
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
		if m.busy && !m.canceled && event.Kind == agent.Approval {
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

func (m *model) onKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "esc":
		return tea.Quit
	case "pgup":
		m.scroll(-1)
	case "pgdown":
		m.scroll(1)
	case "ctrl+c":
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
		if m.approval != nil {
			m.onApprovalKey(key)
		} else if !m.busy {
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

func (m *model) submit() tea.Cmd {
	input := string(m.input.text)
	switch strings.TrimSpace(input) {
	case "":
		return nil
	case "/quit":
		return tea.Quit
	}

	if err := m.agent.Submit(agent.Input{Text: input}); err != nil {
		m.transcript.add(agent.Trace{Kind: "warn", Text: err.Error()})
		m.transcript.follow = true
		return nil
	}
	m.busy = true
	m.transcript.closeReasoning()
	m.transcript.reasoningText = ""
	m.transcript.reasoningTokens, m.transcript.reasoningBudget = 0, 0
	m.transcript.blocks = removeKind(m.transcript.blocks, reasoningKind)
	m.transcript.addUser(input)
	m.transcript.follow = true
	m.activity = "generating"
	m.input = editor{}
	return nil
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
	defer cancel()
	_, err := tea.NewProgram(newModel(ctx, a, info), tea.WithContext(ctx)).Run()
	return err
}
