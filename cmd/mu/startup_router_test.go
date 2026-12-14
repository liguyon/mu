package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/server"
	"github.com/liguyon/mu/internal/session"
)

const (
	fixtureModelID    = "org/model +?#&:Q4"
	fixtureModelAlias = "friendly model"
	otherModelID      = "other-model"
)

func newRouterFixture(t *testing.T, model http.Handler) *httptest.Server {
	t.Helper()
	return httptest.NewServer(routerFixture(t, model, fixtureModelID))
}

func routerFixture(t *testing.T, model http.Handler, ids ...string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/props" && r.URL.RawQuery == "":
			writeResponse(t, w, "application/json", `{"role":"router"}`)
		case r.RequestURI == "/models":
			entries := make([]string, 0, len(ids))
			for _, id := range ids {
				entries = append(entries, fmt.Sprintf(`{"id":%q,"status":{"value":"loaded"}}`, id))
			}
			writeResponse(t, w, "application/json", `{"data":[`+strings.Join(entries, ",")+`]}`)
		default:
			model.ServeHTTP(w, r)
		}
	}
}

func TestSelectStartupModel(t *testing.T) {
	loaded := server.CatalogModel{ID: fixtureModelID, Status: server.ModelLoaded}
	cold := server.CatalogModel{ID: otherModelID, Status: "unloaded"}
	loadedDefault := server.CatalogModel{ID: "default", Status: server.ModelLoaded}
	coldDefault := server.CatalogModel{ID: "default", Status: "unloaded"}
	for _, tc := range []struct {
		name       string
		want       string
		configured *string
		catalog    []server.CatalogModel
		needsPick  bool
		invalid    bool
	}{
		{name: "configured loaded", catalog: []server.CatalogModel{loaded}, configured: new(fixtureModelID), want: fixtureModelID},
		{name: "configured unloaded", catalog: []server.CatalogModel{loaded, cold}, configured: new(otherModelID), want: otherModelID},
		{name: "exact configured ID", catalog: []server.CatalogModel{loaded}, configured: new(" " + fixtureModelID), invalid: true},
		{name: "unknown configured ID", catalog: []server.CatalogModel{loaded}, configured: new(fixtureModelAlias), invalid: true},
		{name: "sole loaded", catalog: []server.CatalogModel{loaded, coldDefault}, want: fixtureModelID},
		{name: "zero loaded", catalog: []server.CatalogModel{cold, coldDefault}, needsPick: true},
		{name: "multiple loaded", catalog: []server.CatalogModel{loaded, loadedDefault}, needsPick: true},
		{name: "sole loaded default", catalog: []server.CatalogModel{cold, loadedDefault}, want: "default"},
		{name: "configured unloaded default", catalog: []server.CatalogModel{loaded, coldDefault}, configured: new("default"), want: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectStartupModel(tc.catalog, tc.configured)
			switch {
			case tc.needsPick:
				if !errors.Is(err, errModelSelectionNeeded) || got != "" {
					t.Fatalf("selection = %q, %v; want selection needed", got, err)
				}
			case tc.invalid:
				if err == nil || !strings.Contains(err.Error(), "invalid configuration") || got != "" {
					t.Fatalf("selection = %q, %v; want invalid configuration", got, err)
				}
			case err != nil || got != tc.want:
				t.Fatalf("selection = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestDelegatedRouterSelectionNeeded(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	model := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("model-specific request before selection: %s", r.RequestURI)
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(routerFixture(t, model, fixtureModelID, otherModelID))
	defer srv.Close()
	setStartupConfig(t, srv.URL)
	var stdout, stderr bytes.Buffer
	status := runDelegated(t.Context(), []string{"task"}, nil, &stdout, &stderr)
	checkDelegatedResult(t, status, stdout.Bytes(), delegatedFailure("", "startup_error"))
	if !strings.Contains(stderr.String(), "explicit model ID") {
		t.Errorf("delegated stderr = %q; want explicit model diagnostic", stderr.String())
	}
	checkNoStartupSession(t, workspace)
}

func serveIdentityRouter(t *testing.T, requests *atomic.Int64, window int) string {
	t.Helper()
	model := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var id string
		if r.Method == http.MethodGet {
			id = r.URL.Query().Get("model")
		} else {
			var body struct {
				Model string `json:"model"`
			}
			if err := json.UnmarshalRead(r.Body, &body); err != nil {
				t.Errorf("decode model request %s: %v", r.URL.Path, err)
			}
			id = body.Model
		}
		if id != fixtureModelID {
			t.Errorf("%s routed to %q; want %q", r.URL.Path, id, fixtureModelID)
			http.Error(w, "wrong model", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", fmt.Sprintf(`{"model_alias":%q,"model_ftype":"IQ4_XS","default_generation_settings":{"n_ctx":%d}}`, fixtureModelAlias, window))
		case "/apply-template":
			writeResponse(t, w, "application/json", `{"prompt":"fixture"}`)
		case "/tokenize":
			writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
		case "/v1/chat/completions":
			writeResponse(t, w, "text/event-stream", probeFinish)
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(routerFixture(t, model, fixtureModelID, otherModelID))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSessionOperationsKeepCanonicalModel(t *testing.T) {
	var requests atomic.Int64
	url := serveIdentityRouter(t, &requests, 32768)
	cfgPath := setStartupRequestConfig(t, url, "", 16384, nil)
	setModel := func(id string) {
		t.Helper()
		putFile(t, cfgPath, fmt.Sprintf("server_url = %q\nmodel = %q\n", url, id))
	}
	setModel(fixtureModelID)
	workspace := t.TempDir()
	rt, err := startRuntime(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkRuntimeClose(t, rt) })
	a := rt.agent
	initial := a.CurrentSession()
	checkSessionModel(t, initial)

	setModel(otherModelID)
	fresh, err := a.New(t.Context())
	if err != nil || !fresh.Committed || fresh.View.ID == initial.ID {
		t.Fatalf("new session = %+v, %v", fresh, err)
	}
	checkSessionModel(t, fresh.View)
	ask, result := beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Reload(t.Context()) })
	endLifecycleConfirmation(t, a, ask, result, true)
	checkSessionModel(t, a.CurrentSession())

	ask, result = beginLifecycleConfirmation(t, a, func() (agent.SessionOutcome, error) { return a.Resume(t.Context(), initial.ID) })
	endLifecycleConfirmation(t, a, ask, result, true)
	checkSessionModel(t, a.CurrentSession())
	submitLifecycleTurn(t, a)
	checkRuntimeClose(t, rt)

	dir := filepath.Join(workspace, ".mu", "sessions", initial.ID)
	putFile(t, filepath.Join(dir, "events.jsonl"), lifecycleLog(t, dir)+tornEvent)
	resumed, err := startResumedRuntime(t.Context(), workspace, initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer checkRuntimeClose(t, resumed)
	checkSessionModel(t, resumed.agent.CurrentSession())
	if strings.Contains(lifecycleLog(t, dir), tornEvent) {
		t.Error("successful resume left the torn event in the log")
	}
	submitLifecycleTurn(t, resumed.agent)
}

func checkSessionModel(t *testing.T, view agent.SessionView) {
	t.Helper()
	start, ok := view.Events[0].(*core.SessionStart)
	if !ok {
		t.Fatalf("first event = %T; want session start", view.Events[0])
	}
	if start.Model != fixtureModelID || view.Model != fixtureModelAlias || view.Quant != "IQ4_XS" {
		t.Errorf("session model ID = %q, alias = %q, quant = %q", start.Model, view.Model, view.Quant)
	}
}

const tornEvent = `{"interrupted write"`

func TestResumeRejectsInvalidModelIdentityOrWindow(t *testing.T) {
	const window = 16384
	var requests atomic.Int64
	url := serveIdentityRouter(t, &requests, window)
	path := setStartupRequestConfig(t, url, "", window, nil)
	putFile(t, path, fmt.Sprintf("server_url = %q\nmodel = %q\n", url, fixtureModelID))
	workspace := t.TempDir()
	rt, err := startRuntime(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer checkRuntimeClose(t, rt)
	active := rt.agent.CurrentSession().ID
	for _, tc := range []struct {
		budget         *int
		name, id, want string
		requests       int64
	}{
		{name: "empty", want: "no recorded model ID"},
		{name: "missing", id: "removed", want: `model ID "removed" is missing`},
		{name: "alias only", id: fixtureModelAlias, want: "is missing from the router catalog"},
		{name: "reasoning reservation", id: fixtureModelID, budget: new(1), want: "reasoning budget 1", requests: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, err := session.Create(workspace)
			if err != nil {
				t.Fatal(err)
			}
			dir := log.Directory()
			id := filepath.Base(dir)
			start := &core.SessionStart{Model: tc.id, W: window, Wq: window}
			start.RequestSettings = &core.RequestSettings{Params: core.Params{ReasoningBudget: tc.budget}}
			if appendErr := log.Append(start); appendErr != nil {
				t.Fatal(appendErr)
			}
			closeLifecycleLog(t, log)

			before := lifecycleLog(t, dir) + tornEvent
			putFile(t, filepath.Join(dir, "events.jsonl"), before)
			requests.Store(0)
			outcome, err := rt.agent.Resume(t.Context(), id)
			checkLifecycleFailure(t, outcome, err, tc.want)
			checkResumeWriterAvailable(t, workspace, id)
			_, err = startResumedRuntime(t.Context(), workspace, id)
			checkLifecycleError(t, err, tc.want)
			checkResumeWriterAvailable(t, workspace, id)
			if got := requests.Load(); got != tc.requests {
				t.Errorf("model request count = %d; want %d", got, tc.requests)
			}
			if rt.agent.CurrentSession().ID != active || lifecycleLog(t, dir) != before {
				t.Error("failed resume changed the active session or target log")
			}
		})
	}
}

func checkResumeWriterAvailable(t *testing.T, workspace, id string) {
	t.Helper()
	log, err := session.OpenForResume(workspace, id)
	if err != nil {
		t.Fatalf("cannot reacquire target session writer: %v", err)
	}
	closeLifecycleLog(t, log)
}
