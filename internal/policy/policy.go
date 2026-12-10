// Package policy decides whether tool calls need approval.
package policy

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"mvdan.cc/sh/v3/syntax"
)

// Policy checks tool calls against user approval settings.
type Policy struct {
	userDir   string
	workspace string
}

// CanAllowAlways reports whether the call can be saved as a whole Bash call.
func (p *Policy) CanAllowAlways(call core.ToolCall) bool {
	_, err := p.approvalArgs(call)
	return err == nil
}

// AllowAlways records permission for an exact Bash call.
func (p *Policy) AllowAlways(call core.ToolCall) error {
	argv, err := p.approvalArgs(call)
	if err != nil {
		return err
	}
	return config.SaveBashApproval(p.userDir, argv)
}

func (p *Policy) approvalArgs(call core.ToolCall) ([]string, error) {
	if call.Name != "bash" {
		return nil, errors.New("only Bash calls qualify")
	}
	if !p.trustsSettings() {
		return nil, errors.New("user approval settings path is untrusted")
	}
	if !shellEnvironmentSafe(p.workspace) {
		return nil, errors.New("untrusted Bash environment")
	}
	file, err := parseCall(call)
	if err != nil {
		return nil, err
	}
	argv, ok := simpleArgs(file)
	if !ok {
		return nil, errors.New("approval requires a single foreground Bash command with literal arguments")
	}
	return argv, nil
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
	r, ok := loadRules(settings.BashAllowlist, additions.BashAllowlist)
	if !ok {
		return agent.Prompt
	}
	if call.Name != "bash" {
		if settings.EditWriteApproval == config.ApprovalAuto {
			return agent.Allow
		}
		return agent.Prompt
	}
	return p.checkBash(call, r, additions.BashExactApprovals)
}

func (p *Policy) checkBash(call core.ToolCall, r rules, approvals [][]string) agent.Verdict {
	if !shellEnvironmentSafe(p.workspace) {
		return agent.Prompt
	}
	file, err := parseCall(call)
	if err != nil {
		return agent.Prompt
	}
	if len(approvals) > 0 {
		if argv, ok := simpleArgs(file); ok && slices.ContainsFunc(approvals, func(saved []string) bool {
			return slices.Equal(argv, saved)
		}) {
			return agent.Allow
		}
	}
	if r.allow(file, p.workspace) {
		return agent.Allow
	}
	return agent.Prompt
}

func parseCall(call core.ToolCall) (*syntax.File, error) {
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return nil, err
	}
	return parse(args.Command)
}

func (p *Policy) trustsSettings() bool {
	if p.userDir == "" || p.workspace == "" || withinWorkspace(p.workspace, p.userDir) {
		return false
	}
	// The settings directory may not exist yet. Trust its nearest existing
	// ancestor before creating it, even when neither settings file exists.
	for dir := p.userDir; ; dir = filepath.Dir(dir) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			if withinWorkspace(p.workspace, resolved) {
				return false
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) || dir == filepath.Dir(dir) {
			return false
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	for _, file := range []string{"config.toml", "allow.toml"} {
		path, err := filepath.EvalSymlinks(filepath.Join(p.userDir, file))
		if err == nil && withinWorkspace(p.workspace, path) {
			return false
		}
	}
	return true
}
