# Add vertical padding to the prompt

- Context:
  - `internal/ui/layout.go`, `internal/ui/editor.go`
  - `docs/develop/tickets/008-terminal-layout.md`
- Scope:
  - `internal/ui/layout.go` and prompt layout tests

## Implementation tasks

- Add one full-width row of the prompt background above and below the normal editor. Use Lip Gloss `PaddingVertical(1)` and use the style's padding/frame getters in layout math. Verify that rendering preserves the editor's existing line breaks and terminal cell widths. If block rendering rewraps a row, keep the existing inline row rendering and use Lip Gloss to render the padding rows.
- Keep the existing editor content cap. Enable the padding only when the capped editor, both padding rows, and one transcript row fit. Include the padded block in the existing layout accounting and offset the cursor by the top padding. Keep padding inside the background and keep the footer pinned.
- Update existing prompt row-position assertions in `layout_polish_test.go` and `input_palette_test.go` for the padding. Keep submitted user messages and approval controls at their existing sizes.

## Acceptance tests

- `internal/ui/prompt_padding_test.go` checks full-width themed padding around multiline input, cursor alignment, and the compact terminal fallback through `View`.

### Terminal verification checklist

- [ ] In both terminal themes, check the blank prompt, wrapped input, and input with explicit newlines. Verify the padding shares the prompt background and the cursor follows the active line.
- [ ] Shrink to three rows and verify typing remains visible. Grow the window and confirm both padding rows return.
- [ ] Submit a prompt and check the busy prompt, pinned footer, and approval controls.

## Acceptance criteria

- The normal prompt has one background-colored blank row above and below its text when the row budget permits, including during busy turns.
- Cursor placement and existing editor wrapping and scrolling are preserved. The rendered view stays within the terminal height.
- Compact terminals omit both padding rows together to preserve the editor and transcript space. Approval controls and submitted user messages retain their current layout.

## Decisions

- Apply the requested padding to the live textarea. Use one terminal row at each edge.
