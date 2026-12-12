package ui

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	tea "charm.land/bubbletea/v2"
)

const promptHistoryLimit = 200

type promptHistory struct {
	save     func() error
	dir      string
	entries  []string
	pending  []string
	saving   []string
	position int // Offset from the end. Zero means the editor is past the newest entry.
	loading  bool
}

type historyLoadResult struct {
	err     error
	entries []string
}

type historySaveResult struct{ err error }

func newPromptHistory(workspace string) promptHistory {
	if workspace == "" {
		return promptHistory{}
	}
	return promptHistory{dir: filepath.Join(workspace, ".mu"), loading: true}
}

func (h *promptHistory) load() tea.Cmd {
	if !h.loading {
		return nil
	}
	dir := h.dir
	return func() tea.Msg {
		entries, err := readPromptHistory(dir)
		if err != nil {
			err = fmt.Errorf("load prompt history: %w", err)
		}
		return historyLoadResult{entries: entries, err: err}
	}
}

func (h *promptHistory) finishLoad(entries []string) {
	h.entries = mergePromptHistory(entries, h.entries)
	h.loading = false
}

func (h *promptHistory) recall(direction int) (string, bool) {
	position := h.position + direction
	switch {
	case position < 0 || position > len(h.entries):
		return "", false
	case position == 0:
		h.position = 0
		return "", true
	default:
		h.position = position
		return h.entries[len(h.entries)-position], true
	}
}

func (h *promptHistory) accept(entry string) tea.Cmd {
	h.entries = appendPromptHistory(h.entries, entry)
	if h.dir == "" {
		return nil
	}
	h.pending = appendPromptHistory(h.pending, entry)
	return h.startSave()
}

func (h *promptHistory) startSave() tea.Cmd {
	// Wait for the startup snapshot so it cannot contain our own writes.
	if h.loading || h.save != nil || len(h.pending) == 0 {
		return nil
	}
	h.saving, h.pending = h.pending, nil
	dir, entries := h.dir, h.saving
	// Shutdown can run a queued command or join one that already started.
	save := sync.OnceValue(func() error { return savePromptHistory(dir, entries) })
	h.save = save
	return func() tea.Msg { return historySaveResult{err: save()} }
}

func (h *promptHistory) finishSave(err error) tea.Cmd {
	queued := len(h.pending) > 0
	h.completeSave(err)
	if queued {
		return h.startSave()
	}
	return nil
}

func (h *promptHistory) completeSave(err error) {
	if err != nil {
		h.pending = mergePromptHistory(h.saving, h.pending)
	}
	h.save, h.saving = nil, nil
}

func (h *promptHistory) flush() error {
	if h.save != nil {
		h.completeSave(h.save())
	}
	if len(h.pending) == 0 {
		return nil
	}
	// Saving reads the file under lock even if startup load was still pending.
	if err := savePromptHistory(h.dir, h.pending); err != nil {
		return err
	}
	h.pending = nil
	return nil
}

func mergePromptHistory(entries, pending []string) []string {
	for _, entry := range pending {
		entries = appendPromptHistory(entries, entry)
	}
	return entries
}

func appendPromptHistory(entries []string, entry string) []string {
	if len(entries) > 0 && entries[len(entries)-1] == entry {
		return entries
	}
	if len(entries) == promptHistoryLimit {
		copy(entries, entries[1:])
		entries[len(entries)-1] = entry
		return entries
	}
	return append(entries, entry)
}

func readPromptHistory(dir string) ([]string, error) {
	file, err := os.Open(filepath.Join(dir, "history.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := decodePromptHistory(file)
	return entries, errors.Join(err, file.Close())
}

func decodePromptHistory(r io.Reader) ([]string, error) {
	reader := bufio.NewReader(r)
	var entries []string
	for {
		line, err := reader.ReadBytes('\n')
		var entry *string
		if json.Unmarshal(line, &entry) == nil && entry != nil {
			entries = appendPromptHistory(entries, *entry)
		}
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func savePromptHistory(dir string, pending []string) error {
	if err := updatePromptHistoryFile(dir, pending); err != nil {
		return fmt.Errorf("save prompt history: %w", err)
	}
	return nil
}

func updatePromptHistoryFile(dir string, pending []string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close() //nolint:errcheck // Closing releases the directory lock after the transaction.
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("lock history directory: %w", err)
	}
	entries, err := readPromptHistory(dir)
	if err != nil {
		return err
	}
	return replacePromptHistory(dir, mergePromptHistory(entries, pending))
}

func replacePromptHistory(dir string, entries []string) error {
	file, err := os.CreateTemp(dir, ".history-")
	if err != nil {
		return err
	}
	writeErr := encodePromptHistory(file, entries)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, "history.jsonl")); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

func encodePromptHistory(w io.Writer, entries []string) error {
	buffer := bufio.NewWriter(w)
	encoder := jsontext.NewEncoder(buffer)
	for _, entry := range entries {
		if err := json.MarshalEncode(encoder, entry); err != nil {
			return err
		}
	}
	return buffer.Flush()
}
