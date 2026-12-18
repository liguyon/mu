package session_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func TestForkCopiesHistoryAndArtifacts(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	source, dir := createSession(t, workspace)
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		assertNextArtifact(t, source, id)
		if err := source.WriteArtifact(id, []byte{0xff, 0, id[1]}); err != nil {
			t.Fatal(err)
		}
	}
	start := &core.SessionStart{
		StartedAt:     time.Date(2025, time.January, 20, 1, 0, 0, 0, time.UTC),
		Model:         "test-model",
		FormatVersion: core.SessionFormatVersion,
	}
	start.Head = "system"
	call := core.ToolCall{ID: "call-1", Name: "read", Arguments: "{}"}
	history := []core.Event{
		start,
		&core.Trace{Kind: "setup"},
		&core.User{Text: source.ArtifactPath("a1"), Display: "first", ArtifactID: "a1"},
		&core.Assistant{ToolCalls: []core.ToolCall{call}},
		&core.ToolResult{CallID: call.ID, Text: source.ArtifactPath("a3"), ArtifactID: "a3"},
		&core.User{Text: "duplicate artifact reference", ArtifactID: "a3"},
		&core.RequestMetrics{UsedContext: 150},
		&core.Fold{Masks: []core.Mask{{EventIndex: 4, Text: "summary"}}},
		&core.SessionStart{StartedAt: start.StartedAt, Model: "another start"},
		&core.User{Text: "selected", ArtifactID: "a4"},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{Head: "later"}},
	}
	appendEvents(t, source, history...)
	originalLog := readFile(t, filepath.Join(dir, "events.jsonl"))
	tail := []core.Event{
		&core.Trace{Kind: "fork", Text: filepath.Base(dir)},
		&core.ToolResult{CallID: "interrupted", IsError: true},
	}

	fork, err := source.Fork(t.Context(), 9, tail...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, fork) })
	forkDir := fork.Directory()
	if forkDir == dir || filepath.Dir(forkDir) != filepath.Dir(dir) {
		t.Fatalf("fork directory = %q, want a sibling of %q", forkDir, dir)
	}
	assertHeld(t, forkDir)
	assertHeld(t, dir)

	infos, _, err := session.List(workspace)
	if err != nil || len(infos) != 2 || infos[0].Dir != forkDir || !infos[0].StartedAt.After(start.StartedAt) {
		t.Fatalf("List = %+v, %v, want the new fork first", infos, err)
	}
	newStart := *start
	newStart.StartedAt = infos[0].StartedAt
	want := append([]core.Event{&newStart}, history[1:9]...)
	want = append(want, tail...)
	assertEvents(t, fork.Events(), want)
	assertEvents(t, source.Events(), history)
	if got := readFile(t, filepath.Join(dir, "events.jsonl")); !bytes.Equal(got, originalLog) {
		t.Fatal("fork changed the source log")
	}
	if entries := readDir(t, filepath.Join(forkDir, "artifacts")); len(entries) != 2 {
		t.Fatalf("fork has %d artifacts, want 2", len(entries))
	}
	for _, id := range []string{"a1", "a3"} {
		assertArtifactCopy(t, source.ArtifactPath(id), fork.ArtifactPath(id))
	}
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		if got := readFile(t, source.ArtifactPath(id)); !bytes.Equal(got, []byte{0xff, 0, id[1]}) {
			t.Errorf("source artifact %s = %v", id, got)
		}
	}
	assertNextArtifact(t, fork, "a4")
	closeSession(t, fork)
	assertHeld(t, dir)
	closeSession(t, source)

	reopened, err := session.OpenForResume(workspace, filepath.Base(forkDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, reopened) })
	assertEvents(t, reopened.Events(), want)
	assertNextArtifact(t, reopened, "a5")
	original, err := session.OpenForResume(workspace, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, original) })
	assertEvents(t, original.Events(), history)
}

func TestForkBeforeFirstUser(t *testing.T) {
	t.Parallel()
	source, _ := createSession(t, t.TempDir())
	setup := &core.Trace{Kind: "setup"}
	appendEvents(t, source, &core.SessionStart{FormatVersion: core.SessionFormatVersion}, setup, &core.User{Text: "first"})
	fork, err := source.Fork(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, fork) })
	events := fork.Events()
	start, ok := events[0].(*core.SessionStart)
	if !ok || start.StartedAt.IsZero() {
		t.Fatalf("fork start = %#v", events[0])
	}
	assertEvents(t, events, []core.Event{start, setup})
}

func TestForkFailuresLeaveOnlySource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		artifact    string
		tail        []core.Event
		cutoff      int
		start       bool
		closed      bool
		artifactDir bool
	}{
		{name: "negative cutoff", cutoff: -1, start: true},
		{name: "past end", cutoff: 3, start: true},
		{name: "non-user cutoff", cutoff: 0, start: true},
		{name: "missing start", cutoff: 1},
		{name: "closed source", cutoff: 2, start: true, closed: true},
		{name: "missing artifact", cutoff: 2, start: true, artifact: "a1"},
		{name: "invalid artifact ID", cutoff: 2, start: true, artifact: "../a1"},
		{name: "nonregular artifact", cutoff: 2, start: true, artifact: "a1", artifactDir: true},
		{name: "invalid tail", cutoff: 2, start: true, tail: []core.Event{nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source, dir := createSession(t, t.TempDir())
			if tc.start {
				appendEvents(t, source, &core.SessionStart{FormatVersion: core.SessionFormatVersion})
			}
			appendEvents(t, source, &core.User{ArtifactID: tc.artifact}, &core.User{Text: "selected"})
			if tc.artifactDir {
				if err := os.Mkdir(source.ArtifactPath(tc.artifact), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.closed {
				closeSession(t, source)
			}
			fork, err := source.Fork(t.Context(), tc.cutoff, tc.tail...)
			if fork != nil || err == nil {
				t.Fatalf("Fork = %v, %v, want an error and no writer", fork, err)
			}
			assertNoFork(t, dir)
		})
	}
}

func TestForkCancellation(t *testing.T) {
	t.Parallel()
	source, dir := createSession(t, t.TempDir())
	appendEvents(t, source, &core.SessionStart{FormatVersion: core.SessionFormatVersion}, &core.User{Text: "selected"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if fork, err := source.Fork(ctx, 1); fork != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("Fork canceled before staging = %v, %v", fork, err)
	}
	staging := filepath.Join(filepath.Dir(dir), ".fork-staging")
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging directory after early cancellation: %v", err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	atPublish := cancelStagedFork{Context: ctx, staging: staging, cancel: cancel}
	if fork, err := source.Fork(atPublish, 1); fork != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("Fork canceled at publication = %v, %v", fork, err)
	}
	assertNoFork(t, dir)
	assertHeld(t, dir)
}

type cancelStagedFork struct {
	context.Context //nolint:containedctx // Override Err to cancel at a deterministic staging checkpoint.
	cancel          context.CancelFunc
	staging         string
}

func (c cancelStagedFork) Err() error {
	if entries, err := os.ReadDir(c.staging); err == nil && len(entries) > 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestForkStagingIsHidden(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	source, dir := createSession(t, workspace)
	appendEvents(t, source, &core.SessionStart{FormatVersion: core.SessionFormatVersion})
	root := filepath.Dir(dir)
	staging := filepath.Join(root, ".fork-staging")
	for _, name := range []string{".legacy", ".fork-staging", ".fork-staging/abandoned"} {
		fixture := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(fixture, "artifacts"), 0o700); err != nil {
			t.Fatal(err)
		}
		log := []byte("{\"type\":\"session_start\"}\n")
		if err := os.WriteFile(filepath.Join(fixture, "events.jsonl"), log, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	infos, _, err := session.List(workspace)
	if err != nil || len(infos) != 2 || infos[0].Dir != filepath.Join(root, ".legacy") || infos[1].Dir != dir {
		t.Fatalf("List with leftover staging = %+v, %v", infos, err)
	}
	for _, id := range []string{".fork-staging", ".fork-staging/abandoned"} {
		if reopened, err := session.OpenForResume(workspace, id); err == nil {
			closeSession(t, reopened)
			t.Errorf("lookup opened %q", id)
		}
	}
	if _, err := os.Stat(filepath.Join(staging, "session.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lookup touched the staging lock: %v", err)
	}
}

func assertNextArtifact(t *testing.T, log *session.Session, want string) {
	t.Helper()
	if id, err := log.ReserveArtifact(); id != want || err != nil {
		t.Fatalf("ReserveArtifact = %q, %v, want %s", id, err, want)
	}
}

func assertArtifactCopy(t *testing.T, source, dest string) {
	t.Helper()
	if !bytes.Equal(readFile(t, source), readFile(t, dest)) {
		t.Fatalf("artifact %q differs from %q", dest, source)
	}
	original, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(original, copied) {
		t.Errorf("artifact %q shares the source inode", dest)
	}
}

func assertNoFork(t *testing.T, source string) {
	t.Helper()
	root := filepath.Dir(source)
	for _, entry := range readDir(t, root) {
		switch entry.Name() {
		case filepath.Base(source):
		case ".fork-staging":
			if staged := readDir(t, filepath.Join(root, entry.Name())); len(staged) != 0 {
				t.Errorf("staged forks left after failure: %v", staged)
			}
		default:
			t.Errorf("unexpected published fork %q", entry.Name())
		}
	}
}
