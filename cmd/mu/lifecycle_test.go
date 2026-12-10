package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func TestLifecycleNew(t *testing.T) {
	f := startLifecycle(t)
	initial := lifecycleSessions(t, f.workspace)[0]
	if err := f.a.Submit(agent.Input{Text: "old history"}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f.a)
	putFile(t, filepath.Join(f.workspace, "AGENTS.md"), "new instructions")
	checkNewHeadReport(t, f)
	list, err := f.a.Sessions()
	if err != nil || len(list) != 2 || list[1].ID != filepath.Base(initial.Dir) || list[1].FirstUserLine != "old history" ||
		list[1].StartedAt.IsZero() || list[1].Model != "lifecycle-model" {
		t.Fatalf("Sessions = (%+v, %v), want a new session and the original metadata", list, err)
	}
	view := f.a.CurrentSession()
	if view.ID != list[0].ID || view.Wq != 16384 || len(view.Events) != 1 {
		t.Fatalf("unexpected fresh session: %+v", view)
	}
	record, ok := view.Events[0].(*core.SessionStart)
	if !ok || !strings.Contains(record.Head, "new instructions") {
		t.Errorf("fresh session missing the rebuilt head: %+v", view.Events[0])
	}
	checkLifecycleLock(t, initial.Dir, false)
	checkLifecycleLock(t, filepath.Join(filepath.Dir(initial.Dir), view.ID), true)
}

func checkNewHeadReport(t *testing.T, f lifecycleFixture) {
	t.Helper()
	startupDiagnostics := f.diagnostics.String()
	if !strings.Contains(startupDiagnostics, "Session head (") || !strings.Contains(startupDiagnostics, "shadowed by built-in /stats") {
		t.Fatalf("missing startup diagnostics: %q", startupDiagnostics)
	}
	report, err := f.a.New()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(report, "Session head (core 3, schemas 0, user content 0, total 3, cap ") ||
		!strings.Contains(report, "user allowance") {
		t.Errorf("unexpected head report: %q", report)
	}
	if got := f.diagnostics.String(); got != startupDiagnostics {
		t.Errorf("interactive operation changed startup diagnostics: %q", got)
	}
}

func TestLifecycleResume(t *testing.T) {
	f := startLifecycle(t)
	initial := lifecycleSessions(t, f.workspace)[0]
	target := createLifecycleHistory(t, f.workspace)
	dir := target.Directory()
	id := filepath.Base(dir)
	checkLifecycleError(t, f.a.Resume(id), "held")
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	f.window.Store(16384)
	checkLifecycleError(t, f.a.Resume(id), "24576")
	checkLifecycleLock(t, dir, false)
	f.window.Store(32768)

	ask, result := beginLifecycleConfirmation(t, f.a, func() error { return f.a.Resume(id) })
	checkLifecycleCost(t, ask, 5)
	_, err := f.a.New()
	checkLifecycleError(t, err, "busy")
	checkLifecycleError(t, f.a.Submit(agent.Input{Text: "blocked"}), "busy")
	if current := f.a.CurrentSession(); current.ID != filepath.Base(initial.Dir) {
		t.Errorf("switched before confirmation: %+v", current)
	}
	if got := strings.Count(lifecycleLog(t, dir), "\n"); got != 4 {
		t.Errorf("target changed before confirmation: %d records", got)
	}
	endLifecycleConfirmation(t, f.a, ask, result, false)
	checkLifecycleLock(t, dir, false)

	ask, result = beginLifecycleConfirmation(t, f.a, func() error { return f.a.Resume(id) })
	checkLifecycleCost(t, ask, 5)
	endLifecycleConfirmation(t, f.a, ask, result, true)
	view := f.a.CurrentSession()
	if view.ID != id || view.Wq != 24576 || view.Model != "lifecycle-model" {
		t.Errorf("resumed session = %+v, want the target with recorded Wq and current model", view)
	}
	checkLifecycleReplay(t, view.Events)
	checkLifecycleLock(t, initial.Dir, false)
	checkLifecycleLock(t, dir, true)
	if err := f.a.Submit(agent.Input{Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f.a)
	req := <-f.turns
	if req.MaxTokens != 3072 || len(req.Messages) != 6 || req.Messages[0].Content != "recorded head" || req.Messages[4].ToolCallID != "missing" {
		t.Errorf("first resumed request has incorrect budget, head or replay: %+v", req)
	}
}

func createLifecycleHistory(t *testing.T, workspace string) *session.Session {
	t.Helper()
	log, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLifecycleLog(t, log) })
	start := &core.SessionStart{Model: "old-model", W: 32768, Wq: 24576, Ceiling: 24576}
	start.Head = "recorded head"
	start.RequestSettings = &core.RequestSettings{MaxTokens: 3072}
	for _, event := range []core.Event{
		start,
		&core.User{Text: "old request"},
		&core.Assistant{ToolCalls: []core.ToolCall{
			{ID: "finished", Name: "read", Arguments: "{}"}, {ID: "missing", Name: "bash", Arguments: "{}"},
		}},
		&core.ToolResult{CallID: "finished", Text: "recorded result"},
	} {
		if err := log.Append(event); err != nil {
			t.Fatal(err)
		}
	}
	return log
}

func checkLifecycleReplay(t *testing.T, events []core.Event) {
	t.Helper()
	var results []*core.ToolResult
	var warning bool
	for _, event := range events {
		switch v := event.(type) {
		case *core.ToolResult:
			results = append(results, v)
		case *core.Trace:
			warning = warning || v.Kind == "warn" && strings.Contains(v.Text, "old-model") &&
				strings.Contains(v.Text, "lifecycle-model")
		}
	}
	if len(results) != 2 || results[0].Text != "recorded result" ||
		results[1].CallID != "missing" || !results[1].IsError ||
		results[1].Text != "interrupted before completion; the command may or may not have run" {
		t.Errorf("unexpected replay tool results: %+v", results)
	}
	if !warning {
		t.Error("replayed log lacks the model change warning")
	}
}

func TestLifecycleReload(t *testing.T) {
	f := startLifecycle(t)
	path := lifecycleSessions(t, f.workspace)[0].Dir
	before := lifecycleLog(t, path)
	head := filepath.Join(f.workspace, "AGENTS.md")
	putFile(t, head, "too large")
	checkLifecycleError(t, f.a.Reload(), "cap")
	putFile(t, head, "changed instructions")
	setStartupConfig(t, f.url, "reasoning = \"budget\"\n")
	checkLifecycleError(t, f.a.Reload(), "reasoning")
	setStartupRequestConfig(t, f.url, "", 8192, nil)
	checkLifecycleError(t, f.a.Reload(), "ceiling")
	setStartupRequestConfig(t, f.url, "", 24576, nil)

	ask, result := beginLifecycleConfirmation(t, f.a, f.a.Reload)
	checkLifecycleCost(t, ask, 2)
	if logs := lifecycleLog(t, path); logs != before {
		t.Error("reload wrote to the log before confirmation")
	}
	endLifecycleConfirmation(t, f.a, ask, result, false)
	if logs := lifecycleLog(t, path); logs != before {
		t.Error("failed or denied reload wrote to the log")
	}

	ask, result = beginLifecycleConfirmation(t, f.a, f.a.Reload)
	checkLifecycleCost(t, ask, 2)
	endLifecycleConfirmation(t, f.a, ask, result, true)
	if logs := lifecycleLog(t, path); !strings.Contains(logs, "changed instructions") {
		t.Error("accepted reload did not persist the rebuilt head")
	}
	if err := f.a.Submit(agent.Input{Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f.a)
	req := <-f.turns
	if req.MaxTokens != 3072 || !strings.Contains(req.Messages[0].Content, "changed instructions") {
		t.Errorf("first request after reload did not use the rebuilt head: %+v", req)
	}
}

func TestLifecycleRejectsActiveTurn(t *testing.T) {
	f := startLifecycle(t)
	if err := f.a.Submit(agent.Input{Text: "blocked generation"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.a.Interrupt)
	wait, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case event := <-f.a.Events():
			if state, ok := event.(agent.State); ok && state.Activity == "generating" {
				_, err := f.a.New()
				checkLifecycleError(t, err, "busy")
				checkLifecycleError(t, f.a.Resume("irrelevant"), "busy")
				checkLifecycleError(t, f.a.Reload(), "busy")
				f.a.Interrupt()
				break
			}
			if done, ok := event.(agent.Done); ok {
				if done.Reason != agent.UserInterrupt {
					t.Errorf("turn ended with %s", done.Reason)
				}
				return
			}
		case <-wait.Done():
			t.Fatal("turn never started")
		}
	}
}

type lifecycleFixture struct {
	diagnostics *bytes.Buffer
	a           *agent.Agent
	window      *atomic.Int64
	turns       chan turnRequest
	workspace   string
	url         string
}

func startLifecycle(t *testing.T) lifecycleFixture {
	t.Helper()
	f := lifecycleFixture{workspace: t.TempDir(), window: &atomic.Int64{}, turns: make(chan turnRequest, 2)}
	f.window.Store(32768)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", fmt.Sprintf(`{"model_alias":"lifecycle-model","model_ftype":"IQ4_XS","default_generation_settings":{"n_ctx":%d}}`, f.window.Load()))
		case "/apply-template":
			renderHeadFixture(t, w, r, lifecyclePromptCount)
		case "/tokenize":
			prefillStartupTokensForLifecycle(t, w, r)
		case "/v1/chat/completions":
			streamLifecycleFixture(t, w, r, f.turns)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	f.url = server.URL
	setStartupConfig(t, server.URL)
	putStartupSkill(t, filepath.Join(f.workspace, ".mu", "skills"), "stats", "---\ndescription: Reserved guide\n---\n")
	f.diagnostics = &bytes.Buffer{}
	a, _, err := startWithDiagnostics(t.Context(), f.workspace, f.diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	f.a = a

	return f
}

func lifecyclePromptCount(r headRequest) int {
	switch {
	case strings.Contains(r.Messages[0].Content, "too large"):
		return 3000
	case strings.Contains(r.Messages[0].Content, "changed instructions"):
		return 5
	case r.Messages[0].Content == "recorded head":
		for _, message := range r.Messages {
			if message.ToolCallID == "missing" {
				return 5
			}
		}
		return 4
	default:
		return 3
	}
}

func prefillStartupTokensForLifecycle(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var req struct {
		Content string `json:"content"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	count := 1
	if rendered, ok := strings.CutPrefix(req.Content, "rendered:"); ok {
		var err error
		count, err = strconv.Atoi(rendered)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	tokens := strings.TrimSuffix(strings.Repeat(`{"id":1,"piece":"x"},`, count), ",")
	writeResponse(t, w, "application/json", `{"tokens":[`+tokens+`]}`)
}

func streamLifecycleFixture(t *testing.T, w http.ResponseWriter, r *http.Request, turns chan<- turnRequest) {
	t.Helper()
	req, ok := readTurnRequest(w, r)
	if !ok {
		return
	}
	const finish = "data: " + `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}` + "\n\n"
	const timing = "data: " + `{"timings":{"prompt_n":20,"prompt_ms":2000,"prompt_per_second":10}}` + "\n\n"
	if isStartupProbe(req.Messages) {
		writeResponse(t, w, "text/event-stream", finish+timing+"data: [DONE]\n\n")
		return
	}
	if req.Messages[len(req.Messages)-1].Content == "blocked generation" {
		<-r.Context().Done()
		return
	}
	turns <- req
	writeResponse(t, w, "text/event-stream", finish+timing+"data: [DONE]\n\n")
}

func beginLifecycleConfirmation(t *testing.T, a *agent.Agent, action func() error) (agent.Ask, <-chan error) {
	t.Helper()
	done := make(chan error, 1)
	t.Cleanup(a.Interrupt)
	go func() { done <- action() }()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case event := <-a.Events():
			if ask, ok := event.(agent.Ask); ok {
				if ask.Kind != agent.Confirm {
					t.Fatalf("confirmation kind = %q", ask.Kind)
				}
				return ask, done
			}
		case err := <-done:
			t.Fatalf("returned before confirmation: %v", err)
		case <-timeout.C:
			t.Fatal("confirmation not received")
		}
	}
}

func endLifecycleConfirmation(t *testing.T, a *agent.Agent, ask agent.Ask, done <-chan error, allow bool) {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	select {
	case ask.Reply <- agent.Answer{Allow: allow}:
	case <-timeout.C:
		t.Fatal("answer was not accepted")
	}
	for {
		select {
		case <-a.Events():
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		case <-timeout.C:
			t.Fatal("operation did not finish")
		}
	}
}

func checkLifecycleCost(t *testing.T, ask agent.Ask, tokens int) {
	t.Helper()
	if !strings.Contains(ask.Message, fmt.Sprintf("%d tok", tokens)) ||
		!strings.Contains(ask.Message, fmt.Sprintf("%.1f", float64(tokens)/10)) {
		t.Errorf("confirmation %q lacks %d tokens and their cost at 10 tokens/s", ask.Message, tokens)
	}
}

func lifecycleSessions(t *testing.T, workspace string) []session.Info {
	t.Helper()
	list, err := session.List(workspace)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func checkLifecycleError(t *testing.T, err error, fragment string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("error = %v, want %q", err, fragment)
	}
}

func lifecycleLog(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func checkLifecycleLock(t *testing.T, dir string, held bool) {
	t.Helper()
	log, err := session.Open(dir)
	if held {
		if log != nil {
			closeLifecycleLog(t, log)
		}
		checkLifecycleError(t, err, "held")
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

func closeLifecycleLog(t *testing.T, log *session.Session) {
	t.Helper()
	if err := log.Close(); err != nil {
		t.Error(err)
	}
}
