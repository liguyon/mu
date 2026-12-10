# Stream and bound reasoning

- Context
  - `docs/plan.md:5`, `docs/spec.md:141–154,215–226,279–287,333–359`, and `docs/architecture.md:131–181,194–204`
  - `docs/develop/tickets/021-complete-startup-and-freeze-requests.md` established the optional frozen reasoning allowance in `core.Params.ReasoningBudget`.
  - `internal/server/stream.go:38–87,116–160` already decodes the reasoning field for startup probing. The pinned capture in `internal/server/testdata/llama-server/` has distinct reasoning and prose deltas and aggregate completion usage.
  - `internal/agent/turn.go:79–120,221–253` preflights, streams, and commits each completion. `internal/ui/ui.go:101–179` and `internal/ui/transcript.go` handle terminal input and live transcript blocks.
- Scope
  - Stream data and metering in `internal/core/model.go`, `internal/server/stream.go`, `internal/server/client.go`, and the Agent model interface in `internal/agent/agent.go`
  - Turn handling in `internal/agent/turn.go` and notifications in `internal/agent/event.go`
  - Terminal input and transcript rendering in `internal/ui/ui.go` and `internal/ui/transcript.go`
  - Acceptance coverage in `internal/server/client_test.go`, `internal/agent/reasoning_test.go`, and `internal/ui/reasoning_test.go`

## Implementation tasks

- Deliver each nonempty SSE `reasoning_content` fragment through `core.Delta.Reasoning`. Deliver prose, measurements, tool calls, and final completion data through their existing channels. Keep the startup probe's ability to find its marker across fragments.
- In budget mode, accumulate the reasoning prefix for that completion. Meter the joined text with `Model.TokenizeReasoning` as it arrives, using the existing llama-server `/tokenize` endpoint without adding or parsing special tokens. Emit the new fragment and measured count against B as `agent.ReasoningProgress`. Start a fresh meter at each model request.
- Use a cancellable child context for streaming. When the measured count first exceeds `floor(5 × B / 4)`, cancel the stream and stop with `agent.ReasoningOverrun`. Report the measured count and B in the ordinary live and logged stop trace. Treat the overrun as distinct from the user interrupt and server error paths. A simultaneous user interrupt still applies if it was observed before the overrun.
- Reject the offending completion before persistence, repair, truncation recovery, or tool execution, including when a canceled stream returns a partial completion. Preserve the user's input and earlier completed iterations. When the meter fails, stop with the existing token-count failure reason and a fixed diagnostic identifying the reasoning meter.
- Add a dim collapsed reasoning block for the latest user turn. Show the live count and budget and a `Ctrl+R` hint. Toggle the block with `Ctrl+R` during and after generation, with approval handling taking precedence. Render expanded text using the existing terminal sanitization and wrapping. On the next accepted user turn, close the previous block, drop its text and hide its toggle. Keep prior accepted prose and tool pairs visible when removing already streamed prose from an overrun completion.

## Acceptance tests

- `internal/server/client_test.go`, `TestStreamReasoningReplay` asserts the reasoning fragments from the pinned SSE fixture separately from ordinary content. Existing `TestStreamReplay` covers finish reason, usage, and timings. `TestTokenizeReasoningWithoutSpecialTokens` checks the HTTP body and the returned pieces.
- `internal/agent/reasoning_test.go`, `TestReasoningProgressAndHistory` checks fragment and count progress, retokenization across SSE fragment boundaries, acceptance at the exact limit, per-completion reset across a tool call, and exclusion of reasoning from the raw log, replay compilation, and live requests.
- `internal/agent/reasoning_test.go`, `TestReasoningOverrunCancelsAndDiscardsCompletion` checks the first token above integral and fractional thresholds and above an explicit zero allowance, cancellation before normal stream completion, matching stop traces, discarded prose and tool calls, preservation of a prior tool result, and a successful next user submission.
- `internal/agent/reasoning_test.go`, `TestReasoningOffAndMeterFailure` checks that stray reasoning in off mode leaves the answer path unchanged and that a tokenizer error cannot expose its echoed input in the session.
- `internal/ui/reasoning_test.go`, `TestReasoningBlock` drives the public Bubble Tea model through count updates, toggling, and a new submission. `TestReasoningOverrunRemovesOnlyRejectedProse` verifies that the terminal clears the rejected draft while preserving prior prose, tool pairs, and the stop trace.

## Acceptance criteria

- A live reasoning stream has its own channel and token count. The transcript shows one collapsed, dim block for the current turn once reasoning arrives. The count updates as it streams, and the body is available via the displayed shortcut until another user turn starts.
- Each completion may reach exactly `floor(5 × B / 4)` reasoning tokens. The first count above it cancels that request, produces one live and replayable stop trace, rejects the candidate completion, and returns control to the user. Prior completed iterations and their paired results are retained.
- Raw reasoning is absent from session events, artifacts, and rendered or generated prompt history. Visible prose and tool results from accepted completions continue to work in budget mode.
- Off mode ignores stray reasoning and displays no reasoning block. Token-count failure stops budget-mode generation without leaking the text through error diagnostics.

## Terminal verification

- [ ] In a reasoning-enabled session, submit a prompt that generates reasoning. Inspect the collapsed line for dim styling and a changing count, then expand it with `Ctrl+R` during streaming. Resize the terminal and confirm the expanded body wraps while the footer stays pinned.
- [ ] Collapse and reopen the body after the answer. Submit a follow-up and confirm the earlier body closes and its text is no longer available through `Ctrl+R`.

## Decisions

- Use the presence of the frozen budget pointer to distinguish budget mode from off. A supplied zero limits the stream to zero reasoning tokens.
- Count the full text delivered in the reasoning channel, including the answer-now message when the server includes it there. The pinned stream offers no separate metadata for injected text. Retokenize the joined prefix because isolated fragment counts can disagree at token boundaries and usage reports only aggregate completion tokens.
- The tokenizer receives the reasoning prefix only to measure it. Keep the prefix out of all chat-template inputs, completion requests, artifacts, and persisted diagnostics.
- B applies per model request, including requests that follow tool results. The latest turn's block collects its reasoning fragments in arrival order and displays the running count for the currently streaming completion. A completed user turn remains current until the next accepted submission. Earlier turns may retain a collapsed count summary.
- Reuse `Done` with `ReasoningOverrun` and generating state boundaries to identify the draft to remove. A late successful stream return cannot override a meter stop.
