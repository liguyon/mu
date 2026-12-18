package session_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func TestSessionWriterLock(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	log, dir := createSession(t, workspace)
	assertHeld(t, dir)
	if _, err := session.OpenForResume(workspace, filepath.Base(dir)); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("OpenForResume while held = %v", err)
	}
	lockPath := filepath.Join(dir, "session.lock")
	pid := strconv.Itoa(os.Getpid())
	if got := strings.TrimSpace(string(readFile(t, lockPath))); got != pid {
		t.Errorf("lock PID = %q, want %s", got, pid)
	}

	id, err := log.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	closeSession(t, log)
	if _, statErr := os.Stat(lockPath); !os.IsNotExist(statErr) {
		t.Fatalf("released lock stat = %v, want no lockfile", statErr)
	}
	reopened, err := session.OpenForResume(workspace, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, reopened) })

	closeSession(t, log)
	assertHeld(t, dir)
	if err := log.Append(&core.User{Text: "old writer"}); err == nil {
		t.Error("closed writer appended a record")
	}
	if _, err := log.ReserveArtifact(); err == nil {
		t.Error("closed writer reserved an artifact")
	}
	if err := log.WriteArtifact(id, []byte("old writer")); err == nil {
		t.Error("closed writer changed an artifact")
	}
}

const abandonedLockWorkspace = "MU_TEST_ABANDONED_LOCK_WORKSPACE"

func TestSessionReclaimsAbandonedLockOnce(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAbandonedLockFixture$")
	cmd.Env = append(cmd.Environ(), abandonedLockWorkspace+"="+workspace)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create abandoned session: %v\n%s", err, output)
	}
	root := filepath.Join(workspace, ".mu", "sessions")
	entries := readDir(t, root)
	if len(entries) != 1 {
		t.Fatalf("found %d abandoned sessions, want one", len(entries))
	}
	dir := filepath.Join(root, entries[0].Name())

	const attempts = 12
	start := make(chan struct{})
	type result struct {
		log *session.Session
		err error
	}
	results := make(chan result, attempts)
	for range attempts {
		go func() {
			<-start
			log, err := session.Open(dir)
			results <- result{log, err}
		}()
	}
	close(start)
	winners := 0
	for range attempts {
		got := <-results
		if got.err == nil {
			winners++
			t.Cleanup(func() { closeSession(t, got.log) })
			assertEvents(t, got.log.Events(), []core.Event{&core.User{Text: "before exit"}})
		}
	}
	if winners != 1 {
		t.Fatalf("%d contenders opened the abandoned session, want exactly one", winners)
	}
}

func TestAbandonedLockFixture(t *testing.T) {
	workspace := os.Getenv(abandonedLockWorkspace)
	if workspace == "" {
		t.Skip("subprocess fixture")
	}
	log, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(&core.User{Text: "before exit"}); err != nil {
		t.Fatal(err)
	}
	// The process exits without releasing its writer lock.
}

func TestSessionRecoversTornTail(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	log, dir := createSession(t, workspace)
	before := &core.User{Text: "complete record"}
	appendEvents(t, log, before)
	id, err := log.ReserveArtifact()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte{0xff, '\n', 0}
	if writeErr := log.WriteArtifact(id, payload); writeErr != nil {
		t.Fatal(writeErr)
	}
	if nextID, reserveErr := log.ReserveArtifact(); reserveErr != nil || nextID != "a2" {
		t.Fatalf("reserve empty artifact = %q, %v, want a2", nextID, reserveErr)
	}
	closeSession(t, log)

	path := filepath.Join(dir, "events.jsonl")
	prefix := readFile(t, path)
	appendLogBytes(t, path, `{"type":"user","text":"part`)
	torn := readFile(t, path)
	reopened, err := session.OpenForResume(workspace, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, reopened) })
	if data := readFile(t, path); !bytes.Equal(data, torn) {
		t.Fatalf("resume opened with modified log: %q, want %q", data, torn)
	}
	assertEvents(t, reopened.Events(), []core.Event{before})
	if got := readFile(t, reopened.ArtifactPath(id)); !bytes.Equal(got, payload) {
		t.Errorf("saved artifact = %v, want %v", got, payload)
	}
	if nextID, reserveErr := reopened.ReserveArtifact(); reserveErr != nil || nextID != "a3" {
		t.Errorf("reserve after recovery = %q, %v, want a3", nextID, reserveErr)
	}
	after := &core.User{Text: "next record"}
	appendEvents(t, reopened, after)
	if data := readFile(t, path); !bytes.HasPrefix(data, prefix) {
		t.Errorf("recovery changed the complete log bytes: %q, want prefix %q", data, prefix)
	}
	closeSession(t, reopened)

	replayed, err := session.OpenForResume(workspace, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, replayed) })
	assertEvents(t, replayed.Events(), []core.Event{before, after})
}

func TestSessionKeepsCorruptCompleteRecord(t *testing.T) {
	t.Parallel()
	log, dir := createSession(t, t.TempDir())
	appendEvents(t, log, &core.User{Text: "complete record"})
	closeSession(t, log)
	path := filepath.Join(dir, "events.jsonl")
	prefix := readFile(t, path)
	appendLogBytes(t, path, "{bad}\n")
	corrupt := readFile(t, path)
	if reopened, err := session.Open(dir); err == nil {
		closeSession(t, reopened)
		t.Fatal("Open accepted a corrupt newline-terminated record")
	} else if !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("corrupt newline-terminated record returned %v, want invalid session", err)
	}
	if got := readFile(t, path); !bytes.Equal(got, corrupt) {
		t.Errorf("failed Open changed the log: %q, want %q", got, corrupt)
	}
	if err := os.WriteFile(path, prefix, 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := session.Open(dir)
	if err != nil {
		t.Fatalf("failed Open left the session locked: %v", err)
	}
	closeSession(t, reopened)
}

func TestSessionListing(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	if got, _, err := session.List(workspace); err != nil || len(got) != 0 {
		t.Fatalf("List of new workspace = %+v, %v, want no sessions", got, err)
	}
	older, olderDir := createSession(t, workspace)
	newer, err := session.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, newer) })
	newerDir := filepath.Dir(filepath.Dir(newer.ArtifactPath("a1")))
	start := time.Date(2025, time.January, 20, 1, 0, 0, 0, time.UTC)
	later := start.Add(time.Hour)
	appendEvents(t, older,
		&core.SessionStart{StartedAt: start, Model: "first-model"},
		&core.User{Text: strings.Repeat("ø", 100) + "\n" + strings.Repeat("ignored", 16384), Display: "alternate display"},
		&core.RequestMetrics{UsedContext: 300},
		&core.User{Text: "later user input"},
		&core.RequestMetrics{UsedContext: 100},
	)
	appendEvents(t, newer, &core.SessionStart{StartedAt: later, Model: "second-model"})
	closeSession(t, older)
	olderPath := filepath.Join(olderDir, "events.jsonl")
	appendLogBytes(t, olderPath, `{"type":"request_metrics","used_context":9999}`)
	tornLog := readFile(t, olderPath)

	broken := filepath.Join(filepath.Dir(olderDir), "broken")
	if mkdirErr := os.Mkdir(broken, 0o700); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	if writeErr := os.WriteFile(filepath.Join(broken, "events.jsonl"), []byte("{bad}\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	got, failures, err := session.List(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 || failures[0].ID != "broken" || !strings.Contains(failures[0].Err.Error(), "events.jsonl:1:") {
		t.Errorf("List failures = %+v, want the broken session and record location", failures)
	}
	want := []session.Info{
		{Dir: newerDir, StartedAt: later, Model: "second-model"},
		{Dir: olderDir, StartedAt: start, Model: "first-model", FirstUserLine: strings.Repeat("ø", 79) + "…", PeakTokens: 300},
	}
	if !slices.Equal(got, want) {
		t.Errorf("List = %+v, want %+v", got, want)
	}
	if current := readFile(t, olderPath); !bytes.Equal(current, tornLog) {
		t.Errorf("List changed the log: %q, want %q", current, tornLog)
	}
	assertHeld(t, newerDir)
}

func appendEvents(t *testing.T, log *session.Session, events ...core.Event) {
	t.Helper()
	for _, event := range events {
		if err := log.Append(event); err != nil {
			t.Fatal(err)
		}
	}
}

func appendLogBytes(t *testing.T, path, suffix string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString(suffix)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("could not write log fixture: write %v, close %v", writeErr, closeErr)
	}
}

func TestOpenForResume(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	log, dir := createSession(t, workspace)
	closeSession(t, log)
	root := filepath.Dir(dir)
	opaque := "opaque session"
	if err := os.Rename(dir, filepath.Join(root, opaque)); err != nil {
		t.Fatal(err)
	}
	corrupt, createErr := session.Create(workspace)
	if createErr != nil {
		t.Fatal(createErr)
	}
	corruptDir := corrupt.Directory()
	closeSession(t, corrupt)
	if err := os.WriteFile(filepath.Join(corruptDir, "events.jsonl"), []byte("invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, opaque), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.OpenForResume(workspace, "unknown"); !errors.Is(err, session.ErrNotFound) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unknown session error = %v, want both ErrNotFound and os.ErrNotExist", err)
	}
	for _, id := range []string{"", ".", "..", "../sessions", dir, "part/child", "nul\x00", "alias", filepath.Base(corruptDir)} {
		got, err := session.OpenForResume(workspace, id)
		if err == nil {
			closeSession(t, got)
			t.Errorf("OpenForResume(%q) succeeded", id)
		} else if errors.Is(err, session.ErrBusy) {
			t.Errorf("OpenForResume(%q) reported writer contention: %v", id, err)
		}
	}
	reopened, err := session.OpenForResume(workspace, opaque)
	if err != nil {
		t.Fatal(err)
	}
	closeSession(t, reopened)
	if entries := readDir(t, root); len(entries) != 3 {
		t.Errorf("session inventory changed: %v", entries)
	}
}
