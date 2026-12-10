package ui

import (
	"encoding/json/v2"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type approval struct {
	reply          chan<- agent.Answer
	preview        string
	reason         editor
	denying        bool
	canAllowAlways bool
}

func (m *model) onApprovalKey(key tea.KeyPressMsg) {
	prompt := m.approval
	if prompt.denying {
		if key.Keystroke() == "enter" {
			m.answer(agent.Answer{Reason: string(prompt.reason.text)})
		} else {
			prompt.reason.onKey(key)
		}
		return
	}
	switch key.Keystroke() {
	case "y":
		m.answer(agent.Answer{Allow: true})
	case "a":
		if prompt.canAllowAlways {
			m.answer(agent.Answer{Allow: true, AllowAlways: true})
		}
	case "n":
		prompt.denying = true
	}
}

func (m *model) answer(answer agent.Answer) {
	reply := m.approval.reply
	m.clearApproval()
	// The agent gives each prompt its own buffered reply channel.
	reply <- answer
}

func (m *model) clearApproval() {
	if m.approval != nil {
		m.approval = nil
		m.transcript.showPreview = false
		m.transcript.follow = true
	}
}

func approvalPreview(call core.ToolCall) string {
	var args struct {
		Path      string `json:"path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
		Content   string `json:"content"`
		Command   string `json:"command"`
	}
	title := "approval · " + call.Name + "\n"
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return title + call.Arguments
	}
	switch call.Name {
	case "bash":
		return title + args.Command
	case "edit":
		return title + args.Path + "\n" + diffLines("-", args.OldString) + diffLines("+", args.NewString)
	case "write":
		return title + args.Path + "\n" + args.Content
	default:
		return title + call.Arguments
	}
}

func diffLines(prefix, text string) string {
	if text == "" {
		return ""
	}
	var diff strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		diff.WriteString(prefix)
		diff.WriteString(line)
		diff.WriteByte('\n')
	}
	return diff.String()
}
