package ui

import (
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/skill"
)

type commandArguments uint8

const (
	exactCommand commandArguments = iota
	unicodeArguments
	modelArguments
	statsArguments
)

type completionEnter uint8

const (
	insertCommand completionEnter = iota
	runCommandOnEnter
	runDuringStartupOnEnter
)

type commandAvailability uint8

const (
	readyOnly commandAvailability = iota
	beforeStartup
	whileBusy
)

type builtinCommand struct {
	run          func(*model, string) tea.Cmd
	entry        skill.Entry
	args         commandArguments
	enter        completionEnter
	availability commandAvailability
}

var builtinCommands = []builtinCommand{
	{entry: skill.Entry{Name: core.CommandNew, Description: "Start a new session"}, args: unicodeArguments, run: (*model).startNewSession},
	{entry: skill.Entry{Name: core.CommandQuit, Description: "Quit mu"}, availability: whileBusy, enter: runDuringStartupOnEnter, run: func(m *model, _ string) tea.Cmd {
		return m.quit()
	}},
	{entry: skill.Entry{Name: core.CommandReload, Description: "Reload the session head"}, run: func(m *model, _ string) tea.Cmd {
		return m.startSessionOperation(reloadSession, "", nil)
	}},
	{entry: skill.Entry{Name: core.CommandModel, Description: "Choose a model"}, args: modelArguments, availability: beforeStartup, enter: runCommandOnEnter, run: func(m *model, args string) tea.Cmd {
		m.clearPrompt()
		return m.startModelCatalog(args)
	}},
	{entry: skill.Entry{Name: core.CommandResume, Description: "Resume a session"}, run: func(m *model, _ string) tea.Cmd {
		return m.startSessionPicker()
	}},
	{entry: skill.Entry{Name: core.CommandFold, Description: "Fold eligible session history"}, args: unicodeArguments, enter: runCommandOnEnter, run: (*model).startFold},
	{entry: skill.Entry{Name: core.CommandFork, Description: "Fork before a user message"}, args: unicodeArguments, enter: runCommandOnEnter, run: func(m *model, args string) tea.Cmd {
		if args != "" {
			m.transcript.warn(errors.New("usage: /fork"))
			return nil
		}
		return m.startForkPicker()
	}},
	{entry: skill.Entry{Name: core.CommandStats, Description: "Show token usage and session statistics"}, args: statsArguments, run: (*model).startStats},
}

func lookupBuiltin(name string) *builtinCommand {
	for i := range builtinCommands {
		if builtinCommands[i].entry.Name == name {
			return &builtinCommands[i]
		}
	}
	return nil
}

func parseBuiltin(input, trimmed string) (*builtinCommand, string) {
	name, args, _ := splitSkillInvocation(trimmed)
	cmd := lookupBuiltin(name)
	if cmd == nil {
		return nil, ""
	}
	switch cmd.args {
	case exactCommand:
		if trimmed != "/"+name {
			return nil, ""
		}
	case unicodeArguments:
		// The first Unicode whitespace rune separates the command from its arguments.
	case modelArguments:
		_, args, _ = splitSkillInvocation(strings.TrimLeftFunc(input, unicode.IsSpace))
		args = strings.TrimLeftFunc(args, unicode.IsSpace)
	case statsArguments:
		suffix := strings.TrimPrefix(trimmed, "/"+name)
		if suffix != "" && suffix[0] != ' ' && suffix[0] != '\t' {
			return nil, ""
		}
		args = strings.TrimSpace(suffix)
	}
	return cmd, args
}
