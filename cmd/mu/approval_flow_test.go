package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestStartupSavesExactApproval(t *testing.T) {
	server := serveApprovalCalls(t, map[string]core.ToolCall{
		"original":   {Name: "bash", Arguments: `{"command":"printf '%s' 'two words'"}`},
		"equivalent": {Name: "bash", Arguments: `{"command":"printf %s \"two words\""}`},
		"changed":    {Name: "bash", Arguments: `{"command":"printf %s three"}`},
		"compound":   {Name: "bash", Arguments: `{"command":"printf '%s' 'two words' && pwd"}`},
		"redirect":   {Name: "bash", Arguments: `{"command":"printf '%s' 'two words' > /dev/null"}`},
		"expansion":  {Name: "bash", Arguments: `{"command":"printf %s \"$HOME\""}`},
		"legacy":     {Name: "bash", Arguments: `{"command":"printf %s legacy"}`},
		"write":      {Name: "write", Arguments: `{"path":"sample.txt","content":"new"}`},
	})
	setStartupConfig(t, server.URL)
	dir := filepath.Join(os.Getenv("HOME"), ".mu")
	configPath, allowPath := filepath.Join(dir, "config.toml"), filepath.Join(dir, "allow.toml")
	configBefore, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	const legacy = "bash_allowlist = ['printf %s legacy']\n"
	putFile(t, allowPath, legacy)

	a := startApprovalAgent(t, t.TempDir())
	check := func(a *agent.Agent, action string, canSave *bool, choice agent.Answer, wantError bool) {
		t.Helper()
		prompted, result := runApprovalDecision(t, a, action, func(ask agent.Ask) agent.Answer {
			if canSave != nil && ask.CanAllowAlways != *canSave {
				t.Errorf("%s: allow always available = %v, want %v", action, ask.CanAllowAlways, *canSave)
			}
			return choice
		})
		if prompted != (canSave != nil) || (result.Outcome != core.ToolSucceeded) != wantError {
			t.Errorf("%s: prompted = %v, result = %+v, want prompt = %v and error = %v", action, prompted, result, canSave != nil, wantError)
		}
	}

	canSave, cannotSave := true, false
	check(a, "original", &canSave, agent.Answer{Allow: true}, false)
	checkApprovalFile(t, allowPath, legacy)
	check(a, "original", &canSave, agent.Answer{Allow: true, AllowAlways: true}, false)
	checkApprovalFile(t, configPath, string(configBefore))
	check(a, "equivalent", nil, agent.Answer{}, false)
	check(a, "legacy", nil, agent.Answer{}, false)
	check(a, "changed", &canSave, agent.Answer{}, true)
	for _, action := range []string{"compound", "redirect", "expansion", "write"} {
		check(a, action, &cannotSave, agent.Answer{}, true)
	}

	fresh := startApprovalAgent(t, t.TempDir())
	check(fresh, "original", nil, agent.Answer{}, false)
	if err := os.Remove(allowPath); err != nil {
		t.Fatal(err)
	}
	check(a, "original", &canSave, agent.Answer{}, true)
}

func TestStartupApprovalSaveFailureLeavesCallUnrun(t *testing.T) {
	server := serveApprovalCalls(t, map[string]core.ToolCall{
		"create": {Name: "bash", Arguments: `{"command":"touch approval-marker"}`},
	})
	setStartupConfig(t, server.URL)
	allowPath := filepath.Join(os.Getenv("HOME"), ".mu", "allow.toml")
	workspace := t.TempDir()
	a := startApprovalAgent(t, workspace)

	const invalid = "bash_allowlist = ["
	prompted, result := runApprovalDecision(t, a, "create", func(agent.Ask) agent.Answer {
		putFile(t, allowPath, invalid)
		return agent.Answer{Allow: true, AllowAlways: true}
	})
	if !prompted || result.Outcome != core.ToolFailed || !strings.Contains(strings.ToLower(result.Summary), "allow once") {
		t.Errorf("prompted = %v, result = %+v, want a save error pointing to allow once", prompted, result)
	}
	if _, err := os.Stat(filepath.Join(workspace, "approval-marker")); !os.IsNotExist(err) {
		t.Errorf("command reached the filesystem, marker stat error = %v", err)
	}
	checkApprovalFile(t, allowPath, invalid)
}

func startApprovalAgent(t *testing.T, workspace string) *agent.Agent {
	t.Helper()
	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
