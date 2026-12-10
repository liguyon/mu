package session

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReserveArtifact persists the next artifact ID as an empty file.
func (s *Session) ReserveArtifact() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("session is closed")
	}
	if s.lastArtifact == math.MaxUint64 {
		return "", errors.New("artifact IDs exhausted")
	}
	id := "a" + strconv.FormatUint(s.lastArtifact+1, 10)
	file, err := os.OpenFile(s.ArtifactPath(id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	s.lastArtifact++
	if err := file.Close(); err != nil {
		return "", err
	}
	return id, nil
}

// WriteArtifact replaces a reserved artifact's contents.
func (s *Session) WriteArtifact(id string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session is closed")
	}
	path := s.ArtifactPath(id)
	if path == "" || artifactNumber(id) > s.lastArtifact {
		return fmt.Errorf("unreserved artifact ID %q", id)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unreserved artifact ID %q", id)
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".artifact-")
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

// ArtifactPath resolves a valid artifact ID to its path. Invalid IDs return "".
func (s *Session) ArtifactPath(id string) string {
	if artifactNumber(id) == 0 {
		return ""
	}
	return filepath.Join(s.dir, artifactsDir, id)
}

func artifactNumber(id string) uint64 {
	digits, ok := strings.CutPrefix(id, "a")
	if !ok {
		return 0
	}
	number, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || strconv.FormatUint(number, 10) != digits {
		return 0
	}
	return number
}
