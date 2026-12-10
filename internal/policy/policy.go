// Package policy decides whether tool calls need approval.
package policy

import (
	"encoding/json/v2"
	"os"
	"path/filepath"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
)

// Policy checks tool calls against user approval settings.
type Policy struct {
	userDir   string
	workspace string
}

// New constructs a policy for the current working directory.
func New() *Policy {
	workspace, err := os.Getwd()
	if err != nil {
		return &Policy{}
	}
	return ForWorkspace(workspace)
}

// ForWorkspace constructs a policy for the running session.
func ForWorkspace(workspace string) *Policy {
	dir, err := config.UserDir()
	if err != nil {
		return &Policy{}
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return &Policy{}
	}
	root, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return &Policy{}
	}
	return &Policy{userDir: dir, workspace: root}
}

// Check reports whether call needs approval.
func (p *Policy) Check(call core.ToolCall) agent.Verdict {
	if (agent.PromptPolicy{}).Check(call) == agent.Allow {
		return agent.Allow
	}
	if call.Name != "edit" && call.Name != "write" && call.Name != "bash" {
		return agent.Prompt
	}
	if !p.trustsSettings() {
		return agent.Prompt
	}
	settings, additions, err := config.LoadApproval(p.userDir)
	if err != nil {
		return agent.Prompt
	}
	rules, ok := loadRules(settings.BashAllowlist, additions)
	if !ok {
		return agent.Prompt
	}
	if call.Name != "bash" {
		if settings.EditWriteApproval == config.ApprovalAuto {
			return agent.Allow
		}
		return agent.Prompt
	}
	var args struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(call.Arguments), &args) == nil && rules.allow(args.Command, p.workspace) {
		return agent.Allow
	}
	return agent.Prompt
}

func (p *Policy) trustsSettings() bool {
	if p.userDir == "" || p.workspace == "" || withinWorkspace(p.workspace, p.userDir) {
		return false
	}
	for _, file := range []string{"config.toml", "allow.toml"} {
		path, err := filepath.EvalSymlinks(filepath.Join(p.userDir, file))
		if err == nil && withinWorkspace(p.workspace, path) {
			return false
		}
	}
	return true
}
