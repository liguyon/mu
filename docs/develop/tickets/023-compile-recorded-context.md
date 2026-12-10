# Compile recorded heads and folds

- Context
  - `docs/plan.md:6`, `docs/spec.md:177–226,244–261,279–309`, and `docs/architecture.md:17–19,109–113,218–225`
  - `internal/core/event.go:15–38,75–93` defines the frozen head, request settings, fold masks, and reload snapshots.
  - `internal/ctxmgr/compile.go:31–60` projects model-visible messages from the mirrored events.
  - `cmd/mu/startup.go:66–120` and `cmd/mu/head.go:39–59` assemble, measure, and record the initial head.
  - `internal/agent/turn.go:79–125,247–295` preflights and streams a request and meters its reasoning.
- Scope
  - `internal/core/event.go`, `internal/ctxmgr/compile.go`, `cmd/mu/startup.go`, and `internal/agent/turn.go`
  - Public compiler, startup, and Agent acceptance coverage and compiler golden fixtures

## Implementation tasks

- Record the measured tool schema list in the optional `HeadSnapshot.ToolSchemas` field. Keep the existing hash and flat session-start header. Use the same schema list that was measured and probed at startup.
- Make `ctxmgr.Compile` project the initial head and subsequent head snapshots from the ordered event slice. Produce one opening system message from the latest head. Carry forward the most recent supplied schema list and request settings, including the completion limit, whenever a snapshot omits those fields. Preserve the existing reserve from the initial Wq for logs without recorded request settings.
- Apply accumulated fold masks from the supplied events. A mask addresses an earlier event by its zero-based position in the full log. Use the call ID to address an individual repaired assistant call. Replace only its arguments with a JSON object containing the recorded summary. Replace only the text of a targeted tool result. On a repeated substitution for one target, apply the last recorded mask. Ignore invalid references.
- Keep compilation independent of storage, server calls, and mutable process state. Walk model-visible messages in their original order. Copy calls and mutable request values so the returned request can be modified independently of its source events.
- Use the compiled context for both live render and stream. Fill absent recorded settings and schemas from the existing Agent defaults for legacy logs. Use the request's effective reasoning budget for metering.

## Acceptance tests

- `internal/ctxmgr/compile_test.go`, `TestCompileReplay` uses the existing JSONL log and checks the updated golden request. The legacy head and reserve are preserved and its old result mask is applied.
- `internal/ctxmgr/recorded_context_test.go`, `TestCompileRecordedContextReplay` compares complete deterministic request bytes from repeated compilation and independent replay with `testdata/recorded-context.golden.json`. It covers a reload, cumulative and repeated masks, a multi-call assistant message, reused IDs across groups, preserved prose and user messages, and independence from changes to the returned request.
- `internal/ctxmgr/recorded_context_test.go`, `TestCompileStableBetweenRecordedChanges` checks the byte-identical message prefix when appending normal messages and the first changed message after recorded folds and reloads. `TestCompileIgnoresInvalidMaskTargets` covers an out-of-range or future index, unsupported event types, and unmatched call IDs. `TestCompileHeadSnapshotPresence` covers omitted fields, an explicit empty schema list, and a zero reasoning allowance.
- `cmd/mu/startup_replay_test.go`, `TestStartupRecordsAReplayableToolHead` reopens a session from startup and checks that compilation returns recorded schemas matching the startup hash.
- `internal/agent/recorded_context_test.go`, `TestAgentUsesRecordedContextForBothModelRequests` submits a turn against a reopened session and checks that render and stream use the recorded head, mask, schemas, and settings. It checks that reasoning is measured against the recorded budget.

## Acceptance criteria

- The same log compiles to the same request bytes across repeated and independent replay. The first message uses the latest recorded system text. Available recorded tool schemas, template settings, sampling options, reasoning settings and completion limit follow the applicable head.
- Fold substitutions preserve the message order, assistant prose, user text, tool names, call IDs, and call/result pairing. A call mask affects the named call and its unchanged siblings retain their arguments. A result mask affects only the indexed result. Unchanged prefixes remain byte-identical until the first affected message. Compilation leaves original log records intact.
- Existing logs without serialized schemas or request settings reopen and compile with their recorded system text and available history. Hashes remain readable and legacy live requests use their existing defaults for fields absent from the log.
- Live preflight and generation receive the same compiled request. The reasoning meter follows the same effective settings.

## Decisions

- A nonnil `Trace.Head` is the recorded head change. Trace text remains presentation metadata. The initial session-start Wq supplies the legacy reserve.
- A nil schema slice indicates an older snapshot without a recorded list. A present empty list explicitly clears tool schemas. Absent settings or schemas in any reload carry forward the last available recorded values. Keep the existing deterministic schema fingerprint.
- For an assistant mask, `Mask.Text` contains the plain summary. Encode it as the value of the `summary` property in the historical call arguments so quotes and other characters remain valid JSON. For a tool result, the raw mask text is the new content. Result references accept an omitted call ID for legacy masks or an ID matching the result.
- Keep the existing event shapes for masked calls and results. Fold planning and eligibility belong to plan item 15. Closing previously unpaired calls and emitting new reload snapshots belong to plan item 17.
- Normalize startup tool schemas through their persisted JSON representation before measuring and hashing them, so the recorded schema bytes reproduce the startup fingerprint after replay.
- Deep copy nested maps, slices, arrays, and pointers in recorded request values and tool schemas so direct in-memory event inputs are independent of compiled request mutations.
