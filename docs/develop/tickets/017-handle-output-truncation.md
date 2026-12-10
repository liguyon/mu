# Handle output truncation

- Context
  - `docs/plan.md:4`, `docs/spec.md:272–277,333–335`, and `docs/architecture.md:151–181,218–225`
  - `internal/server/stream.go:62–95,145–150` collects the finish reason, measurements, and raw tool-call fragments.
  - `internal/agent/turn.go:77–137` handles completions before they enter the log.
  - `internal/agent/calls.go:220–247` emits tool transcript events and records results. `internal/agent/ingest.go:66–76` stores artifacts.
- Scope
  - `internal/agent/turn.go` and `internal/agent/event.go`
  - `internal/agent/truncation_test.go` and the transcript collector in `internal/agent/agent_test.go`

## Implementation tasks

- Branch on `finish_reason=length` before empty-response recovery and call preparation. Use the completion token count for the cutoff, falling back to generated-token timings and then the request's output limit when the earlier counts are unavailable.
- For a response containing native calls, preserve their IDs, names, order, and raw arguments in the assistant record. Use `{}` as the arguments of every compiled call. Write each raw argument fragment verbatim to a session artifact, and pair each call with an error whose first line is `output cut off at N tokens before the arguments were complete; split the content across smaller calls`. Include the `@aN` retrieval reference in the result and cut trace. Emit the usual call and error-result transcript events.
- Track consecutive completions with cut-off calls within the current turn. Let the model retry after the first cut under the existing iteration cap. Record the second completion's call/result pairs and artifacts before stopping with `RepeatedTruncation`. Reset the streak after a non-truncated completion or a new turn.
- For a length-limited response without calls, keep any visible prose as the final assistant message. Persist and emit a one-line `cut` trace, then finish with `ModelFinished`. Omit a blank assistant record when there is no visible prose.

## Acceptance tests

- `internal/agent/truncation_test.go`, `TestLengthWithToolCalls` checks mixed prose and calls, whole-batch suppression, original and compiled arguments, artifact bytes, tool events, and the next model request.
- `internal/agent/truncation_test.go`, `TestConsecutiveToolCallTruncations` checks the dedicated stop, pairing on the stopping response, token count fallbacks, and streak resets across completions and user turns.
- `internal/agent/truncation_test.go`, `TestLengthWithProse` checks streamed and logged prose, blank output, cut traces, and generation ending after one request.

## Acceptance criteria

- Each call in a length-limited response has a paired recovery error, retrievable raw argument fragment, and `{}` arguments in compiled history. Every call bypasses repair, policy, and execution, including calls whose arguments parse as JSON.
- A second consecutive tool-call truncation stops the turn after both responses are recorded. An intervening non-truncated completion or a new user turn lets the model recover from another first truncation.
- A length-limited response without calls ends the turn with the visible prose and a persisted and emitted cut trace. Empty or whitespace-only output produces a cut trace and no blank assistant record or retry.

## Decisions

- Treat every call in a length-limited batch as cut off because the server reports a completion-wide finish reason and supplies no per-call completion marker.
- Keep any prose that preceded native calls in the assistant record. Use one artifact per raw argument fragment so each result can point to its own bytes.
- Store all fragments before appending the assistant call batch so an artifact write failure leaves no unanswered calls in history. Append the paired results before the cut traces.
- A tool-call truncation clears the empty-response retry flag because the model produced a call batch. An interrupt after the first cut is honored after the batch is recorded.
