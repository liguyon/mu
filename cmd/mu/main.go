// mu harness
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/liguyon/mu/internal/ui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	workspace, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("locate workspace: %w", err)
	}
	a, footer, skills, err := start(context.Background(), workspace)
	if err != nil {
		return err
	}
	return ui.Run(a, footer, skills)
}
