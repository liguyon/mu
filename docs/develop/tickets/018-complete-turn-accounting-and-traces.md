# Complete turn accounting and traces

- Context
  - `docs/plan.md:1`, `docs/spec.md:83–97,215–243,290–309,333–351`, and `docs/architecture.md:8–31,131–181`
  - `internal/agent/metrics.go` already derives the context usage shown in the live footer. `internal/agent/turn.go:77–106,221–253` measures and streams each request.
  - `internal/agent/calls.go:173–245` ingests results and emits summaries. `internal/ctxmgr/ingest.go:91–216` fits previews and writes retrieval markers.
  - `internal/tool/file.go:219–340` provides read, edit, and write outcomes. `internal/session/session.go:48–126` replays the JSONL log.
- Scope
  - `internal/core/event.go`, `internal/core/tool.go`, `internal/session/session.go`
  - `internal/agent/turn.go`, `internal/agent/metrics.go`, `internal/agent/ingest.go`, `internal/agent/calls.go`, `internal/ctxmgr/ingest.go`, and `internal/tool/file.go`
  - Acceptance tests in `internal/agent/turn_accounting_test.go`, shared fixtures in `internal/agent/agent_test.go`, the artifact failure check in `internal/agent/persistence_test.go`, and the transcript smoke test in `internal/ui/ui_test.go`
  - `internal/ctxmgr/preview_test.go`

## Implementation tasks

- Append one `request_metrics` event after each successful stream, before handling its completion. Record the preflight count, server usage and timings, and final used context. Reuse the footer's completed-request accounting. Compare server prompt usage with preflight and persist and emit a `warn` trace containing both counts when usage is higher. Continue the turn using the existing preflight budget decision.
- Decode request metrics on session replay and expose the maximum recorded context usage through `Session.PeakTokens`. Keep metrics and informational traces out of compiled prompts.
- Carry original and retained token counts out of the ingestion gate using counts it already has. Persist and emit one `cut` trace per clipped tool result with the call ID, both token counts, and retrieval details. Preserve the exact model-visible preview and marker in the result. Keep call and result pairing intact if appending a trace fails.
- Include the omitted artifact line range in clipped non-file markers, with the alias and real artifact path. For a partial-line cut, use the containing line range and state the number of tokens elided. File markers keep the shown window and omitted source range. Command markers keep the exit code. Count all marker text against the existing cap.
- Enrich the stored and emitted result summary with the original token count and a cut indicator when applicable. Retain the tool's outcome, command exit status where available, and artifact alias. Give clipped file summaries the source path and omitted source lines. Report added and removed line counts for successful edits. Keep summaries on one transcript line, with no raw result content.
- Have the write tool return explicit overwrite metadata only after a successful replacement. Persist and emit a `warn` trace with the call ID and destination path, including when a subsequent attempt to meter the result fails.

## Acceptance tests

- `internal/agent/turn_accounting_test.go`, `TestRequestAccounting` covers higher, equal, lower, and missing reported prompt usage, including an empty reply and a length stop. It reopens the session to verify usage, timings, peak context, trace parity, and request compilation.
- `internal/agent/turn_accounting_test.go`, `TestToolResultAccounting` checks bounded file and command previews, verifies that their references retrieve the omitted text, and compares persisted cut traces and summaries with the live events.
- `internal/agent/turn_accounting_test.go`, `TestToolMutationAccounting` checks successful overwrite, creation, failed write, and the edit summary through the real tools.
- `internal/ctxmgr/preview_test.go`, `TestArtifactPreviewIdentifiesPartiallyOmittedLine` checks retrieval when the cap splits a single long line.
- `internal/ui/ui_test.go`, `TestTurnTranscript` checks that the richer result still occupies one line below its call and notices render with their prefixes.

## Acceptance criteria

- Every completed request has replayable measurements, even if its response is empty or cut off. Higher server prompt usage emits exactly one matching live and persisted warning. Equal, lower, and missing usage emit none.
- Reopening a session recovers its peak used context across all completed requests. The server total takes precedence when available. With no logged accounting, the peak is zero. Accounting records never enter the prompt.
- Each clipped result has one matching live and persisted cut trace. Original and preview sizes are distinguishable, the follow-up prompt contains exactly the stored preview, and its marker identifies the omitted data and how to retrieve it within the existing result cap.
- The tool result line shows outcome, size, and applicable retrieval or exit details. Small artifact-backed results still have an alias. Successful edits show lines added and removed. An overwrite warning appears for a successful replacement only.

## Decisions

- Use the maximum final context usage across completed requests as the session peak. This uses the same server-total precedence and fallback as the footer.
- Count edit additions and removals as logical lines in the actual inserted and removed fragments, including a final line without a newline. An empty fragment counts as zero.
- For a cut within a line, give the containing one-based line numbers so the caller can retrieve the full lines.
- Count the complete model-visible preview, including its marker, as the retained size. For an unclipped result, reuse the original count.
- Append tool cut traces after the corresponding result. If the trace append fails, stop with a persistence error and give only the remaining calls synthetic results.
- Report the resolved workspace-relative destination in overwrite warnings. Append the warning before storing or metering the result so it records the completed mutation even if ingestion fails.
- When a successful stream reports only prompt progress, use the reported prompt total for the final usage. Fall back to the same timing and preflight counts as the footer.
- Put size and cut status before the error description so the transcript's error length limit preserves those fields.
