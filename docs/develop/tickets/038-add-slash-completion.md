# Complete slash commands and skills above the prompt

- Context
  - Tickets 034 and 036
- Scope
  - `internal/ui/ui.go`, `internal/ui/layout.go`, and the built-in command and skill registry wiring

## Implementation tasks

- Show matching built-ins and skills above the prompt while editing an initial slash command name. Filter as the name changes, deduplicate using dispatch precedence, and stop offering name completions once arguments begin.
- Extend the prompt surface upward with a bounded list. Highlight the selected row, scroll to keep it visible, and keep the agent state above the list. Preserve the prompt and footer positions while opening or closing the list at ordinary heights.
- Route Up and Down to the list while open. Tab and Enter insert the selected name and a trailing space. Submission still requires Enter after completion. Escape dismisses the list without changing the draft and keeps it closed through cursor movement. Keep normal typing and horizontal editing available while the list is open.
- During implementation, review existing slash dispatch tests and update any key sequences that assume Enter submits while the menu is open. Retain the dispatch, live skill lookup, and argument coverage.

## Acceptance tests

Manual terminal checks.

- Type / and filter to built-ins and skills. Check selection, scrolling, and that visibility follows command-name editing. Exercise a shared command name if available and verify the selected name resolves with normal precedence.
- Use Tab and Enter to complete a name, type arguments, and submit. Check that accepting a name never executes it immediately and the arguments reach normal dispatch.
- Open the list, move through candidates, dismiss it with Escape, and use Up and Down in a multiline draft. Check that cursor movement does not reopen it.
- Resize with the menu open. Check that the selected row stays visible, the prompt is usable, and the menu shrinks before hiding the agent state.

## Acceptance criteria

- Up and Down move the editor cursor whenever the completion list is closed.
- Selecting a completion edits the draft without submitting it.
- The list uses the prompt surface and takes available space from the transcript.

## Decisions

- Build on ticket 036. Ticket 037 can be implemented independently.
