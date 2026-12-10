package ui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type approval struct {
	reply          chan<- agent.Answer
	callID         string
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
	m.activity = "waiting for tool result"
	// The agent gives each prompt its own buffered reply channel.
	reply <- answer
}

func (m *model) clearApproval() {
	if m.approval != nil {
		m.transcript.collapseApproval(m.approval.callID)
		m.approval = nil
		m.transcript.showPreview = false
		m.transcript.follow = true
	}
}

func approvalPreview(call core.ToolCall) string {
	var args map[string]jsontext.Value
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || len(args) == 0 {
		return call.Arguments
	}

	var lines []string
	switch call.Name {
	case "bash":
		lines = append(lines, takeArgument(args, "command"))
	case "edit":
		lines = append(lines, takeArgument(args, "path"))
		diff := diffLines("-", takeArgument(args, "old_string")) + diffLines("+", takeArgument(args, "new_string"))
		lines = append(lines, strings.TrimSuffix(diff, "\n"))
	case "write":
		lines = append(lines, takeArgument(args, "path"), takeArgument(args, "content"))
	}
	var keys []string
	for key := range args {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		lines = append(lines, key+": "+takeArgument(args, key))
	}
	return strings.Join(lines, "\n")
}

func takeArgument(args map[string]jsontext.Value, key string) string {
	raw := args[key]
	delete(args, key)
	if raw.Kind() == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return string(raw)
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
