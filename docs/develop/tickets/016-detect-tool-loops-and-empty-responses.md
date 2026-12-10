# Detect tool loops and recover from empty responses

- Context
  - `docs/plan.md:3`
  - `docs/spec.md:135–164` and `docs/architecture.md:149–181,218–225`
  - `internal/agent/turn.go:36–116` owns completion handling and stop traces.
  - `internal/agent/calls.go:18–74,148–195` prepares calls, checks approval, and pairs results.
  - `internal/tool/repair.go:18–88` repairs paths and scalars. Valid JSON can retain its original formatting.
- Scope
  - `internal/agent/turn.go`, `internal/agent/calls.go`, and `internal/agent/event.go`
  - `internal/agent/loop_recovery_test.go`

## Implementation tasks

- Keep a rolling window of up to four eligible calls for each user turn. Build the comparison key from the tool name and repaired arguments. Normalize JSON formatting, object key order, and equivalent string escapes for comparison while retaining the arguments used for approval, execution, and replay.
- Check the window after repair and before policy. On the third consecutive identical call or the fourth call of an A–B–A–B pattern, record a paired error identifying the repetition and asking the model to change its arguments or approach. Keep the blocked call in the window so a continued pattern can be detected immediately.
- Give the model the corrective result in the next request. If another pattern matches after that request, end the turn with a loop stop. Use the existing pending-result path to keep the triggering call and any unprocessed calls paired.
- Recognize an empty completion before appending an assistant message. Retry once with unchanged model-visible history. Stop on a second consecutive empty completion. Report loop and empty-response stops through the existing stop trace and `Done` event.

## Acceptance tests

- `internal/agent/loop_recovery_test.go`, `TestRepeatedToolCalls` exercises both loop patterns across response boundaries, including repaired paths, scalar coercion, and JSON key order. It checks same-batch corrections, correction replay, recurrence before policy, session pairing, and reset on a new turn.
- `internal/agent/loop_recovery_test.go`, `TestEmptyResponseRecovery` checks recovery to prose, consecutive blank responses, retry after an intervening native call, unchanged retry requests, and the iteration cap.
- `internal/agent/loop_recovery_test.go`, `TestToolCallAsPlainText` checks that tool-shaped text is streamed and logged as final prose without tool events or filesystem changes.

## Acceptance criteria

- Identical normalized calls trip the detector on the third consecutive match. Alternating distinct calls trip it on the fourth call. Both patterns work within and across response batches. A suppressed call bypasses approval and execution and has a paired result with a next step.
- The model receives a correction before a later detection stops the turn. The stop is logged and emitted to the UI. Every logged call in the final batch has a result, and a fresh user turn starts with clean loop state.
- A completion with no native calls and only empty or whitespace content gets one retry within the iteration cap. Blank attempts do not enter model history. A second consecutive blank completion yields an empty-response stop trace. A native call with no prose remains a tool call.
- Tool-shaped plain text remains final prose.

## Decisions

- Compare successfully repaired calls within the configured call cap. Begin tracking before approval so repeatedly denied calls can also trigger a correction.
- Treat any new loop match after the model receives a correction as recurrence. Further matches in the original response get corrective results while unrelated calls proceed in order.
- Count both empty-response attempts against the existing per-turn iteration cap. Keep truncation recovery in plan item 7.
- Preserve number spellings in comparison keys to avoid rounding large integers. If a tool implementation accepts arguments that cannot be formatted as JSON, compare the repaired argument string as supplied.
- On a recurring match, pair the triggering call with the repetition error and pair later calls in the batch with the existing pending-result message.
