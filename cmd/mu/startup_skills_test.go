package main

import (
	"bytes"
	"errors"
	"io"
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
	const readSkill = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"read-skill","type":"function","function":{"name":"read","arguments":"{\"path\":\"skill:guide\"}"}}]}}]}`
	const readResource = `{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"id":"read-resource","type":"function","function":{"name":"read","arguments":"{\"path\":\"skill:guide/template.md\",\"start_line\":2}"}}]}}]}`
	const done = `{"choices":[{"index":0,"finish_reason":"stop","delta":{"content":"Done."}}]}`
	workspace := t.TempDir()
	followup := make(chan turnMessage, 2)
	server := serveSkillStartup(t, func(w http.ResponseWriter, r *http.Request) {
		req, ok := readTurnRequest(w, r)
		if !ok {
			return
		}
		if respondToStartupProbe(t, w, req.Messages) {
			return
		}
		event := readSkill
		last := req.Messages[len(req.Messages)-1]
		if last.Role == core.RoleTool {
			event = readResource
			if last.ToolCallID == "read-resource" {
				event = done
			}
			select {
			case followup <- last:
			default:
				t.Error("duplicate follow-up skill result")
			}
		}
		writeResponse(t, w, "text/event-stream", "data: "+event+"\n\ndata: [DONE]\n\n")
	})
	setStartupConfig(t, server.URL)
	user := filepath.Join(os.Getenv("HOME"), ".mu", "skills")
	guide := putStartupSkill(t, user, "guide", "Initial user skill")
	userOther := putStartupSkill(t, user, "other", "Shadowed user skill")
	projectOther := putStartupSkill(t, filepath.Join(workspace, ".mu", "skills"), "other", "Project skill")
	var warnings bytes.Buffer
	a, _, _, err := activateTestInteractive(t.Context(), workspace, &warnings)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{userOther, projectOther} {
		if !strings.Contains(warnings.String(), path) {
			t.Errorf("startup warnings = %q, want collision mentioning %s", warnings.String(), path)
		}
	}
	putFile(t, guide, "---\ndescription: Updated description\nresources: [template.md]\n---\nRead skill:guide/template.md\n")
	putFile(t, filepath.Join(filepath.Dir(guide), "template.md"), "Title\nIssue template\n")
	if err := a.Submit(agent.Input{Text: "Read the guide skill"}); err != nil {
		t.Fatal(err)
	}
	if got := finishTurn(t, a); got != "Done." {
		t.Errorf("streamed prose = %q, want Done.", got)
	}
	checkStartupSkillRead(t, followup, filepath.Dir(guide))
	select {
	case last := <-followup:
		if last.Role != core.RoleTool || last.ToolCallID != "read-resource" || last.Content != "2: Issue template\n" {
			t.Errorf("follow-up resource result = %+v, want the second line of the user template", last)
		}
	default:
		t.Error("model did not receive a resource result")
	}
}

func checkStartupSkillRead(t *testing.T, followup <-chan turnMessage, directory string) {
	t.Helper()
	select {
	case last := <-followup:
		header, body, _ := strings.Cut(last.Content, "\n")
		if last.Role != core.RoleTool || last.ToolCallID != "read-skill" ||
			!strings.Contains(header, directory) || body != "1: Read skill:guide/template.md\n" {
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
	a, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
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
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
