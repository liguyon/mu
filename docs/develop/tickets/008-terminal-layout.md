# Anchor the transcript and distinguish the prompt

- Context
  - `docs/spec.md:310-315,349-352,361-366`
  - `docs/architecture.md:194-204`
  - `docs/develop/tickets/007-pinned-footer.md`
  - `internal/ui/layout.go:16-73`, `internal/ui/transcript.go:80-107,132-158`
  - `internal/ui/ui.go:91-114`, `internal/ui/editor.go:90-105`
- Scope
  - `internal/ui/layout.go`, `internal/ui/ui.go`, `internal/ui/transcript.go`, `internal/ui/layout_polish_test.go`
  - `docs/spec.md`

## Implementation tasks

- Select visible transcript lines using the existing viewport. Use Lip Gloss top placement to pad the remaining transcript rows below those lines. Keep shared row accounting for rendering, paging, and cursor positioning, including a zero-height transcript viewport.
- Render the full activity label on a reserved line immediately above the active controls. Keep the normal textarea renderable during busy turns, using the existing input gating and hiding its cursor. Keep the approval preview in the transcript viewport and put the existing approval choices or denial editor in the prompt region.
- Use a shared Lip Gloss background for the regular textarea and submitted user messages. Style already-wrapped rows to full terminal width so the cursor and wrapping stay aligned. Use a light and dark palette selected through Bubble Tea's background color support, with a readable fallback for terminals that supply no theme information. Ensure cached messages reflect palette changes.
- Update the UX layout section to describe the transcript, state row, prompt, and approval placement.

## Acceptance tests

- `internal/ui/layout_polish_test.go` checks top placement, pinned input, paging, and follow behavior in `TestTranscriptStartsAtTopAndFollowsWhenFull`.
- `internal/ui/layout_polish_test.go` checks separate state and prompt rows, full activity labels, input gating, and approval controls in `TestActivityAbovePrompt`.
- `internal/ui/layout_polish_test.go` checks that user and input rows have a background and span the viewport width, including wrapped content, in `TestUserInputBackgrounds`.
- Existing tests cover the editor cursor with multiline input and resize, and approval previews and the denial editor on compact terminals.

### Terminal verification checklist

- [ ] Submit a short prompt in a tall terminal and watch a streamed reply fill downward. Keep streaming past viewport height, page up during output, and page back down to the latest lines.
- [ ] Check the state line during generation, tool execution, and approval. Try allowing and denying a call, then shrink the terminal to two rows and confirm the preview and controls remain reachable.
- [ ] In light and dark terminal themes, check that the textarea and user messages have the same shade through the right edge, including the empty textarea and wrapped or blank lines. Check that the cursor, prompt sign, user text, and wide graphemes stay readable. Check that assistant output, tool output and trace rows use the ordinary background.

## Acceptance criteria

- The first transcript line is at the top. New lines fill downward until the viewport fills. Output follows the tail when the viewport is at the bottom, and new output preserves the user's view while paged back. The prompt and footer stay pinned.
- At normal dimensions, the state occupies a dedicated row in idle and busy modes. It displays the full activity label when it fits. The normal prompt begins with `›` in both modes. During a turn it stays visible with editing disabled and no editor cursor.
- During approval, the state displays `awaiting approval` when the state row fits. The choices or denial editor occupy the prompt region, with the preview scrollable above them. At compact heights, preserve the active controls and a transcript or preview row whenever height permits. The state row can disappear to make room.
- The textarea and user messages have a shared, full-width background. Multiline input, wrapped text, and cursor placement still work. Other transcript rows use the terminal background.

## Decisions

- Display `idle` on the reserved state row. Approval controls replace the normal textarea.
- Keep viewport sizing, paging, and cursor offsets explicit. Use Lip Gloss for placement and backgrounds. Ticket 009 owns the startup metrics.
- At compact heights, reserve the active controls first, then one transcript row, then the state row, then any footer rows that fit. Truncate activity labels that exceed the terminal width.
- Use explicit ANSI 256-color foreground and background pairs for readable input text. Start with the dark pair as the fallback and refresh cached user rows when a background reply changes the palette.
