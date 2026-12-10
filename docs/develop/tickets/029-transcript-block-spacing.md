# Add a blank row between transcript blocks

- Context:
  - `internal/ui/transcript.go` assembles cached block rows in `transcript.lines` and records the approval preview offset.
  - `internal/ui/layout.go` uses the assembled rows for the transcript viewport and lays out the live prompt separately.
- Scope:
  - `internal/ui/transcript.go` and existing UI acceptance tests.

## Implementation tasks

- Append one empty row before each block after the first in `transcript.lines`. Keep the separator outside the cached block rows.
- Record the approval preview offset after inserting the separator so it points to the header. Use the existing viewport calculations with the resulting row count.

## Acceptance tests

- `internal/ui/transcript_gutter_test.go` checks blank rows across message, reasoning, trace, and tool boundaries and checks consecutive rows within streamed prose and tool details.
- `internal/ui/layout_polish_test.go` checks that the first block starts at the top, the next block follows one blank row later, and paging and following continue to work.
- `internal/ui/viewport_test.go` retains coverage for approval preview scrolling. The existing public UI interfaces require no stubs.

### Terminal verification checklist

- [ ] Submit a multiline prompt and stream a reply. Verify the gap is unstyled and continuation rows stay together.
- [ ] Open a long approval preview after several blocks in a short terminal. Verify the header starts at the top of the transcript viewport and the preview can be paged.

## Acceptance criteria

- Exactly one unstyled terminal row separates adjacent transcript blocks, including consecutive blocks of the same kind.
- The transcript adds no spacing before the first block or after the final block. Content line breaks and wrapped rows within a block are preserved.
- The viewport includes separators in its row count. Approval previews still anchor to their header when the preview fills the viewport, and the live prompt, activity line, and footer retain their layout.

## Decisions

- Apply the spacing to every block kind, including traces and reasoning.
