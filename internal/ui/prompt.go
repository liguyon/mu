package ui

import (
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/skill"
)

// SkillSource supplies the active registry to the prompt.
type SkillSource interface {
	SkillEntries() ([]skill.Entry, error)
	SkillBody(string) (string, string, error)
}

type skillInvocation struct {
	input, name, args string
}

func (*skillInvocation) interactionState() {}

type skillBodyResult struct {
	err   error
	owner *skillInvocation
	text  string
}

func (m *model) onInputKey(key tea.KeyPressMsg) tea.Cmd {
	stroke := key.Keystroke()
	if m.useCompletion(stroke) {
		return nil
	}
	switch stroke {
	case "ctrl+d":
		if len(m.input.text) == 0 {
			return m.quit()
		}
		return nil
	case "alt+enter":
		m.input.insert("\n")
		return nil
	case "enter":
		return m.submit()
	case "ctrl+left":
		m.input.moveWordLeft()
	case "ctrl+right":
		m.input.moveWordRight()
	case "ctrl+w":
		m.input.deleteWord()
	case "ctrl+p":
		m.recallPrompt(1)
	case "ctrl+n":
		m.recallPrompt(-1)
	default:
		m.input.onKey(key)
	}
	return nil
}

func (m *model) submit() tea.Cmd {
	input := string(m.input.text)
	trimmed := strings.TrimSpace(input)
	if trimmed == "/quit" {
		return m.quit()
	}
	if _, checking := m.interaction.(*turnAdmission); checking {
		return nil
	}
	if _, switching := m.interaction.(*modelSwitch); switching {
		m.modelStatus = "Model preparation is underway"
		return nil
	}
	name, args, _ := splitSkillInvocation(strings.TrimLeftFunc(input, unicode.IsSpace))
	if name == "model" {
		m.clearPrompt()
		return m.startModelCatalog(strings.TrimLeftFunc(args, unicode.IsSpace))
	}
	if _, loading := m.interaction.(*modelCatalogLookup); loading {
		return nil
	}
	m.modelStatus = ""
	if s := m.startup; s != nil {
		if s.attempt != nil || s.phase == loadingModel {
			m.transcript.addTrace("info", "Model preparation is underway")
		}
		return nil
	}
	return m.submitReady(input, trimmed)
}

func (m *model) submitReady(input, trimmed string) tea.Cmd {
	switch trimmed {
	case "":
		return nil
	case "/resume":
		return m.startSessionPicker()
	case "/reload":
		return m.startSessionOperation(reloadSession, "", nil)
	}
	if trimmed == "/stats" || strings.HasPrefix(trimmed, "/stats ") || strings.HasPrefix(trimmed, "/stats\t") {
		return m.startStats(strings.TrimSpace(strings.TrimPrefix(trimmed, "/stats")))
	}

	name, args, _ := splitSkillInvocation(trimmed)
	switch name {
	case "new":
		return m.startNewSession(args)
	case "fold":
		return m.startFold(args)
	case "fork":
		if args != "" {
			m.transcript.warn(errors.New("usage: /fork"))
			return nil
		}
		return m.startForkPicker()
	}
	if name, args, ok := splitSkillInvocation(input); ok {
		return m.loadSkill(&skillInvocation{input: input, name: name, args: args})
	}
	return m.submitTurn(agent.Input{Text: input})
}

func (m *model) quit() tea.Cmd {
	m.quitting = true
	switch op := m.interaction.(type) {
	case *modelCatalogLookup:
		op.cancel()
	case *modelSwitch:
		op.cancel()
	case *turnAdmission:
		op.cancel()
	}
	if m.startup != nil {
		m.stopStartup("")
	}
	return tea.Quit
}

func (m *model) loadSkill(invocation *skillInvocation) tea.Cmd {
	source := m.skills
	if source == nil {
		m.transcript.warn(errors.New("skill lookup is unavailable"))
		return nil
	}
	m.interaction = invocation
	m.completion = completion{}
	ctx := m.ctx
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		_, body, err := source.SkillBody(invocation.name)
		return skillBodyResult{
			owner: invocation, text: strings.ReplaceAll(body, "$ARGUMENTS", invocation.args), err: err,
		}
	}
}

func (m *model) finishSkillInvocation(result skillBodyResult) tea.Cmd {
	if result.owner == nil || m.interaction != result.owner {
		return nil
	}
	m.interaction = editing{}
	if result.err != nil {
		m.transcript.warn(result.err)
		return nil
	}
	return m.submitTurn(agent.Input{Text: result.text, Invocation: result.owner.input})
}

func (m *model) startTurn(agentInput agent.Input, start func(agent.Input) error) tea.Cmd {
	if err := start(agentInput); err != nil {
		m.transcript.warn(err)
		return nil
	}
	m.interaction = &runningTurn{}
	display := agentInput.Text
	if agentInput.Invocation != "" {
		display = agentInput.Invocation
	}
	m.transcript.startTurn(display, agentInput.Invocation != "")
	m.activity = "generating"
	m.clearPrompt()
	return m.history.accept(display)
}

func (m *model) clearPrompt() {
	m.input = editor{}
	m.completion = completion{}
	m.history.position = 0
}

func (m *model) recallPrompt(direction int) {
	if text, ok := m.history.recall(direction); ok {
		runes := []rune(text)
		m.input = editor{text: runes, cursor: len(runes)}
		m.completion = completion{}
	}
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

func (m *model) pastePrompt(text string) {
	m.input.insert(text)
}
