# Compile session history and cap incoming context

- Context:
  - `docs/plan.md:51-57,67-76,111-130`
  - `docs/spec.md:187-242,290-303`
  - `docs/architecture.md:19,22,109-129,153-177`
  - `internal/config/budget.go:34-62`
  - `internal/core/event.go:15-72` and `internal/core/model.go:14-63`
  - `internal/server/client.go:137-160` and `internal/session/artifact.go:13-67`
- Scope:
  - `internal/ctxmgr/`

## Implementation tasks

- Add `NewBudget(workingWindow int) Budget` using the existing config helpers. Expose `Reserve`, `PromptCap`, `HeadCap`, `PerResultCap`, and `InputCap`.
- Expose `Compile(events []core.Event) core.Request` and project the frozen head and model-visible history from the event log. Set `MaxTokens` from the reserve for the recorded working window.
- Expose `Ingest(raw string, source ResultSource, budget Budget, counter Counter) (string, error)` for tool results. Define `ResultSource` with `Kind` (`FileRead`, `Command`, or `Other`), `Artifact ArtifactRef`, `FilePath string`, `FirstLine int`, and `ExitCode int`. `ArtifactRef` carries a bare `ID` such as `a17` and a real `Path`.
- Expose `IngestInput(raw string, ref ArtifactRef, budget Budget, counter Counter) (text string, truncated bool, err error)`. Use the existing counter method signatures `Count(core.Request) (int, error)` and `Pieces(string) ([]core.Piece, error)`. Meter incoming fragments and final previews with `Pieces`.

## Acceptance tests

- `internal/ctxmgr/compile_test.go` — `TestBudgetFromWorkingWindow` checks the three supported budget tiers against config.
- `internal/ctxmgr/compile_test.go` — `TestCompileReplay` checks complete request bytes from repeated compilation and independent replay using the files in `internal/ctxmgr/testdata/`.
- `internal/ctxmgr/ingest_test.go` — `TestIngestPassThrough` covers empty, under-cap, and exact-cap tool results.
- `internal/ctxmgr/ingest_test.go` — `TestIngestArtifactPreviews` and `TestIngestFileWindow` check whole-line clipping, preview proportions, retrieval information, and the complete preview cap.
- `internal/ctxmgr/ingest_test.go` — `TestIngestCutsOversizedLineOnTokenBoundaries` checks the fallback when the result is one oversized line.
- `internal/ctxmgr/ingest_test.go` — `TestIngestInputCap` checks pass-through, the higher user-input cap, and the truncation signal and artifact marker.
- `internal/ctxmgr/ingest_test.go` — `TestIngestTokenizationFailure` checks error propagation through both ingestion entry points.

## Acceptance criteria

- Budget values match the existing config calculations for the supplied session working window.
- Compilation of the same log produces identical request bytes. The frozen head is the first message. User text, assistant content and repaired calls, and tool results appear in log order, with tool results linked by call ID. The output reserve comes from the session's recorded working window. Trace entries, presentation metadata, and fold records contribute no messages or replacements.
- Tool results and user input within their respective caps pass through byte for byte. A truncated preview fits its cap including metadata, preserves whole lines where possible, and cuts on boundaries from `Pieces` when a line is too large. Tokenization errors are returned to the caller.
- File previews keep a leading window, label it `lines a-b of N` relative to the read output, and identify the original path and omitted source line range. Other tool previews give the omitted amount, artifact alias, and real artifact path. Command previews additionally report the exit code and allocate about 25% of retained content to the head and 75% to the tail. Other tool and user previews allocate about 70% to the head and 30% to the tail.
- Oversized user input returns a preview and signals truncation. An input at or below the cap needs no artifact reference.

## Decisions

- Group the milestone in one ticket for the new package. The acceptance-only commit references the planned public API and is expected to fail until the package exists.
- Follow spec §7.4 for file reads. `ResultSource` groups the kind and retrieval metadata because the architecture sketch has no place for the command exit code or the source line offset. `FirstLine` is the one-based source line of the first returned line.
- Use the other-result split for oversized user input. Agent wiring in M1.5 owns artifact persistence, notification, and attaching the session's schemas and sampling settings before counting or streaming. Reload and fold application belong to M4 and M3, respectively.
- M1.3 uses the output reserve for `MaxTokens`. Adding the reasoning budget belongs to M7.
- Use the first event as the session start. An empty log or a log without a leading session start contributes no system message or output reserve.
- Divide the content allowance by token count after reserving space for the marker. Prefer whole lines within each side's allowance and fall back to token cuts when that side cannot fit a whole line. Cuts in valid UTF-8 also preserve rune boundaries. Use a token count for elisions that include a partial line.
- Measure the assembled preview and reduce retained content if needed. If only the full marker fits, return it alone. For files, that window is labeled `lines 0-0 of N`. Return an error when the marker exceeds the cap or the pieces cannot be mapped back to the original text.
- Require the real source path or artifact ID and path only for oversized content. Treat an unspecified file line offset as line 1.
