//go:build !unix

package tool

import (
	"context"
	"errors"
)

func runBash(context.Context, string, string) (string, int, error) {
	return "", -1, errors.New("process-group execution requires a Unix workspace")
}
