package session_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func TestCreateSession(t *testing.T) {
	workspace := t.TempDir()
	log, dir := createSession(t, workspace)
	if got := log.Events(); len(got) != 0 {
		t.Fatalf("new session events = %#v, want empty", got)
	}
	if contents := readFile(t, filepath.Join(dir, "events.jsonl")); len(contents) != 0 {
		t.Fatalf("new event log = %q, want empty", contents)
	}
	if entries := readDir(t, filepath.Join(dir, "artifacts")); len(entries) != 0 {
		t.Fatalf("new artifacts directory has %d entries, want 0", len(entries))
	}

	second, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, second) })
	if entries := readDir(t, filepath.Join(workspace, ".mu", "sessions")); len(entries) != 2 {
		t.Fatalf("successive creations produced %d entries, want 2", len(entries))
	}
}

func TestSessionEventReplay(t *testing.T) {
	log, dir := createSession(t, t.TempDir())
	eventPath := filepath.Join(dir, "events.jsonl")
	call := core.ToolCall{ID: "call-1", Name: "read", Arguments: `{"path":"README.md"}`}
	want := []core.Event{
		&core.SessionStart{
			StartedAt: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC),
			Head:      "System prompt", ToolSchemaHash: "schema-hash",
			Model: "test-model", W: 16384, Ceiling: 8192, Wq: 8192,
		},
		&core.User{Text: "First line\nSecond line", Display: "Input"},
		&core.Assistant{Content: "Reading", RawToolCalls: []core.ToolCall{call}, ToolCalls: []core.ToolCall{call}},
		&core.ToolResult{CallID: call.ID, Text: "Contents\n", ArtifactID: "a1"},
		&core.Fold{Masks: []core.Mask{{EventIndex: 3, Text: "Summary"}}},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{Head: "Updated prompt"}},
	}
	for i, event := range want {
		if err := log.Append(event); err != nil {
			t.Fatalf("Append event %d: %v", i, err)
		}
		assertEvents(t, log.Events(), want[:i+1])
		assertEvents(t, readEvents(t, eventPath), want[:i+1])
	}

	closeSession(t, log)
	reopened, err := session.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, reopened) })
	assertEvents(t, reopened.Events(), want)

	next := &core.User{Text: "Continue"}
	if err := reopened.Append(next); err != nil {
		t.Fatal(err)
	}
	want = append(want, next)
	assertEvents(t, reopened.Events(), want)
	assertEvents(t, readEvents(t, eventPath), want)
}

func TestSessionArtifacts(t *testing.T) {
	log, dir := createSession(t, t.TempDir())
	first, err := log.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	second, err := log.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	if first != "a1" || second != "a2" {
		t.Fatalf("reserved IDs = %q, %q, want a1, a2", first, second)
	}

	payload := []byte{0, '\n', 0xff}
	if errr := log.WriteArtifact(first, payload); errr != nil {
		t.Fatal(errr)
	}
	path := log.ArtifactPath(first)
	if filepath.Dir(path) != filepath.Join(dir, "artifacts") {
		t.Fatalf("artifact path %q is outside the session artifacts directory", path)
	}
	if got := readFile(t, path); !bytes.Equal(got, payload) {
		t.Fatalf("artifact = %v, want %v", got, payload)
	}

	closeSession(t, log)
	reopened, err := session.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, reopened) })
	if got := reopened.ArtifactPath(first); got != path {
		t.Fatalf("reopened artifact path = %q, want %q", got, path)
	}
	if got := readFile(t, path); !bytes.Equal(got, payload) {
		t.Fatalf("reopened artifact = %v, want %v", got, payload)
	}
	third, err := reopened.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	if third != "a3" {
		t.Fatalf("reserved ID after reopening = %q, want a3", third)
	}
}

func createSession(t *testing.T, workspace string) (*session.Session, string) {
	t.Helper()
	log, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, log) })
	root := filepath.Join(workspace, ".mu", "sessions")
	entries := readDir(t, root)
	if len(entries) != 1 {
		t.Fatalf("session directory has %d entries, want 1", len(entries))
	}
	entry := entries[0]
	if !entry.IsDir() || !regexp.MustCompile(`^[0-9].*-[^-]+$`).MatchString(entry.Name()) {
		t.Fatalf("entry %q is not a timestamp-ID session directory", entry.Name())
	}
	return log, filepath.Join(root, entry.Name())
}

func closeSession(t *testing.T, log *session.Session) {
	t.Helper()
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertHeld(t *testing.T, dir string) {
	t.Helper()
	log, err := session.Open(dir)
	if err == nil {
		closeSession(t, log)
		t.Fatalf("Open(%q) succeeded while held", dir)
	}
	if !strings.Contains(err.Error(), filepath.Base(dir)) || !strings.Contains(strings.ToLower(err.Error()), "lock") {
		t.Errorf("Open(%q) error = %v, want the session and its lock named", dir, err)
	}
}

func readDir(t *testing.T, path string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readEvents(t *testing.T, path string) []core.Event {
	t.Helper()
	data := readFile(t, path)
	lines := bytes.Split(data, []byte{'\n'})
	if len(lines[len(lines)-1]) != 0 {
		t.Fatalf("event log %q does not end at a record boundary", path)
	}
	events := make([]core.Event, 0, len(lines)-1)
	for i, line := range lines[:len(lines)-1] {
		event, err := core.UnmarshalEvent(line)
		if err != nil {
			t.Fatalf("decode event on line %d: %v", i+1, err)
		}
		events = append(events, event)
	}
	return events
}

func assertEvents(t *testing.T, got, want []core.Event) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("event count = %d, want %d", len(got), len(want))
	}
	for i, event := range want {
		if !reflect.DeepEqual(got[i], event) {
			t.Fatalf("event %d = %#v, want %#v", i, got[i], event)
		}
	}
}
