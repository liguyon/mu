package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestStartupWiresLiveSkillReads(t *testing.T) {
	const call = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"read-skill","type":"function","function":{"name":"read","arguments":"{\"path\":\"skill:guide\"}"}}]}}]}`
	const done = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
	workspace := t.TempDir()
	followup := make(chan turnMessage, 1)
	server := serveSkillStartup(t, func(w http.ResponseWriter, r *http.Request) {
		req, ok := readTurnRequest(w, r)
		if !ok {
			return
		}
		if respondToStartupProbe(t, w, req.Messages) {
			return
		}
		event := call
		if len(req.Messages) > 2 {
			event = done
			select {
			case followup <- req.Messages[len(req.Messages)-1]:
			default:
				t.Error("duplicate follow-up skill result")
			}
		}
		writeResponse(t, w, "text/event-stream", "data: "+event+"\n\ndata: [DONE]\n\n")
	})
	setStartupConfig(t, server.URL)
	user := filepath.Join(os.Getenv("HOME"), ".config", "harness", "skills")
	guide := putStartupSkill(t, user, "guide", "Initial user skill")
	userOther := putStartupSkill(t, user, "other", "Shadowed user skill")
	projectOther := putStartupSkill(t, filepath.Join(workspace, ".mu", "skills"), "other", "Project skill")
	var warnings bytes.Buffer
	a, _, _, err := startWithDiagnostics(t.Context(), workspace, &warnings)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{userOther, projectOther} {
		if !strings.Contains(warnings.String(), path) {
			t.Errorf("startup warnings = %q, want collision mentioning %s", warnings.String(), path)
		}
	}
	putFile(t, guide, "---\ndescription: Updated description\n---\nUpdated user skill\n")
	if err := a.Submit(agent.Input{Text: "Read the guide skill"}); err != nil {
		t.Fatal(err)
	}
	if got := finishTurn(t, a); got != "Done." {
		t.Errorf("streamed prose = %q, want Done.", got)
	}
	checkStartupSkillRead(t, followup, filepath.Dir(guide))
}

func checkStartupSkillRead(t *testing.T, followup <-chan turnMessage, directory string) {
	t.Helper()
	select {
	case last := <-followup:
		header, body, _ := strings.Cut(last.Content, "\n")
		if last.Role != core.RoleTool || last.ToolCallID != "read-skill" ||
			!strings.Contains(header, directory) || body != "1: Updated user skill\n" {
			t.Errorf("follow-up skill result = %+v, want the directory and live body", last)
		}
	default:
		t.Error("model did not receive a follow-up skill result")
	}
}

func TestStartupRejectsInvalidSkillBeforeCreatingSession(t *testing.T) {
	server := serveSkillStartup(t, http.NotFound)
	setStartupConfig(t, server.URL)
	workspace := t.TempDir()
	path := putStartupSkill(t, filepath.Join(workspace, ".mu", "skills"), "invalid",
		"---\ndescription: "+strings.Repeat("x", 101)+"\n---\nBody")
	a, _, _, err := start(t.Context(), workspace)
	if a != nil || err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("startup created agent = %t, error = %v, want no agent and an error naming %s", a != nil, err, path)
	}
	entries, err := os.ReadDir(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("invalid skill created %d sessions, want none", len(entries))
	}
}

func serveSkillStartup(t *testing.T, stream http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"startup-test","default_generation_settings":{"n_ctx":24576}}`)
		case "/tokenize":
			writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"fixture"}]}`)
		case "/apply-template":
			writeResponse(t, w, "application/json", `{"prompt":"fixture"}`)
		case "/v1/chat/completions":
			stream(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func putStartupSkill(t *testing.T, root, name, contents string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	putFile(t, path, contents)
	return path
}
