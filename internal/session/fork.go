package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/liguyon/mu/internal/core"
)

const forkStagingDir = ".fork-staging"

// Fork publishes a locked session containing the events before the selected
// user event, followed by tail. The caller keeps ownership of the source.
func (s *Session) Fork(ctx context.Context, cutoff int, tail ...core.Event) (_ *Session, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("session is closed")
	}
	startedAt := time.Now().UTC()
	prefix, err := forkPrefix(s.events, cutoff, startedAt)
	if err != nil {
		return nil, err
	}
	pending, err := ReadApproval(s.ID(), prefix)
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return nil, fmt.Errorf("%w: fork prefix has a pending approval", ErrInvalidSession)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}

	root := filepath.Dir(s.dir)
	staging := filepath.Join(root, forkStagingDir)
	if err = prepareForkStaging(staging); err != nil {
		return nil, err
	}
	fork, err := create(staging, startedAt)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, fork.Close(), os.RemoveAll(fork.dir))
		}
	}()

	if err = rebindForkApprovals(prefix, fork.ID()); err != nil {
		return nil, err
	}
	if err = s.populateFork(fork, prefix, tail); err != nil {
		return nil, err
	}
	finalDir := filepath.Join(root, filepath.Base(fork.dir))
	if _, statErr := os.Lstat(finalDir); !errors.Is(statErr, os.ErrNotExist) {
		if statErr == nil {
			statErr = os.ErrExist
		}
		return nil, fmt.Errorf("publish fork %s: %w", finalDir, statErr)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = os.Rename(fork.dir, finalDir); err != nil {
		return nil, fmt.Errorf("publish fork %s: %w", finalDir, err)
	}
	fork.dir = finalDir
	return fork, nil
}

func prepareForkStaging(path string) error {
	if err := os.Mkdir(path, 0o700); !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("fork staging path %s is not a directory", path)
	}
	return nil
}

func forkPrefix(events []core.Event, cutoff int, startedAt time.Time) ([]core.Event, error) {
	if cutoff < 0 || cutoff >= len(events) {
		return nil, fmt.Errorf("fork cutoff %d is out of range", cutoff)
	}
	if _, ok := events[cutoff].(*core.User); !ok {
		return nil, fmt.Errorf("fork cutoff %d does not identify a user event", cutoff)
	}
	for i, event := range events[:cutoff] {
		if start, ok := event.(*core.SessionStart); ok {
			prefix := slices.Clone(events[:cutoff])
			copied := *start
			copied.StartedAt = startedAt
			prefix[i] = &copied
			return prefix, nil
		}
	}
	return nil, errors.New("fork prefix has no session start")
}

func (s *Session) populateFork(fork *Session, prefix, tail []core.Event) error {
	copied := make(map[string]struct{})
	for _, event := range prefix {
		appendEvent := fork.Append
		if trace, ok := event.(*core.Trace); ok && trace.Decision != nil {
			appendEvent = fork.AppendSynced
		}
		if err := appendEvent(event); err != nil {
			return err
		}
		var id string
		switch event := event.(type) {
		case *core.User:
			id = event.ArtifactID
		case *core.ToolResult:
			id = event.ArtifactID
		}
		if _, ok := copied[id]; id == "" || ok {
			continue
		}
		number := artifactNumber(id)
		if number == 0 {
			return fmt.Errorf("invalid fork artifact ID %q", id)
		}
		if err := copyArtifact(s.ArtifactPath(id), fork.ArtifactPath(id)); err != nil {
			return fmt.Errorf("copy fork artifact %q: %w", id, err)
		}
		copied[id] = struct{}{}
		fork.lastArtifact = max(fork.lastArtifact, number)
	}
	for _, event := range tail {
		if err := fork.Append(event); err != nil {
			return err
		}
	}
	return nil
}

// rebindForkApprovals preserves the validated, consumed decisions in the
// prefix. Its event positions are unchanged and its tokens belong to the fork.
func rebindForkApprovals(prefix []core.Event, id string) error {
	for i, event := range prefix {
		trace, ok := event.(*core.Trace)
		if !ok || trace.Approval == nil {
			continue
		}
		stop := *trace.Approval
		assistant, _ := prefix[stop.AssistantIndex].(*core.Assistant)
		token, err := core.ApprovalID(id, stop.AssistantIndex, stop.CallIndex, assistant.ToolCalls[stop.CallIndex])
		if err != nil {
			return err
		}
		stop.SessionID, stop.ID = id, token
		stopTrace := *trace
		stopTrace.Approval = &stop
		prefix[i] = &stopTrace

		record, _ := prefix[i+1].(*core.Trace)
		decisionTrace := *record
		decision := *decisionTrace.Decision
		decision.ID = token
		decisionTrace.Decision = &decision
		prefix[i+1] = &decisionTrace
	}
	return nil
}

func copyArtifact(source, destination string) (err error) {
	// Opening without following symlinks or waiting on FIFOs lets us check the
	// type of the actual file being copied.
	input, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, input.Close()) }()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", source)
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	return errors.Join(err, output.Close())
}
