package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func TestDelegatedInput(t *testing.T) {
	for _, tc := range []struct {
		name, stdin, id, task, reason string
		args                          []string
	}{
		{name: "argument verbatim", args: []string{" /literal "}, stdin: "ignored", task: " /literal "},
		{name: "stdin to EOF", stdin: "one\ntwo\n\n", task: "one\ntwo\n\n"},
		{name: "option terminator", args: []string{"--resume", "opaque id", "--", "-task"}, id: "opaque id", task: "-task"},
		{name: "resume from stdin", args: []string{"--resume", "opaque id"}, stdin: "/literal\n", id: "opaque id", task: "/literal\n"},
		{name: "resume and narrow from stdin", args: []string{"--tools", "none", "--resume", "opaque id"}, stdin: "follow-up\n", id: "opaque id", task: "follow-up\n"},
		{name: "selected tools with stdin", args: []string{"--tools", "all"}, stdin: "  task\n\n", task: "  task\n\n"},
		{name: "literal help task", args: []string{"--tools", "none", "--", "--help"}, task: "--help"},
		{name: "unknown option", args: []string{"--unknown"}, reason: "invalid_input"},
		{name: "extra positional", args: []string{"one", "two"}, reason: "invalid_input"},
		{name: "misplaced resume", args: []string{"task", "--resume", "id"}, reason: "invalid_input"},
		{name: "missing resume ID", args: []string{"--resume"}, reason: "invalid_input"},
		{name: "empty resume ID", args: []string{"--resume", ""}, reason: "invalid_input"},
		{name: "empty argument", args: []string{""}, stdin: "ignored", reason: "invalid_input"},
		{name: "blank stdin", stdin: " \n\t", reason: "invalid_input"},
		{name: "read error", reason: "stdin_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdin io.Reader = strings.NewReader(tc.stdin)
			if tc.reason == "stdin_error" {
				stdin = iotest.ErrReader(errors.New("stdin broken"))
			}
			if tc.reason != "" {
				var stdout, stderr bytes.Buffer
				status := runDelegated(t.Context(), tc.args, stdin, &stdout, &stderr)
				checkDelegatedResult(t, status, stdout.Bytes(), delegatedFailure("", tc.reason))
				if stderr.Len() == 0 {
					t.Error("missing input diagnostic")
				}
				return
			}
			options, args, err := parseDelegatedOptions(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			task, reason, err := delegatedInput(t.Context(), args, stdin)
			if err != nil || reason != "" || options.resumeID != tc.id || task != tc.task {
				t.Fatalf("input = (%q, %q, %q, %v), want (%q, %q)", options.resumeID, task, reason, err, tc.id, tc.task)
			}
		})
	}
}

type unreadStdin struct{ t *testing.T }

func (r unreadStdin) Read([]byte) (int, error) {
	r.t.Error("unexpected stdin read")
	return 0, io.EOF
}

func TestDelegatedRejectsInvalidToolOptions(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	rejectStartupRequests(t)
	tests := append(invalidToolOptions(),
		[]string{"task", "--tools", "none"},
		[]string{"--resume", "id", "--resume", "other", "task"},
		[]string{"--resume", "--approve", "token"},
		[]string{"--pending"},
		[]string{"--approve", "token"},
		[]string{"--deny", "token"},
		[]string{"--pending", "--resume", "id", "--pending"},
		[]string{"--resume", "id", "--approve", "token", "--approve", "next"},
		[]string{"--resume", "id", "--deny", "token", "--deny", "next"},
		[]string{"--resume", "id", "--deny", "token", "--reason", "one", "--reason", "two"},
		[]string{"--resume", "id", "--approve", "token", "--deny", "token"},
		[]string{"--resume", "id", "--pending", "--approve", "token"},
		[]string{"--resume", "id", "--pending", "--deny", "token"},
		[]string{"--resume", "id", "--approve"},
		[]string{"--resume", "id", "--deny", "--tools", "none"},
		[]string{"--resume", "id", "--deny", "token", "--reason"},
		[]string{"--resume", "id", "--deny", "token", "--reason", " \t\n"},
		[]string{"--resume", "id", "--approve", "token", "--reason", "feedback"},
		[]string{"--resume", "id", "--reason", "feedback"},
		[]string{"--resume", "id", "--pending", "--tools", "none"},
		[]string{"--resume", "id", "--pending", "--"},
		[]string{"--resume", "id", "--approve", "token", "--"},
		[]string{"--resume", "id", "--deny", "token", "extra"},
	)
	for _, args := range tests {
		var stdout, stderr bytes.Buffer
		status := runDelegated(t.Context(), args, unreadStdin{t}, &stdout, &stderr)
		checkDelegatedResult(t, status, stdout.Bytes(), delegatedFailure("", "invalid_input"))
		if stderr.Len() == 0 {
			t.Errorf("%q produced no diagnostic", args)
		}
	}
	checkNoStartupSession(t, workspace)
}

func TestDelegatedToolSelection(t *testing.T) {
	const task = "--help"
	const answer = "Done."
	server := serveDelegatedTurns(t, func(w http.ResponseWriter, _ *http.Request, req turnRequest) {
		if len(req.Messages) != 2 || req.Messages[1].Content != task {
			t.Errorf("request messages = %v, want literal task %q", req.Messages, task)
		}
		writeDelegatedChunk(t, w, `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`)
	})
	setStartupConfig(t, server.URL)
	var fingerprint string
	for _, tc := range []struct {
		name, list string
		want       []string
	}{
		{name: "default", want: []string{"read", "edit", "write", "bash", "grep", "glob"}},
		{name: "none", list: "none"},
		{name: "reordered", list: "glob,read,grep", want: []string{"read", "grep", "glob"}},
		{name: "equivalent", list: "grep,glob,read", want: []string{"read", "grep", "glob"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			args := []string{"--", task}
			if tc.list != "" {
				args = append([]string{"--tools", tc.list}, args...)
			}
			var stdout, stderr bytes.Buffer
			status := runDelegated(t.Context(), args, unreadStdin{t}, &stdout, &stderr)
			if status != 0 {
				t.Fatalf("delegated run failed: %s%s", stdout.String(), stderr.String())
			}
			id := delegatedID(t, stdout.Bytes())
			checkDelegatedResult(t, status, stdout.Bytes(), delegatedResult{
				Outcome: "finished", SessionID: id, Answer: new(answer), Truncated: new(false),
			})
			hash := checkRecordedTools(t, readStartupEvents(t, workspace), tc.want)
			switch tc.name {
			case "reordered":
				fingerprint = hash
			case "equivalent":
				if hash == "" || hash != fingerprint {
					t.Errorf("equivalent list hash = %q, want %q", hash, fingerprint)
				}
			}
		})
	}
}

func TestDelegatedCancelsOpenStdin(t *testing.T) {
	stdin, writer := io.Pipe()
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- runDelegated(ctx, nil, stdin, &stdout, io.Discard) }()
	// This succeeds only once the adapter is reading, while EOF is withheld.
	if _, err := io.WriteString(writer, "partial task"); err != nil {
		t.Fatal(err)
	}
	cancel()
	checkDelegatedResult(t, waitDelegated(t, done), stdout.Bytes(), delegatedFailure("", "cancelled"))
}

func TestDelegatedFreshAndResume(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	const first = "/literal task"
	const second = "follow up\nwith detail\n\n"
	const final = "Final answer."
	putFile(t, filepath.Join(workspace, "sample.txt"), "fixture")
	putStartupSkill(t, filepath.Join(workspace, ".mu", "skills"), "stats", "---\ndescription: Reserved guide\n---\n")
	requests := make(chan []turnMessage, 6)
	server := serveDelegatedTurns(t, func(w http.ResponseWriter, _ *http.Request, req turnRequest) {
		if len(req.Tools) != 1 || req.Tools[0].Function.Name != "read" {
			t.Errorf("delegated request tools = %v, want read", req.Tools)
		}
		requests <- req.Messages
		switch len(req.Messages) {
		case 2:
			const early = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"content":"Earlier text.","tool_calls":[{"index":0,"id":"read-1","type":"function","function":{"name":"read","arguments":"{\"path\":\"sample.txt\"}"}}]}}]}`
			writeDelegatedChunk(t, w, early)
		case 4:
			const finish = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Final answer."}}]}`
			writeDelegatedChunk(t, w, finish)
		default:
			const truncated = `{"choices":[{"index":0,"finish_reason":"length","delta":{}}]}`
			writeDelegatedChunk(t, w, truncated)
		}
	})
	setStartupConfig(t, server.URL)
	var id string
	for _, resume := range []bool{false, true} {
		args := []string{"--tools", "read", first}
		want := delegatedResult{Outcome: "finished", Answer: new(final), Truncated: new(false)}
		if resume {
			args = []string{"--resume", id}
			want.Answer, want.Truncated = new(""), new(true)
		}
		var stdout, stderr bytes.Buffer
		writer := delegatedWriter(func(data []byte) (int, error) {
			var result delegatedResult
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			checkDelegatedLock(t, workspace, result.SessionID)
			return stdout.Write(data)
		})
		status := runDelegated(t.Context(), args, strings.NewReader(second), writer, &stderr)
		if !resume {
			id = delegatedID(t, stdout.Bytes())
			if !strings.Contains(stderr.String(), "shadowed by built-in /stats") {
				t.Errorf("fresh stderr = %q, want skill collision warning", stderr.String())
			}
		}
		want.SessionID = id
		checkDelegatedResult(t, status, stdout.Bytes(), want)
		if strings.Contains(stdout.String(), "Session head (") || strings.Contains(stderr.String(), "Session head (") {
			t.Errorf("unexpected head report (resume=%t) in stdout %q or stderr %q", resume, stdout.String(), stderr.String())
		}
	}
	checkDelegatedReplay(t, requests, first, final, second)
	log := checkDelegatedLock(t, workspace, id)
	checkRecordedTools(t, log.Events(), []string{"read"})
	var users []string
	for _, event := range log.Events() {
		if user, ok := event.(*core.User); ok {
			users = append(users, user.Text)
		}
	}
	if !reflect.DeepEqual(users, []string{first, second}) {
		t.Errorf("recorded users = %q", users)
	}
}

func checkDelegatedReplay(t *testing.T, requests <-chan []turnMessage, first, final, second string) {
	t.Helper()
	if len(requests) != 3 {
		t.Fatalf("model requests = %d, want two completions before resume and one after", len(requests))
	}
	firstRequest, toolRequest, resumedRequest := <-requests, <-requests, <-requests
	if len(firstRequest) != 2 || firstRequest[1] != (turnMessage{Role: core.RoleUser, Content: first}) ||
		len(toolRequest) != 4 || len(resumedRequest) != 6 || !reflect.DeepEqual(resumedRequest[:4], toolRequest) ||
		resumedRequest[4] != (turnMessage{Role: core.RoleAssistant, Content: final}) ||
		resumedRequest[5] != (turnMessage{Role: core.RoleUser, Content: second}) {
		t.Fatalf("unexpected conversation across requests: %v / %v / %v", firstRequest, toolRequest, resumedRequest)
	}
}

func TestDelegatedApproval(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	const arguments = `{"command":"printf a >> approval-marker"}`
	server := serveApprovalCalls(t, map[string]core.ToolCall{"create": {Name: "bash", Arguments: arguments}})
	setStartupConfig(t, server.URL)
	status, stdout, _, pending := invokeDelegated(t, "create")
	id, token := pending.SessionID, pending.ApprovalID
	checkApprovalToken(t, token)
	checkDelegatedResult(t, status, stdout, delegatedResult{
		Outcome: "approval_required", SessionID: id, ApprovalID: token,
		Action:      &core.ToolCall{ID: "call-2", Name: "bash", Arguments: arguments},
		Tools:       []string{"read", "edit", "write", "bash", "grep", "glob"},
		Explanation: new("The current workspace policy requires approval for this tool call."),
	})
	log := checkDelegatedLock(t, workspace, id)
	before := lifecycleLog(t, log.Directory())
	if _, err := os.Stat("approval-marker"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("blocked action reached the filesystem: %v", err)
	}

	rejectStartupRequests(t)
	writer, err := session.OpenForResume(workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	status, output, _, _ := invokeDelegated(t, "--pending", "--resume", id)
	checkDelegatedResult(t, status, output, delegatedFailure("", "session_busy"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	status, lookup, _, _ := invokeDelegated(t, "--pending", "--resume", id)
	if status != 1 || !bytes.Equal(lookup, stdout) {
		t.Errorf("lookup result = %d %q, want exit 1 and %q", status, lookup, stdout)
	}
	status, output, diagnostic, _ := invokeDelegated(t, "--resume", id, "while waiting")
	checkDelegatedResult(t, status, output, delegatedFailure(id, "approval_pending"))
	if !strings.Contains(diagnostic, "--pending") {
		t.Errorf("follow-up diagnostic = %q, want lookup guidance", diagnostic)
	}
	status, output, _, _ = invokeDelegated(t, "--resume", id, "--approve", strings.Repeat("0", 64))
	checkDelegatedResult(t, status, output, delegatedFailure(id, "stale_approval"))
	status, output, _, _ = invokeDelegated(t, "--tools", "read", "--approve", token, "--resume", id)
	checkDelegatedResult(t, status, output, delegatedFailure(id, "invalid_tool_selection"))

	setStartupConfig(t, "http://127.0.0.1:1")
	status, output, _, _ = invokeDelegated(t, "--approve", token, "--resume", id)
	checkDelegatedResult(t, status, output, delegatedFailure(id, "startup_error"))
	status, lookup, _, _ = invokeDelegated(t, "--pending", "--resume", id)
	if status != 1 || !bytes.Equal(lookup, stdout) {
		t.Errorf("lookup after model setup failure = %d %q, want exit 1 and %q", status, lookup, stdout)
	}
	if after := lifecycleLog(t, log.Directory()); after != before {
		t.Fatal("lookup, rejected invocation, or failed model startup wrote to the log")
	}

	setStartupConfig(t, server.URL)
	status, output, _, _ = invokeDelegated(t, "--approve", token, "--resume", id)
	checkDelegatedResult(t, status, output, delegatedResult{
		Outcome: "finished", SessionID: id, Answer: new("Done."), Truncated: new(false),
	})
	rejectStartupRequests(t)
	status, output, _, _ = invokeDelegated(t, "--resume", id, "--approve", token)
	checkDelegatedResult(t, status, output, delegatedFailure(id, "stale_approval"))
	status, output, _, _ = invokeDelegated(t, "--resume", id, "--pending")
	checkDelegatedResult(t, status, output, delegatedFailure(id, "no_pending_approval"))
	checkDelegatedLock(t, workspace, id)
	if content, err := os.ReadFile("approval-marker"); err != nil || string(content) != "a" {
		t.Errorf("approved command marker = %q, error = %v, want exactly one execution", content, err)
	}
}

func invokeDelegated(t *testing.T, args ...string) (exit int, output []byte, diagnostic string, result delegatedResult) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	exit = runDelegated(t.Context(), args, unreadStdin{t}, &stdout, &stderr)
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("%q produced invalid result %q: %v; stderr: %s", args, stdout.Bytes(), err, stderr.String())
	}
	return exit, stdout.Bytes(), stderr.String(), result
}

func checkApprovalToken(t *testing.T, token string) {
	t.Helper()
	if len(token) != 64 || strings.Trim(token, "0123456789abcdef") != "" {
		t.Fatalf("approval ID = %q, want lowercase SHA-256 hex", token)
	}
}

func TestDelegatedActivationFailure(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	setStartupConfig(t, "http://127.0.0.1:1")
	log, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(log.Directory())

	check := func(args []string, reason string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		status := runDelegated(t.Context(), args, nil, &stdout, &stderr)
		checkDelegatedResult(t, status, stdout.Bytes(), delegatedFailure("", reason))
		if stderr.Len() == 0 {
			t.Error("missing activation diagnostic")
		}
	}
	check([]string{"task"}, "startup_error")
	check([]string{"--resume", "missing", "task"}, "session_not_found")
	check([]string{"--resume", id, "task"}, "session_busy")
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(log.Directory(), "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	check([]string{"--resume", id, "task"}, "startup_error")
}

func TestDelegatedRejectsInvalidSession(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	rejectStartupRequests(t)
	for _, contents := range []string{
		"{\"type\":\"session_start\"}\n",
		"{invalid JSON}\n",
	} {
		log, err := session.Create(workspace)
		if err != nil {
			t.Fatal(err)
		}
		if err := log.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(log.Directory(), "events.jsonl")
		putFile(t, path, contents)
		id := filepath.Base(log.Directory())

		status, output, _, _ := invokeDelegated(t, "--resume", id, "--pending")
		checkDelegatedResult(t, status, output, delegatedFailure(id, "invalid_session"))
		status, output, _, _ = invokeDelegated(t, "--resume", id, "follow up")
		checkDelegatedResult(t, status, output, delegatedFailure(id, "invalid_session"))
		if got := lifecycleLog(t, log.Directory()); got != contents {
			t.Errorf("invalid session was modified: %q, want %q", got, contents)
		}
	}
}

func TestDelegatedColdModel(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	var requests atomic.Int64
	router := serveColdIdentityRouter(t, &requests, 32768)
	setStartupConfig(t, router.url, fmt.Sprintf("model = %q\n", fixtureModelID))

	run := func(args []string, want delegatedResult) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		status := runDelegated(t.Context(), args, nil, &stdout, &stderr)
		if want.Outcome == "finished" && want.SessionID == "" {
			want.SessionID = delegatedID(t, stdout.Bytes())
		}
		checkDelegatedResult(t, status, stdout.Bytes(), want)
		if want.Outcome != "finished" && !strings.Contains(stderr.String(), "fixture load refused") {
			t.Errorf("missing load failure diagnostic in %q", stderr.String())
		}
		return want.SessionID
	}

	router.reject.Store(true)
	run([]string{"task"}, delegatedFailure("", "startup_error"))
	checkNoStartupSession(t, workspace)
	if requests.Load() != 0 {
		t.Fatal("model checks ran after failed readiness")
	}

	router.reject.Store(false)
	finished := delegatedResult{Outcome: "finished", Answer: new(""), Truncated: new(true)}
	id := run([]string{"task"}, finished)
	log := checkDelegatedLock(t, workspace, id)
	before := lifecycleLog(t, log.Directory())
	setStartupConfig(t, router.url, fmt.Sprintf("model = %q\n", otherModelID))
	router.state.Store(coldUnloaded)
	router.reject.Store(true)
	args := []string{"--resume", id, "follow up"}
	run(args, delegatedFailure(id, "startup_error"))
	checkResumeWriterAvailable(t, workspace, id)
	if lifecycleLog(t, log.Directory()) != before {
		t.Fatal("failed delegated resume modified the session log")
	}

	router.reject.Store(false)
	finished.SessionID = id
	run(args, finished)
	if got := router.loads.Load(); got != 4 {
		t.Errorf("explicit loads = %d; want one per delegated attempt", got)
	}
}

func TestDelegatedTurnAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		resume bool
		reject bool
	}{
		{name: "fresh recovery"},
		{name: "resume recovery", resume: true},
		{name: "fresh load failure", reject: true},
		{name: "resume load failure", resume: true, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			var requests atomic.Int64
			model := identityModelHandler(t, &requests, 32768)
			var router *coldRouterFixture
			var evicted atomic.Bool
			router = serveColdRouter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				afterCheck := r.URL.Path == "/v1/chat/completions" && !tc.resume
				afterEstimate := r.URL.Path == "/tokenize" && tc.resume
				if (afterCheck || afterEstimate) && evicted.CompareAndSwap(false, true) {
					router.state.Store(coldUnloaded)
				}
				model.ServeHTTP(w, r)
			}))
			router.state.Store(coldReady)
			router.reject.Store(tc.reject)
			setStartupConfig(t, router.url, fmt.Sprintf("model = %q\n", fixtureModelID))
			args := []string{"task after eviction"}
			var resumedID string
			if tc.resume {
				log, err := session.Create(workspace)
				if err != nil {
					t.Fatal(err)
				}
				resumedID = filepath.Base(log.Directory())
				start := &core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: fixtureModelID, W: 32768, Wq: 16384}
				if err := errors.Join(log.Append(start), log.Close()); err != nil {
					t.Fatal(err)
				}
				args = append([]string{"--resume", resumedID}, args...)
			}
			var stdout, stderr bytes.Buffer
			status := runDelegated(t.Context(), args, nil, &stdout, &stderr)
			id := delegatedID(t, stdout.Bytes())
			if tc.resume && id != resumedID {
				t.Fatalf("delegated result used session %q, want %q", id, resumedID)
			}
			want := delegatedResult{Outcome: "finished", SessionID: id, Answer: new(""), Truncated: new(true)}
			if tc.reject {
				want = delegatedFailure(id, "submit_error")
				if !strings.Contains(stderr.String(), "fixture load refused") || !strings.Contains(stderr.String(), fixtureModelID) {
					t.Errorf("missing readiness diagnostic in %q", stderr.String())
				}
			}
			checkDelegatedResult(t, status, stdout.Bytes(), want)
			if router.loads.Load() != 1 {
				t.Errorf("load requests = %d, want one after activation", router.loads.Load())
			}
			log := checkDelegatedLock(t, workspace, id)
			if tc.reject {
				wantEvents := 1
				if tc.resume {
					wantEvents++ // The activation trace precedes turn admission.
				}
				artifacts, err := os.ReadDir(filepath.Join(log.Directory(), "artifacts"))
				if len(log.Events()) != wantEvents || err != nil || len(artifacts) != 0 {
					t.Fatalf("rejected admission left %d records and artifacts %v: %v", len(log.Events()), artifacts, err)
				}
			}
		})
	}
}

func TestDelegatedTurnAndShutdownFailure(t *testing.T) {
	for _, tc := range []struct {
		reason, diagnostic string
		breakLock          bool
	}{
		{reason: "server_error", diagnostic: "fixture turn failure"},
		{reason: "shutdown_error", diagnostic: "close session", breakLock: true},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			server := serveDelegatedTurns(t, func(w http.ResponseWriter, _ *http.Request, _ turnRequest) {
				if tc.breakLock {
					locks, err := filepath.Glob(filepath.Join(workspace, ".mu", "sessions", "*", "session.lock"))
					if err != nil || len(locks) != 1 {
						t.Errorf("locks = %v, error = %v", locks, err)
					} else if err := os.Remove(locks[0]); err != nil {
						t.Error(err)
					}
					const finish = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
					writeDelegatedChunk(t, w, finish)
					return
				}
				http.Error(w, "fixture turn failure", http.StatusBadRequest)
			})
			setStartupConfig(t, server.URL)
			var stdout, stderr bytes.Buffer
			status := runDelegated(t.Context(), []string{"task"}, nil, &stdout, &stderr)
			id := delegatedID(t, stdout.Bytes())
			checkDelegatedResult(t, status, stdout.Bytes(), delegatedFailure(id, tc.reason))
			if !strings.Contains(stderr.String(), tc.diagnostic) {
				t.Errorf("diagnostics = %q, want %q", stderr.String(), tc.diagnostic)
			}
			checkDelegatedLock(t, workspace, id)
		})
	}
}

func TestDelegatedCancelsBlockedRequest(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	started := make(chan struct{})
	server := serveDelegatedTurns(t, func(w http.ResponseWriter, r *http.Request, _ turnRequest) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			http.Error(w, "request was not cancelled", http.StatusInternalServerError)
		}
	})
	setStartupConfig(t, server.URL)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- runDelegated(ctx, []string{"task"}, nil, &stdout, io.Discard) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model request did not start")
	}
	cancel()
	status := waitDelegated(t, done)
	id := delegatedID(t, stdout.Bytes())
	checkDelegatedResult(t, status, stdout.Bytes(), delegatedFailure(id, "cancelled"))
	checkDelegatedLock(t, workspace, id)
}

func TestDelegatedStdoutFailure(t *testing.T) {
	var stderr bytes.Buffer
	writes := 0
	writer := delegatedWriter(func([]byte) (int, error) {
		writes++
		return 0, errors.New("stdout broken")
	})
	status := runDelegated(t.Context(), []string{""}, nil, writer, &stderr)
	if writes != 1 || status != 1 || !strings.Contains(stderr.String(), "write result: stdout broken") {
		t.Errorf("writes = %d, exit = %d, diagnostics = %q", writes, status, stderr.String())
	}
}

func TestDelegatedStopCodes(t *testing.T) {
	for reason, code := range map[agent.StopReason]string{
		agent.UserInterrupt:      "cancelled",
		agent.IterationCap:       "iteration_cap",
		agent.ContextFull:        "context_full",
		agent.ServerError:        "server_error",
		agent.TokenCountError:    "token_count_error",
		agent.PersistenceError:   "persistence_error",
		agent.ToolLoop:           "tool_loop",
		agent.EmptyResponse:      "empty_response",
		agent.RepeatedTruncation: "repeated_truncation",
		agent.ReasoningOverrun:   "reasoning_overrun",
	} {
		if got := delegatedTerminal("id", agent.Done{Reason: reason}); !reflect.DeepEqual(got, delegatedFailure("id", code)) {
			t.Errorf("stop %q mapped to %+v, want %q", reason, got, code)
		}
	}
}

func TestDelegatedMalformedTerminal(t *testing.T) {
	for _, done := range []agent.Done{
		{Reason: agent.ModelFinished},
		{Reason: agent.ApprovalRequired},
		{Reason: agent.ContextFull, Answer: &agent.TurnAnswer{}},
		{Reason: "unexpected"},
	} {
		if got := delegatedTerminal("id", done); !reflect.DeepEqual(got, delegatedFailure("id", "internal_error")) {
			t.Errorf("terminal %+v mapped to %+v", done, got)
		}
	}
}

type delegatedWriter func([]byte) (int, error)

func (w delegatedWriter) Write(data []byte) (int, error) { return w(data) }

func serveDelegatedTurns(t *testing.T, turn func(http.ResponseWriter, *http.Request, turnRequest)) *httptest.Server {
	t.Helper()
	return serveSkillStartup(t, func(w http.ResponseWriter, r *http.Request) {
		if req, ok := readTurnRequest(w, r); ok && !respondToStartupProbe(t, w, req.Messages) {
			turn(w, r, req)
		}
	})
}

func writeDelegatedChunk(t *testing.T, w http.ResponseWriter, chunk string) {
	t.Helper()
	writeResponse(t, w, "text/event-stream", "data: "+chunk+"\n\ndata: [DONE]\n\n")
}

func waitDelegated(t *testing.T, done <-chan int) int {
	t.Helper()
	select {
	case status := <-done:
		return status
	case <-time.After(5 * time.Second):
		t.Fatal("delegated command did not exit")
		return 1
	}
}

func delegatedID(t *testing.T, data []byte) string {
	t.Helper()
	var result delegatedResult
	if err := json.Unmarshal(data, &result); err != nil || result.SessionID == "" {
		t.Fatalf("expected an active session in %q: %v", data, err)
	}
	return result.SessionID
}

func checkDelegatedLock(t *testing.T, workspace, id string) *session.Session {
	t.Helper()
	log, err := session.OpenForResume(workspace, id)
	if err != nil {
		t.Fatalf("reacquire session %q: %v", id, err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return log
}

func checkDelegatedResult(t *testing.T, status int, data []byte, want delegatedResult) {
	t.Helper()
	wantStatus := 1
	if want.Outcome == "finished" {
		wantStatus = 0
	}
	if status != wantStatus {
		t.Errorf("exit = %d, want %d", status, wantStatus)
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		t.Errorf("expected a newline-terminated result: %q", data)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var got map[string]any
	if err := decoder.Decode(&got); err != nil {
		t.Fatalf("decode result %q: %v", data, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Errorf("expected EOF after one object: %v", err)
	}
	expected := map[string]any{"outcome": want.Outcome}
	if want.SessionID != "" {
		expected["session_id"] = want.SessionID
	}
	switch want.Outcome {
	case "finished":
		expected["answer"], expected["truncated"] = *want.Answer, *want.Truncated
	case "approval_required":
		expected["approval_id"] = want.ApprovalID
		expected["action"] = map[string]any{"id": want.Action.ID, "name": want.Action.Name, "arguments": want.Action.Arguments}
		expected["explanation"] = *want.Explanation
		names := make([]any, len(want.Tools))
		for i, name := range want.Tools {
			names[i] = name
		}
		expected["tools"] = names
	case "failed":
		expected["reason"] = want.Reason
	}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("result = %#v, want %#v", got, expected)
	}
}
