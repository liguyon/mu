package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/tool"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/server"
)

const (
	answerNow         = "Answer now."
	probeFinish       = "data: {\"choices\":[{\"index\":0,\"finish_reason\":\"length\",\"delta\":{}}]}\n\ndata: [DONE]\n\n"
	probePrompt       = "rendered startup probe"
	probeReasoningSSE = "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"The\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Answer\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\" now.\"}}]}\n\n"
)

func TestStartupFreezesRequestSettings(t *testing.T) {
	for _, tc := range []struct {
		cap, budget         *int
		name                string
		window, ceiling, wq int
		reserve             int
	}{
		{name: "off at minimum", window: 16384, ceiling: 16384, wq: 16384, reserve: 2048},
		{name: "default budget at working minimum", window: 18432, ceiling: 16384, wq: 16384, budget: new(2048), reserve: 2048},
		{name: "lower cap", window: 20000, ceiling: 32768, wq: 19744, cap: new(256), budget: new(256), reserve: 2468},
		{name: "zero cap", window: 16384, ceiling: 16384, wq: 16384, cap: new(0), budget: new(0), reserve: 2048},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			mode, probeStream := "", probeFinish
			if tc.budget != nil {
				mode, probeStream = "budget", probeReasoningSSE+probeFinish
			}
			server, requests := serveStartupRequests(t, workspace, tc.window, http.StatusOK, probeStream)
			configPath := setStartupRequestConfig(t, server.URL, mode, tc.ceiling, tc.cap)
			a, footer, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if footer.Wq != tc.wq || footer.PromptCap != tc.wq-tc.reserve {
				t.Errorf("footer Wq = %d, prompt cap = %d; want %d and %d", footer.Wq, footer.PromptCap, tc.wq, tc.wq-tc.reserve)
			}
			want := core.RequestSettings{
				Params: core.Params{
					ChatTemplateKwargs: map[string]any{"enable_thinking": tc.budget != nil},
					ReasoningBudget:    tc.budget,
				},
				MaxTokens: tc.reserve,
			}
			if tc.budget != nil {
				want.Params.ReasoningBudgetMessage = answerNow
				want.MaxTokens += *tc.budget
			}
			head := checkFrozenSessionRecord(t, workspace, tc.window, tc.ceiling, tc.wq, want)
			putFile(t, configPath, "reasoning = \"off\"\nceiling = 65536\n")
			if err := a.Submit(agent.Input{Text: headUserInput}); err != nil {
				t.Fatal(err)
			}
			if got := finishTurn(t, a); got != "Done." {
				t.Errorf("streamed prose = %q, want Done.", got)
			}
			checkStartupRequestSequence(t, requests, head, want)
		})
	}
}

func checkFrozenSessionRecord(t *testing.T, workspace string, window, ceiling, workingWindow int, want core.RequestSettings) string {
	t.Helper()
	events := readStartupEvents(t, workspace)
	if len(events) != 1 {
		t.Fatalf("new session has %d events, want only session_start", len(events))
	}
	snapshot, ok := events[0].(*core.SessionStart)
	if !ok {
		t.Fatalf("new session event = %T, want *core.SessionStart", events[0])
	}
	if snapshot.W != window || snapshot.Ceiling != ceiling || snapshot.Wq != workingWindow ||
		snapshot.Head == "" || snapshot.ToolSchemaHash == "" {
		t.Errorf("reopened session W=%d, ceiling=%d, Wq=%d, head=%q, schema hash=%q; want W=%d, ceiling=%d, Wq=%d, head and schema hash",
			snapshot.W, snapshot.Ceiling, snapshot.Wq, snapshot.Head, snapshot.ToolSchemaHash, window, ceiling, workingWindow)
	}
	if !reflect.DeepEqual(snapshot.RequestSettings, &want) {
		t.Errorf("reopened request settings = %+v, want %+v", snapshot.RequestSettings, want)
	}
	return snapshot.Head
}

func TestStartupRejectsProbeFailure(t *testing.T) {
	for _, tc := range []struct {
		name, mode, response, want string
		status                     int
	}{
		{name: "tool support rejected", mode: "off", status: http.StatusBadRequest, response: "tool schemas disabled", want: "tool schemas disabled"},
		{name: "incomplete probe stream", mode: "off", status: http.StatusOK, response: "data: {}\n\n", want: "chat stream"},
		{name: "reasoning budget rejected", mode: "budget", status: http.StatusBadRequest, response: "unknown reasoning_budget_tokens", want: "unknown reasoning_budget_tokens"},
		{
			name: "reasoning budget ignored", mode: "budget", status: http.StatusOK, want: "reasoning",
			response: "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"The\",\"content\":\"Answer now.\"}}]}\n\n" + probeFinish,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			server, requests := serveStartupRequests(t, workspace, 24576, tc.status, tc.response)
			setStartupRequestConfig(t, server.URL, tc.mode, 16384, nil)
			a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
			if a != nil || err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "probe") {
				t.Errorf("startup created agent = %t, error = %v; want a startup probe error mentioning %q", a != nil, err, tc.want)
			}
			if got := countStartupProbes(requests); got != 1 {
				t.Errorf("startup sent %d probes, want one", got)
			}
			checkNoHeadSession(t, workspace)
		})
	}
}

func TestStartupRejectsWindowAfterReservingReasoning(t *testing.T) {
	workspace := t.TempDir()
	server, requests := serveStartupRequests(t, workspace, 18431, http.StatusOK, probeReasoningSSE+probeFinish)
	setStartupRequestConfig(t, server.URL, "budget", 16384, nil)
	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if a != nil || err == nil {
		t.Errorf("startup created agent = %t, error = %v; want a window error", a != nil, err)
	} else {
		for _, part := range []string{"reasoning", "18431", "18432", "--ctx-size"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("window error = %q, want %q", err, part)
			}
		}
	}
	if len(requests) != 0 {
		t.Error("startup rendered or generated before validating the reduced window")
	}
	checkNoHeadSession(t, workspace)
}

type startupWireRequest struct {
	Temperature      *float64 `json:"temperature"`
	TopP             *float64 `json:"top_p"`
	TopK             *int     `json:"top_k"`
	MinP             *float64 `json:"min_p"`
	Seed             *uint32  `json:"seed"`
	ReasoningEffort  string   `json:"reasoning_effort"`
	ReasoningBudget  *int     `json:"reasoning_budget_tokens"`
	Slot             *int     `json:"id_slot"`
	ReasoningMessage string   `json:"reasoning_budget_message"`
	headRequest
	MaxTokens   int  `json:"max_tokens"`
	CachePrompt bool `json:"cache_prompt"`
	Stream      bool `json:"stream"`
}

type observedStartupRequest struct {
	path    string
	request startupWireRequest
}

func serveStartupRequests(t *testing.T, workspace string, window, probeStatus int, probeStream string, caps ...string) (*httptest.Server, chan observedStartupRequest) {
	t.Helper()
	requests := make(chan observedStartupRequest, 64)
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			templateCaps := "{}"
			if len(caps) > 0 {
				templateCaps = caps[0]
			}
			writeResponse(t, w, "application/json", fmt.Sprintf(`{"model_alias":"request-test","total_slots":2,"default_generation_settings":{"n_ctx":%d},"chat_template_caps":%s}`, window, templateCaps))
		case "/apply-template", "/v1/chat/completions":
			var request startupWireRequest
			if err := json.UnmarshalRead(r.Body, &request); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			requests <- observedStartupRequest{request: request, path: r.URL.Path}
			if r.URL.Path == "/apply-template" {
				prompt := "fixture"
				if isStartupProbe(request.Messages) {
					prompt = probePrompt
				}
				writeResponse(t, w, "application/json", fmt.Sprintf(`{"prompt":%q}`, prompt))
				return
			}
			if isStartupProbe(request.Messages) {
				respondToObservedProbe(t, w, workspace, probeStatus, probeStream)
				return
			}
			const done = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
			writeResponse(t, w, "text/event-stream", "data: "+done+"\n\ndata: [DONE]\n\n")
		case "/tokenize":
			observeStartupTokenization(t, w, r, requests)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func observeStartupTokenization(t *testing.T, w http.ResponseWriter, r *http.Request, requests chan<- observedStartupRequest) {
	t.Helper()
	var request struct {
		Content string `json:"content"`
	}
	if err := json.UnmarshalRead(r.Body, &request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if request.Content == probePrompt {
		requests <- observedStartupRequest{path: r.URL.Path}
	}
	writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
}

func respondToObservedProbe(t *testing.T, w http.ResponseWriter, workspace string, status int, stream string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(workspace, ".mu", "sessions"))
	if workspace != "" && (len(entries) != 0 || (err != nil && !errors.Is(err, os.ErrNotExist))) {
		t.Errorf("sessions during probe = %v, error = %v; want no session", entries, err)
	}
	if status != http.StatusOK {
		http.Error(w, stream, status)
		return
	}
	writeResponse(t, w, "text/event-stream", stream)
}

func setStartupRequestConfig(t *testing.T, url, mode string, ceiling int, reasoningCap *int) string {
	t.Helper()
	setStartupConfig(t, url)
	configPath := filepath.Join(os.Getenv("HOME"), ".mu", "config.toml")
	config := fmt.Sprintf("server_url = %q\nceiling = %d\n", url, ceiling)
	if mode != "" {
		config += fmt.Sprintf("reasoning = %q\n", mode)
	}
	if reasoningCap != nil {
		config += fmt.Sprintf("reasoning_cap = %d\n", *reasoningCap)
	}
	putFile(t, configPath, config)
	return configPath
}

func countStartupProbes(requests chan observedStartupRequest) int {
	count := 0
	for range len(requests) {
		event := <-requests
		if event.path == "/v1/chat/completions" && isStartupProbe(event.request.Messages) {
			count++
		}
	}
	return count
}

func checkStartupRequestSequence(t *testing.T, requests chan observedStartupRequest, head string, settings core.RequestSettings) {
	t.Helper()
	observed, probePaths := collectStartupRequests(requests)
	probeChat, turnChat := observed["probe completion"], observed["turn completion"]
	if !slices.Equal(probePaths, []string{"/apply-template", "/tokenize", "/v1/chat/completions"}) || !reflect.DeepEqual(observed["probe render"], probeChat) {
		t.Errorf("startup probe requests = %v, want one matching render, tokenize, and completion in that order", probePaths)
	}
	probe := settings
	probe.MaxTokens = 1
	if settings.Params.ReasoningBudget != nil {
		probe.MaxTokens = 48
		probe.Params.ReasoningBudget = new(1)
	}
	headRender := observed["head render"]
	checkWireRequestSettings(t, "probe", probeChat, probe)
	checkWireRequestSettings(t, "head", headRender, settings)
	checkWireRequestSettings(t, "first turn", turnChat, settings)
	if !reflect.DeepEqual(observed["turn render"], turnChat) {
		t.Error("first turn render and completion requests differ")
	}
	if len(turnChat.Tools) != 6 || !reflect.DeepEqual(probeChat.Tools, turnChat.Tools) || !reflect.DeepEqual(headRender.Tools, turnChat.Tools) {
		t.Error("probe, head and first turn must carry the same tool schemas")
	}
	if len(turnChat.Messages) != 2 || turnChat.Messages[0] != (turnMessage{Role: core.RoleSystem, Content: head}) {
		t.Error("first turn is missing the recorded head or contains probe history")
	}
}

func collectStartupRequests(requests chan observedStartupRequest) (map[string]startupWireRequest, []string) {
	observed := make(map[string]startupWireRequest)
	var probePaths []string
	for range len(requests) {
		event := <-requests
		req := event.request
		switch {
		case event.path == "/tokenize":
			probePaths = append(probePaths, event.path)
		case isStartupProbe(req.Messages):
			probePaths = append(probePaths, event.path)
			if event.path == "/apply-template" {
				observed["probe render"] = req
			} else {
				observed["probe completion"] = req
			}
		case len(req.Messages) == 1 && len(req.Tools) > 0:
			observed["head render"] = req
		case len(req.Messages) == 2 && req.Messages[1].Content == headUserInput && event.path == "/apply-template":
			observed["turn render"] = req
		case len(req.Messages) == 2 && req.Messages[1].Content == headUserInput:
			observed["turn completion"] = req
		}
	}
	return observed, probePaths
}

func checkWireRequestSettings(t *testing.T, label string, req startupWireRequest, settings core.RequestSettings) {
	t.Helper()
	checkWireGenerationSettings(t, label, req, settings.Params)
	thinking, hasThinking := req.Template["enable_thinking"]
	if !hasThinking || thinking != (settings.Params.ReasoningBudget != nil) ||
		!reflect.DeepEqual(req.ReasoningBudget, settings.Params.ReasoningBudget) ||
		req.ReasoningMessage != settings.Params.ReasoningBudgetMessage || req.MaxTokens != settings.MaxTokens ||
		req.Slot == nil || *req.Slot != settings.Params.Slot || !req.CachePrompt || !req.Stream {
		t.Errorf("%s request settings = thinking %v, reasoning budget %v, message %q, max_tokens %d, slot %v, cache_prompt %t, stream %t; want %+v, cache and stream",
			label, req.Template, req.ReasoningBudget, req.ReasoningMessage, req.MaxTokens, req.Slot, req.CachePrompt, req.Stream, settings)
	}
}

func isStartupProbe(messages []turnMessage) bool {
	return len(messages) == 2 &&
		messages[0].Role == core.RoleSystem &&
		messages[1] == (turnMessage{Role: core.RoleUser, Content: startupProbeInput})
}

func respondToStartupProbe(t *testing.T, w http.ResponseWriter, messages []turnMessage) bool {
	t.Helper()
	if !isStartupProbe(messages) {
		return false
	}
	writeResponse(t, w, "text/event-stream", probeFinish)
	return true
}

func checkWireGenerationSettings(t *testing.T, label string, req startupWireRequest, params core.Params) {
	t.Helper()
	if !reflect.DeepEqual(req.Temperature, params.Temperature) || !reflect.DeepEqual(req.TopP, params.TopP) ||
		!reflect.DeepEqual(req.TopK, params.TopK) || !reflect.DeepEqual(req.MinP, params.MinP) ||
		!reflect.DeepEqual(req.Seed, params.Seed) || req.ReasoningEffort != params.ReasoningEffort {
		t.Errorf("%s request generation settings = %+v, want %+v", label, req, params)
	}
}

func TestSessionGenerationSettingsSurviveResumeAndReload(t *testing.T) {
	workspace := t.TempDir()
	const caps = `{"supports_reasoning_effort":true,"reasoning_effort_levels":["low","high","xhigh"],"reasoning_effort_rejected":["medium"]}`
	srv, requests := serveStartupRequests(t, "", 24576, http.StatusOK, probeReasoningSSE+probeFinish, caps)
	path := setStartupRequestConfig(t, srv.URL, "budget", 16384, new(256))
	const settings = "temperature = 0\ntop_p = 0.75\ntop_k = 0\nmin_p = 0.1\nseed = 0\n"
	base := fmt.Sprintf("server_url = %q\nreasoning = \"budget\"\nreasoning_cap = 256\nceiling = 16384\n", srv.URL)
	putFile(t, path, base+settings+"reasoning_effort = \"medium\"\n")
	if _, err := activateTestRuntime(t.Context(), workspace, io.Discard, tool.AllSelection()); err == nil ||
		!strings.Contains(err.Error(), `reasoning_effort "medium"`) || len(requests) != 0 {
		t.Fatalf("rejected effort: requests = %d, error = %v", len(requests), err)
	}

	putFile(t, path, base+settings+"reasoning_effort = \"low\"\n")
	rt, err := activateTestRuntime(t.Context(), workspace, io.Discard, tool.AllSelection())
	if err != nil {
		t.Fatal(err)
	}
	id := rt.agent.CurrentSession().ID
	if closeErr := rt.agent.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	want := core.RequestSettings{MaxTokens: 2304, Params: core.Params{
		Temperature: new(0.0), TopP: new(0.75), TopK: new(0), MinP: new(0.1), Seed: new(uint32(0)),
		ReasoningEffort: "low", ReasoningBudget: new(256), ReasoningBudgetMessage: answerNow,
		ChatTemplateKwargs: map[string]any{"enable_thinking": true},
	}}
	checkFrozenSessionRecord(t, workspace, 24576, 16384, 16384, want)

	putFile(t, path, fmt.Sprintf("server_url = %q\nreasoning = \"off\"\ntemperature = 1.0\nseed = -1\n", srv.URL))
	resumed, err := startResumedRuntime(t.Context(), workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	a := resumed.agent
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	putFile(t, filepath.Join(workspace, "AGENTS.md"), "Rebuilt workspace instructions")
	ask, result := beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Reload(t.Context()) })
	endLifecycleConfirmation(t, a, ask, result, true)
	view := a.CurrentSession()
	events := view.Events
	reload, ok := events[len(events)-1].(*core.Trace)
	if !ok || reload.Head == nil || !reflect.DeepEqual(reload.Head.RequestSettings, &want) ||
		view.Wq != 16384 || !strings.Contains(reload.Head.Head, "Rebuilt workspace instructions") {
		t.Fatalf("unexpected rebuilt head: %+v", events[len(events)-1])
	}

	if err := a.Submit(agent.Input{Text: headUserInput}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, a)
	checkRecordedGenerationRequests(t, requests, want)
}

func checkRecordedGenerationRequests(t *testing.T, requests chan observedStartupRequest, want core.RequestSettings) {
	t.Helper()
	for range len(requests) {
		observed := <-requests
		if observed.path == "/tokenize" {
			continue
		}
		expected := want
		if isStartupProbe(observed.request.Messages) {
			expected.MaxTokens = 48
			expected.Params.ReasoningBudget = new(1)
		}
		checkWireRequestSettings(t, observed.path, observed.request, expected)
	}
}

func TestResolveReasoningEffort(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		caps       server.ChatTemplateCaps
		enabled    bool
	}{
		{name: "legacy off"},
		{name: "legacy budget", enabled: true},
		{name: "template default", enabled: true, caps: server.ChatTemplateCaps{SupportsReasoningEffort: true}},
		{name: "documented off", caps: server.ChatTemplateCaps{SupportsReasoningEffort: true}, want: "none"},
		{name: "advertised off", caps: server.ChatTemplateCaps{SupportsReasoningEffort: true, ReasoningEffortLevels: []string{"off"}}, want: "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveReasoningEffort(nil, tc.enabled, tc.caps)
			if err != nil || got != tc.want {
				t.Errorf("resolveReasoningEffort() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
