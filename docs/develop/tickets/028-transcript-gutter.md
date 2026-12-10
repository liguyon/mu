# Give transcript items a shared marker column

- Context:
  - `internal/ui/transcript.go:45` stores submitted text, `:139` builds approval headers, and `:177` caches rendered rows.
  - `internal/ui/layout.go:69` renders the live prompt separately.
- Scope:
  - `internal/ui/transcript.go` and transcript acceptance tests.

## Implementation tasks

- Store submitted text and approval headers without their leading markers. Choose each first-row marker from the block kind and tool state during rendering.
- Reserve two terminal cells for the marker and gap before wrapping or truncating the content. Use a blank gutter on continuation rows. Keep the tree indent within the content width and align preview continuations with the argument text.
- Apply the submitted-user background across the assembled rows and keep the trace marker dim. Preserve width-based cache invalidation and approval viewport anchoring.

## Acceptance tests

- `internal/ui/transcript_gutter_test.go` checks alignment through the public UI view for user and streamed assistant rows, reasoning, traces, pending and completed tools, and approval previews. The existing public UI interfaces require no stubs.

### Terminal verification checklist

- [ ] Resize during streamed prose and an expanded multiline approval. Verify wrapping, tree indentation, and preview scrolling.
- [ ] Verify that the submitted-user background covers the gutter and that the trace marker is dim in light and dark terminals.
- [ ] Check one- and two-column widths for bounded rows and usable content.

## Acceptance criteria

- Submitted user items use `›` and assistant prose blocks use `•` on their first row. Further deltas in the same prose block leave a single marker. Wrapped and explicit continuation rows share the content start column.
- Tool headers keep `?`, `✓`, and `✗` in the gutter for approval, success, and failure or denial. Pending tools reserve an empty gutter. Results and approval previews retain their indented `└` in the content column.
- Trace blocks use a dim `~` and retain their trace kind in the text. Reasoning reserves an empty gutter. The live prompt and activity line keep their current layout.
- Rows fit the terminal width and are reflowed on resize.

## Decisions

- Use two cells for the gutter where at least one content cell remains. Below three columns, give the available width to content.
- Use `~` as a temporary marker for every trace kind.
- Omit the tree prefix when it would leave no room for result or preview text.
- Use an ellipsis for a wrapped row that still exceeds the available width, such as a double-width glyph in a one-cell content area.
