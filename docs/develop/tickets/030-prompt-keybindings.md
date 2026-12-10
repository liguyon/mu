# Add Escape to quit and Ctrl+C to clear the prompt

- Context:
  - `internal/ui/ui.go`, especially `onKey` and `submit`
  - `internal/ui/ui_test.go`, especially `TestInterruptAndQuit`
- Scope:
  - `internal/ui/ui.go`
  - `internal/ui/ui_test.go`

## Implementation tasks

- Handle Escape in the global key switch and return the same quit command as `/quit`.
- Give an active turn priority on Ctrl+C. Keep the existing interrupt, approval cleanup, and repeat suppression until the turn ends.
- When idle, clear the whole prompt editor on Ctrl+C by resetting it to its zero value. This resets the cursor along with the text.

## Acceptance tests

- `internal/ui/ui_test.go`: `TestEscapeQuits` checks the quit command with an idle draft and during an active turn.
- `internal/ui/ui_test.go`: `TestCtrlCClearsPrompt` checks idle multiline draft clearing, empty prompt behavior, and fresh input after clearing.
- `internal/ui/ui_test.go`: `TestInterruptAndQuit` checks that Ctrl+C still interrupts once during approval and that `/quit` still quits.

## Acceptance criteria

- Escape quits from any UI state without submitting the draft.
- Ctrl+C clears an idle prompt, including whitespace-only and multiline drafts. On an empty idle prompt it has no visible effect.
- Ctrl+C interrupts an active turn at most once until Done, including while approval is pending. Interrupting dismisses the approval without sending a reply.
- `/quit` continues to quit.

## Decisions

- Escape is global. Ctrl+C retains priority for interrupting whenever a turn is active.
