// Package session persists the event log and artifacts for a workspace session.
package session

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/liguyon/mu/internal/core"
)

const (
	eventLogName = "events.jsonl"
	artifactsDir = "artifacts"
)

// Session stores a single-owner event log and its artifacts.
type Session struct {
	dir              string
	appendErr        error
	lock             *os.File
	truncateOnAppend *int64
	events           []core.Event
	lastArtifact     uint64
	closed           bool
	mu               sync.Mutex
}

// Directory returns the session directory owned by this writer.
func (s *Session) Directory() string { return s.dir }

// ID returns the session directory name used to reopen this log.
func (s *Session) ID() string { return filepath.Base(s.dir) }

// Create initializes an empty session under the workspace.
func Create(workspace string) (*Session, error) {
	root, err := filepath.Abs(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return create(root, time.Now().UTC())
}

func create(root string, startedAt time.Time) (*Session, error) {
	dir, err := os.MkdirTemp(root, startedAt.Format("20060102T150405Z-"))
	if err != nil {
		return nil, err
	}
	lock, err := acquireLock(dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	if err := os.Mkdir(filepath.Join(dir, artifactsDir), 0o700); err != nil {
		return nil, errors.Join(err, releaseLock(dir, lock), os.RemoveAll(dir))
	}
	if err := os.WriteFile(filepath.Join(dir, eventLogName), nil, 0o600); err != nil {
		return nil, errors.Join(err, releaseLock(dir, lock), os.RemoveAll(dir))
	}
	return &Session{dir: dir, lock: lock}, nil
}

// ErrBusy indicates that another writer holds the session lock.
var ErrBusy = errors.New("session writer busy")

// ErrNotFound indicates that the requested session directory is absent.
var ErrNotFound = errors.New("session not found")

// OpenForResume opens the session writer and defers log repair until the first append.
func OpenForResume(workspace, id string) (*Session, error) {
	if id == "" || id == "." || id == ".." || filepath.IsAbs(id) || strings.ContainsAny(id, "/\\\x00") {
		return nil, fmt.Errorf("invalid session ID %q", id)
	}
	if id == forkStagingDir {
		return nil, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	dir := filepath.Join(workspace, ".mu", "sessions", id)
	entry, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("session %q: %w: %w", id, ErrNotFound, err)
	}
	if err != nil {
		return nil, fmt.Errorf("inspect session %q: %w", id, err)
	}
	if !entry.IsDir() {
		return nil, fmt.Errorf("session %q is not a directory", id)
	}
	return open(dir, false)
}

// Open replays the event log and finds the latest artifact reservation.
func Open(dir string) (*Session, error) {
	return open(dir, true)
}

func open(dir string, repair bool) (*Session, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	lock, err := acquireLock(dir)
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(dir, eventLogName)
	events, completeBytes, torn, err := scanEvents(logPath)
	if err != nil {
		return nil, errors.Join(err, releaseLock(dir, lock))
	}
	if torn && repair {
		if err = os.Truncate(logPath, completeBytes); err != nil {
			return nil, errors.Join(err, releaseLock(dir, lock))
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, artifactsDir))
	if err != nil {
		return nil, errors.Join(err, releaseLock(dir, lock))
	}
	session := &Session{dir: dir, events: events, lock: lock}
	if torn && !repair {
		session.truncateOnAppend = &completeBytes
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			session.lastArtifact = max(session.lastArtifact, artifactNumber(entry.Name()))
		}
	}
	return session, nil
}

// Close releases the session's writer lock.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	err := releaseLock(s.dir, s.lock)
	s.closed = true
	return err
}

func scanEvents(path string) ([]core.Event, int64, bool, error) {
	var events []core.Event
	completeBytes, torn, err := walkEvents(path, func(event core.Event) {
		events = append(events, event)
	})
	return events, completeBytes, torn, err
}

// walkEvents decodes newline-terminated records and ignores an incomplete tail.
func walkEvents(path string, visit func(core.Event)) (completeBytes int64, torn bool, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, false, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	reader := bufio.NewReader(file)
	var record []byte
	for line := 1; ; line++ {
		part, err := reader.ReadSlice('\n')
		for errors.Is(err, bufio.ErrBufferFull) {
			record = append(record, part...)
			part, err = reader.ReadSlice('\n')
		}
		if errors.Is(err, io.EOF) {
			return completeBytes, len(record)+len(part) > 0, nil
		}
		if err != nil {
			return 0, false, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if len(record) > 0 {
			record = append(record, part...)
			part = record
		}
		event, err := core.UnmarshalEvent(part[:len(part)-1])
		if err != nil {
			return 0, false, fmt.Errorf("%s:%d: %w: %w", path, line, ErrInvalidSession, err)
		}
		visit(event)
		completeBytes += int64(len(part))
		record = record[:0]
	}
}

// Append writes a complete JSON line before updating the event mirror.
func (s *Session) Append(event core.Event) error {
	return s.append(event, false)
}

// AppendSynced syncs the complete JSON line before updating the event mirror.
func (s *Session) AppendSynced(event core.Event) error {
	return s.append(event, true)
}

func (s *Session) append(event core.Event, durable bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session is closed")
	}
	if s.appendErr != nil {
		return s.appendErr
	}
	record, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	stored, err := core.UnmarshalEvent(record)
	if err != nil {
		return fmt.Errorf("validate event: %w", err)
	}
	if err = s.checkApprovalAppend(stored, durable); err != nil {
		return err
	}

	file, err := os.OpenFile(filepath.Join(s.dir, eventLogName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if completeBytes := s.truncateOnAppend; completeBytes != nil {
		if truncateErr := file.Truncate(*completeBytes); truncateErr != nil {
			return errors.Join(truncateErr, file.Close())
		}
		s.truncateOnAppend = nil
	}
	record = append(record, '\n')
	if err = s.writeRecord(file, record, durable); err != nil {
		return err
	}
	s.events = append(s.events, stored)
	return nil
}

func (s *Session) writeRecord(file *os.File, record []byte, durable bool) error {
	n, writeErr := file.Write(record)
	if writeErr == nil && n != len(record) {
		writeErr = io.ErrShortWrite
	}
	var syncErr error
	if writeErr == nil && durable {
		syncErr = file.Sync()
	}
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		if durable || n > 0 {
			s.appendErr = fmt.Errorf("event log append left the file state uncertain: %w", err)
			return s.appendErr
		}
		return err
	}
	return nil
}

func (s *Session) checkApprovalAppend(event core.Event, durable bool) error {
	trace, _ := event.(*core.Trace)
	decision := isApprovalDecision(trace)
	if decision && !durable {
		return errors.New("approval decision requires a synced append")
	}
	last := s.lastTrace()
	waiting := last != nil && last.Approval != nil
	if waiting || decision || (trace != nil && trace.Approval != nil) {
		events := slices.Clip(s.events)
		events = append(events, event)
		_, err := ReadApproval(s.ID(), events)
		return err
	}
	return nil
}

func (s *Session) lastTrace() *core.Trace {
	if len(s.events) == 0 {
		return nil
	}
	trace, _ := s.events[len(s.events)-1].(*core.Trace)
	return trace
}

// Events returns a copy of the ordered event slice. Its entries are read-only.
func (s *Session) Events() []core.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

// PeakTokens returns the highest recorded context usage for a completed request.
func (s *Session) PeakTokens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	peak := 0
	for _, event := range s.events {
		if metrics, ok := event.(*core.RequestMetrics); ok {
			peak = max(peak, metrics.UsedContext)
		}
	}
	return peak
}

func acquireLock(dir string) (*os.File, error) {
	lockPath := filepath.Join(dir, "session.lock")
	for {
		file, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			if _, err = fmt.Fprintln(file, os.Getpid()); err == nil {
				err = file.Sync()
			}
			if err == nil {
				return file, nil
			}
			return nil, errors.Join(fmt.Errorf("write session lock %s: %w", lockPath, err), removeOwnedLock(lockPath, file), file.Close())
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		stale, lockErr := reclaimStaleLock(lockPath)
		if lockErr != nil {
			return nil, lockErr
		}
		if !stale {
			return nil, fmt.Errorf("session %s is held by another writer (lock %s): %w", filepath.Base(dir), lockPath, ErrBusy)
		}
	}
}

// reclaimStaleLock serializes contenders on the existing inode. A waiter must
// recheck that the path still names that inode before it can reclaim it.
func reclaimStaleLock(path string) (bool, error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return false, errors.Join(fmt.Errorf("inspect session lock %s: %w", path, err), file.Close())
	}
	stale, inspectErr := inspectStaleLock(path, file)
	unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	closeErr := file.Close()
	return stale, errors.Join(inspectErr, unlockErr, closeErr)
}

func inspectStaleLock(path string, file *os.File) (bool, error) {
	openedInfo, err := file.Stat()
	if err != nil {
		return false, err
	}
	currentInfo, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !os.SameFile(openedInfo, currentInfo) {
		return true, nil
	}
	if !currentInfo.Mode().IsRegular() {
		return false, fmt.Errorf("session lock %s is not a regular file; ownership is uncertain", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read session lock %s: %w", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false, fmt.Errorf("session lock %s has missing or invalid PID data; ownership is uncertain", path)
	}
	err = syscall.Kill(pid, 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return false, fmt.Errorf("session %s is held by pid %d (lock %s): %w", filepath.Base(filepath.Dir(path)), pid, path, ErrBusy)
	}
	if !errors.Is(err, syscall.ESRCH) {
		return false, fmt.Errorf("cannot determine whether pid %d from session lock %s is alive: %w", pid, path, err)
	}
	if err := removeOwnedLock(path, file); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	return true, nil
}

func removeOwnedLock(path string, file *os.File) error {
	openedInfo, err := file.Stat()
	if err != nil {
		return err
	}
	currentInfo, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(openedInfo, currentInfo) {
		return fmt.Errorf("session lock %s was replaced before release", path)
	}
	return os.Remove(path)
}

func releaseLock(dir string, file *os.File) error {
	if file == nil {
		return nil
	}
	path := filepath.Join(dir, "session.lock")
	removeErr := removeOwnedLock(path, file)
	return errors.Join(removeErr, file.Close())
}
