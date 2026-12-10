# Render the session head report inside the TUI

- Context
  - Tickets 033 and 035
- Scope
  - `cmd/mu/startup.go`, the lifecycle result in `internal/agent`, and `internal/ui/ui.go`

## Implementation tasks

- Carry the formatted head budget report with the successful new-session result. Render it as the first entry in the new session transcript after applying the session and before returning to the prompt.
- Stop direct terminal writes from the interactive lifecycle path. Check diagnostics emitted by the head builder as well as the budget report itself. Keep pre-launch diagnostics on the startup writer and route interactive errors through the existing TUI error path.
- Update existing lifecycle or startup assertions if they expect the interactive report on the diagnostics writer. Preserve coverage for startup diagnostics and head-cap failures.

## Acceptance tests

Manual terminal checks.

- Start mu and run /new twice. After each successful reset check for one head report above the state row, a normal empty prompt with a visible cursor, and immediate typing.
- Check /resume and /reload for duplicate new-session reports or output drawn over the prompt. Exercise a failed session operation and verify the existing UI reports the error and remains usable.

## Acceptance criteria

- Successful /new shows one head report in the new transcript and leaves the prompt ready to type.
- Interactive lifecycle diagnostics cannot write over the TUI.

## Decisions

- Keep the full head budget breakdown in the transcript.
- Suppress nonfatal skill collision diagnostics during /new. Startup still reports them, and lifecycle failures appear through the TUI warning path.
- Keep the report in the live transcript. /resume does not replay it, and /reload does not add another copy.
