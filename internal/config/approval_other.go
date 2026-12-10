//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package config

import (
	"errors"
	"os"
)

func lockApprovalDirectory(string) (*os.File, error) {
	return nil, errors.ErrUnsupported
}
