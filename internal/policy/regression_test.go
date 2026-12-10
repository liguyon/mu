package policy_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

func TestBashApprovalOptionBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := policy.ForWorkspace(t.TempDir())
	for _, tc := range []struct {
		command string
		want    agent.Verdict
	}{
		{`rg -ni -e 'two words' -- *.txt`, agent.Allow},
		{`head -qn2 'two words'`, agent.Allow},
		{`tail --lines=-2 file`, agent.Allow},
		{`cat -- file\[1\]`, agent.Allow},
		{`cat -- >(pwd)`, agent.Prompt},
		{`cat *.txt`, agent.Prompt},
		{`rg --regexp --pre=cat needle`, agent.Prompt},
		{`rg -nz needle`, agent.Prompt},
		{`rg --hostname-bin=helper needle`, agent.Prompt},
		{`fd -Hl needle`, agent.Prompt},
		{`fd --list-details needle`, agent.Prompt},
		{`'git status'`, agent.Prompt},
		{`git show --ext-diff HEAD`, agent.Prompt},
		{`pwd >& unexpected.txt`, agent.Prompt},
	} {
		t.Run(tc.command, func(t *testing.T) {
			checkBash(t, p, tc.command, tc.want)
		})
	}
}

func TestApprovalSettingsReplacementAndWorkspaceSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	workspace := t.TempDir()
	p := policy.ForWorkspace(workspace)
	dir := filepath.Join(home, ".config", "mu")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "allow.toml")
	const settings = "bash_allowlist = ['printf %s \"two words\"']\n"
	const command = `printf %s two\ words`
	checkBash(t, p, command, agent.Prompt)
	write(path, settings)
	checkBash(t, p, command, agent.Allow)

	replacement := filepath.Join(dir, "replacement")
	write(replacement, "bash_allowlist = ['printf $DYNAMIC']\n")
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	checkBash(t, p, "pwd", agent.Prompt)

	workspaceSettings := filepath.Join(workspace, "allow.toml")
	write(workspaceSettings, settings)
	if err := os.Symlink(workspaceSettings, replacement); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	checkBash(t, p, command, agent.Prompt)
}

func TestExactApprovalRejectsTildeInAssignmentArgument(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := policy.ForWorkspace(t.TempDir())
	literal := core.ToolCall{Name: "bash", Arguments: `{"command":"printf %s 'target=path:~'"}`}
	expansion := core.ToolCall{Name: "bash", Arguments: `{"command":"printf %s target=path:~"}`}
	if err := p.AllowAlways(literal); err != nil {
		t.Fatal(err)
	}
	if p.CanAllowAlways(expansion) || p.Check(expansion) != agent.Prompt {
		t.Fatal("the unquoted tilde expands and must require one-time approval")
	}
}

func checkBash(t *testing.T, p *policy.Policy, command string, want agent.Verdict) {
	t.Helper()
	args, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Check(core.ToolCall{Name: "bash", Arguments: string(args)}); got != want {
		t.Errorf("Check(%q) = %v, want %v", command, got, want)
	}
}
