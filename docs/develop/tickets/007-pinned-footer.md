# Pin the prompt and status footer

- Context:
  - `docs/plan.md:160-169`
  - `docs/spec.md:187-226,310-329,349-352,361-366`
  - `docs/architecture.md:194-204`
  - `internal/ui/transcript.go:133-193`, `internal/ui/editor.go:92-107`, `internal/ui/viewport_test.go`
  - `internal/agent/event.go:39-46`, `internal/agent/turn.go:95-105`, `internal/server/client.go:25-44`
- Scope:
  - `internal/ui/`
  - `cmd/mu/main.go`, `cmd/mu/startup.go`

## Implementation tasks

- Give the transcript, prompt and footer distinct regions in the Bubble Tea view. Reserve rows for the footer and the active input, activity indicator or approval controls before calculating transcript height. Put unused transcript space above the prompt controls. Use the same transcript height for rendering and paging, and position the cursor using the rendered region offsets.
- Preserve multiline editing, busy input gating, and the scrollable approval preview. Keep the approval choices or denial editor in the prompt region and leave room for the preview when the terminal has at least two rows.
- Pass the launch workspace, model name, quant and frozen working window from startup to the UI. Show the workspace basename on the first footer row. Fetch the branch with a Bubble Tea command running `git rev-parse --abbrev-ref HEAD` in the workspace at startup and when a turn returns to idle. Show the workspace by itself when the branch is unavailable, including for a detached HEAD.
- Store the latest existing `agent.Metrics` event in the UI and render the status row from it and static session metadata. Use the counted prompt size for context usage and the timing counters `cached / (cached + prefilled)` for cache hit. Use the reported prompt ceiling and fold trigger for the meter. Show model information before the first completion and omit measurements that are unavailable.
- Measure alignment and truncation in terminal cells. Render the left and right groups on one row with a gap and with the working-window value at the far right. Fit the directory and branch to one row as well.

## Acceptance tests

- `internal/ui/footer_test.go` checks the bottom-anchored prompt and cursor with a short transcript, a scrolled transcript, a resize and multiline input in `TestPromptStaysAboveFooter`.
- `internal/ui/footer_test.go` checks the status row's contents, both insets and width limits, and the workspace label in `TestFooterStatusAlignmentAndNarrowResize`.
- `internal/ui/footer_test.go` checks the approval preview and editing and submitting a denial on a two-row terminal in `TestShortTerminalKeepsApprovalControls`.

### Terminal verification checklist

- [x] Start in a Git repository and outside one. Verify the workspace label in both and the branch in the repository. Switch branches in another terminal, complete a turn, and check that the branch label refreshes.
- [x] With a short transcript and after several turns, scroll and resize while editing a draft. Check that the prompt stays above the footer, the cursor follows the active input line, and older transcript content remains reachable. Repeat with an approval preview.
- [x] Check the status row before streaming, after each completed request, and at progressively narrower widths. Check that the meter fill updates while the fold tick stays fixed at a given width and that the status row never wraps.
- [ ] In light, dark and remapped ANSI palettes, check that the text and bar remain legible. Check the ASCII bar fallback where selected or required by the terminal.

## Acceptance criteria

- At normal dimensions the footer occupies two rows with a blank row above and below and a one-cell inset on both sides. The prompt stays directly above it while the transcript scrolls independently. Transcript, prompt and footer fit within the screen after wrapping or resizing.
- Row 1 shows the workspace and available Git branch. Row 2 shows prefill and generation speed, context meter and numeric usage, and cache hit aligned left. Server model, quant and numeric `Wq` align right. Adjacent groups have at least one blank cell between them.
- As width decreases, shorten the meter, then omit it, then drop speed and cache hit as needed. Truncate the model label to preserve `Wq`. Retain both numeric context usage and `Wq` while they fit.
- As height decreases, remove padding before hiding the workspace row and then the status row. Keep the active prompt or approval controls visible. When an approval is active, preserve a scrollable preview above the controls if height permits.
- Regular text inherits the terminal foreground. Use faint separators and unfilled bar cells, ANSI cyan for fill and ANSI yellow for the fold tick. Bar shapes distinguish all three parts in monochrome, with `#`, `-` and `|` available for ASCII.

## Decisions

- The prompt move is part of the footer ticket. Input history, path completion, paste handling and transcript rendering optimizations remain separate milestone work.
- Use binary token counts when formatting `K`, with one decimal place. A working window of 32,768 displays as `Wq 32.0K`.
- The planning commit contains a constructor stub and intentionally failing acceptance tests.
- Keep at least one transcript row whenever the terminal has room for it. Add both footer padding rows when at least three transcript rows can remain. At compact heights, only reserve footer rows with content, and keep the status row longer than the workspace row.
- Limit the context meter to 20 cells and omit it when its width would fall below three cells. Reserve room for changing numeric measurements to keep the fold tick in place as the meter fills.
- Use the ASCII meter when `MU_ASCII=1`, when `TERM=dumb`, or when the locale explicitly specifies a non-UTF-8 character set. Use the normal terminal foreground for status labels.
- Treat a failed Git lookup as an unavailable branch, time out lookups after two seconds, and apply only the result of the most recently scheduled lookup.
