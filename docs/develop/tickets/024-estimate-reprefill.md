# Estimate prompt re-prefill cost

- Context
  - `docs/plan.md:7–10`, `docs/spec.md:215–226,290–309,333–336`, and `docs/architecture.md:17–19,149–185`
  - `internal/agent/turn.go:79–119,273–330` renders and counts the generation request and receives completed stream timings. `internal/agent/metrics.go:22–29,76–101` assembles the separate turn-average footer metrics.
  - `internal/server/client.go:63–114` implements prompt rendering, probe validation, and request tokenization. `internal/core/model.go:59–93` defines token IDs and server timings.
  - `cmd/mu/startup.go:89–133,153–169` probes the server before creating the Agent. `internal/ctxmgr/compile.go` reconstructs effective messages and recorded settings from session events.
- Scope
  - `internal/agent/prefill.go`, `internal/agent/agent.go`, `internal/agent/turn.go`, `internal/server/client.go`, and `cmd/mu/startup.go`
  - `docs/architecture.md:182–185` and the Agent and startup acceptance tests

## Implementation tasks

- Expose `Agent.EstimatePrefill(ctx, previous, next)` for idle callers with complete requests. Keep the estimation logic reusable by the turn loop for fold planning. Render and tokenize each candidate through the same request-counting path used by live preflight. Pass errors back to the caller with their cause intact. The estimate leaves the log and event stream untouched and never calls generation.
- Compare ordered token IDs up to the first mismatch or the end of the shorter token sequence. Return the number of tokens in the new sequence after this shared prefix. For full prefill, accept a nil previous request and count the entire candidate. Make the token comparison reusable with preflight token pieces so a future fold can reuse measurements it already has.
- Keep the latest finite, positive prefill rate from a completed stream with final timings in the Agent. Seed it from a qualifying startup probe when available. Preserve the probe’s existing request, finish-reason and optional reasoning-marker validation. Keep the rate independent of the duration-weighted turn metrics and cache-hit ratio in the footer.
- Return the estimate as a token count and optional seconds. Divide by the latest usable rate. Return unknown seconds for positive cost when the rate is unavailable, and zero seconds for zero cost.
- Update the architecture’s cache-cost description to state the token comparison and the full-prefill case. Plan item 15 uses the estimate for fold traces, item 17 uses it for resume and reload confirmations, and item 18 adds their UI.

## Acceptance tests

- `internal/agent/prefill_test.go`, `TestEstimatePrefillUsesRenderedTokenPrefix` checks a change within a token, extension, shortening, equivalent rendered requests, divergence at the start, and full prefill. The template and schemas affect the rendered input, and estimating leaves the session and model generation untouched.
- `internal/agent/prefill_test.go`, `TestEstimatePrefillUsesLatestFinalRate` exercises two distinct rates in one turn, then cached, provisional, and failed requests. It checks both relative and full estimates across turns.
- `internal/agent/prefill_test.go`, `TestEstimatePrefillReturnsCountingErrors` covers render errors, tokenization errors, and cancellation.
- `cmd/mu/startup_prefill_test.go`, `TestStartupMakesFullPrefillEstimateAvailable` starts the harness against a scripted HTTP server and estimates a full request with final, provisional, or absent probe timings. It checks request tokenization flags and permits only the validation probe to generate.

## Acceptance criteria

- The estimate counts only the new suffix from the first differing token ID, even when the rendered strings share part of that token or matching tokens follow the divergence. Matching or strictly shortened token sequences cost zero. A full-prefill estimate counts every token in the new rendered request.
- The duration uses the last available final prefill speed from the running harness, including a valid startup probe sample. Requests with missing, invalid, provisional, or failed measurements leave that speed available for subsequent estimates.
- When a positive token cost has no usable timing sample, the estimate still reports the token cost and leaves the duration unknown. A zero-token cost reports zero seconds.
- Computing an estimate uses rendering and tokenization only. Cancellation and counting errors are reported without a cost or any change to the session. Existing turns still use the same request for preflight and generation and preserve their existing footer accounting.

## Decisions

- Spec §7.3 defines cache reuse by the first differing token. Tokenizing the byte prefix by itself can count a token that changes when the rest of the prompt is present. Use the complete rendered token sequences and compare IDs. The estimator can reuse token pieces from a caller that has already measured either prompt.
- The timing sample belongs to the running harness and represents the server it is using. Saved timings from the session targeted for resume may describe a different model or server. Start with the probe’s final sample when available and refresh it through live generation.
- Keep the existing startup validation behavior. Lift the server probe’s final timing information to startup without adding requests or treating a provisional timing chunk as final.
- Later operations supply their effective compiled requests, including any legacy defaults they would apply for generation. A nil previous request explicitly means a cold prompt for resume.
