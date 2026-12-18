package main

import (
	"crypto/sha256"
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
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/tool"
)

func invalidToolOptions() [][]string {
	return [][]string{
		{"--tools"}, {"--tools", ""}, {"--tools", "unknown"}, {"--tools", "Read"},
		{"--tools", "read,read"}, {"--tools", "read,,glob"}, {"--tools", "all,read"},
		{"--tools", "none,read"}, {"--tools", "none", "--tools", "read"},
	}
}

func TestInteractiveRejectsInvalidToolOptions(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	rejectStartupRequests(t)
	tests := append(invalidToolOptions(), []string{"--unknown"}, []string{"task"}, []string{"--tools", "none", "task"})
	for _, args := range tests {
		_, _, _, err := discoverInteractive(t.Context(), args)
		if err == nil {
			t.Errorf("discoverInteractive(%q) succeeded, want an input error", args)
		}
	}
	checkNoStartupSession(t, workspace)
}

func rejectStartupRequests(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid options triggered a server request to %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	setStartupConfig(t, server.URL)
}

func checkNoStartupSession(t *testing.T, workspace string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(workspace, ".mu", "sessions")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected no session directory, stat returned %v", err)
	}
}

func checkRecordedTools(t *testing.T, events []core.Event, want []string) string {
	t.Helper()
	record, ok := events[0].(*core.SessionStart)
	if !ok || record.ToolSchemas == nil {
		t.Fatalf("expected a session start with a tool schema array, got %+v", events[0])
	}
	names := make([]string, len(record.ToolSchemas))
	for i, schema := range record.ToolSchemas {
		names[i] = schema.Name
	}
	checkToolNames(t, names, want)
	return record.ToolSchemaHash
}

func TestInteractiveToolSelection(t *testing.T) {
	server, requests := serveStartupRequests(t, "", 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	for _, tc := range []struct {
		name       string
		args, want []string
	}{
		{name: "default", want: []string{"read", "edit", "write", "bash", "grep", "glob"}},
		{name: "none", args: []string{"--tools", "none"}},
		{name: "subset", args: []string{"--tools", "glob,read,grep"}, want: []string{"read", "grep", "glob"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			ctx := t.Context()
			target, discoveredWorkspace, selection, err := discoverInteractive(ctx, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			checkNoStartupSession(t, workspace)
			if len(requests) != 0 {
				t.Fatal("discovery made model-specific requests")
			}
			var a *agent.Agent
			startup := target.startup(discoveredWorkspace, selection, func(rt *startupRuntime) { a = rt.agent })
			if readyErr := startup.WaitReady(ctx, target.id); readyErr != nil {
				t.Fatal(readyErr)
			}
			prepared, err := startup.Check(ctx, target.id)
			if err != nil {
				t.Fatal(err)
			}
			checkNoStartupSession(t, workspace)
			activation, err := prepared.Activate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			activation.Accepted()
			t.Cleanup(func() {
				if err := a.Close(); err != nil {
					t.Error(err)
				}
			})
			checkRecordedTools(t, readStartupEvents(t, workspace), tc.want)
			footer := activation.Info
			checkToolNames(t, footer.ToolNames, tc.want)
			checkToolNames(t, footer.ToolNames, a.CurrentSession().ToolNames)
			if tc.name == "none" {
				inherited, err := a.New(t.Context())
				if err != nil || !inherited.Committed {
					t.Fatalf("inherited session: %+v, %v", inherited, err)
				}
				checkToolNames(t, inherited.View.ToolNames, nil)
			}
			for len(requests) > 0 {
				<-requests
			}
		})
	}
}

func TestStartupRecordsAReplayableToolHead(t *testing.T) {
	workspace := t.TempDir()
	server, _ := serveStartupRequests(t, workspace, 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	if _, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard); err != nil {
		t.Fatal(err)
	}
	events := readStartupEvents(t, workspace)
	if len(events) != 1 {
		t.Fatalf("startup recorded %d events, want one", len(events))
	}
	start, ok := events[0].(*core.SessionStart)
	if !ok {
		t.Fatalf("first event = %T, want a session start", events[0])
	}
	req := ctxmgr.Compile(events)
	if len(req.Tools) == 0 || !reflect.DeepEqual(req.Tools, start.ToolSchemas) {
		t.Fatalf("compiled tools = %v, want the recorded startup schemas", req.Tools)
	}
	encoded, err := json.Marshal(req.Tools, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	if hash := fmt.Sprintf("%x", sha256.Sum256(encoded)); hash != start.ToolSchemaHash {
		t.Errorf("replayed tool schema hash = %q, want startup hash %q", hash, start.ToolSchemaHash)
	}
}

func TestStartupSelectionOrder(t *testing.T) {
	server, requests := serveStartupRequests(t, "", 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	want := []string{"read", "grep", "glob"}
	var fingerprint string
	for _, list := range []string{"glob,read,grep", "grep,glob,read"} {
		workspace := t.TempDir()
		runtime, err := activateTestRuntime(t.Context(), workspace, io.Discard, parseTestSelection(t, list))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { checkRuntimeClose(t, runtime) })
		record, ok := readStartupEvents(t, workspace)[0].(*core.SessionStart)
		if !ok {
			t.Fatal("missing startup record")
		}
		if fingerprint != "" && fingerprint != record.ToolSchemaHash {
			t.Fatalf("permuted selection changed fingerprint: %q to %q", fingerprint, record.ToolSchemaHash)
		}
		fingerprint = record.ToolSchemaHash
		for i, schema := range record.ToolSchemas {
			if i >= len(want) || schema.Name != want[i] {
				t.Fatalf("recorded tool %d = %q, want %v", i, schema.Name, want)
			}
		}
		if len(record.ToolSchemas) != len(want) {
			t.Fatalf("recorded %d schemas, want %d", len(record.ToolSchemas), len(want))
		}
		checkToolNames(t, runtime.agent.CurrentSession().ToolNames, want)
		submitLifecycleTurn(t, runtime.agent)
		// Measurement also renders the core alone and each prefix of the selection.
		var fullRenders, completions int
		for len(requests) > 0 {
			req := <-requests
			switch {
			case req.path == "/apply-template" && len(req.request.Tools) == len(want):
				fullRenders++
			case req.path == "/v1/chat/completions":
				completions++
			default:
				continue
			}
			checkToolNames(t, wireToolNames(t, req.request.headRequest), want)
		}
		if fullRenders < 3 || completions != 2 {
			t.Fatalf("observed %d full renders and %d completions", fullRenders, completions)
		}
		inherited, err := runtime.agent.New(t.Context())
		if err != nil || !inherited.Committed {
			t.Fatalf("inherited session: %+v, %v", inherited, err)
		}
		checkToolNames(t, inherited.View.ToolNames, want)
		explicit, err := runtime.agent.NewWithSelection(t.Context(), parseTestSelection(t, "edit"))
		if err != nil || !explicit.Committed {
			t.Fatalf("explicit session: %+v, %v", explicit, err)
		}
		checkToolNames(t, explicit.View.ToolNames, []string{"edit"})
		for len(requests) > 0 {
			<-requests
		}
	}
}

func TestDelegatedNarrowsOrdinaryResumeInRecordedOrder(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	server, requests := serveStartupRequests(t, workspace, 32768, http.StatusOK, probeFinish)
	setStartupConfig(t, server.URL)
	schemas := []core.ToolSchema{
		{Name: "glob", Description: "frozen glob", Parameters: map[string]any{}},
		{Name: "bash", Description: "frozen bash", Parameters: map[string]any{}},
		{Name: "read", Description: "frozen read", Parameters: map[string]any{}},
	}
	id := createToolSnapshot(t, workspace, schemas, nil)
	want := []core.ToolSchema{schemas[0], schemas[2]}
	finished := delegatedResult{Outcome: "finished", SessionID: id, Answer: new("Done."), Truncated: new(false)}
	status, output, diag, _ := invokeDelegated(t, "--resume", id, "--tools", "read,glob", "narrow the tool set")
	if status != 0 {
		t.Fatalf("ordinary narrowing failed: %s%s", output, diag)
	}
	checkDelegatedResult(t, status, output, finished)
	checkNarrowedResumeRequests(t, requests, want, true)
	log := checkDelegatedLock(t, workspace, id)
	fingerprint, err := schemaHash(want)
	if err != nil {
		t.Fatal(err)
	}
	events := log.Events()
	resume, ok := events[1].(*core.Trace)
	if !ok || resume.Kind != "resume" || resume.Head == nil || resume.Head.ToolSchemaHash != fingerprint ||
		resume.Head.Head != "original head" || !reflect.DeepEqual(resume.Head.ToolSchemas, want) ||
		resume.Head.Diagnostics == nil || len(resume.Head.Diagnostics.SchemaCosts) != len(want) {
		t.Fatalf("narrowing did not persist the measured frozen head: %+v", events[1])
	}
	for _, args := range [][]string{
		{"--resume", id, "inherit the set"},
		{"--tools", "glob,read", "--resume", id, "select the same set"},
	} {
		status, output, _, _ := invokeDelegated(t, args...)
		checkDelegatedResult(t, status, output, finished)
		checkNarrowedResumeRequests(t, requests, want, false)
	}
	log = checkDelegatedLock(t, workspace, id)
	var headChanges int
	for _, event := range log.Events() {
		if trace, ok := event.(*core.Trace); ok && trace.Head != nil {
			headChanges++
		}
	}
	if headChanges != 1 {
		t.Errorf("inherited or equivalent selection wrote a new head, got %d head changes", headChanges)
	}
}

func checkNarrowedResumeRequests(t *testing.T, requests <-chan observedStartupRequest, want []core.ToolSchema, measured bool) {
	t.Helper()
	var renders, headOnly int
	var turn bool
	for len(requests) > 0 {
		observed := <-requests
		req := observed.request
		if len(req.Messages) < 1 || req.Messages[0].Content != "original head" {
			continue
		}
		names := wireToolNames(t, req.headRequest)
		checkToolNames(t, names, []string{want[0].Name, want[1].Name})
		switch observed.path {
		case "/apply-template":
			renders++
			if len(req.Messages) == 1 {
				headOnly++
			}
		case "/v1/chat/completions":
			turn = true
		}
	}
	// The initial resume estimates the frozen head and measures it separately.
	if renders == 0 || !turn || (measured && headOnly < 2) {
		t.Fatalf("narrowed requests for measured=%t: renders=%d, head-only=%d, completion=%t", measured, renders, headOnly, turn)
	}
}

func parseTestSelection(t *testing.T, list string) tool.Selection {
	t.Helper()
	selection, err := tool.ParseSelection(list)
	if err != nil {
		t.Fatal(err)
	}
	return selection
}

func checkRuntimeClose(t *testing.T, runtime *startupRuntime) {
	t.Helper()
	if err := runtime.agent.Close(); err != nil {
		t.Error(err)
	}
}

func checkToolNames(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}
}

func wireToolNames(t *testing.T, req headRequest) []string {
	t.Helper()
	names := make([]string, len(req.Tools))
	for i, raw := range req.Tools {
		var item turnTool
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		names[i] = item.Function.Name
	}
	return names
}

func submitLifecycleTurn(t *testing.T, a *agent.Agent) {
	t.Helper()
	if err := a.Submit(agent.Input{Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, a)
}
