# mu

`mu` is a minimal coding agent-harness for small models and local deployments.

## Architecture

### Package layout

```
cmd/mu/         main.go, startup.go      composition root + startup checks
internal/
  core/         types only               events, messages, tool calls, schemas, Request
  config/       config.toml, allow.toml  loading and constants
  server/       llama-server client      Props, Render, Tokenize, Stream
  session/      log + artifacts + lock   Append, Events, artifacts, List, lockfile
  ctxmgr/       pure compile             Compile, PlanFold, Ingest, Budget
  tool/         six tools                Schemas, Repair, Describe, Run, error contract
  policy/       approval                 command parser, allowlist, Check
  skill/        discovery                index, expansion, resolver for skill:<name>
  agent/        run loop + facade        Agent, turn loop, stops, loop detection
  ui/           bubbletea                the only package importing bubbletea
```

### Dependency direction

`cmd/mu` is the composition root: it constructs and connects the application packages. The UI calls the agent through its public API. The agent uses `server`, `session`, `ctxmgr`, `tool`, and `policy`; these packages depend on shared types from `core` where needed. `core` is the base layer and imports no other project packages.

Keep the UI at the edge of the architecture. It may import `agent` and `core`, and may read `skill` to expand `/name` commands. It must not be imported by `agent`, `ctxmgr`, `tool`, `policy`, or `session`; those packages must not depend on Bubble Tea either. `server` alone handles llama-server's wire format. `cmd/mu` and the UI may use `config`; tools receive skill access through the `Resolver` rather than importing UI code.

## Guidelines

- The project uses go1.27.4. Default to newer stdlib packages like `encoding/json/v2` and latest stable releases for third parties.
- Run `make fmt` and `make check` before finishing if any Go code was written.
- If you're implementing a plan, create a branch from main and commit your implementation there.
- llama-server serves at `http://192.168.122.1:9931`.
