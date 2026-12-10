# Add idle session lifecycle operations

- Context:
  - `docs/spec.md` §§7.2, 7.9, 8, 9.3, 10.5
  - `docs/architecture.md` D3, D16–D17 and §§4–6
  - `cmd/mu/startup.go`, `cmd/mu/head.go`, `internal/agent/prefill.go`, `internal/agent/calls.go`, `internal/session/session.go`
- Scope:
  - `cmd/mu/startup.go`, `internal/agent/lifecycle.go`, related Agent, log metadata, and composition changes
  - `cmd/mu/lifecycle_test.go`

## Implementation tasks

- Use the existing startup head builder and validation from startup, New and Reload via an injected builder in the composition root. Keep config and diagnostics wiring in `cmd/mu`. Recheck current server properties on Resume, use the recorded settings for that session, and use the measured head cap, window and reasoning support checks when building a candidate on Reload.
- Add an idle guard shared by Submit, New, Resume and Reload. The caller runs the lifecycle method outside the UI update loop. Resume and Reload emit `Ask{Kind: Confirm}` and await an answer while retaining the current session. A negative answer is a successful cancellation. Release temporary locks on denial, cancellation or failure. Interrupt cancels a pending confirmation. Avoid holding the Agent mutex across model I/O or awaiting the answer.
- Open Resume targets by workspace session ID. Prepare synthetic results in memory before rendering and record them after confirmation using the same result construction as live interruption. Leave completed pairs untouched. Match calls in their original groups, including IDs reused by later groups. Use full prompt cost for Resume and the shared token prefix calculation for Reload. Log confirmation-related traces on commit, including the old and current model names for a model change warning.
- Switch the active log and its artifact resolver together on New or Resume, release the previous writer lock, reset session-specific fold state and cache metrics, and keep the latest valid speed sample for future estimates. Expose active session state and the log-derived listing for the next TUI ticket. Keep replay and footer refresh in item 18.
- Persist the accepted reload snapshot and any changed context settings together in a reload trace so later resumes recover the same effective request settings. Older logs retain their start metadata and existing request defaults.

## Acceptance tests

- `cmd/mu/lifecycle_test.go`: `TestLifecycleNew` covers an empty new session with rebuilt head and transferred writer ownership.
- `cmd/mu/lifecycle_test.go`: `TestLifecycleResume` covers the recorded ceiling, full prefill confirmation, refusal for an undersized server, held locks, cancellation, model change warning and synthetic results.
- `cmd/mu/lifecycle_test.go`: `TestLifecycleReload` covers the cost of the new rendered suffix, denial and acceptance, validation before confirmation, and persistence of the rebuilt snapshot.
- `cmd/mu/lifecycle_test.go`: `TestLifecycleRejectsActiveTurn` covers rejection during generation. The confirmation tests also check that another operation cannot run while the answer is pending.

## Acceptance criteria

- New creates and owns a fresh log with a newly built snapshot. The former log remains intact and its writer lock is released.
- Resume refuses a held target or a server W below recorded Wq. A different model triggers a persisted warning. Resume ignores a changed config ceiling and preserves the target snapshot and budget.
- Resume presents a confirmation with the full prompt token cost and a time estimate if a measured speed is available. The target log receives interrupt results only on acceptance and the next request can compile its complete call and result pairs.
- Reload validates the current config, measured head and reasoning setup before asking. It reports the changed suffix's cost and persists the new snapshot only on acceptance. Failure or denial leaves the active request unchanged.
- The Agent rejects concurrent turn and lifecycle work, and its listing and active session view give the UI the session IDs, current budget and replay events it needs.

## Decisions

- Reload is the explicit point to apply edited ceiling and reasoning settings. Resume uses the latest accepted snapshot and context settings, falling back to the original session start for logs without reload settings.
- Expose the session ID as the session directory basename and include the actual current server model and quant in the active session view. Retain the original model and start time as listing metadata.
- The resume fixture keeps the original writer open for the held-session check, then closes that same writer before testing resume on an unlocked session.
