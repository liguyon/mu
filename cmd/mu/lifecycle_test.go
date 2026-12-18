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
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
	"github.com/liguyon/mu/internal/ui"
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
	list, _, err := f.a.Sessions(t.Context())
	if err != nil || len(list) != 2 || list[1].ID != filepath.Base(initial.Dir) || list[1].FirstUserLine != "old history" ||
		list[1].StartedAt.IsZero() || list[1].Model != fixtureModelID {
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
	checkFinalSession(t, f.a, list[0].ID, 3, 3)
}

func TestLifecycleSwitchModel(t *testing.T) {
	rt, requests := startSwitchLifecycle(t, nil)
	a := rt.agent
	previous := a.CurrentSession()
	before := requests.Load()
	noop, err := a.SwitchModel(t.Context(), previous.ModelID)
	if err != nil || noop.Committed || requests.Load() != before {
		t.Fatalf("active ID switch = %+v, %v, requests = %d to %d", noop, err, before, requests.Load())
	}
	switched, err := a.SwitchModel(t.Context(), otherModelID)
	if err != nil || !switched.Committed || switched.View.ID == previous.ID {
		t.Fatalf("switch = %+v, %v", switched, err)
	}
	checkSwitchedSession(t, switched.View)
	checkResumeWriterAvailable(t, rt.workspace, previous.ID)
	estimate, err := a.EstimatePrefill(t.Context(), nil, core.Request{})
	if err != nil || estimate.Tokens != 1 || estimate.Seconds == nil || *estimate.Seconds != 1.0/40 {
		t.Fatalf("target estimate = %+v, %v; want one token at 40 tokens/s", estimate, err)
	}

	fresh, err := a.New(t.Context())
	if err != nil || !fresh.Committed || fresh.View.ID == switched.View.ID {
		t.Fatalf("new after switch = %+v, %v", fresh, err)
	}
	checkSwitchedSession(t, fresh.View)
	ask, result := beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Reload(t.Context()) })
	endLifecycleConfirmation(t, a, ask, result, true)
	current := a.CurrentSession()
	checkSwitchedSession(t, current)
	if current.ID != fresh.View.ID {
		t.Fatalf("reload changed the session ID to %q", current.ID)
	}
	ask, result = beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) {
		return a.Resume(t.Context(), previous.ID)
	})
	if ask.Message != "Resume session? Re-prefill cost: 1 tok" {
		t.Errorf("resume used a prefill rate from the active model: %q", ask.Message)
	}
	endLifecycleConfirmation(t, a, ask, result, true)
	if restored := a.CurrentSession(); restored.ID != previous.ID || restored.ModelID != fixtureModelID {
		t.Fatalf("previous session did not resume: %+v", restored)
	}
}

func TestLifecycleSwitchPreparationFailure(t *testing.T) {
	rt, _ := startSwitchLifecycle(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "target failed validation", http.StatusServiceUnavailable)
	})
	previous := rt.agent.CurrentSession()
	outcome, err := rt.agent.SwitchModel(t.Context(), otherModelID)
	checkLifecycleFailure(t, outcome, err, "target failed validation")
	checkSwitchUncommitted(t, rt, previous.ID)
}

func TestLifecycleSwitchCancellation(t *testing.T) {
	started := make(chan struct{})
	rt, _ := startSwitchLifecycle(t, func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})
	a := rt.agent
	previous := a.CurrentSession()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan lifecycleResult, 1)
	go func() {
		outcome, err := a.SwitchModel(ctx, otherModelID)
		done <- lifecycleResult{outcome: outcome, err: err}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("target preparation never started")
	}
	checkLifecycleError(t, a.Submit(agent.Input{Text: "busy"}), "busy")
	_, err := a.New(t.Context())
	checkLifecycleError(t, err, "busy")
	a.Interrupt()
	select {
	case result := <-done:
		if !errors.Is(result.err, context.Canceled) || result.outcome.Committed {
			t.Fatalf("canceled switch = %+v, %v", result.outcome, result.err)
		}
	case <-ctx.Done():
		t.Fatal("canceled switch did not finish")
	}
	checkSwitchUncommitted(t, rt, previous.ID)
}

func TestLifecycleSwitchCleanupError(t *testing.T) {
	rt, _ := startSwitchLifecycle(t, nil)
	a := rt.agent
	lock := filepath.Join(lifecycleSessions(t, rt.workspace)[0].Dir, "session.lock")
	if err := os.Rename(lock, lock+".original"); err != nil {
		t.Fatal(err)
	}
	putFile(t, lock, "replacement lock")
	outcome, err := a.SwitchModel(t.Context(), otherModelID)
	checkLifecycleError(t, err, "was replaced before release")
	if !outcome.Committed || a.CurrentSession().ID != outcome.View.ID {
		t.Fatalf("switch with cleanup error = %+v, active = %+v", outcome, a.CurrentSession())
	}
	checkSwitchedSession(t, outcome.View)
}

func checkSwitchedSession(t *testing.T, view agent.SessionView) {
	t.Helper()
	start, ok := view.Events[0].(*core.SessionStart)
	if !ok || start.Model != otherModelID || view.ModelID != otherModelID || view.Model != "target alias" ||
		view.Wq != 24576 || view.PromptCap != ctxmgr.NewBudget(24576).PromptCap {
		t.Fatalf("target session = %+v, start = %+v", view, start)
	}
	checkToolNames(t, view.ToolNames, []string{"read", "glob"})
}

func checkSwitchUncommitted(t *testing.T, rt *startupRuntime, previous string) {
	t.Helper()
	if count := len(lifecycleSessions(t, rt.workspace)); count != 1 || rt.agent.CurrentSession().ID != previous {
		t.Fatalf("uncommitted switch left %d sessions, active %q", count, rt.agent.CurrentSession().ID)
	}
}

func startSwitchLifecycle(t *testing.T, targetProps http.HandlerFunc) (*startupRuntime, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		id := r.URL.Query().Get("model")
		if r.Method == http.MethodPost {
			var body struct {
				Model string `json:"model"`
			}
			if err := json.UnmarshalRead(r.Body, &body); err != nil {
				t.Error(err)
				http.Error(w, "invalid body", http.StatusBadRequest)
				return
			}
			id = body.Model
		}
		alias, window, rate := fixtureModelAlias, 16384, 10
		switch id {
		case fixtureModelID:
		case otherModelID:
			alias, window, rate = "target alias", 24576, 40
		default:
			t.Errorf("unexpected model ID %q for %s", id, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/props":
			if id == otherModelID && targetProps != nil {
				targetProps(w, r)
				return
			}
			writeResponse(t, w, "application/json", fmt.Sprintf(`{"model_alias":%q,"default_generation_settings":{"n_ctx":%d}}`, alias, window))
		case "/apply-template":
			writeResponse(t, w, "application/json", `{"prompt":"fixture"}`)
		case "/tokenize":
			writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
		case "/v1/chat/completions":
			finish := fmt.Sprintf("data: "+`{"choices":[{"index":0,"finish_reason":"length"}],"timings":{"prompt_n":20,"prompt_per_second":%d}}`+"\n\ndata: [DONE]\n\n", rate)
			writeResponse(t, w, "text/event-stream", finish)
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(routerFixture(t, handler, fixtureModelID, otherModelID))
	t.Cleanup(srv.Close)
	cfg := setStartupRequestConfig(t, srv.URL, "", 32768, nil)
	putFile(t, cfg, fmt.Sprintf("server_url = %q\nceiling = 32768\nmodel = %q\n", srv.URL, fixtureModelID))
	selection, err := tool.ParseSelection("glob,read")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := activateTestRuntime(t.Context(), t.TempDir(), io.Discard, selection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, rt) })
	return rt, &requests
}

func checkNewHeadReport(t *testing.T, f lifecycleFixture) {
	t.Helper()
	startupDiagnostics := f.diagnostics.String()
	if strings.Contains(startupDiagnostics, "Session head (") || !strings.Contains(startupDiagnostics, "shadowed by built-in /stats") {
		t.Fatalf("unexpected startup diagnostics: %q", startupDiagnostics)
	}
	outcome, err := f.a.New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Committed || outcome.View.ID != f.a.CurrentSession().ID {
		t.Fatalf("unexpected new outcome: %+v", outcome)
	}
	report := outcome.HeadReport
	if !strings.HasPrefix(report, "Session head (core 3, schemas 0, user content 0, total 3, cap ") ||
		!strings.Contains(report, "user allowance") {
		t.Errorf("unexpected head report: %q", report)
	}
	if got := f.diagnostics.String(); got != startupDiagnostics {
		t.Errorf("interactive operation changed startup diagnostics: %q", got)
	}
}

func checkFinalSession(t *testing.T, a *agent.Agent, id string, tokens, headTotal int) (agent.SessionView, *agent.PrefillEstimate) {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	view, estimate := a.FinalSession()
	if view.ID != id {
		t.Errorf("final session = %q, want %q", view.ID, id)
	}
	if estimate == nil || estimate.Tokens != tokens || estimate.Seconds == nil || *estimate.Seconds != float64(tokens)/10 {
		t.Errorf("final estimate = %+v, want %d tokens at 10 tokens/s", estimate, tokens)
	}
	if d := view.HeadDiagnostics; (d == nil && headTotal != 0) || (d != nil && d.Total != headTotal) {
		t.Errorf("final head diagnostics = %+v, want total %d", d, headTotal)
	}
	return view, estimate
}

func TestLifecycleResume(t *testing.T) {
	f := startLifecycle(t)
	initial := lifecycleSessions(t, f.workspace)[0]
	target := createLifecycleHistory(t, f.workspace)
	dir := target.Directory()
	id := filepath.Base(dir)
	outcome, err := f.a.Resume(t.Context(), id)
	checkLifecycleFailure(t, outcome, err, "held")
	if closeErr := target.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	f.window.Store(16384)
	outcome, err = f.a.Resume(t.Context(), id)
	checkLifecycleFailure(t, outcome, err, "24576")
	checkLifecycleLock(t, dir, false)
	f.window.Store(32768)

	ask, result := beginLifecycleConfirmation(t, f.a, func() (agent.SessionOutcome, error) { return f.a.Resume(t.Context(), id) })
	checkLifecycleCost(t, ask, 7)
	outcome, err = f.a.New(t.Context())
	checkLifecycleFailure(t, outcome, err, "busy")
	checkLifecycleError(t, f.a.Submit(agent.Input{Text: "blocked"}), "busy")
	if current := f.a.CurrentSession(); current.ID != filepath.Base(initial.Dir) {
		t.Errorf("switched before confirmation: %+v", current)
	}
	if got := strings.Count(lifecycleLog(t, dir), "\n"); got != 6 {
		t.Errorf("target changed before confirmation: %d records", got)
	}
	endLifecycleConfirmation(t, f.a, ask, result, false)
	checkLifecycleLock(t, dir, false)

	ask, result = beginLifecycleConfirmation(t, f.a, func() (agent.SessionOutcome, error) { return f.a.Resume(t.Context(), id) })
	checkLifecycleCost(t, ask, 7)
	endLifecycleConfirmation(t, f.a, ask, result, true)
	view := f.a.CurrentSession()
	if view.ID != id || view.Wq != 24576 || view.Model != "lifecycle-model" {
		t.Errorf("resumed session = %+v, want the target with recorded Wq and current model", view)
	}
	checkLifecycleReplay(t, view.Events)
	checkLifecycleLock(t, initial.Dir, false)
	checkLifecycleLock(t, dir, true)
	before := lifecycleLog(t, dir)
	final, estimate := checkFinalSession(t, f.a, id, 7, 0)
	var report bytes.Buffer
	if err := reportSessionExit(&report, final, estimate, nil); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(report.String(), "\n")
	if got := strings.Fields(lines[1]); len(got) != 3 || got[2] != "2" {
		t.Errorf("fold count line = %q, want count 2", lines[1])
	}
	if after := lifecycleLog(t, dir); after != before {
		t.Error("exit summary changed the session log")
	}
	f.failRender.Store(true)
	failed, unavailable := f.a.FinalSession()
	if failed.ID != id || unavailable != nil {
		t.Errorf("failed render returned ID %q and estimate %+v, want ID %q and no estimate", failed.ID, unavailable, id)
	}
}

func TestLifecycleFork(t *testing.T) {
	server, requests := serveStartupRequests(t, "", 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	workspace := t.TempDir()
	runtime, err := activateTestRuntime(t.Context(), workspace, io.Discard, tool.AllSelection())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, runtime) })
	a, log := runtime.agent, runtime.resolver.log
	sourceID, sourceDir := a.CurrentSession().ID, log.Directory()
	artifact, err := log.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	const artifactText = "retained artifact"
	if writeErr := log.WriteArtifact(artifact, []byte(artifactText+"\n")); writeErr != nil {
		t.Fatal(writeErr)
	}
	for _, event := range []core.Event{
		&core.Trace{Kind: "setup", Text: "record before the first prompt"},
		&core.User{Text: "first request", ArtifactID: artifact},
		&core.Assistant{Content: "first answer"},
		&core.User{Text: "second request"},
		&core.Assistant{Content: "second answer"},
	} {
		if appendErr := log.Append(event); appendErr != nil {
			t.Fatal(appendErr)
		}
	}
	archive := filepath.Dir(sourceDir)
	for id, contents := range map[string]string{
		"broken-session": "{bad}\n",
		"torn-session":   "{\"type\":\"session_start\",\"model\":\"torn-model\"}\n{",
	} {
		dir := filepath.Join(archive, id)
		if mkdirErr := os.Mkdir(dir, 0o700); mkdirErr != nil {
			t.Fatal(mkdirErr)
		}
		if writeErr := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(contents), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	original := lifecycleLog(t, sourceDir)
	drainLifecycleRequests(requests)

	m, _ := ui.New(a, ui.FooterInfo{}, nil).Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	driver := slashSkillFixture{t: t, a: a, m: m}
	driver.submit("/fork")
	if view := driver.m.View().Content; !strings.Contains(view, "› Turn 2 · second request") ||
		!strings.Contains(view, "Turn 1 · first request") || !strings.Contains(view, `warn: session "broken-session"`) ||
		!strings.Contains(view, "events.jsonl:1:") {
		t.Fatalf("fork picker lost the recorded prompts: %q", view)
	}
	cmd := driver.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("fork picker did not schedule a fork")
	}
	driver.applyCommand(runSlashCommand(cmd))
	fork := a.CurrentSession()
	if fork.ID == sourceID {
		t.Fatalf("/fork kept the source active: %q", driver.m.View().Content)
	}
	forkDir := filepath.Join(filepath.Dir(sourceDir), fork.ID)
	provenance := "Forked from session " + sourceID + " before turn 2"
	checkLifecycleLock(t, sourceDir, false)
	checkLifecycleLock(t, forkDir, true)
	checkForkTrace(t, fork.Events, 4, provenance)
	checkLifecycleForkView(t, &driver, provenance)
	if len(requests) != 0 || lifecycleLog(t, sourceDir) != original || len(lifecycleSessions(t, workspace)) != 3 {
		t.Fatal("fork contacted the model, modified the source, or published the wrong number of sessions")
	}
	if resolved := runtime.resolver.ArtifactPath(artifact); resolved != filepath.Join(forkDir, "artifacts", artifact) {
		t.Fatalf("artifact resolves to %q outside fork %q", resolved, forkDir)
	}
	read := tool.New(workspace, runtime.resolver).Run(t.Context(), core.ToolCall{
		Name: "read", Arguments: fmt.Sprintf(`{"path":"@%s"}`, artifact),
	})
	if read.IsError || !strings.Contains(read.Raw, artifactText) {
		t.Fatalf("read @%s in fork = %+v", artifact, read)
	}

	driver.submit("/resume ")
	if view := driver.m.View().Content; !strings.Contains(view, `warn: session "broken-session"`) ||
		!strings.Contains(view, "events.jsonl:1:") || !strings.Contains(view, "torn-model") ||
		!strings.Contains(view, "first request") {
		t.Fatalf("resume picker omitted available sessions or the corrupt log warning: %q", view)
	}
	driver.key(tea.KeyPressMsg{Code: tea.KeyEscape})
	resumeLifecycleSession(t, &driver, sourceID)
	checkLifecycleLock(t, forkDir, false)
	checkLifecycleLock(t, sourceDir, true)
	if resumed := lifecycleLog(t, sourceDir); !strings.HasPrefix(resumed, original) || a.CurrentSession().ID != sourceID {
		t.Fatal("original session did not resume with its full log")
	}
	for _, text := range []string{"first request", "first answer", "second request", "second answer"} {
		if !strings.Contains(driver.m.View().Content, text) {
			t.Errorf("resumed source transcript is missing %q", text)
		}
	}
	resumeLifecycleSession(t, &driver, fork.ID)
	if a.CurrentSession().ID != fork.ID {
		t.Fatal("could not reopen the fork through /resume")
	}
	checkLifecycleForkView(t, &driver, provenance)
	drainLifecycleRequests(requests)

	nested, err := a.Fork(t.Context(), fork.ID, 2)
	if err != nil || !nested.Committed {
		t.Fatalf("nested fork = %+v, %v", nested, err)
	}
	checkForkTrace(t, nested.View.Events, 2, "Forked from session "+fork.ID+" before turn 1")
	if !reflect.DeepEqual(nested.View.Events[1], &core.Trace{Kind: "setup", Text: "record before the first prompt"}) {
		t.Fatalf("nested fork setup = %#v", nested.View.Events[1])
	}
	nestedDir := filepath.Join(filepath.Dir(sourceDir), nested.View.ID)
	checkLifecycleLock(t, forkDir, false)
	checkLifecycleLock(t, nestedDir, true)
	if len(requests) != 0 || len(lifecycleSessions(t, workspace)) != 4 {
		t.Fatal("nested fork contacted the model or published the wrong number of sessions")
	}
}

func checkLifecycleForkView(t *testing.T, driver *slashSkillFixture, provenance string) {
	t.Helper()
	view := driver.m.View().Content
	if !strings.Contains(view, "first request") || !strings.Contains(view, "first answer") ||
		!strings.Contains(view, provenance) || strings.Contains(view, "second request") || strings.Contains(view, "second answer") {
		t.Fatalf("fork transcript does not match the retained prefix: %q", view)
	}
}

func checkForkTrace(t *testing.T, events []core.Event, index int, text string) {
	t.Helper()
	if len(events) != index+1 {
		t.Fatalf("fork retained %d records, want %d", len(events), index+1)
	}
	if trace, ok := events[index].(*core.Trace); !ok || *trace != (core.Trace{Kind: "fork", Text: text}) {
		t.Fatalf("fork trace = %#v, want %q", events[index], text)
	}
}

func TestStartResumedRuntimeLookup(t *testing.T) {
	f := startLifecycle(t)
	initial := f.a.CurrentSession().ID
	probes := f.probes.Load()
	if _, err := startResumedRuntime(t.Context(), f.workspace, initial); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("idle writer contention = %v", err)
	}
	if _, err := startResumedRuntime(t.Context(), f.workspace, "unknown"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown ID = %v", err)
	}
	if f.probes.Load() != probes {
		t.Fatal("lookup failures reached the model probe")
	}
	if err := f.a.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := startResumedRuntime(t.Context(), f.workspace, initial)
	if err != nil {
		t.Fatal(err)
	}
	if operationErr := reopened.agent.Close(); operationErr != nil {
		t.Fatal(operationErr)
	}

	if got := len(lifecycleSessions(t, f.workspace)); got != 1 {
		t.Errorf("session count = %d, want 1", got)
	}
}

func TestStartResumedRuntime(t *testing.T) {
	f := startLifecycle(t)

	target := createLifecycleHistory(t, f.workspace)
	dir := target.Directory()
	id := filepath.Base(dir)
	artifact, err := target.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	artifactPath := target.ArtifactPath(artifact)
	closeLifecycleLog(t, target)
	f.window.Store(16384)
	_, err = startResumedRuntime(t.Context(), f.workspace, id)
	checkLifecycleError(t, err, "24576")
	checkLifecycleLock(t, dir, false)
	f.window.Store(32768)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runtime, err := startResumedRuntime(ctx, f.workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := runtime.agent.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	view := runtime.agent.CurrentSession()
	if view.ID != id || runtime.window != 24576 || runtime.model != "lifecycle-model" || runtime.quant != "IQ4_XS" {
		t.Errorf("unexpected resumed runtime metadata: %s %d %s %s", view.ID, runtime.window, runtime.model, runtime.quant)
	}
	if got := runtime.resolver.ArtifactPath(artifact); got != artifactPath {
		t.Errorf("artifact path = %q, want %q", got, artifactPath)
	}
	checkLifecycleReplay(t, view.Events)
	checkLifecycleLock(t, dir, true)
	if operationErr := runtime.agent.Submit(agent.Input{Text: "continue"}); operationErr != nil {
		t.Fatal(operationErr)
	}
	finishTurn(t, runtime.agent)
	req := <-f.turns
	if req.MaxTokens != 3072 || len(req.Tools) != 1 || req.Tools[0].Function.Name != "read" ||
		len(req.Messages) != 6 || req.Messages[0].Content != "recorded head" || req.Messages[1].Content != "old request" ||
		req.Messages[3].Content != "folded result" || req.Messages[4].ToolCallID != "missing" || req.Messages[5].Content != "continue" {
		t.Errorf("unexpected resumed request: %+v", req)
	}

	if operationErr := runtime.agent.Close(); operationErr != nil {
		t.Fatal(operationErr)
	}
	reopened, err := startResumedRuntime(ctx, f.workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	checkLifecycleReplay(t, reopened.agent.CurrentSession().Events)
	if operationErr := reopened.agent.Close(); operationErr != nil {
		t.Fatal(operationErr)
	}
	if got := len(lifecycleSessions(t, f.workspace)); got != 2 {
		t.Errorf("session count = %d, want 2", got)
	}
}

func createLifecycleHistory(t *testing.T, workspace string) *session.Session {
	t.Helper()
	log, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLifecycleLog(t, log) })
	start := &core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: fixtureModelID, W: 32768, Wq: 24576, Ceiling: 24576}
	start.Head = "recorded head"
	start.ToolSchemas = []core.ToolSchema{{Name: "read", Parameters: map[string]any{"type": "object"}}}
	start.RequestSettings = &core.RequestSettings{MaxTokens: 3072}
	for _, event := range []core.Event{
		start,
		&core.User{Text: "old request"},
		&core.Assistant{ToolCalls: []core.ToolCall{
			{ID: "finished", Name: "glob", Arguments: "{}"}, {ID: "missing", Name: "bash", Arguments: "{}"},
		}},
		&core.ToolResult{CallID: "finished", Text: "recorded result"},
		&core.Fold{Masks: []core.Mask{{EventIndex: 3, Text: "first fold"}}},
		&core.Fold{Masks: []core.Mask{{EventIndex: 3, Text: "folded result"}}},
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
	for _, event := range events {
		if v, ok := event.(*core.ToolResult); ok {
			results = append(results, v)
		}
	}
	if len(results) != 2 || results[0].Text != "recorded result" ||
		results[1].CallID != "missing" || !results[1].IsError ||
		results[1].Text != "interrupted before completion; the command may or may not have run" {
		t.Errorf("unexpected replay tool results: %+v", results)
	}
}

func TestLifecycleReload(t *testing.T) {
	f := startLifecycle(t)
	path := lifecycleSessions(t, f.workspace)[0].Dir
	before := lifecycleLog(t, path)
	head := filepath.Join(f.workspace, "AGENTS.md")
	putFile(t, head, "too large")
	outcome, err := f.a.Reload(t.Context())
	checkLifecycleFailure(t, outcome, err, "cap")
	putFile(t, head, "changed instructions")
	setStartupRequestConfig(t, f.url, "", 8192, nil)
	outcome, err = f.a.Reload(t.Context())
	checkLifecycleFailure(t, outcome, err, "ceiling")
	setStartupRequestConfig(t, f.url, "budget", 24576, nil)

	ask, result := beginLifecycleConfirmation(t, f.a, func() (agent.SessionOutcome, error) { return f.a.Reload(t.Context()) })
	checkLifecycleCost(t, ask, 2)
	if logs := lifecycleLog(t, path); logs != before {
		t.Error("reload wrote to the log before confirmation")
	}
	endLifecycleConfirmation(t, f.a, ask, result, false)
	if logs := lifecycleLog(t, path); logs != before {
		t.Error("failed or denied reload wrote to the log")
	}

	ask, result = beginLifecycleConfirmation(t, f.a, func() (agent.SessionOutcome, error) { return f.a.Reload(t.Context()) })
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
	if req.MaxTokens != 2048 || !strings.Contains(req.Messages[0].Content, "changed instructions") {
		t.Errorf("first request after reload did not use the rebuilt head: %+v", req)
	}
	checkFinalSession(t, f.a, filepath.Base(path), 5, 5)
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
			if state, ok := event.(agent.State); ok && state.Phase == agent.ActivityGenerating {
				outcome, err := f.a.New(t.Context())
				checkLifecycleFailure(t, outcome, err, "busy")
				outcome, err = f.a.Resume(t.Context(), "irrelevant")
				checkLifecycleFailure(t, outcome, err, "busy")
				outcome, err = f.a.Reload(t.Context())
				checkLifecycleFailure(t, outcome, err, "busy")
				outcome, err = f.a.Fork(t.Context(), f.a.CurrentSession().ID, 1)
				checkLifecycleFailure(t, outcome, err, "busy")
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
	failRender  *atomic.Bool
	diagnostics *bytes.Buffer
	a           *agent.Agent
	window      *atomic.Int64
	probes      *atomic.Int64
	turns       chan turnRequest
	workspace   string
	url         string
	footer      ui.FooterInfo
}

func startLifecycle(t *testing.T) lifecycleFixture {
	t.Helper()
	f := lifecycleFixture{failRender: &atomic.Bool{}, workspace: t.TempDir(), window: &atomic.Int64{}, probes: &atomic.Int64{}, turns: make(chan turnRequest, 2)}
	f.window.Store(32768)
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			f.probes.Add(1)
			writeResponse(t, w, "application/json", fmt.Sprintf(`{"model_alias":"lifecycle-model","model_ftype":"IQ4_XS","default_generation_settings":{"n_ctx":%d}}`, f.window.Load()))
		case "/apply-template":
			if f.failRender.Load() {
				http.Error(w, "render failed", http.StatusBadRequest)
				return
			}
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
	a, info, _, err := activateTestInteractive(t.Context(), f.workspace, f.diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	f.a, f.footer = a, info
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})

	return f
}

func lifecyclePromptCount(r headRequest) int {
	switch {
	case strings.Contains(r.Messages[0].Content, "too large"):
		return 3000
	case strings.Contains(r.Messages[0].Content, "changed instructions"):
		return 5
	case r.Messages[0].Content == "recorded head":
		count := 4
		for _, message := range r.Messages {
			switch {
			case message.ToolCallID == "missing":
				count++
			case message.Content == "folded result":
				count += 2
			}
		}
		return count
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

type lifecycleResult struct {
	err     error
	outcome agent.SessionOutcome
}

func beginLifecycleConfirmation(t *testing.T, a *agent.Agent, action func() (agent.SessionOutcome, error)) (agent.Ask, <-chan lifecycleResult) {
	t.Helper()
	done := make(chan lifecycleResult, 1)
	t.Cleanup(a.Interrupt)
	go func() {
		outcome, err := action()
		done <- lifecycleResult{outcome: outcome, err: err}
	}()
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
		case result := <-done:
			t.Fatalf("returned before confirmation: %+v", result)
		case <-timeout.C:
			t.Fatal("confirmation not received")
		}
	}
}

func endLifecycleConfirmation(t *testing.T, a *agent.Agent, ask agent.Ask, done <-chan lifecycleResult, allow bool) {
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
		case result := <-done:
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.outcome.Committed != allow {
				t.Fatalf("committed = %v, want %v", result.outcome.Committed, allow)
			}
			if allow && result.outcome.View.ID != a.CurrentSession().ID {
				t.Errorf("outcome view = %q, want %q", result.outcome.View.ID, a.CurrentSession().ID)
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
	list, _, err := session.List(workspace)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func checkLifecycleFailure(t *testing.T, outcome agent.SessionOutcome, err error, fragment string) {
	t.Helper()
	checkLifecycleError(t, err, fragment)
	if outcome.Committed || outcome.View.ID != "" {
		t.Errorf("failed operation reported an active session: %+v", outcome)
	}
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

func TestSessionUICleanupFailureAfterCommit(t *testing.T) {
	for _, operation := range []string{"new", "resume"} {
		t.Run(operation, func(t *testing.T) {
			f := startLifecycle(t)
			previous := lifecycleSessions(t, f.workspace)[0].Dir
			m, _ := ui.New(f.a, f.footer, nil).Update(tea.WindowSizeMsg{Width: 240, Height: 45})
			driver := slashSkillFixture{t: t, a: f.a, m: m, turns: f.turns}
			driver.turn("previous conversation")
			<-f.turns

			var target string
			if operation == "resume" {
				log := createLifecycleHistory(t, f.workspace)
				target = log.Directory()
				closeLifecycleLog(t, log)
			}

			lock := filepath.Join(previous, "session.lock")
			if err := os.Rename(lock, lock+".original"); err != nil {
				t.Fatal(err)
			}
			putFile(t, lock, "replacement lock")

			want := []string{"was replaced before release", "Wq 16.0K", "Session head ("}
			switch operation {
			case "new":
				driver.submit("/new ")
				target = filepath.Join(filepath.Dir(previous), f.a.CurrentSession().ID)
			case "resume":
				resumeLifecycleSession(t, &driver, filepath.Base(target))
				want = []string{"was replaced before release", "Wq 24.0K", "old request"}
			}

			checkCommittedSessionUI(t, &driver, previous, target, want)
			req := driver.checkRequest("continue in active session")
			if operation == "resume" && (len(req.Tools) != 1 || req.Tools[0].Function.Name != "read") {
				t.Fatalf("turn after cleanup failure used the wrong tools: %v", req.Tools)
			}
		})
	}
}

func resumeLifecycleSession(t *testing.T, driver *slashSkillFixture, id string) {
	t.Helper()
	driver.submit("/resume ")
	list, _, err := driver.a.Sessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if list[0].ID != id {
		driver.key(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	cmd := driver.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("session picker did not schedule resume")
	}
	result := runSlashCommand(cmd)
	driver.m, _ = driver.m.Update(driver.readResumeAsk(result))
	driver.key(tea.KeyPressMsg{Code: 'y', Text: "y"})
	driver.applyCommand(result)
}

func checkCommittedSessionUI(t *testing.T, driver *slashSkillFixture, previous, target string, want []string) {
	t.Helper()
	view := driver.m.View().Content
	for _, fragment := range want {
		if !strings.Contains(view, fragment) {
			t.Errorf("active UI lacks %q in %q", fragment, view)
		}
	}
	if target == previous || driver.a.CurrentSession().ID != filepath.Base(target) ||
		strings.Contains(view, "previous conversation") {
		t.Fatalf("UI did not switch to the new active session: %q", view)
	}
	driver.turn("continue in active session")
	if !strings.Contains(lifecycleLog(t, target), "continue in active session") ||
		strings.Contains(lifecycleLog(t, previous), "continue in active session") {
		t.Error("following turn was logged to the wrong session")
	}
}

func TestLifecycleResumeSelection(t *testing.T) {
	server, requests := serveStartupRequests(t, "", 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	workspace := t.TempDir()
	runtime, err := activateTestRuntime(t.Context(), workspace, io.Discard, parseTestSelection(t, "read"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, runtime) })
	a := runtime.agent
	drainLifecycleRequests(requests)

	recorded := []core.ToolSchema{
		{Name: "glob", Description: "frozen glob", Parameters: map[string]any{"type": "object", "title": "Recorded glob"}},
		{Name: "read", Description: "frozen read", Parameters: map[string]any{"type": "object", "title": "Recorded read"}},
	}
	id := createToolSnapshot(t, workspace, []core.ToolSchema{{Name: "bash"}}, recorded)
	ask, result := beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Resume(t.Context(), id) })
	checkLifecycleSchemas(t, requests, recorded)
	endLifecycleConfirmation(t, a, ask, result, true)
	submitLifecycleTurn(t, a)
	checkLifecycleSchemas(t, requests, recorded)
	checkRuntimeClose(t, runtime)

	delegated, err := startResumedRuntime(t.Context(), workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, delegated) })
	a = delegated.agent
	submitLifecycleTurn(t, a)
	checkLifecycleSchemas(t, requests, recorded)

	checkReloadAppendFailure(t, delegated, id)
	drainLifecycleRequests(requests)
	submitLifecycleTurn(t, a)
	checkLifecycleSchemas(t, requests, recorded)

	before := len(a.CurrentSession().Events)
	ask, result = beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Reload(t.Context()) })
	if len(a.CurrentSession().Events) != before {
		t.Fatal("reload appended before confirmation")
	}
	drainLifecycleRequests(requests)
	endLifecycleConfirmation(t, a, ask, result, true)
	view := a.CurrentSession()
	checkToolNames(t, view.ToolNames, []string{"read", "glob"})
	trace, ok := view.Events[before].(*core.Trace)
	if !ok || trace.Head == nil {
		t.Fatal("reload did not append a head snapshot")
	}
	head := trace.Head
	if head.ToolSchemaHash == "" || head.ToolSchemas[1].Description == recorded[0].Description {
		t.Fatalf("reload did not persist current definitions and fingerprint: %+v", head)
	}

	unavailable := createToolSnapshot(t, workspace, []core.ToolSchema{{Name: "retired-tool"}}, nil)
	outcome, err := a.Resume(t.Context(), unavailable)
	checkLifecycleFailure(t, outcome, err, "retired-tool")
	_, err = startResumedRuntime(t.Context(), workspace, unavailable)
	checkLifecycleError(t, err, "retired-tool")
	if a.CurrentSession().ID != id || len(requests) != 0 {
		t.Fatal("unavailable tool changed the active session or reached prefill")
	}
	badLog := filepath.Join(workspace, ".mu", "sessions", unavailable)
	if strings.Count(lifecycleLog(t, badLog), "\n") != 1 {
		t.Fatal("unavailable target was modified")
	}

	legacy := createToolSnapshot(t, workspace, nil, nil)
	ask, result = beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Resume(t.Context(), legacy) })
	endLifecycleConfirmation(t, a, ask, result, true)
	all := []string{"read", "edit", "write", "bash", "grep", "glob"}
	checkToolNames(t, a.CurrentSession().ToolNames, all)
	submitLifecycleTurn(t, a)
	for len(requests) > 0 {
		request := <-requests
		if request.path != "/tokenize" {
			checkToolNames(t, wireToolNames(t, request.request.headRequest), all)
		}
	}
}

func checkReloadAppendFailure(t *testing.T, runtime *startupRuntime, id string) {
	t.Helper()
	a := runtime.agent
	before := a.CurrentSession()
	log, registry := runtime.resolver.log, runtime.resolver.registry
	ask, result := beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Reload(t.Context()) })
	path := filepath.Join(runtime.workspace, ".mu", "sessions", id, "events.jsonl")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Rename(path+".saved", path); err != nil {
			t.Error(err)
		}
	}()
	ask.Reply <- agent.Answer{Allow: true}
	select {
	case failed := <-result:
		checkLifecycleFailure(t, failed.outcome, failed.err, "events.jsonl")
	case <-time.After(5 * time.Second):
		t.Fatal("reload did not return after append failure")
	}
	view := a.CurrentSession()
	if view.ID != before.ID || len(view.Events) != len(before.Events) ||
		runtime.resolver.log != log || runtime.resolver.registry != registry {
		t.Fatal("failed reload append changed active session or resolver")
	}
	checkToolNames(t, view.ToolNames, before.ToolNames)
}

func TestLifecycleZeroTools(t *testing.T) {
	server, requests := serveStartupRequests(t, "", 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	workspace := t.TempDir()
	runtime, err := activateTestRuntime(t.Context(), workspace, io.Discard, tool.AllSelection())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, runtime) })
	a := runtime.agent
	drainLifecycleRequests(requests)

	fresh, err := a.NewWithSelection(t.Context(), parseTestSelection(t, "none"))
	if err != nil || !fresh.Committed {
		t.Fatalf("new without tools: %+v, %v", fresh, err)
	}
	id := fresh.View.ID
	dir := filepath.Join(workspace, ".mu", "sessions", id)
	if !strings.Contains(lifecycleLog(t, dir), `"tool_schemas":[]`) {
		t.Fatal("empty selection missing from stored head")
	}
	submitLifecycleTurn(t, a)
	checkLifecycleSchemas(t, requests, []core.ToolSchema{})
	if _, err := a.NewWithSelection(t.Context(), parseTestSelection(t, "glob")); err != nil {
		t.Fatal(err)
	}
	drainLifecycleRequests(requests)

	for _, action := range []func() (agent.SessionOutcome, error){
		func() (agent.SessionOutcome, error) { return a.Resume(t.Context(), id) },
		func() (agent.SessionOutcome, error) { return a.Reload(t.Context()) },
	} {
		ask, result := beginLifecycleConfirmation(t, a, action)
		checkLifecycleSchemas(t, requests, []core.ToolSchema{})
		endLifecycleConfirmation(t, a, ask, result, true)
		view := a.CurrentSession()
		if schemas := ctxmgr.Compile(view.Events).Tools; schemas == nil || len(schemas) != 0 {
			t.Fatalf("compiled selection = %#v", schemas)
		}
		submitLifecycleTurn(t, a)
		checkLifecycleSchemas(t, requests, []core.ToolSchema{})
	}
	checkRuntimeClose(t, runtime)
	if _, estimate := a.FinalSession(); estimate == nil {
		t.Fatal("final prefill estimate is unavailable")
	}
	checkLifecycleSchemas(t, requests, []core.ToolSchema{})
}

func createToolSnapshot(t *testing.T, workspace string, initial, latest []core.ToolSchema) string {
	t.Helper()
	log, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLifecycleLog(t, log)
	start := &core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: fixtureModelID, W: 32768, Ceiling: 16384, Wq: 16384}
	start.Head, start.ToolSchemas = "original head", initial
	if err := log.Append(start); err != nil {
		t.Fatal(err)
	}
	if latest != nil {
		head := &core.HeadSnapshot{Head: "latest head", ToolSchemas: latest}
		if err := log.Append(&core.Trace{Kind: "reload", Head: head}); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Base(log.Directory())
}

func drainLifecycleRequests(requests <-chan observedStartupRequest) {
	for len(requests) > 0 {
		<-requests
	}
}

func checkLifecycleSchemas(t *testing.T, requests <-chan observedStartupRequest, want []core.ToolSchema) {
	t.Helper()
	var observed int
	for len(requests) > 0 {
		req := <-requests
		if req.path == "/tokenize" {
			continue
		}
		observed++
		if req.request.Tools == nil || len(req.request.Tools) != len(want) {
			t.Fatalf("%s tools = %v, want %v", req.path, req.request.Tools, want)
		}
		for i, raw := range req.request.Tools {
			var wire struct {
				Function struct {
					Parameters  map[string]any `json:"parameters"`
					Name        string         `json:"name"`
					Description string         `json:"description"`
				} `json:"function"`
			}
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(core.ToolSchema(wire.Function), want[i]) {
				t.Fatalf("%s tool %d = %+v, want %+v", req.path, i, wire.Function, want[i])
			}
		}
	}
	if observed == 0 {
		t.Fatal("no model requests observed")
	}
}

func TestLifecycleSelectionEnforcement(t *testing.T) {
	server := serveApprovalCalls(t, map[string]core.ToolCall{
		"saved":   {Name: "bash", Arguments: `{"command":"touch selection-marker"}`},
		"unsaved": {Name: "bash", Arguments: `{"command":"touch other-marker"}`},
		"write":   {Name: "write", Arguments: `{"path":"sample.txt","content":"new"}`},
	})
	setStartupConfig(t, server.URL)
	putFile(t, filepath.Join(os.Getenv("HOME"), ".mu", "allow.toml"), "bash_allowlist = ['touch selection-marker']\n")
	workspace := t.TempDir()
	runtime, err := activateTestRuntime(t.Context(), workspace, io.Discard, tool.AllSelection())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, runtime) })
	id := createToolSnapshot(t, workspace, []core.ToolSchema{{Name: "write", Description: "frozen write"}}, nil)
	a := runtime.agent
	ask, result := beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Resume(t.Context(), id) })
	endLifecycleConfirmation(t, a, ask, result, true)

	for _, action := range []string{"saved", "unsaved"} {
		prompted, result := runApprovalDecision(t, a, action, func(agent.Ask) agent.Answer {
			return agent.Answer{}
		})
		if prompted || result.Outcome != core.ToolFailed || !strings.Contains(result.Summary, `disabled tool "bash"`) {
			t.Errorf("%s reached policy or execution: prompted=%t, result=%+v", action, prompted, result)
		}
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "selection-marker")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("disabled call created a file or stat failed: %v", statErr)
	}

	checkRuntimeClose(t, runtime)
	delegated, err := startResumedRuntime(t.Context(), workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, delegated) })
	prompted, failed := runApprovalDecision(t, delegated.agent, "write", func(agent.Ask) agent.Answer {
		return agent.Answer{Allow: true}
	})
	if !prompted || failed.Outcome != core.ToolSucceeded {
		t.Fatalf("enabled recorded tool did not reach policy and execute: %t, %+v", prompted, failed)
	}
}

type failingLifecycleStore struct{ agent.SessionStore }

func (failingLifecycleStore) Create() (agent.SessionHandle, error) {
	return failingLifecycleLog{}, nil
}

type failingLifecycleLog struct{ agent.SessionHandle }

func (failingLifecycleLog) Append(core.Event) error { return errors.New("snapshot append failed") }
func (failingLifecycleLog) Close() error            { return nil }

func TestLifecycleSelectionFailedAppend(t *testing.T) {
	server, requests := serveStartupRequests(t, "", 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	workspace := t.TempDir()
	runtime, err := activateTestRuntime(t.Context(), workspace, io.Discard, parseTestSelection(t, "read"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, runtime) })
	a := runtime.agent
	before := a.CurrentSession()
	log := runtime.resolver.log
	registry := runtime.resolver.registry
	lifecycle := workspaceLifecycle(workspace, runtime.resolver, captureSkillBodies(registry), activateResolver(runtime.resolver, registry))
	lifecycle.Store = failingLifecycleStore{lifecycle.Store}
	a.ConfigureLifecycle(lifecycle, &workspaceLog{Session: log, id: before.ID}, before.Model, before.Quant, before.Wq)

	outcome, err := a.NewWithSelection(t.Context(), parseTestSelection(t, "none"))
	checkLifecycleFailure(t, outcome, err, "snapshot append failed")
	if a.CurrentSession().ID != before.ID || runtime.resolver.log != log || runtime.resolver.registry != registry {
		t.Fatal("failed append changed active session or resolver")
	}
	drainLifecycleRequests(requests)
	submitLifecycleTurn(t, a)
	for len(requests) > 0 {
		request := <-requests
		if request.path != "/tokenize" {
			checkToolNames(t, wireToolNames(t, request.request.headRequest), []string{"read"})
		}
	}
}
