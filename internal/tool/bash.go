package tool

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/liguyon/mu/internal/core"
)

const defaultTimeout = 30 * time.Second

var errToolTimeout = errors.New("tool timeout expired")

func (r *Runner) bash(ctx context.Context, args arguments) core.ToolOutput {
	command, err := args.text(commandArg)
	if err != nil {
		return argumentFailure(bashTool, err)
	}
	if strings.TrimSpace(command) == "" {
		return failure("bash failed because command is empty. Provide a Bash command.")
	}
	milliseconds, err := args.positiveInt(timeoutArg, math.MaxInt64/int64(time.Millisecond))
	if err != nil {
		return argumentFailure(bashTool, err)
	}
	if r.rootErr != nil {
		return failure(fmt.Sprintf("bash failed because the workspace path is invalid (%v). Set a valid workspace root.", r.rootErr))
	}

	timeout := defaultTimeout
	if milliseconds != 0 {
		timeout = time.Duration(milliseconds) * time.Millisecond
	}
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, errToolTimeout)
	defer cancel()

	raw, code, err := runBash(ctx, r.root, command)
	summary := fmt.Sprintf("exit %d", code)
	if err == nil {
		return core.ToolOutput{Kind: core.ToolOutputCommand, Raw: raw, Summary: summary, ExitCode: code}
	}
	var message string
	switch {
	case errors.Is(context.Cause(ctx), errToolTimeout):
		message = fmt.Sprintf("bash timed out after %d ms. Increase timeout_ms.", timeout.Milliseconds())
	case errors.Is(ctx.Err(), context.Canceled):
		message = "bash was interrupted because the caller canceled it. Rerun the command."
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		message = "bash timed out because the caller deadline expired. Rerun with a longer caller deadline."
	case code > 0:
		message = "bash failed with " + summary + ". Check the command and its output."
	default:
		message = fmt.Sprintf("bash could not complete (%v). Check the command and workspace.", err)
	}
	summary = oneLine(message)
	if raw != "" {
		message += "\n" + raw
	}
	return core.ToolOutput{
		Kind: core.ToolOutputCommand, Raw: message, Summary: summary,
		ExitCode: code, IsError: true,
	}
}
