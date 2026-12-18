# mu

WIP

## Configuration


| Purpose | User level | Project level |
| --- | --- | --- |
| Server, model request, and approval settings | `~/.mu/config.toml` | — |
| Additional Bash rules and saved approvals | `~/.mu/allow.toml` | — |
| Agent instructions | `~/.mu/AGENTS.md` | `AGENTS.md` |
| Skills | `~/.mu/skills/<name>/SKILL.md` | `.mu/skills/<name>/SKILL.md` |


mu includes both `AGENTS.md` files when present, with user instructions
first. A project skill takes precedence over a user skill with the same
name. Invoke skills in the terminal UI with `/<name>`.
See the [skill authoring guide](docs/skills.md).

Run `bin/mu generate-config` to write `config.example.toml` and
`allow.example.toml` to the current directory.

## Delegated runs

Run `mu run` from the workspace. Give it one task argument or pipe the
task through stdin to EOF. Each invocation writes one newline-terminated
JSON object to stdout and sends diagnostics to stderr. Parse stdout on
both exit codes. A `finished` outcome exits 0 and includes `answer` and
the boolean `truncated`. A `failed` outcome exits 1 and includes a
machine-readable `reason`.

When the policy requires approval, mu pauses and exits 1 with
`approval_required`. The result includes `session_id`, `approval_id`,
the prepared `action`, the active `tools` in recorded order, and an
`explanation`. Decode `action.arguments` as JSON text, then review the
exact action, current workspace, and applicable permissions. Earlier
calls in the batch may have already run.

```sh
mu run --tools all 'Create fix/parser from main, fix the parser, run make check, and commit.'
mu run --resume "$session_id" --pending
mu run --resume "$session_id" --approve "$approval_id"
mu run --resume "$session_id" --deny "$next_approval_id" --reason 'Leave the diff for review.' --tools read,grep,glob
```

Treat model output as untrusted. Pass the session ID and reviewed
approval ID as separate arguments. Never interpolate a proposed
command into a shell or approve in a loop. The token identifies one
occurrence and grants no authority on its own. File contents, Git state,
and environment can change between invocations. Review again when
circumstances change.

`--approve` authorizes one stored call, subject to current policy.
`--deny` records a denial and passes any `--reason` text to the model
verbatim. Both decisions skip later calls from the paused batch and
continue the same task through its next CLI outcome. Review each new
approval separately. Lookup and decision forms take no task or `--`
separator and skip stdin.

To send a follow-up task after resolving any pending decision, use
`mu run --resume "$session_id" 'Check the stdin path too.'` Place options
before the task in any order. Omitting `--tools` on resume inherits the
recorded tools. A requested list must be a subset and takes effect for
later CLI and TUI resumes. Use `none` for an empty selection. Approval
requires the approved tool to stay enabled. To remove Bash after one
approved call, narrow at the next pause or follow-up. Any intervening
allowed Bash calls may run with their ordinary access to the workspace.

| Failure reason | Condition |
| --- | --- |
| `invalid_input` | Malformed options, task, or tool list |
| `approval_pending` | A follow-up or TUI resume targeted a session waiting for a decision |
| `no_pending_approval` | Lookup found no pending action |
| `stale_approval` | The token does not match a live approval in the requested session |
| `invalid_tool_selection` | The selection widens the session or excludes the tool being approved |
| `invalid_session` | The log format is unsupported or the approval records are inconsistent |

Use `--pending` to recover an outstanding approval if CLI output is
lost. The lookup takes the session lock, makes no model requests, and
writes no log records. If a decision was recorded and execution was
interrupted, inspect the workspace for side effects before requesting more
work. Mu dispatches each approved call at most once. An interrupted or
failed turn can still leave changes from a tool call.
