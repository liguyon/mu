# Wire session commands and graceful shutdown into the TUI

- Context:
  - `docs/plan.md`, item 18
  - `docs/spec.md`, §§6.6, 8, 9.2–9.3 and 9.7
  - `docs/architecture.md`, §§4 and 6–8
  - `internal/ui/ui.go`, command dispatch, event pump, and terminal entry point
  - `internal/ui/transcript.go` and `internal/ui/layout.go`, transcript blocks and prompt controls
  - `internal/agent/lifecycle.go`, lifecycle methods and `SessionView`
  - `internal/agent/turn.go:44–64`, final turn notifications
- Scope:
  - `internal/ui/`, command dispatch, lifecycle result handling, picker, confirmation, replay, and shutdown
  - `internal/agent/`, shutdown and any replay metadata shared with the UI
  - `cmd/mu/main.go` if needed to connect terminal and Agent cleanup

## Implementation tasks

- Dispatch `/new`, `/resume`, and `/reload` from the idle editor as Bubble Tea commands. Keep the event pump active during operations and guard against another edit or submission until each command finishes. Report failures as transcript warnings and restore the editor.
- Use `Sessions` to populate an in-model picker with start time, model, first user line, and peak tokens. Keep the selection visible as it moves. Use Up, Down, and Enter to choose an entry and Ctrl+C to dismiss the picker. Show an empty-state notice if there are no sessions. Send the selected session ID to `Resume`.
- Show an Agent `Ask{Kind: Confirm}` message, including the estimated time when supplied, with y/n choices. Send one answer. A declined operation leaves the active transcript and footer intact. Keep confirmation separate from tool approval and its permanent allow choice.
- On a successful new or resumed session, replace the previous transcript and set the viewport to follow the new history. Translate replayed users, assistant prose, repaired calls with their paired results, and traces through the live block renderer. Retain the brief tool description and result summary, including recorded artifacts, and keep raw tool content out of the viewport. Prefer a recorded user display label when present. For reload, retain live history and apply the new recorded trace. Refresh model, quant, Wq, and budget measurements from the active session and clear metrics belonging to the former session.
- Route Escape, `/quit`, and terminal shutdown to the same interrupt and finish sequence. Keep receiving notifications until `Done` for an active turn. For pending lifecycle work, cancel and wait for its result. Ensure an unexpected Bubble Tea exit still cancels and drains pending work before releasing the active writer with `Agent.Close`. Keep Escape global and Ctrl+C as the interrupt key.

## Acceptance tests

- `internal/ui/session_commands_test.go`: `TestSessionCommandNew` covers dispatch, history reset and footer refresh. `TestSessionCommandResume` covers picker metadata and selection, confirmation and decline, replayed tool pairs and traces, and the refreshed footer. `TestSessionCommandReload` covers confirmation, decline, and the recorded reload notice and footer.
- `internal/ui/ui_test.go`: `TestEscapeQuits` covers idle exit, a single interrupt for repeated Escape during a turn, and quit after `Done`. `TestInterruptAndQuit` covers Ctrl+C and `/quit`.
- `internal/agent/shutdown_test.go`: `TestSessionShutdownClosesWriter` covers cancellation during approval after the terminal stops reading events, persisted interrupt results, and immediate reopening of the session after shutdown.

## Acceptance criteria

- Lifecycle commands operate on the Agent and stay out of submitted conversation input. Errors and cancellations restore idle input and keep the current session view.
- The picker shows log-derived metadata and resumes the chosen session after the user accepts the visible cost. Reload follows the same confirmation flow.
- New starts an empty transcript. Resume shows the selected history with the same user, assistant, tool, and trace presentation used live. Reload keeps the current history and shows the logged notice. Session changes update the footer to match the active model and window.
- Quit cancels active work, lets the Agent finish recording the interrupt, and releases the session lock before returning to the shell.

### Terminal verification checklist

- [ ] Run `make run`, submit a prompt, then run `/new`. Confirm that the transcript clears and the new session accepts input.
- [ ] Run `/resume`, move the selection through several sessions, and check the listed metadata and selection on a short terminal. Decline the cost once, then accept it. Check the restored transcript and footer.
- [ ] Run `/reload`, confirm the cost, and check that the existing conversation stays visible with the reload notice.
- [ ] Press Escape while generating or during tool approval. Repeat from another run by sending SIGTERM from a second terminal. Reopen the interrupted session and check its interrupt trace and any paired results. Verify that `/quit` releases the lock from the idle editor.

## Decisions
