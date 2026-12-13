# Session tool selector

The navigation benchmark described in `docs/codex-sessions/00-nav-bench.md` needs to run `read,grep,glob` and compare it with sets that add outline or symbol search. Use the same binary for every tool set so the comparison captures the effect of tool availability and schema tokens on prefill. The tool set determines both which schemas the model receives and which tools it can execute.

## Specification

### Commands

```sh
mu run --tools read,grep,glob 'Find where mu freezes the session head.'
mu run --tools read,grep,glob < task.txt
mu --tools read,grep,glob
```

In the interactive prompt, enter `/new --tools read,grep,glob` to create and activate a fresh session. Enter `/new` to create one with the active session’s tool names. Reserve `/new` as a built-in command, including its argument form.

- Use `--tools LIST` in all three entry points. `LIST` is one comma-separated argument with exact, case-sensitive names. The current built-ins are `read`, `edit`, `write`, `bash`, `grep`, and `glob`.
- Accept `all` and `none` as standalone values. With no flag, a fresh process starts with all built-ins. An explicit list enables exactly those names. Input order has no effect on schema order or the schema fingerprint.
- Reject unknown names, duplicates, empty entries, missing values, repeated flags, and lists that mix `all` or `none` with other entries. CLI errors occur before reading stdin, contacting llama-server, or creating a session. `mu run` reports `failed` with reason `invalid_input` using its existing JSON contract. Interactive startup errors go to stderr, and `/new` argument errors appear in the TUI before a session operation starts.
- In `mu run`, place flags before the task. Preserve `--` as the end of options and pass the task argument or stdin through verbatim. Combining `--resume` and `--tools` is an input error.
- Advertise the option and valid names in root and run help. Show enabled names, or `none`, in the interactive session-start report.

### Session lifecycle

| Operation | Effective tool set |
| --- | --- |
| `mu` or fresh `mu run` | Explicit selection or all built-ins |
| `/new` | Active session’s tool names, with current schema definitions |
| `/new --tools LIST` | Explicit selection, with current schema definitions |
| `/resume` or `mu run --resume ID` | The target session’s exact frozen schemas and their names |
| `/reload` | Current schema definitions for the active session’s tool names, using the existing prefill confirmation |

Freeze the ordered schemas and their fingerprint in the existing head snapshot. An empty `tool_schemas` array means zero tools. A legacy log with no recorded schemas resolves to the current built-ins. If a target snapshot names a tool the binary cannot provide, fail activation and identify the missing name.

Every new call to a disabled tool produces a normal tool error before approval or execution. Enabled tools still go through workspace policy. This applies to model-callable tools. User commands such as `/stats` and direct slash-skill expansion keep their existing behavior. Model-initiated skill and artifact reads require `read`.

## Architecture

### Tool catalog and selection

Put each built-in’s schema and handler in a single ordered catalog in `internal/tool`. Bind an immutable selection of catalog entries to each runner. Keep the existing default constructor behavior for callers that request the ordinary all-tools runner. Use catalog order when building a fresh head and retain recorded schema order when replaying a head.

Use the bound entries for schema advertisement, argument repair, and dispatch. The existing preparation error path pairs a rejected call with an error result before the policy check. Check the same membership in `Runner.Run` so direct runner calls enforce it too. Build any retry suggestions from the enabled names. Keep typed catalog schemas available for repair and normalized schemas available for requests and persistence. [Runner](../internal/tool/tool.go) · [Repair](../internal/tool/repair.go) · [Call processing](../internal/agent/calls.go)

### Entry points and composition

`cmd/mu` parses the root and delegated options and constructs runners from validated selections. Share the pure list parser and catalog validation across both CLI paths and the interactive session facade. Each surface owns its command syntax. The UI passes the optional list to a bounded facade call for validation, then launches the existing session operation with the validated selection. The UI reads the committed names from the session view for its report. [CLI routing](../cmd/mu/main.go) · [Delegated input](../cmd/mu/delegated.go) · [Session UI](../internal/ui/sessions.go)

Carry the bound runner in the lifecycle candidate alongside the model, settings, and head. At startup and for fresh sessions or reloads, build the selected runner before measuring the head. Use its schemas to measure token cost, probe the model, and write the snapshot. At resume, read the effective schemas from the log and bind a runner to those names before estimating prefill or committing activation. Use the recorded definitions for model requests and the current handlers for execution. [Startup](../cmd/mu/startup.go) · [Head measurement](../cmd/mu/head.go) · [Agent lifecycle](../internal/agent/lifecycle.go)

Activate the runner, log, resolver, and request state together at the existing lifecycle commit point. A failed build, failed snapshot append, or declined confirmation leaves the current session active. If closing the previous session fails after activation, report the error and apply the committed session view. A fresh session writes its own start record. A reload appends its new head to the current log. [Agent lifecycle](../internal/agent/lifecycle.go) · [Terminal UI architecture](ui.md)

### Request projection and compatibility

Keep the existing head snapshot format. Carry the distinction between absent schemas and a non-nil empty slice through normalization, encoding, decoding, compilation, and request defaults. On reload, take the tool names from the effective compiled head, including any earlier reload. On resume, any legacy fallback must use the full catalog, even when the current interactive session has a restricted set. Historical call/result pairs remain part of replay. [Head snapshot](../internal/core/event.go) · [Request compilation](../internal/ctxmgr/compile.go) · [Request defaults](../internal/agent/turn.go)

The existing server adapter already serializes the tool list for both render and streaming requests, including an empty array. Keep that wire handling in `internal/server`. Keep tool selection out of the approval policy and user configuration. [Server request body](../internal/server/request.go)

## Implementation stages

1. **Catalog and enforcement.** Add list validation and runner binding. Establish the membership and stable ordering rules in [Tool catalog and selection](#tool-catalog-and-selection).
2. **Session integration.** Carry bound runners through startup, new, resume, and reload. Cover the snapshot and fallback cases in [Session lifecycle](#session-lifecycle) and [Request projection and compatibility](#request-projection-and-compatibility).
3. **CLI exposure.** Add the flag to root and delegated invocation and update help. Follow the input and error contracts in [Commands](#commands).
4. **Interactive exposure.** Add the flag to `/new` and report the active names through the existing session UI. Follow [Commands](#commands) and [Entry points and composition](#entry-points-and-composition).
5. **End-to-end verification.** Confirm the same explicit selection in both modes. Compare the frozen `session_start.tool_schemas` names with the benchmark invocation and retain the fingerprint with the trial. Cover `none`, legacy replay, and a model call to a disabled tool with a saved approval.
