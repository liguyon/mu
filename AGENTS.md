# mu

mu is a minimal coding-agent harness for open-weight models served by llama-server. It is designed for smaller models on consumer hardware, where limited context and imperfect tool calls are everyday constraints.

## Architecture

### Package layout

```
cmd/mu/         composition root         wiring, startup, mu run, config scaffolding
internal/
  core/         types only               events, messages, tool calls, schemas, Request
  config/       config.toml, allow.toml  loading, defaults, budget constants
  server/       llama-server client      Props, Render, Tokenize, Stream
  session/      log + artifacts + lock   Append, Events, artifacts, List, forks, lockfile
  ctxmgr/       pure compile             Compile, PlanFold, Ingest, Budget
  tool/         six tools                Schemas, Repair, Describe, Run, error contract
  policy/       approval                 bash command parser, allowlist, Check
  skill/        discovery                Registry, entries, bodies, skill:<name> bodies
  agent/        run loop + facade        Agent, turn loop, admission, folds, stops
  ui/           bubbletea                the only package importing bubbletea
```

The tool surface is read, edit, write, bash, grep, and glob. Keep it small.

### Dependency direction

`cmd/mu` is the composition root: it constructs and connects the application packages. The UI calls the agent through its public API. The agent uses `server`, `session`, `ctxmgr`, `tool`, `skill`, and `policy`; these packages depend on shared types from `core` where needed. `server`, `ctxmgr`, and `agent` also read `config` for budgets and defaults. `core` is the base layer and imports no other project packages.

`policy` owns the approval interfaces, verdicts, and default rules. It uses tool names from `tool`. `cmd/mu` constructs the workspace policy and injects it into the agent.

Keep the UI at the edge of the architecture. It may import `agent`, `core`, and `skill` to expand `/name` commands. It must not be imported by any other package, and `agent`, `ctxmgr`, `tool`, `policy`, `session`, `server`, and `config` must not depend on Bubble Tea either. `server` alone handles llama-server's wire format. `cmd/mu` and the UI may use `config`; tools receive skill access through the tool `Resolver` rather than importing UI code.

## Guidelines

- The project uses go1.27.4. Default to newer stdlib packages like `encoding/json/v2` and latest stable releases for third parties.
- Run `make check` before finishing if any Go code was written.
- If you're implementing a change, create a branch from main and commit your implementation on that branch.
- `docs/` holds prose design notes; `AGENTS.md` stays an overview.
- llama-server serves at `http://192.168.122.1:9931` in this environment.
