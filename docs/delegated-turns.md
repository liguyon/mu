# Delegated turns

An agent in another harness can delegate a task to a local mu agent, receive a result it can act on, and continue the conversation in a later invocation. Each invocation runs one turn in the current workspace and exits. The caller retains the session ID for each delegation thread.

## CLI invocation

`mu` opens the interactive TUI. `mu run` accepts one task as a positional argument or reads the entire task from stdin when the argument is omitted. Stdin is read to EOF. A fresh invocation creates a normal workspace session. To send a follow-up, invoke `mu run --resume <session-id>` with one new message through the same input mechanism.

Delegated execution requires no terminal interaction. It uses the same workspace configuration, model, tools, skill resolution, and approval policy as interactive execution.

## Session continuity

Session IDs are opaque and scoped to the current workspace. Both entry points can reopen the same session once its writer releases the lock. A delegated resume opens only the requested session and reports `session_busy` if another process owns it, including an idle TUI. An unknown ID is a failure.

Supplying the ID authorizes session activation and any associated prefill. Interactive resume keeps its prefill preview and confirmation. Both entry points share replay, recorded request settings, compatibility checks, and recovery of interrupted tool calls. The current approval policy applies to tool calls on every turn.

## Approval boundary

Mu executes calls that its policy permits. When the policy requires approval for a prepared call, the delegated turn ends with `approval_required`. The result includes the prepared action and states that the current workspace policy requires approval. The existing policy verdict is sufficient for this release.

The blocked call and subsequent calls in its batch are recorded as unexecuted so the session can be resumed with a coherent transcript. Earlier allowed calls may already have changed the workspace. A follow-up supplies a new message and can ask mu to take a different approach. The blocked call never runs automatically on resume.

Permission from the parent harness to launch mu covers process launch. Relaying a human decision through the parent harness is deferred. If added, an allow-once decision must be bound to the exact action mu requested, with the parent acting as a relay for the human's decision.

## Result contract

Stdout carries one JSON result per invocation. Diagnostics go to stderr. The result carries a stable outcome code and includes the session ID whenever an active session was established.

| Outcome | Result contents |
| --- | --- |
| Turn finished | The final assistant answer and whether it was truncated by the output limit. The answer can report that the delegated task is incomplete. |
| `approval_required` | The prepared action and the approval explanation. The turn was interrupted and partial work may exist. |
| Run failed | A specific failure reason, such as `session_busy`. |

Exit zero means the turn finished. Approval stops and failures use a nonzero exit status, with the JSON outcome identifying the condition. The final answer comes from the turn's terminal outcome, since live text can span several model requests. Cancellation interrupts the active operation and lets the agent finalize pending records. The CLI closes the session and releases its writer lock before publishing the result.

## Architecture

- `cmd/mu` remains the composition root. Both entry points share startup wiring and checks. The CLI adapter owns argument and stdin handling, consumption of agent events, and the JSON and exit status contract. The TUI adapter assembles footer and skill inputs.
- `internal/agent` owns the turn loop, the approval stop after the shared policy check, transcript finalization, and the terminal outcome. It owns shared session activation and replay. The interactive entry point supplies the resume confirmation.
- `internal/policy` decides which prepared calls need approval through the existing policy interface. `internal/session` owns the event log and writer lock and exposes lock contention to the caller.
- `internal/ui` owns terminal presentation and interactive approval. Bubble Tea stays in this package. The existing tool resolver supplies skill and artifact access, and `internal/server` owns the model wire format.

## Implementation sequence

1. Share startup composition across entry points while preserving interactive startup. See [Architecture](#architecture).
2. Support direct session activation by ID and report writer contention. See [Session continuity](#session-continuity).
3. Add the delegated approval stop and finalize the interrupted batch. See [Approval boundary](#approval-boundary).
4. Expose the terminal turn result, including the final answer and truncation status. See [Result contract](#result-contract).
5. Wire `mu run` through one turn and session shutdown. See [CLI invocation](#cli-invocation) and [Result contract](#result-contract).
6. Verify fresh turns, follow-ups across entry points, approval stops after partial work, busy sessions, and failure and cancellation results.
