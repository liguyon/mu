# Repair and bound assistant tool calls

- Context
  - `docs/plan.md:3`
  - `docs/spec.md:102-123,159-163,290-303,333-336,401-417`
  - `docs/architecture.md:98-107,131-148,151-180,218-225`
  - `internal/tool/repair.go:17-52` provides argument repair and corrective errors.
  - `internal/core/event.go:41-57`, `internal/ctxmgr/compile.go:36-49`, and `internal/ui/transcript.go:58-59` already support the log, next model request, and trace rendering.
- Scope
  - `internal/agent/agent.go`, `internal/agent/turn.go`, and `internal/agent/calls.go`
  - `cmd/mu/startup.go:70-74`
  - Acceptance tests in `internal/agent/` and `cmd/mu/`

## Implementation tasks

- Pass `cfg.ToolCallCap` through startup to `agent.Options`. Use the config default for callers that leave the option unset.
- Before appending the assistant event, prepare the first `tool_call_cap` calls using `Tools.Repair`. Build a separate ordered call list for model history and preserve the original list verbatim in `RawToolCalls`.
- Process the prepared batch in order. For each changed call, append a `repair` trace and emit the same one-line text with the call ID and repair notes. Use the repaired call for the tool description, policy check, approval prompt, and execution.
- Return the repair error as the paired result when a call cannot be repaired. For each overflow call, return a result that names the limit and asks the model to retry in a smaller batch. Use the existing tool-result log and transcript events and skip approval, execution, and execution artifacts for these results.
- Keep the existing persistence failure and interrupt handling. Once an assistant batch is logged, use the pending-call path to close unpaired IDs when interrupted.

## Acceptance tests

- `internal/agent/call_preparation_test.go`, `TestRepairBeforeApprovalAndExecution` verifies repaired arguments at the policy check and approval prompt, a write followed by a read of its output, matching live and logged repair traces, the original and repaired calls in the log, and the repaired batch in the next request.
- `internal/agent/call_preparation_test.go`, `TestCallCapPairsRejectedAndOverflowCalls` verifies that irreparable and unknown calls count toward the cap, overflow calls receive ordered error results, skipped calls bypass policy and approval, model-visible arguments are safe placeholders, and the next assistant response gets a fresh cap.
- `cmd/mu/startup_test.go`, `TestStartupWiresToolCallCap` verifies that setting `tool_call_cap = 1` yields one read result and one overflow error through the normal startup path.
- `internal/agent/stop_test.go`, `TestInterruptApproval` remains coverage for pairing pending calls on interrupt.

## Acceptance criteria

- A repairable call reaches policy, approval, and execution with the same repaired arguments and the original ID and name. The log preserves both versions. Each changed call has one matching live and persisted repair trace. Unchanged calls produce no repair trace.
- The default cap is four. Each assistant response can use its own configured number of call positions in the order received, even when some calls inside the cap are rejected.
- Irreparable calls receive a reason and the expected schema or available tool names. Overflow calls receive the configured limit and a concrete retry instruction. Neither kind requests approval or executes.
- The next prompt includes each call and its exact logged result in order. Rejected and overflow calls retain their IDs and names and carry valid JSON arguments. Interrupts still close logged calls that lack a result.

## Decisions

- Rejects and overflow calls use `{}` as the arguments in model-visible history. The raw log retains their original arguments for inspection. Overflow calls skip argument repair entirely.
- This ticket uses the existing approval policy and approval answers. Policy and denial changes are covered by items 4 and 5.
- Nonpositive caps passed directly to the agent use the configuration default. The config loader still requires a positive value.
- Corrective results go straight to the log and transcript without tokenization so their full text is available and they never create artifacts.
- Pending calls still announce any argument repairs when the turn closes them. A repair trace append failure stops execution and closes the unpaired calls through the existing persistence error path.
