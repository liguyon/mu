package tool_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

func TestBash(t *testing.T) {
	t.Parallel()
	requireBash(t)
	for _, tc := range []struct {
		name     string
		command  string
		exitCode int
	}{
		{name: "workspace and both streams", command: "test -f notes.txt || exit 9; printf 'stdout\\n'; printf 'stderr\\n' >&2"},
		{name: "nonzero exit", command: "printf 'stdout\\n'; printf 'stderr\\n' >&2; exit 7", exitCode: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			putFile(t, filepath.Join(root, notesFile), "")
			got := tool.New(root, nil).Run(t.Context(), call(t, bashTool, map[string]any{commandArg: tc.command}))
			if tc.exitCode == 0 {
				checkSuccess(t, got, core.ToolOutputCommand, "exit 0")
				if got.Raw != "stdout\nstderr\n" {
					t.Errorf("combined output = %q", got.Raw)
				}
			} else {
				checkError(t, got, bashTool, "exit 7", "check the command")
				if !strings.Contains(got.Raw, "stdout\nstderr\n") || !strings.Contains(got.Summary, "exit 7") {
					t.Errorf("nonzero result lost command output or summary status: %+v", got)
				}
			}
			if got.ExitCode != tc.exitCode || got.Kind != core.ToolOutputCommand {
				t.Errorf("Run = %+v, want command result with exit code %d", got, tc.exitCode)
			}
		})
	}
}

func TestBashTimeout(t *testing.T) {
	t.Parallel()
	requireBash(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	runner := tool.New(t.TempDir(), nil)
	got := runner.Run(ctx, call(t, bashTool, map[string]any{commandArg: "sleep 5", timeoutArg: 100}))
	checkError(t, got, bashTool, "timed out", timeoutArg)
	if ctx.Err() != nil {
		t.Error("Run exceeded the caller's deadline while enforcing a shorter tool timeout")
	}
	if got.Kind != core.ToolOutputCommand || got.ExitCode != -1 {
		t.Errorf("Run = %+v, want command result with no exit status", got)
	}
}

func requireBash(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath(bashTool); err != nil {
		t.Skip("bash is unavailable")
	}
}
