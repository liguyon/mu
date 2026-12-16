//go:build unix

package tool

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func runBash(ctx context.Context, root, command string) (string, int, error) {
	output, writer, err := os.Pipe()
	if err != nil {
		return "", -1, err
	}
	cmd := exec.CommandContext(ctx, BashTool, "-c", command)
	cmd.Dir = root
	// Git inspection can refresh and rewrite the index under an optional lock.
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = writer, writer
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			err = os.ErrProcessDone
		}
		// Stop reading even if a descendant outside the group still has the pipe.
		return errors.Join(err, output.SetReadDeadline(time.Now().Add(250*time.Millisecond)))
	}
	if err := cmd.Start(); err != nil {
		return "", -1, errors.Join(err, writer.Close(), output.Close())
	}
	closeErr := writer.Close()
	// Keep CommandContext's cancellation active until combined output is drained,
	// including when the shell exits before a child that inherited the pipe.
	data, readErr := io.ReadAll(output)
	waitErr := cmd.Wait()
	return string(data), cmd.ProcessState.ExitCode(), errors.Join(waitErr, readErr, closeErr, output.Close())
}
