# mu

mu is a minimal coding-agent harness for open-weight models served by
`llama-server`. It is designed for smaller models on consumer hardware,
where limited context and imperfect tool calls are everyday constraints.

## Design

- **You own the workflow.** mu runs the model and its tools. Use `AGENTS.md`
  and Markdown skills to define how work is planned, verified, and handed
  off. A handoff can be as simple as leaving a file for the next session.
- **Keep the tool surface small.** mu uses native tool calls and repairs
  malformed arguments where the correction is unambiguous. Tool errors
  give the model a concrete next step. Execution follows the user's
  approval policy.
- **Compile context from a session log.** Each request is built from an
  append-only log under a token budget. As context fills, mu replaces
  older tool details with short references using deterministic rules.
  A stable prompt prefix lets the server reuse cached work between folds.
- **Show what happened.** The terminal UI shows token use and records
  traces for repairs, truncation, folds, and stops. Session logs and saved
  artifacts live under `.mu/sessions/` in the workspace. You decide when
  to resume a session or start fresh.

## Getting started

Build mu from this checkout with Go using the version in [go.mod](go.mod).

```sh
make build
```

Run `llama-server` separately with a model whose chat template supports
native tool calls and at least 16,384 context tokens per server slot.
By default, mu connects to `http://127.0.0.1:9931`. Set `server_url` in
`~/.mu/config.toml` if your server is elsewhere.

Launch the built binary from the directory you want to use as your
workspace. Run it without arguments for the terminal UI, or use
`mu run 'Describe the task here'` to delegate one task from the command
line. See `mu run --help` for the output and approval behavior.

In the terminal UI, use `/new` to start fresh or `/resume` to open an
existing session. While idle, use `/fork` to select a user message and
start a new session containing only the history before that message.
The fork opens with an empty composer. Use `/resume` to return to the
original session with its full history. The fork uses the current
workspace and leaves prior file changes, Git changes, and external
effects in place.

Unbounded Go file reads that exceed the per-result token cap return a
declaration outline with source line ranges. Set `start_line` and `end_line`
to read source. Large explicit ranges return a source preview with the
omitted line range, which you can retrieve in smaller reads.

## Configuration

Runtime settings and tool approvals are user-level only. Instructions
and skills can be shared across workspaces or defined for one project.
Project paths below are relative to the workspace root.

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

Run `bin/mu generate-config` from this checkout to write
`config.example.toml` and `allow.example.toml` to the current directory.
Use them as templates for your user-level TOML files.

When upgrading, move your user files manually from `~/.config/mu` into
`~/.mu`. If files already exist there, merge any settings or content you
want to keep before replacing them.
