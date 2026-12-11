# Delegated turns

An agent in another harness can delegate a task to a local mu agent, receive a result it can act on, and continue the conversation in a later invocation. Each invocation runs one turn in the current workspace and exits. The caller retains the session ID for each delegation thread.

## CLI invocation

`mu` opens the interactive TUI. `mu run` accepts one task as a positional argument or reads the entire task from stdin when the argument is omitted. Mu preserves the task verbatim, including leading slashes and trailing newlines. Use `--` before a positional task that starts with `-`. A fresh invocation creates a normal workspace session. To send a follow-up, invoke `mu run --resume <session-id>` with one new message through the same input mechanism.

Delegated execution requires no terminal interaction. It uses the same workspace configuration, model, tools, skill resolution, and approval policy as interactive execution.

## Session continuity

Session IDs are opaque and scoped to the current workspace. Both entry points can reopen the same session once its writer releases the lock. A delegated resume opens only the requested session and reports `session_busy` if another process owns it, including an idle TUI. An unknown ID reports `session_not_found`.

Supplying the ID authorizes session activation and any associated prefill. Interactive resume keeps its prefill preview and confirmation. Both entry points share replay, recorded request settings, compatibility checks, and recovery of interrupted tool calls. The current approval policy applies to tool calls on every turn.

## Approval boundary

Mu executes calls that its policy permits. When the policy requires approval for a prepared call, the delegated turn ends with `approval_required`. The result includes the prepared action and states that the current workspace policy requires approval. The existing policy verdict is sufficient for this release.

The blocked call and subsequent calls in its batch are recorded as unexecuted so the session can be resumed with a coherent transcript. Earlier allowed calls may already have changed the workspace. A follow-up supplies a new message and can ask mu to take a different approach. The blocked call never runs automatically on resume.

Permission from the parent harness to launch mu covers process launch. Relaying a human decision through the parent harness is deferred. If added, an allow-once decision must be bound to the exact action mu requested, with the parent acting as a relay for the human's decision.

## Result contract

Stdout carries one newline-terminated JSON object. Diagnostics go to stderr. Every result has an `outcome` string and includes a `session_id` string once startup has activated a session.

| `outcome` | Additional fields | Exit status |
| --- | --- | --- |
| `finished` | `answer` (string) and `truncated` (boolean). Both fields are always present, including when the answer is empty. | 0 |
| `approval_required` | `action` (object with string fields `id`, `name`, and `arguments`) and `explanation` (string). The arguments string contains the prepared tool arguments. | 1 |
| `failed` | `reason` (machine-readable string). | 1 |

CLI and session failures use `invalid_input`, `stdin_error`, `workspace_error`, `startup_error`, `session_not_found`, `session_busy`, `submit_error`, `shutdown_error`, and `internal_error`. Turn stops use `cancelled`, `iteration_cap`, `context_full`, `server_error`, `token_count_error`, `persistence_error`, `tool_loop`, `empty_response`, `repeated_truncation`, and `reasoning_overrun`. Unexpected terminal events and interactive requests during delegation report `internal_error`.

The answer comes from the terminal model completion. SIGINT and SIGTERM cancel startup, stdin reading, or an active turn. For an active turn, mu waits for the agent to finalize pending records. Mu closes the session and releases its writer lock before publishing the result. A close error reports `shutdown_error` and includes the active session ID. If writing the result fails, mu reports the error to stderr and exits with status 1.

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
