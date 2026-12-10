# Stream live metrics to the footer

- Context
  - `docs/spec.md:323-330`
  - `docs/develop/tickets/009-startup-metrics.md`
  - `internal/server/testdata/llama-server/README.md`
- Scope
  - `internal/server/request.go`, `internal/server/stream.go`, `internal/core/model.go`
  - `internal/agent/turn.go`, `internal/agent/event.go`, `internal/ui/footer.go`
  - `docs/spec.md`

## Implementation tasks

- Set `return_progress` and `timings_per_token` on `/v1/chat/completions` and retain `stream_options.include_usage`. Keep the shared prompt fields stable for `/apply-template`. Decode optional `prompt_progress`, `timings` and `usage` into stream deltas, including events with no assistant text. Preserve prose, tool-call assembly and final completion semantics.
- Derive the current request's used context from `prompt_progress.processed` during prefill. During generation, use the full prompt count plus `timings.predicted_n`. Prefer the prompt count in the stream when available, with the existing rendered prompt token count as a fallback. Reconcile with `usage.total_tokens` when supplied.
- In the agent, keep completed-request timing totals for the current turn and the latest cumulative timing snapshot for the active request. Compute each phase's rate by weighting the server-reported rates by the corresponding server-measured duration. Replace the active snapshot on each timing update and add the request to the completed totals once, using its final timings when available. Start fresh on the next user turn.
- Emit the existing `agent.Metrics` event on progress and timing updates, even when there is no visible assistant text. Keep a separate used-context field for the footer. Retain the last completed request's cache-hit ratio until a newer request provides final cache measurements. Preserve the final-metrics path for streams that omit live fields.
- Drive the footer's numeric usage and meter fill from used context. Preserve the prompt capacity `P`, its fold tick and the existing footer fit rules. Allow for the width of the usage text when the numerator reaches the working window. Document the live metrics and the meter scale in the spec.

## Acceptance tests

No new tests requested.

## Acceptance criteria

- During prefill, the footer updates used context and the `↑` rate as the server reports progress. A cached prompt starts at its reported processed count. For the verified server build `b13016-fac2b1567`, the cached sample reported `cache: 33` and `processed: 33`, then `processed: 37` for a 37-token prompt.
- During generation, used context and the `↓` rate update while output streams, including when a timing update accompanies reasoning or tool-call output. The same 37-token prompt with 20 generated tokens settles at 57 used tokens.
- In a tool-assisted turn, both speeds reflect the current turn's model requests, weighted by the time spent in each phase. Used context follows the active request and can change when a new request starts. A subsequent user turn starts with fresh speed totals.
- Startup still shows the existing placeholders. Streams that provide only final measurements still update the footer on completion. Missing live measurements never cause text chunks to be counted as tokens.
- At widths where the meter fits, the fold tick stays in the same column as the values change. Numeric usage can exceed `P` while generation consumes the reserve, and the meter stays full in that case.

## Decisions

- Live updates follow the server's event cadence. Prefill progress can arrive in batches.
- Use server-measured phase time for the averages. Queue time, tool execution and approval waits are outside those measurements.
- Keep `P` as the display scale and prompt admission limit. The live numerator includes generated tokens once generation starts.
- Use the last live timing snapshot for the turn averages when final timings are absent. Update the cache ratio only from final timings with a measured prompt.
- Keep the recorded HTTP fixtures intact. Update the existing replay expectations for the chat-only flags and compare the shared request fields in their original wire order.
