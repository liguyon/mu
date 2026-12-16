package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/tool"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestStartupWiresWorkspaceTurn(t *testing.T) {
	const instruction = "Preserve the examples in this workspace."
	const fileContent = "workspace fixture"

	server := serveWorkspaceTurn(t, instruction, fileContent)
	setStartupConfig(t, server.URL)
	workspace := t.TempDir()
	putFile(t, filepath.Join(workspace, "AGENTS.md"), instruction+"\n")
	putFile(t, filepath.Join(workspace, "sample.txt"), fileContent+"\n")
	a, footer, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if footer.Workspace != workspace || footer.Model != "startup-test" || footer.Quant != "IQ4_XS" || footer.Wq != 16384 {
		t.Errorf("unexpected footer metadata: %+v", footer)
	}
	checkStartupFooter(t, ui.New(a, footer, nil))

	// The first request should use the snapshot captured at startup.
	putFile(t, filepath.Join(workspace, "AGENTS.md"), "changed after startup\n")
	if err := a.Submit(agent.Input{Text: "Inspect sample.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := finishTurn(t, a); got != "Read the sample." {
		t.Errorf("streamed prose = %q, want %q", got, "Read the sample.")
	}
	start := readSessionStart(t, workspace)
	if start.Model != fixtureModelID || start.W != 24576 || start.Ceiling != 16384 || start.Wq != 16384 {
		t.Errorf("unexpected model and budget in session_start: %+v", start)
	}
	corePrompt, _, hasInstructions := strings.Cut(start.Head, instruction)
	if !hasInstructions || strings.TrimSpace(corePrompt) == "" || start.ToolSchemaHash == "" {
		t.Errorf("session_start is missing the core prompt, workspace instructions, or schema hash: %+v", start)
	}
}

func TestStartupWiresToolCallCap(t *testing.T) {
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"startup-test","default_generation_settings":{"n_ctx":24576}}`)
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
			streamCappedTurn(t, w, req)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	setStartupConfig(t, server.URL, "tool_call_cap = 1\n")
	workspace := t.TempDir()
	putFile(t, filepath.Join(workspace, "sample.txt"), "allowed read\n")
	putFile(t, filepath.Join(workspace, "overflow.txt"), "overflow read\n")
	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Submit(agent.Input{Text: "Inspect both files"}); err != nil {
		t.Fatal(err)
	}
	if got := finishTurn(t, a); got != "Done." {
		t.Errorf("streamed prose = %q, want Done.", got)
	}
}

func streamCappedTurn(t *testing.T, w http.ResponseWriter, req turnRequest) {
	t.Helper()
	const calls = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"allowed","type":"function","function":{"name":"read","arguments":"{\"path\":\"sample.txt\"}"}},{"index":1,"id":"overflow","type":"function","function":{"name":"read","arguments":"{\"path\":\"overflow.txt\"}"}}]}}]}`
	const prose = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
	if len(req.Messages) <= 2 {
		writeResponse(t, w, "text/event-stream", "data: "+calls+"\n\ndata: [DONE]\n\n")
		return
	}
	writeResponse(t, w, "text/event-stream", "data: "+prose+"\n\ndata: [DONE]\n\n")
	if len(req.Messages) != 5 {
		t.Errorf("follow-up has %d messages, want five with both tool results", len(req.Messages))
		return
	}
	first, second := req.Messages[3], req.Messages[4]
	if first.Role != core.RoleTool || first.ToolCallID != "allowed" || !strings.Contains(first.Content, "allowed read") {
		t.Errorf("first tool result = %+v, want the allowed read", first)
	}
	errorText := strings.ToLower(second.Content)
	if second.Role != core.RoleTool || second.ToolCallID != "overflow" ||
		!strings.Contains(errorText, "limit") || !strings.Contains(errorText, "1") || !strings.Contains(errorText, "retry") {
		t.Errorf("second tool result = %+v, want an overflow error for the configured cap of one", second)
	}
}

func checkStartupFooter(t *testing.T, m tea.Model) {
	t.Helper()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	content := m.View().Content
	for _, part := range []string{"Context 0/14.0K tok (0%)", "Wq 16.0K"} {
		if !strings.Contains(content, part) {
			t.Errorf("first view lacks %q", part)
		}
	}
	if strings.ContainsAny(content, "┃█░") {
		t.Error("first view still contains the context meter")
	}
}

func TestStartupRejectsUnreachableServer(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	checkStartupFailure(t, server.URL, server.URL, "connect")
}

func TestStartupRejectsSmallWindow(t *testing.T) {
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/props" {
			t.Errorf("request to %s before the window check", r.URL.Path)
		}
		writeResponse(t, w, "application/json", `{"model_alias":"small","default_generation_settings":{"n_ctx":8192}}`)
	}))
	defer server.Close()
	checkStartupFailure(t, server.URL, "8192", "16384", "--ctx-size")
}

func TestStartupReportsMinimumRawWindowForDefaultCeiling(t *testing.T) {
	workspace := t.TempDir()
	server, requests := serveStartupRequests(t, workspace, 16_384, http.StatusOK, probeReasoningSSE+probeFinish)
	setStartupRequestConfig(t, server.URL, "budget", config.DefaultCeiling, nil)
	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if a != nil || err == nil || !strings.Contains(err.Error(), "18724") {
		t.Fatalf("startup agent = %t, error = %v; want minimum raw window 18724", a != nil, err)
	}
	if len(requests) != 0 {
		t.Fatal("startup rendered or generated before validating the reduced window")
	}
	checkNoHeadSession(t, workspace)
}

func serveWorkspaceTurn(t *testing.T, instruction, fileContent string) *httptest.Server {
	t.Helper()
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"startup-test","model_ftype":"IQ4_XS","default_generation_settings":{"n_ctx":24576}}`)
		case "/tokenize":
			writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
		case "/apply-template":
			if req, ok := readTurnRequest(w, r); ok {
				if !isStartupProbe(req.Messages) && (len(req.Messages) != 1 || req.Messages[0].Role != core.RoleSystem) {
					checkTurnRequest(t, req, instruction, fileContent)
				}
				writeResponse(t, w, "application/json", `{"prompt":"fixture"}`)
			}
		case "/v1/chat/completions":
			if req, ok := readTurnRequest(w, r); ok {
				if respondToStartupProbe(t, w, req.Messages) {
					return
				}
				checkTurnRequest(t, req, instruction, fileContent)
				streamTurn(t, w, req)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

type turnRequest struct {
	Messages  []turnMessage `json:"messages"`
	Tools     []turnTool    `json:"tools"`
	MaxTokens int           `json:"max_tokens"`
}

type turnMessage struct {
	Role       core.Role `json:"role"`
	Content    string    `json:"content"`
	ToolCallID string    `json:"tool_call_id"`
}

type turnTool struct {
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

func readTurnRequest(w http.ResponseWriter, r *http.Request) (turnRequest, bool) {
	var req turnRequest
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return turnRequest{}, false
	}
	return req, true
}

func checkTurnRequest(t *testing.T, req turnRequest, instruction, fileContent string) {
	t.Helper()
	if req.MaxTokens != 2048 {
		t.Errorf("max_tokens = %d, want the 16K tier reserve of 2048", req.MaxTokens)
	}
	if len(req.Messages) < 2 || req.Messages[0].Role != core.RoleSystem ||
		!strings.Contains(req.Messages[0].Content, instruction) ||
		strings.Contains(req.Messages[0].Content, "changed after startup") ||
		req.Messages[1] != (turnMessage{Role: core.RoleUser, Content: "Inspect sample.txt"}) {
		t.Errorf("request does not contain the frozen head followed by the user input: %+v", req.Messages)
	}
	if len(req.Messages) > 2 {
		last := req.Messages[len(req.Messages)-1]
		if last.Role != core.RoleTool || !strings.Contains(last.Content, fileContent) {
			t.Errorf("follow-up request did not get the workspace read result: %+v", last)
		}
	}
	var tools []string
	for _, tool := range req.Tools {
		tools = append(tools, tool.Function.Name)
	}
	slices.Sort(tools)
	if !slices.Equal(tools, []string{"bash", "edit", "glob", "grep", "read", "write"}) {
		t.Errorf("request tools = %q, want all six workspace tools", tools)
	}
}

func streamTurn(t *testing.T, w http.ResponseWriter, req turnRequest) {
	t.Helper()
	const call = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"read-1","type":"function","function":{"name":"read","arguments":"{\"path\":\"sample.txt\"}"}}]}}]}`
	const prose = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Read the sample."}}]}`
	event := call
	if len(req.Messages) > 2 {
		event = prose
	}
	writeResponse(t, w, "text/event-stream", "data: "+event+"\n\ndata: [DONE]\n\n")
}

func finishTurn(t *testing.T, a *agent.Agent) string {
	t.Helper()
	wait := time.NewTimer(5 * time.Second)
	defer wait.Stop()
	var prose strings.Builder
	for {
		select {
		case event := <-a.Events():
			switch event := event.(type) {
			case agent.Ask:
				t.Error("workspace read unexpectedly requested approval")
				event.Reply <- agent.Answer{}
			case agent.TextDelta:
				prose.WriteString(event.Text)
			case agent.Trace:
				t.Logf("%s: %s", event.Kind, event.Text)
			case agent.Done:
				if event.Reason != agent.ModelFinished {
					t.Errorf("turn stopped with %q, want %q", event.Reason, agent.ModelFinished)
				}
				return prose.String()
			}
		case <-wait.C:
			a.Interrupt()
			t.Fatal("configured agent did not finish its turn")
		}
	}
}

func readSessionStart(t *testing.T, workspace string) *core.SessionStart {
	t.Helper()
	events := readStartupEvents(t, workspace)
	if len(events) == 0 {
		t.Fatal("session log is empty")
	}
	start, ok := events[0].(*core.SessionStart)
	if !ok {
		t.Fatalf("first event = %T, want *core.SessionStart", events[0])
	}
	return start
}

func readStartupEvents(t *testing.T, workspace string) []core.Event {
	t.Helper()
	root := filepath.Join(workspace, ".mu", "sessions")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("found %d sessions under %s, want one", len(entries), root)
	}
	data, err := os.ReadFile(filepath.Join(root, entries[0].Name(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var events []core.Event
	for line := range bytes.Lines(data) {
		event, err := core.UnmarshalEvent(line)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func checkStartupFailure(t *testing.T, url string, fragments ...string) {
	t.Helper()
	setStartupConfig(t, url)
	workspace := t.TempDir()
	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if err == nil || a != nil {
		t.Fatalf("start() = (%v, %v), want an error and no agent", a, err)
	}
	for _, fragment := range fragments {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("startup error = %q, want it to contain %q", err, fragment)
		}
	}
	entries, err := os.ReadDir(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("startup failure created %d sessions", len(entries))
	}
}

func setStartupConfig(t *testing.T, url string, extra ...string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".mu")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(dir, "config.toml"), fmt.Sprintf("server_url = %q\nceiling = 16384\n", url)+strings.Join(extra, ""))
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeResponse(t *testing.T, w http.ResponseWriter, contentType, body string) {
	t.Helper()
	w.Header().Set("Content-Type", contentType)
	if _, err := fmt.Fprint(w, body); err != nil {
		t.Error(err)
	}
}

func TestStartRuntimeTurn(t *testing.T) {
	server := serveHeadStartup(t, func(headRequest) int { return 3 }, make(chan headRequest, 1), "")
	setStartupConfig(t, server.URL)
	workspace := t.TempDir()
	var diagnostics bytes.Buffer
	a, _, _, err := activateTestInteractive(t.Context(), workspace, &diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := a.Submit(agent.Input{Text: headUserInput}); err != nil {
		t.Fatal(err)
	}
	if got := finishTurn(t, a); got != "Done." {
		t.Errorf("turn response = %q, want Done.", got)
	}
	readSessionStart(t, workspace)
	if strings.Contains(diagnostics.String(), "Session head (") {
		t.Errorf("startup printed a head report: %q", diagnostics.String())
	}
}

func TestSessionExitReport(t *testing.T) {
	const sessionID = "8f2c1a"
	for _, tc := range []struct {
		name     string
		want     string
		estimate *agent.PrefillEstimate
		view     agent.SessionView
	}{
		{
			name: "complete",
			view: agent.SessionView{
				ID: sessionID, HeadCap: 8000,
				HeadDiagnostics: &core.HeadDiagnostics{Total: 4200, Core: 1200, SchemaTokens: 2400, UserContent: 600},
				Events:          []core.Event{&core.Fold{}, &core.User{}, (*core.Fold)(nil), &core.Fold{}, &core.Fold{}},
			},
			estimate: &agent.PrefillEstimate{Tokens: 24300, Seconds: new(12.16)},
			want: `Session ID  · 8f2c1a
Folds       · 3
Head        · 4,200 / 8,000 tok · core 1,200 · schemas 2,400 · user 600 · user allowance 4,400
Exit prompt · 24,300 tok · estimated re-prefill 12.2s
`,
		},
		{
			name:     "unknown rate",
			view:     agent.SessionView{ID: sessionID},
			estimate: &agent.PrefillEstimate{Tokens: 24300},
			want: `Session ID  · 8f2c1a
Folds       · 0
Head        · unavailable
Exit prompt · 24,300 tok
`,
		},
		{
			name: "unknown prompt size",
			view: agent.SessionView{ID: sessionID},
			want: `Session ID  · 8f2c1a
Folds       · 0
Head        · unavailable
Exit prompt · unavailable
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := reportSessionExit(&output, tc.view, tc.estimate, nil); err != nil {
				t.Fatal(err)
			}
			if got := output.String(); got != tc.want {
				t.Errorf("exit report = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionExitReportWriteFailure(t *testing.T) {
	reader, writer := io.Pipe()
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	uiErr := errors.New("terminal failed")
	err := reportSessionExit(writer, agent.SessionView{ID: "final-session"}, nil, uiErr)
	if !errors.Is(err, io.ErrClosedPipe) || !errors.Is(err, uiErr) {
		t.Fatalf("exit error = %v, want both UI and stderr errors", err)
	}
}

func activateTestInteractive(ctx context.Context, workspace string, diagnostics io.Writer) (*agent.Agent, ui.FooterInfo, ui.SkillSource, error) {
	rt, err := activateTestRuntime(ctx, workspace, diagnostics, tool.AllSelection())
	if err != nil {
		return nil, ui.FooterInfo{}, nil, err
	}
	return rt.agent, runtimeFooter(rt), rt.resolver, nil
}

func activateTestRuntime(ctx context.Context, workspace string, diagnostics io.Writer, selection tool.Selection) (*startupRuntime, error) {
	target, err := discoverStartupTarget(ctx, nil)
	if err != nil {
		return nil, err
	}
	if readyErr := target.client.WaitReady(ctx); readyErr != nil {
		return nil, readyErr
	}
	var active *startupRuntime
	prepared, err := prepareInteractive(ctx, target, workspace, selection.CatalogOrder(), func(rt *startupRuntime) { active = rt })
	if _, writeErr := io.WriteString(diagnostics, prepared.Diagnostics); writeErr != nil {
		return nil, errors.Join(err, writeErr)
	}
	if err != nil {
		return nil, err
	}
	activated, err := prepared.Activate(ctx)
	if err != nil {
		return nil, err
	}
	activated.Accepted()
	return active, nil
}
