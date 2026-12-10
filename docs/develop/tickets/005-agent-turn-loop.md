# Add the agent facade and turn loop

- Context:
  - `docs/plan.md:67-75,90-106,196-202`
  - `docs/architecture.md:10-28,70-193,205-225`
  - `docs/spec.md:135-154,169-174,215-243,262-271,290-303`
  - `internal/core/model.go`, `internal/core/event.go`, `internal/core/tool.go`
  - `internal/server/client.go:61-87`, `internal/server/stream.go:84-93`, `internal/session/artifact.go:13-64`, `internal/ctxmgr/compile.go:12-62`, `internal/ctxmgr/ingest.go:24-83`
- Scope:
  - `internal/agent/`
  - `internal/ctxmgr/ingest.go` if needed to expose preview metadata while preserving existing callers

## Implementation tasks

- Attach the agent to an initialized session. Define consumer-side `Model`, `Log`, `Tools`, and `Policy` interfaces that match existing dependencies. Define the sealed UI event types from architecture §5 separately from session log events.
- Use one turn goroutine and one event channel. Claim the idle state before launching a turn, reject overlapping submissions, and make `Interrupt` cancel the current context. Finish log writes and release turn ownership by the time the consumer receives `Done`.
- Pass user input through the input cap. Store oversized input in an artifact, log the model-visible preview and retrieval marker, and issue a `cut` trace. Preserve any distinct display text from `Input.Display`.
- Compile history from the log on each iteration. Apply the fixed tool schemas, parameters, and generation reserve before rendering and counting. Use the same request for rendering and streaming and the same turn context for rendering, tokenizing, streaming, and tool execution. Emit prose deltas and report completion metrics.
- Append assistant prose and both call lists using the calls as received. Process calls in order. Emit tool descriptions and summaries using the tool's display fields. Prompt for `bash`, `edit`, and `write`; allow `read` directly. Pass the original call to `Ask` and wait for one answer or context cancellation. Log a denial as a model-visible tool error containing the user's reason.
- Ingest tool results with their source metadata. Save full output from executed non-file tools, including output within the per-result cap. Use the original retrieval path and source lines for file reads. Persist the exact model-visible preview, its marker, and its artifact ID when applicable.
- Stop after a call-free completion, at the iteration cap, above the prompt cap, on server or counting failure, or on interrupt. For interrupts, preserve completed results and append synthetic error results for every remaining call from the logged assistant message. Finish with a logged and emitted `stop` trace, an idle state event, and `Done`. Surface session or artifact write errors and stop the turn if persistence fails.

## Acceptance tests

- `internal/agent/agent_test.go` — `TestMultiCallTurn` checks ordered reads and a write, allow-once approval, prose and tool events, the short write artifact, and the compiled requests used for rendering and streaming.
- `internal/agent/approval_ingest_test.go` — `TestPromptPolicy` checks the four policy decisions. `TestApprovalDenial` checks the exact edit prompt, file preservation, and model-visible denial. `TestTurnIngestion` checks oversized input, file reads, and command output, their previews and retrieval routes, and the input cut notice.
- `internal/agent/stop_test.go` — `TestTurnStops` checks the exact and over-budget boundaries, the iteration cap, and server, render, and tokenizer errors. `TestInterruptStreaming` checks cancellation, preservation of a completed result, rejection of busy submissions, and resubmission after `Done`. `TestInterruptApproval` checks cancellation without a reply, synthetic results for pending calls, and file preservation.

## Acceptance criteria

- The facade starts a turn only when idle and accepts another submission once the previous `Done` arrives. Interrupting an idle agent is harmless.
- A turn streams prose, executes calls sequentially with the required approvals, and includes the resulting history in its next model request. The render and stream requests carry identical settings and content.
- Oversized text stays within its fragment cap and retains a retrieval marker in the log. Oversized input has a transcript trace. Full output from executed non-file tools remains retrievable, including short output. Successful file reads use their source path.
- At exactly `P` tokens the request may stream. Above `P`, the turn stops before streaming and the stop trace contains `context full: N/P`. Rendering and tokenization failures stop before generation. A stream error stops without a retry. The iteration cap counts model requests.
- Each stop ends with a stop trace and `Done`. Canceling during a stream or approval wait returns control promptly. The log retains completed calls and pairs every remaining logged call with a synthetic error result.

## Decisions

- This ticket's first commit contains compiling stubs and intentionally failing acceptance tests. The tests use a scripted model, real tools, and a temporary session without a live model server.
- Bind model tokenization to the turn context for both prompt counting and fragment ingestion. The current server counter adapter uses a background context. Keep the existing ingestion entry points compatible if adding access to the marker they generate.
- Store the trace kind as `stop` or `cut`; the UI supplies the colon when rendering. Deliver idle before `Done` and use `Done` as the signal that the consumer may submit again.
- The MVP answer supports allow once and denial. Tool-call caps, repair, persistent approvals, and count-mismatch warnings belong to M2. Folds, session lifecycle, and reasoning remain in their scheduled milestones.
- Treat the configured iteration cap literally. A successful completion with no calls ends the turn even when its prose is empty. Unknown tool names require approval under `PromptPolicy`.
- On a counting or persistence failure after an assistant message with calls, attempt to pair its pending calls with fixed synthetic errors before stopping. Keep results already appended. Report persistence failures with a dedicated stop reason, and include a failed stop-trace append in the UI trace.
- Save executed non-file output before previewing it. A later ingestion or log failure can leave a reserved artifact without a log reference. A short denial needs no artifact. If a denial exceeds the result cap, store its full text and use the standard preview marker.
