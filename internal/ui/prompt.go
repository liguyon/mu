package ui

import (
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

func (m *model) onInputKey(key tea.KeyPressMsg) tea.Cmd {
	if m.onCompletionKey(key.Keystroke()) {
		return nil
	}
	switch key.Keystroke() {
	case "ctrl+d":
		if len(m.input.text) == 0 {
			return tea.Quit
		}
		return nil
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
	trimmed := strings.TrimSpace(input)
	switch trimmed {
	case "":
		return nil
	case "/quit":
		return tea.Quit
	case "/new":
		return m.startSessionOperation(newSession, "")
	case "/resume":
		return m.startSessionPicker()
	case "/reload":
		return m.startSessionOperation(reloadSession, "")
	}
	if trimmed == "/stats" || strings.HasPrefix(trimmed, "/stats ") || strings.HasPrefix(trimmed, "/stats\t") {
		return m.startStats(strings.TrimSpace(strings.TrimPrefix(trimmed, "/stats")))
	}

	agentInput := agent.Input{Text: input}
	skillInvocation := false
	if name, args, ok := splitSkillInvocation(input); ok {
		if m.footer.info.SkillBody == nil {
			m.transcript.warn(errors.New("skill lookup is unavailable"))
			return nil
		}
		_, body, err := m.footer.info.SkillBody(name)
		if err != nil {
			m.transcript.warn(err)
			return nil
		}
		agentInput = agent.Input{
			Text: strings.ReplaceAll(body, "$ARGUMENTS", args), Invocation: input,
		}
		skillInvocation = true
	}

	if err := m.agent.Submit(agentInput); err != nil {
		m.transcript.warn(err)
		return nil
	}
	m.interaction = &runningTurn{}
	m.transcript.startTurn(input, skillInvocation)
	m.activity = "generating"
	m.completion = completion{}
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

func (m *model) pastePrompt(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	m.input.insert(strings.ReplaceAll(text, "\r", "\n"))
}
