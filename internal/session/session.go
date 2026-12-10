// Package session persists the event log and artifacts for a workspace session.
package session

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/liguyon/mu/internal/core"
)

const (
	eventLogName = "events.jsonl"
	artifactsDir = "artifacts"
)

// Session stores a single-owner event log and its artifacts.
type Session struct {
	appendErr    error
	dir          string
	events       []core.Event
	lastArtifact uint64
}

// Create initializes an empty session under the workspace.
func Create(workspace string) (*Session, error) {
	root, err := filepath.Abs(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(root, time.Now().UTC().Format("20060102T150405Z-"))
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(dir, artifactsDir), 0o700); err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	if err := os.WriteFile(filepath.Join(dir, eventLogName), nil, 0o600); err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return &Session{dir: dir}, nil
}

// Open replays the event log and finds the latest artifact reservation.
func Open(dir string) (*Session, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	events, err := readEvents(filepath.Join(dir, eventLogName))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, artifactsDir))
	if err != nil {
		return nil, err
	}
	session := &Session{dir: dir, events: events}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			session.lastArtifact = max(session.lastArtifact, artifactNumber(entry.Name()))
		}
	}
	return session, nil
}

// Close releases the session's writer lock.
func (s *Session) Close() error {
	return nil
}

func readEvents(path string) ([]core.Event, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var events []core.Event
	for line := range bytes.Lines(data) {
		if line[len(line)-1] != '\n' {
			return nil, fmt.Errorf("%s:%d: missing event newline", path, len(events)+1)
		}
		event, err := core.UnmarshalEvent(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, len(events)+1, err)
		}
		events = append(events, event)
	}
	return events, nil
}

// Append writes a complete JSON line before updating the event mirror.
func (s *Session) Append(event core.Event) error {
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

	file, err := os.OpenFile(filepath.Join(s.dir, eventLogName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	n, writeErr := file.Write(append(record, '\n'))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		if n > 0 {
			s.appendErr = fmt.Errorf("event log append left the file state uncertain: %w", err)
		}
		return err
	}
	s.events = append(s.events, stored)
	return nil
}

// Events returns a copy of the ordered event slice. Its entries are read-only.
func (s *Session) Events() []core.Event {
	return slices.Clone(s.events)
}

// PeakTokens returns the highest recorded context usage for a completed request.
func (s *Session) PeakTokens() int {
	peak := 0
	for _, event := range s.events {
		if metrics, ok := event.(*core.RequestMetrics); ok {
			peak = max(peak, metrics.UsedContext)
		}
	}
	return peak
}
