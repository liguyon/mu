# Launch the minimal terminal harness

- Context:
  - `docs/plan.md:77-84,129-143,160-168`
  - `docs/architecture.md:118-148,186-204,218-224`
  - `docs/spec.md:169-171,187-214,290-303,310-351`
  - `internal/agent/agent.go`, `internal/agent/event.go`, `internal/agent/calls.go`, `internal/agent/turn.go`
  - `internal/config/config.go`, `internal/config/budget.go`, `internal/server/client.go:17-59`, `internal/session/session.go:23-73`
- Scope:
  - `cmd/mu/main.go`, `cmd/mu/startup.go`, `cmd/mu/startup_test.go`
  - `internal/ui/`
  - `internal/agent/calls.go` if needed to include artifact references in tool result summaries
  - `go.mod`, `go.sum`

## Implementation tasks

- Implement one Bubble Tea v2 model with a scrollable transcript, a multiline editor, a one-word state indicator, and an inline approval prompt. Schedule one event read at a time from `Init` and re-arm it after each event.
- Append submitted user text and combine consecutive assistant deltas into a plain wrapped prose block. Render tool calls and results by call ID on two adjacent lines. Fit summaries to the viewport width, keep only the first line of an error at up to 120 characters, and include available artifact references without showing raw tool output. Dim traces with Lip Gloss v2. Use terminal defaults and remappable ANSI accents.
- Use Enter to submit, Alt+Enter for a newline, and Page Up and Page Down to scroll. Lock the editor as soon as a turn is submitted and unlock it on `Done`. Ctrl+C interrupts an active turn. Recognize `/quit` while idle.
- In the approval prompt, show the full Bash command, a line diff from the edit arguments with the path, or the write path and proposed contents. Make the full preview reachable by scrolling. Use `y` to allow once or `n` to open a denial reason field. Enter confirms denial, including with an empty reason. Send at most one answer and clear the prompt on answer or cancellation.
- Treat the current directory as the workspace. Load config, fetch server properties with a timeout, check the per-slot minimum, and derive the budget before creating a session. Report startup failures on stderr with a nonzero exit status. Include the configured URL in connection failures and the actual window, required minimum, and `--ctx-size` in minimum-window failures.
- Build the system head from a short coding prompt and the workspace's root `AGENTS.md` when present. Record the frozen head, deterministic hash of the tool schemas, model, and window values in the first session event. Wire the existing server client, budget, session, workspace tools with artifact resolution, and agent prompt policy, then start the terminal program.

## Acceptance tests

- `internal/ui/ui_test.go` covers multiline submission, busy input gating until `Done`, the event pump, streamed prose, adjacent tool lines, first-line tool errors, traces, and resubmission in `TestTurnTranscript`.
- `internal/ui/ui_test.go` covers the Bash, edit, and write previews, allow once, and denial with or without a reason in `TestApproval`.
- `internal/ui/ui_test.go` covers interruption with an unanswered prompt and idle exit via `/quit` in `TestInterruptAndQuit`.
- `cmd/mu/startup_test.go` covers configured startup, frozen session metadata, the turn budget, and a real workspace read through the wired agent against a local fake server in `TestStartupWiresWorkspaceTurn`.
- `cmd/mu/startup_test.go` covers early failure without session creation in `TestStartupRejectsUnreachableServer` and `TestStartupRejectsSmallWindow`.

### Terminal verification checklist

- [x] Start `mu` in a disposable repository using a reachable llama-server. Ask it to fix a small bug, approve the edit once, and verify the resulting diff and the session log.
- [x] Resize the terminal while the transcript is visible. Check wrapping for long prose, two-line tool summaries, and access to a long approval preview. Scroll back with Page Up and return to the bottom with Page Down.
- [x] Compare the transcript in light and dark terminal palettes. Check that regular text uses the terminal foreground, traces remain legible, and any accents inherit the configured ANSI palette. Pseudo-terminal captures confirmed terminal-default text, indexed cyan, and faint traces in both profiles. Visual legibility in a graphical terminal remains unchecked.

## Acceptance criteria

- A healthy startup opens the terminal UI and records a session with a frozen system head, schema hash, server model, and budget. A workspace read uses the launch directory. An unreachable server or too-small per-slot window stops startup before a session is created.
- The transcript displays user input, streamed assistant text, adjacent tool summaries, and dim traces. Long tool summaries fit the terminal and approval content remains inspectable in full.
- Multiline input is accepted when idle. Keystrokes during a turn do not queue another submission. Ctrl+C cancels the turn or approval wait and `Done` restores normal input. `/quit` exits from idle without a model request.
- Approval previews show the supplied arguments and a decision yields one reply. The user can deny with or without a reason. Interrupting an approval does not grant it.

## Decisions

- The first commit contains compiling stubs and intentionally failing acceptance tests.
- Keep Bubble Tea imports in `internal/ui`. Use the narrow turn facade for the UI tests and the concrete agent at startup.
- M1.6 uses the minimum-window guard and existing prompt policy. The head-cap breakdown, tool-bearing startup probe, and running-quit lifecycle are M4. Persistent approval is M2. Metrics and input history are M6. Reasoning mode is M7.
- Startup allows five seconds for `/props` and uses the reasoning-off budget and template setting. An absent root `AGENTS.md` leaves the core prompt in place. Other read errors stop startup.
- The schema hash is SHA-256 over deterministic JSON of the ordered tool schemas. Tool result summaries put stored artifact aliases first so they survive truncation.
- The viewport follows the transcript until the user scrolls up. A new approval shows the start of its preview and answering or canceling it returns to the live transcript. An edit preview shows the removed and added argument lines as one replacement. Terminal control characters are displayed as escaped text.
- The editor starts a turn only for nonblank input and recognizes `/quit` with surrounding whitespace. Regular text inherits the terminal foreground and background. User-message markers use ANSI cyan and traces use the terminal's faint style.
