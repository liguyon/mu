package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

const (
	headUserInput = "Inspect the head"
	headCap       = 2457
)

func TestStartupAssemblesFrozenHead(t *testing.T) {
	const userInstructions = "Keep user preferences.\n\nUse the configured formatter.\n"
	const workspaceInstructions = "Keep workspace examples intact."
	workspace := t.TempDir()
	renderedHead := make(chan headRequest, 1)
	firstTurn := make(chan headRequest, 1)
	server := serveHeadStartup(t, func(req headRequest) int {
		if !strings.Contains(req.Messages[0].Content, "\nCurrent working directory: "+workspace+"\n<workspace_notes>") {
			t.Error("head measurement is missing the current working directory")
		}
		if len(req.Messages) == 1 && strings.Contains(req.Messages[0].Content, "zulu: Workspace guide") && len(req.Tools) > 0 {
			observeHeadRequest(renderedHead, req)
		}
		return 50
	}, firstTurn, "")
	setStartupConfig(t, server.URL)
	userDir := headUserDir(t)
	userFile := filepath.Join(userDir, "AGENTS.md")
	workspaceFile := filepath.Join(workspace, "AGENTS.md")
	putFile(t, userFile, userInstructions)
	putFile(t, workspaceFile, workspaceInstructions)
	skillFile := writeHeadSkills(t, userDir, workspace)

	a, _, _, err := activateTestInteractive(t.Context(), workspace, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := readSessionStart(t, workspace)
	want := fmt.Sprintf(expectedHead, "\nalpha: User guide\nzulu: Workspace guide", userInstructions, workspace, workspaceInstructions+"\n")
	if snapshot.Head != want {
		t.Errorf("frozen head = %q, want %q", snapshot.Head, want)
	}
	if snapshot.ToolSchemaHash == "" {
		t.Error("session start does not identify its tool schemas")
	}

	putFile(t, userFile, "Updated user instructions.\n")
	putFile(t, workspaceFile, "Updated workspace instructions.\n")
	putFile(t, skillFile, "---\ndescription: Updated skill description\n---\nUpdated body.\n")
	if err := a.Submit(agent.Input{Text: headUserInput}); err != nil {
		t.Fatal(err)
	}
	if got := finishTurn(t, a); got != "Done." {
		t.Errorf("streamed prose = %q, want Done.", got)
	}
	checkMeasuredHeadMatchesTurn(t, snapshot.Head, takeHeadRequest(t, renderedHead), takeHeadRequest(t, firstTurn))
}

func writeHeadSkills(t *testing.T, userDir, workspace string) string {
	t.Helper()
	userSkills := filepath.Join(userDir, "skills")
	projectSkills := filepath.Join(workspace, ".mu", "skills")
	putStartupSkill(t, userSkills, "alpha", "---\ndescription: User guide\n---\nPrivate user skill body.\n")
	putStartupSkill(t, userSkills, "zulu", "---\ndescription: Shadowed guide\n---\n")
	putStartupSkill(t, projectSkills, "hidden", "---\ndescription: Hidden guide\nindex: false\n---\n")
	putStartupSkill(t, projectSkills, "stats", "---\ndescription: Reserved guide\n---\n")
	return putStartupSkill(t, projectSkills, "zulu", "---\ndescription: Workspace guide\n---\nPrivate workspace skill body.\n")
}

const expectedHead = `Use plain text for every reply unless the user requests Markdown. Short paragraphs, no backticks, bullets, headings, or emphasis.

You are an agent running inside mu, a coding harness, working on the user's repository with the tools provided.

Skills (load when relevant):%s

The notes below were written by the user and the project. They are reference, not a description of you. Workspace notes override user notes; the user's requests override both.

<user_notes>
%s</user_notes>
Current working directory: %s
<workspace_notes>
%s</workspace_notes>`

func TestFormatEmptyHead(t *testing.T) {
	workspace := t.TempDir()
	if got, want := formatHead(workspace, nil, nil, nil), fmt.Sprintf(expectedHead, "", "", workspace, ""); got != want {
		t.Errorf("empty head = %q, want %q", got, want)
	}
}

func checkMeasuredHeadMatchesTurn(t *testing.T, head string, measured, turn headRequest) {
	t.Helper()
	system := turnMessage{Role: core.RoleSystem, Content: head}
	if !slices.Equal(measured.Messages, []turnMessage{system}) {
		t.Errorf("measured messages = %+v, want the frozen system message only", measured.Messages)
	}
	user := turnMessage{Role: core.RoleUser, Content: headUserInput}
	if !slices.Equal(turn.Messages, []turnMessage{system, user}) {
		t.Errorf("first turn messages = %+v, want the frozen head and user input", turn.Messages)
	}
	if len(measured.Tools) != 6 || !slices.EqualFunc(measured.Tools, turn.Tools, func(a, b jsontext.Value) bool {
		return bytes.Equal(a, b)
	}) {
		t.Errorf("head measurement and generation must carry the same six tool schemas")
	}
	thinking, hasThinking := measured.Template["enable_thinking"]
	if !hasThinking || thinking || !maps.Equal(measured.Template, turn.Template) {
		t.Errorf("head template settings = %v, generation settings = %v, want matching settings with thinking off", measured.Template, turn.Template)
	}
}

func TestStartupEnforcesRenderedHeadCap(t *testing.T) {
	const instructions = "Measure all of these workspace instructions.\n"
	for _, tc := range []struct {
		name  string
		total int
	}{
		{"at cap", headCap},
		{"one over cap", headCap + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := serveHeadStartup(t, func(req headRequest) int {
				if len(req.Tools) == 0 {
					return 31
				}
				if strings.Contains(req.Messages[0].Content, instructions) {
					return tc.total
				}
				return 131
			}, nil, "")
			setStartupConfig(t, server.URL)
			workspace := t.TempDir()
			putFile(t, filepath.Join(workspace, "AGENTS.md"), instructions)
			var diagnostics bytes.Buffer
			a, _, _, err := activateTestInteractive(t.Context(), workspace, &diagnostics)
			if tc.total > headCap {
				checkOverCapStartup(t, workspace, a, err, tc.total)
				return
			}
			if a == nil || err != nil {
				t.Fatalf("startup at cap created agent = %t, error = %v", a != nil, err)
			}
			if strings.Contains(diagnostics.String(), "Session head (") {
				t.Errorf("startup printed a head report: %q", diagnostics.String())
			}
			checkStartupExitHead(t, a, tc.total)
		})
	}
}

func checkStartupExitHead(t *testing.T, a *agent.Agent, total int) {
	t.Helper()
	id := a.CurrentSession().ID
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	view, estimate := a.FinalSession()
	if view.ID != id || id == "" || estimate == nil || estimate.Tokens != total {
		t.Errorf("final view ID = %q, estimate = %+v, want ID %q and %d tokens", view.ID, estimate, id, total)
	}
	if d := view.HeadDiagnostics; d == nil || d.Core != 31 || d.SchemaTokens != 100 ||
		d.UserContent != 2326 || d.Total != total || view.HeadCap != headCap {
		t.Errorf("final diagnostics = %+v, cap = %d", d, view.HeadCap)
	}
}

func checkOverCapStartup(t *testing.T, workspace string, a *agent.Agent, err error, total int) {
	t.Helper()
	if a != nil || err == nil {
		t.Errorf("startup created agent = %t, error = %v, want an over-cap error", a != nil, err)
	} else {
		checkHeadBreakdown(t, err.Error(), total)
	}
	checkNoHeadSession(t, workspace)
}

func checkHeadBreakdown(t *testing.T, message string, total int) {
	t.Helper()
	for _, field := range []struct {
		label string
		count int
	}{
		{"core", 31}, {"schemas", 100}, {"user content", total - 131},
		{"total", total}, {"cap", headCap}, {"user allowance", headCap - 131},
	} {
		pattern := fmt.Sprintf(`(?i)\b%s[\s:=]+%d\b`, field.label, field.count)
		if !regexp.MustCompile(pattern).MatchString(message) {
			t.Errorf("head report = %q, want %s %d", message, field.label, field.count)
		}
	}
}

func TestStartupRejectsHeadMeasurementFailure(t *testing.T) {
	for _, endpoint := range []string{"/apply-template", "/tokenize"} {
		t.Run(strings.TrimPrefix(endpoint, "/"), func(t *testing.T) {
			server := serveHeadStartup(t, func(headRequest) int { return 50 }, nil, endpoint)
			setStartupConfig(t, server.URL)
			workspace := t.TempDir()
			a, _, _, err := activateTestInteractive(t.Context(), workspace, &bytes.Buffer{})
			if a != nil || err == nil || !strings.Contains(err.Error(), endpoint) ||
				!strings.Contains(err.Error(), "head") || !strings.Contains(err.Error(), "fixture failure") {
				t.Errorf("startup created agent = %t, error = %v, want the head measurement failure from %s", a != nil, err, endpoint)
			}
			checkNoHeadSession(t, workspace)
		})
	}
}

func TestStartupRejectsUnreadableHeadInstructions(t *testing.T) {
	server := serveHeadStartup(t, func(headRequest) int { return 50 }, nil, "")
	setStartupConfig(t, server.URL)
	path := filepath.Join(headUserDir(t), "AGENTS.md")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	a, _, _, err := activateTestInteractive(t.Context(), workspace, &bytes.Buffer{})
	if a != nil || err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("startup created agent = %t, error = %v, want an error naming %s", a != nil, err, path)
	}
	checkNoHeadSession(t, workspace)
}

func headUserDir(t *testing.T) string {
	t.Helper()
	path := filepath.Join(os.Getenv("HOME"), ".mu")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkNoHeadSession(t *testing.T, workspace string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("failed startup created %d sessions", len(entries))
	}
}

type headRequest struct {
	Template map[string]bool  `json:"chat_template_kwargs"`
	Messages []turnMessage    `json:"messages"`
	Tools    []jsontext.Value `json:"tools"`
}

func observeHeadRequest(requests chan<- headRequest, req headRequest) {
	select {
	case requests <- req:
	default:
	}
}

func takeHeadRequest(t *testing.T, requests <-chan headRequest) headRequest {
	t.Helper()
	select {
	case req := <-requests:
		return req
	default:
		t.Fatal("server did not receive the expected request")
		return headRequest{}
	}
}

func serveHeadStartup(t *testing.T, renderCount func(headRequest) int, firstTurn chan<- headRequest, failPath string) *httptest.Server {
	t.Helper()
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == failPath {
			http.Error(w, "head measurement fixture failure", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"head-test","default_generation_settings":{"n_ctx":24576}}`)
		case "/apply-template":
			renderHeadFixture(t, w, r, renderCount)
		case "/tokenize":
			tokenizeHeadFixture(t, w, r)
		case "/v1/chat/completions":
			streamHeadFixture(t, w, r, firstTurn)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func renderHeadFixture(t *testing.T, w http.ResponseWriter, r *http.Request, renderCount func(headRequest) int) {
	t.Helper()
	var req headRequest
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(req.Messages) == 0 || req.Messages[0].Role != core.RoleSystem {
		t.Error("template request is missing the system message")
		http.Error(w, "missing system message", http.StatusBadRequest)
		return
	}
	writeResponse(t, w, "application/json", fmt.Sprintf(`{"prompt":"rendered:%d"}`, renderCount(req)))
}

func tokenizeHeadFixture(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var req struct {
		Content      string `json:"content"`
		AddSpecial   bool   `json:"add_special"`
		ParseSpecial bool   `json:"parse_special"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Content == headUserInput {
		writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"Inspect the head"}]}`)
		return
	}
	count, err := strconv.Atoi(strings.TrimPrefix(req.Content, "rendered:"))
	if err != nil || !strings.HasPrefix(req.Content, "rendered:") || !req.AddSpecial || !req.ParseSpecial {
		t.Errorf("tokenizer input = %+v, want rendered request with special tokens enabled", req)
		http.Error(w, "invalid rendered text or tokenizer settings", http.StatusBadRequest)
		return
	}
	tokens := strings.TrimSuffix(strings.Repeat(`{"id":1,"piece":"x"},`, count), ",")
	writeResponse(t, w, "application/json", `{"tokens":[`+tokens+`]}`)
}

func streamHeadFixture(t *testing.T, w http.ResponseWriter, r *http.Request, firstTurn chan<- headRequest) {
	t.Helper()
	var req headRequest
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if respondToStartupProbe(t, w, req.Messages) {
		return
	}
	if firstTurn == nil {
		t.Error("head validation unexpectedly requested a turn completion")
		http.NotFound(w, r)
		return
	}
	observeHeadRequest(firstTurn, req)
	const done = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
	writeResponse(t, w, "text/event-stream", "data: "+done+"\n\ndata: [DONE]\n\n")
}
