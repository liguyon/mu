package session

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/liguyon/mu/internal/core"
)

// Info describes a session using its directory and log.
type Info struct {
	StartedAt     time.Time
	Dir           string
	Model         string
	FirstUserLine string
	PeakTokens    int
}

// ListFailure identifies a session whose log could not be read.
type ListFailure struct {
	Err error
	ID  string
}

// List returns sessions in descending start time order and any per-session failures.
func List(workspace string) (infos []Info, failures []ListFailure, err error) {
	root, err := filepath.Abs(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil {
		return nil, nil, err
	}
	archive, err := os.Open(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, archive.Close()) }()
	for {
		entries, readErr := archive.ReadDir(64)
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name() == forkStagingDir {
				continue
			}
			info, hasStart, infoErr := readSessionInfo(filepath.Join(root, entry.Name()))
			if infoErr != nil {
				failures = append(failures, ListFailure{ID: entry.Name(), Err: infoErr})
			} else if hasStart {
				infos = append(infos, info)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, nil, readErr
		}
	}
	slices.SortFunc(infos, func(a, b Info) int {
		if order := b.StartedAt.Compare(a.StartedAt); order != 0 {
			return order
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	slices.SortFunc(failures, func(a, b ListFailure) int { return strings.Compare(a.ID, b.ID) })
	return infos, failures, nil
}

func readSessionInfo(dir string) (Info, bool, error) {
	info := Info{Dir: dir}
	foundStart := false
	foundUser := false
	_, _, err := walkEvents(filepath.Join(dir, eventLogName), func(event core.Event) {
		switch event := event.(type) {
		case *core.SessionStart:
			if !foundStart {
				info.StartedAt = event.StartedAt
				info.Model = event.Model
				foundStart = true
			}
		case *core.User:
			if !foundUser {
				line, _, _ := strings.Cut(event.Text, "\n")
				line = strings.TrimSuffix(line, "\r")
				info.FirstUserLine = truncatePreview(line)
				foundUser = true
			}
		case *core.RequestMetrics:
			info.PeakTokens = max(info.PeakTokens, event.UsedContext)
		}
	})
	return info, foundStart, err
}

func truncatePreview(text string) string {
	count, last := 0, 0
	for start := range text {
		if count == 80 {
			return text[:last] + "…"
		}
		count++
		last = start
	}
	return strings.Clone(text)
}
