package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestStartupReloadsApprovalPolicy(t *testing.T) {
	server := serveApprovalCalls(t, map[string]core.ToolCall{
		"pwd":     {Name: "bash", Arguments: `{"command":"pwd"}`},
		"custom":  {Name: "bash", Arguments: `{"command":"printf '%s' 'two words'"}`},
		"other":   {Name: "bash", Arguments: `{"command":"printf '%s' 'different words'"}`},
		"read":    {Name: "read", Arguments: `{"path":"sample.txt"}`},
		"grep":    {Name: "grep", Arguments: `{"pattern":"needle"}`},
		"glob":    {Name: "glob", Arguments: `{"pattern":"*.txt"}`},
		"edit":    {Name: "edit", Arguments: `{"path":"sample.txt","old_string":"needle","new_string":"updated"}`},
		"write":   {Name: "write", Arguments: `{"path":"new.txt","content":"new content"}`},
		"outside": {Name: "write", Arguments: `{"path":"../outside.txt","content":"outside"}`},
	})
	setStartupConfig(t, server.URL)
	userDir := filepath.Join(os.Getenv("HOME"), ".mu")
	configPath := filepath.Join(userDir, "config.toml")
	allowPath := filepath.Join(userDir, "allow.toml")
	const customEntry = `"printf %s 'two words'"`

	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	workspaceConfig := filepath.Join(workspace, ".mu")
	if err := os.MkdirAll(workspaceConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(workspaceConfig, "config.toml"), "edit_write_approval = 'auto'\n")
	putFile(t, filepath.Join(workspaceConfig, "allow.toml"), "bash_allowlist = ["+customEntry+"]\n")
	putFile(t, filepath.Join(workspace, "sample.txt"), "needle\n")

	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	check := func(action string, prompt, failure bool) {
		t.Helper()
		if gotPrompt, gotFailure := runApprovalCall(t, a, action); gotPrompt != prompt || gotFailure != failure {
			t.Errorf("%s: prompted = %v, error result = %v, want %v, %v", action, gotPrompt, gotFailure, prompt, failure)
		}
	}

	check("pwd", false, false)
	check("read", false, false)
	check("grep", false, false)
	check("glob", false, false)
	check("custom", true, true)
	check("edit", true, true)
	check("write", true, true)

	putFile(t, configPath, "edit_write_approval = 'auto'\nbash_allowlist = ["+customEntry+"]\n")
	check("custom", false, false)
	check("other", true, true)
	check("pwd", true, true)
	check("edit", false, false)
	check("write", false, false)
	check("outside", false, true)
	checkApprovalFile(t, filepath.Join(workspace, "sample.txt"), "updated\n")
	checkApprovalFile(t, filepath.Join(workspace, "new.txt"), "new content")
	if _, err := os.Stat(filepath.Join(root, "outside.txt")); !os.IsNotExist(err) {
		t.Errorf("outside write changed the filesystem, stat error = %v", err)
	}

	putFile(t, configPath, "edit_write_approval = 'prompt'\nbash_allowlist = []\n")
	check("custom", true, true)
	putFile(t, allowPath, "bash_allowlist = ["+customEntry+"]\n")
	check("custom", false, false)
	check("other", true, true)
	check("write", true, true)
	putFile(t, allowPath, "bash_allowlist = [")
	check("custom", true, true)
	putFile(t, allowPath, "bash_allowlist = ["+customEntry+"]\n")
	check("custom", false, false)
	if err := os.Remove(allowPath); err != nil {
		t.Fatal(err)
	}
	check("custom", true, true)
	putFile(t, configPath, "edit_write_approval = 'auto'\n")
	check("pwd", false, false)
	putFile(t, configPath, "edit_write_approval = [")
	check("pwd", true, true)
	check("write", true, true)
	check("read", false, false)
	putFile(t, configPath, "edit_write_approval = 'prompt'\n")
	check("pwd", false, false)
}

func TestStartupDefaultPolicyDoesNotRunConfiguredHelpers(t *testing.T) {
	for _, tt := range []struct {
		program, arguments string
	}{
		{"git", `{"command":"git diff"}`},
		{"rg", `{"command":"rg needle sample.txt"}`},
	} {
		t.Run(tt.program, func(t *testing.T) {
			if _, err := exec.LookPath(tt.program); err != nil {
				t.Skipf("%s is unavailable: %v", tt.program, err)
			}
			server := serveApprovalCalls(t, map[string]core.ToolCall{
				"inspect": {Name: "bash", Arguments: tt.arguments},
			})
			setStartupConfig(t, server.URL)
			workspace := t.TempDir()
			marker := configureApprovalHelper(t, workspace, tt.program)

			a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if prompted, failed := runApprovalCall(t, a, "inspect"); !prompted && failed {
				t.Error("automatically approved inspection returned an error")
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("configured helper ran without approval, marker stat error = %v", err)
			}
		})
	}
}

func configureApprovalHelper(t *testing.T, workspace, program string) string {
	t.Helper()
	helper := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n: > \"$0.ran\"\ncat \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	sample := filepath.Join(workspace, "sample.txt")
	if program == "git" {
		putFile(t, sample, "before\n")
		runApprovalGit(t, workspace, "init")
		runApprovalGit(t, workspace, "add", "sample.txt")
		runApprovalGit(t, workspace, "config", "--local", "diff.external", helper)
	} else {
		rgConfig := filepath.Join(t.TempDir(), "ripgrep")
		putFile(t, rgConfig, "--pre="+helper+"\n")
		t.Setenv("RIPGREP_CONFIG_PATH", rgConfig)
	}
	putFile(t, sample, "needle\n")
	return helper + ".ran"
}

func serveApprovalCalls(t *testing.T, calls map[string]core.ToolCall) *httptest.Server {
	t.Helper()
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"approval-test","default_generation_settings":{"n_ctx":24576}}`)
		case "/tokenize":
			writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
		case "/apply-template":
			writeResponse(t, w, "application/json", `{"prompt":"fixture"}`)
		case "/v1/chat/completions":
			req, ok := readTurnRequest(w, r)
			if !ok {
				return
			}
			if respondToStartupProbe(t, w, req.Messages) {
				return
			}
			if len(req.Messages) < 2 {
				http.Error(w, "missing user input", http.StatusBadRequest)
				return
			}
			last := req.Messages[len(req.Messages)-1]
			event := `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
			if last.Role == core.RoleUser {
				call, ok := calls[last.Content]
				if !ok {
					http.Error(w, "unknown action", http.StatusBadRequest)
					return
				}
				event = fmt.Sprintf(`{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`,
					len(req.Messages), call.Name, call.Arguments)
			}
			writeResponse(t, w, "text/event-stream", "data: "+event+"\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func runApprovalCall(t *testing.T, a *agent.Agent, action string) (prompted, failed bool) {
	t.Helper()
	prompted, result := runApprovalDecision(t, a, action, func(agent.Ask) agent.Answer {
		return agent.Answer{}
	})
	return prompted, result.Outcome != core.ToolSucceeded
}

func runApprovalDecision(t *testing.T, a *agent.Agent, action string, decide func(agent.Ask) agent.Answer) (bool, agent.ToolDone) {
	t.Helper()
	if err := a.Submit(agent.Input{Text: action}); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	var prompted bool
	var result agent.ToolDone
	var results int
	for {
		select {
		case event := <-a.Events():
			switch event := event.(type) {
			case agent.Ask:
				if prompted || event.Kind != agent.Approval {
					t.Errorf("%s: unexpected approval event %+v", action, event)
				}
				prompted = true
				event.Reply <- decide(event)
			case agent.ToolDone:
				result = event
				results++
			case agent.Done:
				if event.Reason != agent.ModelFinished || results != 1 {
					t.Fatalf("%s: turn ended with %q and %d tool results", action, event.Reason, results)
				}
				return prompted, result
			}
		case <-timer.C:
			a.Interrupt()
			t.Fatalf("%s: timed out waiting for the agent", action)
		}
	}
}

func runApprovalGit(t *testing.T, workspace string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = workspace
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func checkApprovalFile(t *testing.T, path, want string) {
	t.Helper()
	if content, err := os.ReadFile(path); err != nil || string(content) != want {
		t.Errorf("read %s = %q, %v, want %q", path, content, err, want)
	}
}
