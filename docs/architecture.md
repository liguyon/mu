# Harness Architecture

## 1. Shape in one paragraph

One process, one binary, in-process function calls. A pure data package (`core`) is shared by everyone. The `agent` package owns the turn loop and the session, and is the only thing the UI talks to. The UI talks to it through exactly three channels: **method calls in** (submit, interrupt, lifecycle commands), **one event channel out**, and **reply channels carried inside events** for approvals and confirmations. There is no pub/sub, no plugin system, no dependency injection framework. `main` is the composition root and wires concrete types to interfaces.

## 2. Decisions

| # | Decision | Rationale |
| --- | --- | --- |
| D1 | Shared types live in a leaf package `core` (events, messages, tool calls, schemas, request). No logic beyond JSON. | Avoids import cycles between `ctxmgr`, `session`, `server`, `agent` without inventing abstractions. |
| D2 | `agent` defines the interfaces it consumes (`Model`, `Log`, `Tools`, `Policy`); `server`, `session`, `tool`, `policy` satisfy them implicitly. | Go idiom. Agent tests use fakes; nothing else needs an interface. |
| D3 | `agent.Agent` is the facade for the UI. It owns the current session and exposes lifecycle commands (`New`, `Resume`, `Reload`, `Stats`). | Satisfies "ui never touches the log or server" with no extra `app` layer. |
| D4 | Agent-to-UI delivery: one `chan Event` (sealed interface), drained by a single bubbletea `Cmd` that re-arms itself after each message. | The standard bubbletea pattern for external producers. Backpressure is free: a slow UI slows the agent, which is fine. |
| D5 | UI-to-agent: direct method calls plus `context.CancelFunc` for interrupt. Approvals and confirmations are events with an embedded reply channel. | No second channel, no command queue. |
| D6 | **Two goroutines of consequence:** the bubbletea goroutine and one turn goroutine per user message. Streaming and `bash` run synchronously inside the turn goroutine. | The turn loop is strictly sequential by spec (no concurrent requests, sequential tool calls). Concurrency would only add bugs. |
| D7 | The Agent has two states, idle and running. Every method except `Interrupt` is refused while running. The log and session store are touched only by the owner of the current state, so **no mutexes** in `session` or `ctxmgr`. | Matches the spec's "input only when idle" rule and makes single-writer true by construction. |
| D8 | The log is mirrored in memory (`[]core.Event`) and appended to disk per event. Compile always reads the mirror. | Compile is called every iteration; re-reading JSONL would be waste. Resume replays the file once. |
| D9 | `ctxmgr.Compile` is pure and does **no counting**. Folds are log events; Compile applies recorded folds. A separate `PlanFold` counts and decides whether to append a new fold event. | Gives byte-identical, deterministic compilation (principle 3 and 5) and makes it testable with no server. |
| D10 | Token counting is two server primitives: `Render(req) string` and `Tokenize(text) []Piece`. Count = `len(Tokenize(Render(req)))`. | Matches §7.3 exactly. Clipping uses `Piece`s. Cache-cost estimates reuse them (see §6). |
| D11 | Per-fragment token counts are cached in memory next to the mirrored events. Fold planning estimates savings from these, then confirms with one real count and loops if still over target. | Avoids a tokenize call per candidate mask. |
| D12 | Tool results flow through the ingestion gate (`ctxmgr.Ingest`) **inside the agent**, not inside `tool`. `tool` returns raw output; the agent reserves an artifact ID, calls the gate, writes the artifact, logs the result. | Keeps `tool` ignorant of budgets and `session`. |
| D13 | `read` aliases (`@aN`, `skill:<name>`) are served by an injected `Resolver` interface. `tool` imports neither `session` nor `skill`. | Preserves one-way dependencies. |
| D14 | `policy` only *decides* (`Allow` or `Prompt`). The agent does the prompting by emitting an event. `policy` never touches the UI. | Keeps `policy` testable as a pure function over parsed commands. |
| D15 | "Allow always" entries go to a machine-written sibling file `~/.config/mu/allow.toml`; `config.toml` stays hand-edited. Policy stats both files on each check and reloads on mtime change. | Rewriting TOML while preserving comments is a trap. Sibling file is still user config, and it makes both hand edits and allow-always effective immediately (§10.5). *This slightly reinterprets "written to the user config" in §9.5.* |
| D16 | `main` is the composition root and owns the startup sequence (§3.3). It passes `Agent` a `BuildHead func() (core.Head, error)` so `/new` and `/reload` rebuild the head without `agent` importing `skill` or reading files. | Startup logic is glue, not a module. |
| D17 | Interrupt = cancel the turn's context. Streaming aborts; `bash` runs in its own process group and the group is killed on cancel. The agent writes the synthetic results, a `stop:` trace, emits `Done`, and returns to idle. The UI stays "busy" until `Done`. | One mechanism for every blocking point, including approval waits. |
| D18 | `grep` and `glob` are native Go. File enumeration uses `git ls-files -co --exclude-standard` inside a repo, and `filepath.WalkDir` (skipping `.git`) elsewhere. | Respects `.gitignore` for free, no dependency on `rg`/`fd` being installed. |
| D19 | Tools own their own display strings: `Describe(call)` for line 1, `ToolOutput.Summary` for line 2. The UI prints them and never interprets tool semantics. | Keeps §9.4 rendering logic out of the UI. |
| D20 | Lockfile mechanism: an `O_EXCL` file containing the PID, with stale detection by PID liveness. | This is enough for a personal tool. |

## 3. Package layout

```
cmd/mu/        main.go, startup.go     composition root + startup checks
internal/
  core/             types only              events, messages, tool calls, schemas, Request
  config/           config.toml, allow.toml loading and constants
  server/           llama-server client      Props, Render, Tokenize, Stream
  session/          log + artifacts + lock   Append, Events, artifacts, List, lockfile
  ctxmgr/           pure compile             Compile, PlanFold, Ingest, Budget
  tool/             six tools                Schemas, Repair, Describe, Run, error contract
  policy/           approval                 command parser, allowlist, Check
  skill/            discovery                index, expansion, resolver for skill:<name>
  agent/            run loop + facade        Agent, turn loop, stops, loop detection
  ui/               bubbletea               the only package importing bubbletea
```

### Dependency direction

```
                    cmd/mu (wires everything)
                         |
          +--------------+--------------+
          v                             v
         ui  ------------------->    agent
   (bubbletea)    Agent API       /  |  |  \  \
                                 v   v  v   v  v
                             server session ctxmgr tool policy
                                 \    |     |     |     /
                                  +---+-----+-----+----+
                                            v
                                          core

skill, config: used by cmd/mu (and by ui for /name lookup); tool gets skill via Resolver.
```

Rules: `core` imports nothing. `agent`, `ctxmgr`, `tool`, `policy`, `session` never import `ui` or bubbletea. `server` is the only package that knows llama-server's wire format. `ui` imports `agent` and `core` only (plus `skill` read-only for `/name` expansion).

## 4. Interfaces

Sketches, not final signatures.

```go
// core: data only
type Event interface{ isEvent() }  // SessionStart, User, Assistant, ToolResult, Fold, Trace
type Request struct {
    Messages  []Message
    Tools     []ToolSchema
    Params    Params       // fixed per session: sampling, reasoning kwargs, id_slot
    MaxTokens int
}
type Piece struct{ ID int; Text string }

// agent: consumer-side interfaces
type Model interface {
    Render(ctx context.Context, r core.Request) (string, error)      // /apply-template
    Tokenize(ctx context.Context, s string) ([]core.Piece, error)    // /tokenize
    Stream(ctx context.Context, r core.Request, on func(Delta)) (core.Completion, error)
}
type Log interface {
    Append(core.Event) error
    Events() []core.Event
    ReserveArtifact() string                 // "a17"
    WriteArtifact(id string, b []byte) error
    ArtifactPath(id string) string
}
type Tools interface {
    Schemas() []core.ToolSchema
    Repair(core.ToolCall) (core.ToolCall, []string, error)   // repaired call, repair notes
    Describe(core.ToolCall) string                           // transcript line 1
    Run(ctx context.Context, c core.ToolCall) ToolOutput     // raw, kind, summary, exit code, isError
}
type Policy interface {
    Check(core.ToolCall) Verdict            // Allow | Prompt
    AllowAlways(core.ToolCall) error        // appends pattern to allow.toml
}

// ctxmgr: pure functions, counting injected
func Compile(events []core.Event) core.Request
func PlanFold(events []core.Event, b Budget, c Counter) (*core.Fold, error)
func Ingest(raw string, kind Kind, ref ArtifactRef, b Budget, c Counter) (modelText string, err error)
type Counter interface {
    Count(core.Request) (int, error)
    Pieces(text string) ([]core.Piece, error)
}

// agent: the UI-facing facade
func (a *Agent) Events() <-chan Event
func (a *Agent) Submit(in Input) error          // Input{Text, Display}; idle only
func (a *Agent) Interrupt()                     // cancels current turn context
func (a *Agent) New() error
func (a *Agent) Resume(id string) error         // emits Ask{confirm} for re-prefill cost
func (a *Agent) Reload() error                  // emits Ask{confirm}
func (a *Agent) Stats(path string) (StatsReport, error)
func (a *Agent) Sessions() ([]SessionInfo, error)
```

The `server` package implements `Model` and also satisfies `ctxmgr.Counter` via a thin adapter. Both `Render` and `Stream` build their wire bodies through one private function, which enforces the "same object" rule from §7.3 structurally.

## 5. Events out (agent to UI)

One sealed interface, a handful of concrete types:

| Event | Carries | UI reaction |
| --- | --- | --- |
| `TextDelta` | assistant prose chunk | append to live block |
| `ReasoningProgress` | token count vs B, optional text | update collapsed block |
| `ToolCall` | `Describe()` line | print transcript line 1 |
| `ToolDone` | summary line, error flag | print line 2 |
| `Trace` | kind (`fold:`/`cut:`/`repair:`/`stop:`/`warn:`) and text | dim line |
| `Metrics` | prefill/gen t/s, cache-hit, prompt tokens, P, trigger | footer |
| `Ask` | kind (approval or confirm), the call or message, `Reply chan Answer` | inline prompt; send one answer |
| `State` | `generating`, `running bash`, `awaiting approval`, `idle` | indicator beside the input |
| `Done` | stop reason | unlock input |

Every trace is also a logged `trace` event, so the transcript on resume is rebuilt from the log with the same rendering code.

## 6. Runtime flow

### One turn

```
UI: Submit(input) ──> Agent (idle -> running), spawns turn goroutine

turn goroutine:
  Append(user)                                   [input over cap -> artifact + preview]
  for i := 0; i < iteration_cap; i++ {
      fold := ctxmgr.PlanFold(events, budget, counter)   // counts; may return nil
      if fold != nil { Append(fold); emit Trace }
      req  := ctxmgr.Compile(events)                      // pure
      n    := counter.Count(req)
      if n > P { stop("context full") }
      comp := model.Stream(ctx, req, emit TextDelta...)   // blocks; cancellable
      compare comp.usage.prompt_tokens with n -> warn
      emit Metrics
      handle finish_reason=length, empty response, malformed calls
      repaired := tools.Repair(each call, up to tool_call_cap)
      Append(assistant{raw, repaired})
      if no calls: stop("model finished")
      for each call, sequentially:
          loop-detection check
          if policy.Check(call) == Prompt: emit Ask; block on reply or ctx.Done
          out := tools.Run(ctx, call)
          text := ctxmgr.Ingest(out.Raw, out.Kind, ref, ...)
          WriteArtifact (non-file tools); Append(tool_result{text, ref, marker})
          emit ToolDone
  }
  emit Done; Agent -> idle
```

### Cache-cost estimates

For `fold`, `/reload` and resume, the harness renders and tokenizes the complete old and new requests, then compares ordered token IDs through their shared prefix. The cost is the number of tokens in the new request after the first differing ID; a nil old request means full prefill and counts every new token. The estimate converts that cost to seconds using the latest valid final prefill t/s when available. This needs only `Render` and `Tokenize`, with no extra server features.

### Interrupt

`Interrupt()` cancels the turn context. A blocked `Stream` returns, a blocked approval `select` returns, and `bash` is killed by process group. The agent then appends synthetic results for any unpaired calls, appends a `trace`, emits `Done`, and goes idle. Quitting while running does the same, then releases the session lock.

### Approval

The agent emits `Ask{Approval, call, reply}` and waits. The UI renders the exact call (full `bash` command, or `edit` as a diff built from `old_string` and `new_string` with no file read). The answer is one of allow once, allow always, or deny with reason. Allow always calls `policy.AllowAlways`. Deny becomes a normal error tool result.

## 7. UI design (bubbletea v2)

- **One top-level model** with four parts: transcript, input (multiline), footer, and an optional modal slot for an `Ask`. No sub-programs.
- **Event pump:** `Init` returns `waitForEvent(agent.Events())`. On each event, `Update` applies it and returns the same Cmd again. This is the only place the UI reads the channel.
- **Transcript:** an append-only slice of blocks (user, assistant prose, tool pair, trace, reasoning). Finished blocks cache their rendered string (invalidated only on resize). Only the single in-flight block re-renders per delta. The viewport gets its content set from the joined cache. It follows the bottom unless the user has scrolled up.
- **Streaming cost:** bubbletea's renderer already throttles repaints, so the UI simply applies deltas to the in-flight block. No custom tick.
- **No markdown rendering** for assistant prose. Plain wrapped text with dim traces keeps it fast and dependency-free. This can be added later without touching anything below the UI.
- **Slash commands:** parsed in the UI. Built-ins call `Agent` methods (as `tea.Cmd`s, because `/stats` and `/resume` do I/O). Anything else is looked up in the `skill` registry, expanded, and sent via `Submit(Input{Text: expanded, Display: "/name args · N tok"})`.
- **Footer:** row 1 (directory, git branch) is UI-owned: `git rev-parse` run as a Cmd when the agent goes idle. Row 2 is rendered purely from `Metrics` and static session info.
- **Resume rendering:** `Resume` returns the replayed events and the UI renders them with the same block code used live.

## 8. Concurrency summary

```
[bubbletea goroutine] --Submit/Interrupt/commands--> [Agent]
         ^                                              |
         |                                    spawns one turn goroutine
         +----------- chan Event <----------------------+
                                                         |
                                    streaming (sync) + bash (child process group)
```

There are no worker pools, no shared mutable state beyond the Agent's idle/running flag, and no locks around the log. A `bash` child is the only other concurrency, and it is owned by the turn goroutine.

## 9. Testing boundary

- `ctxmgr`: golden tests on `Compile` (same log, same bytes), fold planning against a fake `Counter` (tokens = bytes / 4).
- `tool`: table tests for repair and the error contract against a temp directory.
- `policy`: table tests for the command parser (pipes, `;`, `&&`, redirects, substitutions, unparseable input).
- `agent`: scripted fake `Model` (canned completions, including `length`, empty, malformed), temp-dir `session`, real `tool`, scripted answers to `Ask`. This covers stops, loop detection, interrupt and truncation with no terminal and no server.
- `ui`: smoke test only; it has no logic worth more.

## 10. What was deliberately left out

- Pub/sub or an event bus. One channel has one consumer.
- An `app` or `service` layer between `ui` and `agent`.
- Interfaces for `ctxmgr`, `config`, `skill` or `policy` beyond what `agent` consumes.
- A tokenizer cache beyond per-fragment counts.
- Panic recovery, structured logging, metrics export. Traces and `/stats` are the observability.
- Async slash commands or queued input.
