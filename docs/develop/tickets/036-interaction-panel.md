# Unify the terminal interaction panel

- Context
  - Tickets 026 and 030
- Scope
  - `internal/ui/layout.go`, `internal/ui/approval.go`, `internal/ui/ui.go`

## Implementation tasks

- Give the active mode ownership of its content and cursor. Apply the full-width prompt background, one-cell horizontal inset, and one row of top and bottom padding in the shared panel layout. Include approval, denial, and the existing session interaction modes in the layout. Keep the agent state above the panel and the footer below it.
- Reserve three content rows for both approval steps. Render the question and `[y] allow once · [n] deny · [a] always` with a blank third row. Show `[a] always` only when available. Use compact bracketed keys on narrow terminals.
- Render denial as a heading, a single-line reason field with horizontal scrolling, and a help row. Enter submits, including an empty reason. Escape returns to choices without answering. Preserve the underlying prompt draft and cursor.
- Bind Ctrl+D to quit at an idle, empty prompt. Keep /quit and Ctrl+C. Route Escape to the active interaction first, including existing session picker and confirmation dismissal where applicable. At the plain prompt Escape has no action.
- During implementation, update stale choice text and viewport expectations in `footer_test.go`, `zero_viewport_test.go`, and `ui_test.go`. Replace old Escape-to-quit assertions with checks for the agreed behavior and retain interrupt coverage through Ctrl+C. Review prompt padding and cursor assertions for the shared inset. Remove obsolete assertions only when they cover behavior deliberately retired.

## Acceptance tests

Manual terminal checks.

- In light and dark terminals trigger approvals with and without persistent approval available. Press n, enter a long reason, and press Escape. Check that the transcript preview, state, and footer stay in place across both steps and the background covers the full panel.
- Verify y and a where offered, then deny once with a reason and once with an empty reason. Check that each response is sent once.
- Resize to a short or narrow terminal. Check compact choices and that decorative padding yields before content and preview space. Verify that changing approval steps still uses the same height budget.
- Check Ctrl+D on an empty idle prompt, with a draft, and during an active operation. Check Escape at a plain prompt and Ctrl+C during approval.

## Acceptance criteria

- The panel renders as one surface with the cursor in the active editor.
- Switching approval steps preserves the panel height and the positions of surrounding rows.
- Escape dismisses locally and Ctrl+D quits only from an idle, empty prompt.

## Decisions

- Use the existing prompt colors and omit a drawn border.
- Reserve one transcript row when the terminal has at least two rows. If the panel has fewer than three rows, drop the help or blank row first and the heading second. Drop the horizontal inset below three columns and show bare choice keys when the bracketed keys exceed the content width.
- Escape discards the reason draft and returns to the approval choices. Escape at the choices leaves the approval pending. In a session confirmation it answers no, and in the session picker it closes the picker.
- On short terminals, keep the selected session in view and keep the confirmation keys visible.
