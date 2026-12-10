package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
)

// SaveBashApproval adds a complete argument vector to the user approval file.
func SaveBashApproval(dir string, argv []string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := lockApprovalDirectory(dir)
	if err != nil {
		return fmt.Errorf("lock approval directory: %w", err)
	}
	defer lock.Close() //nolint:errcheck // Closing releases the lock after the transaction's result is fixed.

	_, additions, err := LoadApproval(dir)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(additions.BashExactApprovals, func(saved []string) bool {
		return slices.Equal(argv, saved)
	}) {
		return nil
	}
	additions.BashExactApprovals = append(additions.BashExactApprovals, argv)
	return replaceApprovalFile(filepath.Join(dir, "allow.toml"), additions)
}

func replaceApprovalFile(path string, additions ApprovalAdditions) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".allow-")
	if err != nil {
		return err
	}
	writeErr := toml.NewEncoder(file).Encode(additions)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}
