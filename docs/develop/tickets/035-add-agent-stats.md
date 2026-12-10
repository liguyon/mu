# Report context and file token costs with /stats

- Context:
  - `docs/plan.md`, item 20
  - `docs/spec.md` §§7.2–7.5, 9.7, 10.1 and `docs/architecture.md` §§4, 7
  - `cmd/mu/head.go`, `cmd/mu/startup.go`
  - `internal/agent/lifecycle.go`, `internal/agent/turn.go`, `internal/ctxmgr/compile.go`
  - `internal/skill/skill.go`, `internal/tool/file.go`, `internal/ui/ui.go`
- Scope:
  - Agent stats report, startup wiring and active snapshot diagnostics
  - Read-only skill enumeration and workspace file reads needed for stats
  - Terminal slash command and output

## Implementation tasks

- Implement `Agent.Stats(path)` as an idle operation. Use the same frozen request and defaults as a turn, the existing server meter and shared budget helpers. Use the startup core prompt and reuse its rendered head measurement approach. Expose aggregate core, schemas, user content, total, cap, and user allowance. For schema costs report incremental rendered counts as schemas are added in request order, so the costs sum to the aggregate.
- Use the frozen skill index for per-entry costs, tokenizing the inserted line `\nname: description` as a fragment. Preserve enough index metadata at startup and when recording new or reloaded heads for stats to follow the active snapshot on resume. Handle older snapshots without the new metadata, using their recorded head where entries can be identified. Count current winning skill bodies separately through the registry, including skills with `index: false`, and list those strictly above the active per-result cap. Use normal project, user and built-in precedence.
- Report the active Wq, fold trigger, count of committed folds and whether the history records a fold exhaustion warning. Rank the largest model-visible history fragments by size using the compiled history and its recorded substitutions. Count user and assistant text, tool arguments and tool results without charging head content or counting original masked text. Give each item a recognizable, brief label. Bound the number shown and use a stable order for ties.
- Count the raw contents of a supplied regular workspace file without a preview cap or line numbers. Reuse workspace path resolution and containment. Explain errors with the requested path. Do not send a model completion request, append session records or change session state.
- Handle `/stats` and `/stats <path>` as an asynchronous built-in terminal command. Treat the trimmed remainder as one path, including internal spaces. Show the report in the transcript with the existing trace renderer and show failures as warnings.

## Acceptance tests

- `cmd/mu/stats_test.go`, `TestStatsHeadAndLiveSkillBodies`: Rendered head breakdown, schema costs in request order, frozen index sizes, and current oversized bodies including unindexed skills. A body at the per-result cap is allowed.
- `cmd/mu/stats_test.go`, `TestStatsResumedHistoryAndFold`: A resumed session reports its recorded window and folds. The history ranking reflects mask substitutions and leaves the active log untouched.
- `cmd/mu/stats_test.go`, `TestStatsPath`: Count the raw multibyte contents of a workspace file with spaces in its name. Return path errors for a missing file and a symlink outside the workspace.
- `cmd/mu/stats_test.go`, `TestStatsTerminal`: Both command forms display diagnostics, a missing path warns, and commands leave the log and completion stream untouched.
- Run `go test -race ./cmd/mu -run '^TestStats'` and `make check`. The mock server uses loopback.

## Acceptance criteria

- The Agent and terminal report reflect the active head and budget, including schema costs and frozen indexed skill costs.
- Skill body diagnostics reflect current contents and the active per-result cap.
- History identifies the largest fragments that currently occupy context, and fold status, Wq and the trigger reflect the active session.
- The optional path reports the complete file's token count or a useful path error.
- Using stats leaves the log and model conversation unchanged.

## Verification checklist

- In the terminal, run `/stats` and `/stats path/to/a file`. Check that the report is readable and the prompt accepts input when the report finishes.
- Run `/stats missing-file` and confirm the warning names the path.

## Decisions

- Schema costs are incremental rendered differences. Skill index costs are individual line counts, which can differ from their marginal effect on the rendered head.
- The file operand names one regular file inside the workspace. Its inner spaces are literal.
- Display at most ten history fragments, ordered by token count descending with stable log and call order for ties.
- Persist frozen skill names and descriptions with each head; calculate their fragment counts when `/stats` runs so recorded descriptions remain authoritative after resume.
- When reading a legacy snapshot without head measurements, report a full-head token count as user content and derive indexed entries from the recorded `# Skills` section.
