package tool_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

func TestBashCancelKillsProcessGroup(t *testing.T) {
	t.Parallel()
	requireBash(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	root := t.TempDir()
	runner := tool.New(root, nil)
	cmd := call(t, bashTool, map[string]any{
		commandArg: "sleep 10 & printf '%s %s\\n' \"$BASHPID\" \"$!\" > pids; wait",
	})
	done := make(chan core.ToolOutput, 1)
	go func() { done <- runner.Run(ctx, cmd) }()

	shellPID, childPID := awaitPIDs(t, filepath.Join(root, "pids"), done)
	t.Cleanup(func() {
		if processRunning(t, childPID) {
			if err := syscall.Kill(childPID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				t.Errorf("stop child: %v", err)
			}
		}
	})
	for _, pid := range []int{shellPID, childPID} {
		group, err := syscall.Getpgid(pid)
		if err != nil || group != shellPID {
			t.Errorf("process %d has group %d, err %v, want new group %d", pid, group, err, shellPID)
		}
	}

	cancel()
	select {
	case got := <-done:
		checkError(t, got, bashTool, "canceled", "rerun")
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return promptly after cancel")
	}
	if processRunning(t, shellPID) {
		t.Errorf("shell %d is still running after Run returned", shellPID)
	}
	deadline := time.Now().Add(time.Second)
	for processRunning(t, childPID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if processRunning(t, childPID) {
		t.Errorf("child %d is still running after cancellation", childPID)
	}
}

func awaitPIDs(t *testing.T, path string, done <-chan core.ToolOutput) (int, int) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case result := <-done:
			t.Fatalf("bash returned before starting a child: %+v", result)
		case <-deadline:
			t.Fatal("bash did not report shell and child PIDs")
		case <-ticker.C:
			data, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			var shell, child int
			if _, err := fmt.Sscan(string(data), &shell, &child); err == nil && shell > 0 && child > 0 {
				return shell, child
			}
		}
	}
}

func processRunning(t *testing.T, pid int) bool {
	t.Helper()
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	// procfs can return ESRCH when the process is reaped during the read.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	// Linux may keep a killed child as a zombie until its adoptive parent reaps it.
	_, status, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(status, "Z ")
}
