package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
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

func TestDelegatedDenialNarrowsSession(t *testing.T) {
	const task = "start approval flow"
	const reason = "  Keep the marker untouched.\nUse the existing file.\n"
	workspace := t.TempDir()
	t.Chdir(workspace)
	server := serveDelegatedDenial(t, task, reason)
	setStartupConfig(t, server.URL)
	putFile(t, filepath.Join(os.Getenv("HOME"), ".mu", "allow.toml"), "bash_allowlist = ['touch disabled-marker']\n")
	putFile(t, filepath.Join(workspace, "AGENTS.md"), "frozen notes\n")
	putStartupSkill(t, filepath.Join(workspace, ".mu", "skills"), "guide", "Frozen guide")

	tui := startApprovalAgent(t, workspace)
	_, _, _, pending := invokeDelegated(t, "--tools", "bash,read", task)
	checkApprovalToken(t, pending.ApprovalID)
	id := pending.SessionID
	log := checkDelegatedLock(t, workspace, id)
	before := lifecycleLog(t, log.Directory())
	view := tui.CurrentSession()
	outcome, err := tui.Resume(t.Context(), id)
	if !errors.Is(err, agent.ErrApprovalPending) || outcome.Committed || !strings.Contains(err.Error(), "--pending") {
		t.Fatalf("TUI pending resume = %+v, %v", outcome, err)
	}
	if tui.CurrentSession().ID != view.ID || lifecycleLog(t, log.Directory()) != before {
		t.Fatal("TUI pending resume changed the active session or pending log")
	}

	putFile(t, filepath.Join(workspace, "AGENTS.md"), "updated notes\n")
	putStartupSkill(t, filepath.Join(workspace, ".mu", "skills"), "guide", "Updated guide")
	status, output, diag, _ := invokeDelegated(t, "--reason", reason, "--tools", "none", "--deny", pending.ApprovalID, "--resume", id)
	if status != 0 {
		t.Fatalf("denial failed: %s%s", output, diag)
	}
	finished := delegatedResult{Outcome: "finished", SessionID: id, Answer: new("Done."), Truncated: new(false)}
	checkDelegatedResult(t, status, output, finished)
	log = checkDelegatedLock(t, workspace, id)
	checkDeniedSession(t, log.Events(), reason)

	status, output, _, _ = invokeDelegated(t, "--resume", id, "--tools", "all", "attempted widening")
	checkDelegatedResult(t, status, output, delegatedFailure(id, "invalid_tool_selection"))
	status, output, _, _ = invokeDelegated(t, "--resume", id, "reuse the narrowed head")
	checkDelegatedResult(t, status, output, finished)
	log = checkDelegatedLock(t, workspace, id)
	if tools := ctxmgr.Compile(log.Events()).Tools; tools == nil || len(tools) != 0 {
		t.Fatalf("ordinary resume changed explicit empty selection to %v", tools)
	}

	ask, result := beginLifecycleConfirmation(t, tui, func() (agent.SessionOutcome, error) { return tui.Resume(t.Context(), id) })
	endLifecycleConfirmation(t, tui, ask, result, true)
	checkToolNames(t, tui.CurrentSession().ToolNames, nil)
	for _, path := range []string{"denied-marker", "skipped-marker", "disabled-marker"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("call created %s or stat failed: %v", path, err)
		}
	}
}

func checkDeniedSession(t *testing.T, events []core.Event, reason string) {
	t.Helper()
	req := ctxmgr.Compile(events)
	if req.Tools == nil || len(req.Tools) != 0 {
		t.Fatalf("narrowed tools = %v, want explicit empty selection", req.Tools)
	}
	var userCount int
	var head *core.HeadSnapshot
	var results []core.ToolResult
	for _, event := range events {
		switch event := event.(type) {
		case *core.Trace:
			if event.Head != nil {
				head = event.Head
			}
		case *core.User:
			userCount++
		case *core.ToolResult:
			results = append(results, *event)
		}
	}
	if userCount != 1 || len(results) != 3 {
		t.Fatalf("denial replay added %d user records or has wrong results: %+v", userCount, results)
	}
	if results[0].Outcome != core.ToolDenied || results[0].DenialReason != reason || results[0].CallID != "blocked" ||
		results[1].Outcome != core.ToolFailed || !strings.Contains(results[1].Text, "Skipped after an approval pause") || results[1].CallID != "suffix" ||
		results[2].Outcome != core.ToolFailed || !strings.Contains(results[2].Text, `disabled tool "bash"`) || results[2].CallID != "hallucinated" {
		t.Errorf("unexpected denial, skipped suffix, or disabled-call result: %+v", results)
	}
	start, ok := events[0].(*core.SessionStart)
	if !ok || head == nil || head.Head != start.Head || !reflect.DeepEqual(head.RequestSettings, start.RequestSettings) ||
		head.W != start.W || head.Ceiling != start.Ceiling || head.Wq != start.Wq || head.ToolSchemaHash == start.ToolSchemaHash ||
		head.Diagnostics == nil || !reflect.DeepEqual(head.Diagnostics.SkillIndex, start.Diagnostics.SkillIndex) || len(head.Diagnostics.SchemaCosts) != 0 {
		t.Fatalf("denial did not persist the complete frozen head with empty tool diagnostics: %+v", head)
	}
}

func serveDelegatedDenial(t *testing.T, task, reason string) *httptest.Server {
	t.Helper()
	const batch = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"content":"Waiting for decision","tool_calls":[{"index":0,"id":"blocked","type":"function","function":{"name":"bash","arguments":"{\"command\":\"touch denied-marker\"}"}},{"index":1,"id":"suffix","type":"function","function":{"name":"bash","arguments":"{\"command\":\"touch skipped-marker\"}"}}]}}]}`
	const hallucinated = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"hallucinated","type":"function","function":{"name":"bash","arguments":"{\"command\":\"touch disabled-marker\"}"}}]}}]}`
	const finish = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"approval-test","default_generation_settings":{"n_ctx":24576}}`)
		case "/tokenize":
			writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
		case "/apply-template", "/v1/chat/completions":
			req, ok := readTurnRequest(w, r)
			if !ok {
				return
			}
			checkDenialWire(t, req)
			if r.URL.Path == "/apply-template" {
				writeResponse(t, w, "application/json", `{"prompt":"fixture"}`)
				return
			}
			if respondToStartupProbe(t, w, req.Messages) {
				return
			}
			last := req.Messages[len(req.Messages)-1]
			switch {
			case last.Role == core.RoleUser && last.Content == task:
				writeDelegatedChunk(t, w, batch)
			case last.ToolCallID == "suffix":
				if len(req.Tools) != 0 || !strings.Contains(req.Messages[len(req.Messages)-2].Content, reason) {
					t.Errorf("decision completion omitted denial feedback or still advertises tools: %+v", req)
				}
				writeDelegatedChunk(t, w, hallucinated)
			default:
				writeDelegatedChunk(t, w, finish)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func checkDenialWire(t *testing.T, req turnRequest) {
	t.Helper()
	for i, message := range req.Messages {
		if message.Role == core.RoleAssistant && message.Content == "Waiting for decision" {
			if len(req.Messages) < i+3 || req.Messages[i+1].ToolCallID != "blocked" || req.Messages[i+2].ToolCallID != "suffix" {
				t.Errorf("server received unanswered approval batch: %+v", req.Messages)
			}
			if len(req.Tools) != 0 || !strings.Contains(req.Messages[0].Content, "frozen notes") ||
				strings.Contains(req.Messages[0].Content, "updated notes") {
				t.Errorf("server received changed notes or active tools after denial: %+v", req)
			}
		}
	}
}
