package session

import (
	"errors"
	"fmt"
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

// List returns workspace sessions in descending start time order.
func List(workspace string) ([]Info, error) {
	root, err := filepath.Abs(filepath.Join(workspace, ".mu", "sessions"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	infos := make([]Info, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == forkStagingDir {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		info, hasStart, err := readSessionInfo(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list session %s: %w", dir, err)
		}
		if hasStart {
			infos = append(infos, info)
		}
	}
	slices.SortFunc(infos, func(a, b Info) int {
		if order := b.StartedAt.Compare(a.StartedAt); order != 0 {
			return order
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	return infos, nil
}

func readSessionInfo(dir string) (Info, bool, error) {
	events, _, _, err := scanEvents(filepath.Join(dir, eventLogName))
	if err != nil {
		return Info{}, false, err
	}
	info := Info{Dir: dir}
	foundStart := false
	foundUser := false
	for _, event := range events {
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
	}
	return info, foundStart, nil
}

func truncatePreview(text string) string {
	runes := []rune(text)
	if len(runes) <= 80 {
		return text
	}
	return string(runes[:79]) + "…"
}
