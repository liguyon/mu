# Implementation Plan

## Milestone map

| # | Milestone | Outcome |
| --- | --- | --- |
| M0 | Spikes and scaffolding | Unknowns resolved, repo builds |
| M1 | Walking skeleton (MVP) | Can do real coding work, with sessions logged |
| M2 | Safe and robust tools | Real approval, repair, loop control, all six tools |
| M3 | Context compiler | Folds, cache-cost estimates, exhaustion handling |
| M4 | Session lifecycle | `/new`, `/resume`, `/reload`, locking, full startup checks |
| M5 | Extension | Skills, slash commands, user `AGENTS.md`, `/stats` |
| M6 | UX completion | Footer, metrics, traces, input niceties |
| M7 | Reasoning mode | Budgeted reasoning |
| M8 | Tuning and hardening | 16k tier measurements, constants, cleanup |

M2 to M6 are largely independent after M1 and can be reordered by what hurts most during dogfooding. M3 is the one to pull forward if you hit context walls.

---

## M0. Spikes and scaffolding

- [x] **Repo skeleton**: `go.mod`, directory layout from architecture §3, empty packages with `doc.go`, `cmd/mu/main.go` that prints a version. Done when `go build ./...` and `go vet ./...` pass.
- [x] **Spike: llama-server wire shapes**: with a real server, capture and save as golden fixtures: `/props`, `/apply-template` request and response (with tools and `chat_template_kwargs`), `/tokenize` with `add_special` and `parse_special`, a streamed `/v1/chat/completions` including a tool call, a `finish_reason=length` case and the `timings` object. Done when the fixtures are committed and the reasoning parameter names are written down (needed later for M7, but capture now).
- [x] **`core` package, complete**: all event types (`SessionStart`, `User`, `Assistant`, `ToolResult`, `Fold`, `Trace`) with their full JSON shapes (spec §8), `Message`, `ToolCall`, `ToolSchema`, `Request`, `Params`, `Piece`, `Completion`. `SessionStart` carries model name, W, ceiling, Wq, frozen head text and tool-schema hash. Done when every event round-trips through JSON in a test.
- [x] **`config` package, minimal**: load `~/.config/mu/config.toml` with defaults for every key in spec §11, plus the budget constants in one source file (spec §7.2 formulas as pure functions: `Wq`, `R`, `P`, head cap, per-result cap, input cap, fold trigger/target, tail). Done when a table test reproduces the three rows of the spec §7.2 table exactly.

**Gate:** `go test ./...` green. See the [wire fixtures and reasoning probe](../internal/server/testdata/llama-server/README.md).

---

## M1. Walking skeleton (MVP)

Target: start the binary, chat with the model, it reads and edits files and runs commands with your approval, everything is logged, and it never silently blows the context.

### M1.1 `server`
- [x] `Props()` returning W, model name and quant; startup failure if W < 16,384 naming the value and `--ctx-size` (spec §7.2).
- [x] One private function building the wire body, used by both `Render` and `Stream` (D10, enforces the "same object" rule). `cache_prompt` on and `id_slot` pinned.
- [x] `Render(req)` (`/apply-template`) and `Tokenize(text)` (`/tokenize`, returns `[]Piece`).
- [x] `Stream(ctx, req, onDelta)`: parse SSE, accumulate content and tool calls, return `Completion` (finish reason, usage, timings). Context cancellation aborts promptly.
- [x] Counter adapter: `Count(req) = len(Tokenize(Render(req)))` and `Pieces(text)`.
- [x] Startup probe that a tool-bearing request is accepted (spec §5.2).
- Done when: integration test against the real server (skipped if unreachable) plus replay tests against the M0 fixtures.

### M1.2 `session` (minimal)
- [x] Create `.mu/sessions/<timestamp>-<id>/` with `events.jsonl` and `artifacts/`.
- [x] `Append` (write, flush per event, mirror in memory, D8), `Events()`.
- [x] `ReserveArtifact()` (`a1`, `a2`, never reused), `WriteArtifact`, `ArtifactPath`.
- Done when: a test appends events, reopens the directory and gets identical events. Torn-last-line handling and locking are deferred to M4.

### M1.3 `ctxmgr` (minimal)
- [x] `Budget` built from `config` constants.
- [x] `Compile(events) core.Request`: pure, deterministic, head + history from the log, no folds yet (it must already ignore nothing and apply nothing, but the `Fold` event type exists).
- [x] `Ingest(raw, kind, ref, budget, counter)`: pass-through under the per-result cap, otherwise preview by kind (file read window / command 25-75 / other 70-30), cut on token boundaries using `Pieces`, with the elision marker naming `@aN` and the real artifact path (spec §7.4).
- [x] Input cap for user messages (artifact plus preview).
- Done when: golden tests (same log gives same bytes) and ingest tests with the fake `Counter` (bytes/4) pass.

### M1.4 `tool`: four tools, simple
- [x] Workspace root confinement and path normalization (`./`, absolute inside root).
- [x] `read` (path, line range, line numbers; `@aN` alias through a `Resolver` interface, D13; the `skill:` alias is added in M5).
- [x] `edit` (exact unique match, error says line numbers of all matches, spec §5.4) and `write` (flags overwrite).
- [x] `bash` with timeout, own process group, kill group on cancel (D17).
- [x] `Describe(call)` and `ToolOutput.Summary` (D19), `Schemas()`, an unknown-tool error that lists the tools.
- [x] Error contract: *what happened, why, one next step*.
- Done when: table tests against a temp dir for each tool, including the error messages and the cancel-kills-process-group case.

### M1.5 `agent`: facade and turn loop
- [ ] Consumer interfaces `Model`, `Log`, `Tools`, `Policy` (D2) and the sealed `Event` type with all event kinds from arch §5 (emit the ones that exist so far).
- [ ] Idle/running state, `Submit`, `Interrupt`, `Events()` (D4 to D7).
- [ ] Turn goroutine per arch §6: append user, loop to iteration cap, compile, count, **stop with `context full: N/P` if over P**, stream, append assistant, run calls sequentially, ingest, write artifact, append result.
- [ ] `Ask` events with reply channel; approval wait selects on `ctx.Done` (D17).
- [ ] Interrupt path: cancel, synthetic results for unpaired calls, `stop:` trace, `Done`.
- [ ] Stops implemented now: model finished, user interrupt, iteration cap, context full, server error, token-count failure.
- [ ] Temporary `Policy` stub: **always prompt** for `bash`, `edit`, `write`; allow `read`.
- Done when: agent tests with a scripted fake `Model` cover a multi-call turn, interrupt during stream, interrupt during approval wait, iteration cap and context full.

### M1.6 `ui` (minimal) and `main`
- [ ] Top-level model: transcript viewport, multiline input, one-word state indicator, event pump (arch §7).
- [ ] Block rendering: user, assistant prose (plain wrapped text), two-line tool pairs (spec §9.4), dim traces.
- [ ] Inline approval prompt: shows the full `bash` command or an `edit` diff from `old_string` and `new_string`; allow once or deny with reason (allow-always comes in M2).
- [ ] Interrupt key, `/quit`. Input accepted only when idle.
- [ ] `main`: load config, `Props`, compute budget, build head (core prompt + workspace `AGENTS.md`), create session, wire concrete types, start the UI. Fail with a clear message if the server is unreachable.
- [ ] Minimal core system prompt text (iterate on it constantly from here on).
- Done when: you can launch it in a real repo and ask the model to fix a small bug.

**Dogfood gate:** use it on a real small task. Keep a `NOTES.md` of papercuts; it drives the order of M2 to M6.

---

## M2. Safe and robust tools

- [ ] **`policy` parser**: parse commands into segments across pipes, `;`, `&&`, `||`, redirects and substitutions; unparseable always prompts; redirect to a file prompts except `/dev/null` (spec §5.6). Table tests for every case in arch §9.
- [ ] **Allowlist**: default patterns from spec §5.6 as argument patterns; flags that execute or mutate fall outside (`find -exec/-delete`, `rg --pre`, `git diff --output`-style flags). Table tests.
- [ ] **`allow.toml`** (D15): `AllowAlways` appends a pattern, `Check` stats both files and reloads on mtime change. UI gains the "allow always" choice.
- [ ] **`edit_write_approval`** setting (`prompt` or `auto`), live (spec §10.5).
- [ ] **`grep`** (native regex, result cap, D18) and **`glob`**: file enumeration via `git ls-files -co --exclude-standard` in a repo, `WalkDir` skipping `.git` elsewhere. Free inside the workspace.
- [ ] **Repair** (spec §5.3): JSON syntax, scalar coercion, unknown params stripped with a `repair:` trace, path normalization, `edit` whitespace tolerance only when unambiguous. Table tests with many malformed samples; add real failures from dogfooding as fixtures.
- [ ] **Malformed output** (spec §6.4): unparseable call returns an error with that tool's schema; empty response gets one re-request, then stops; plain-text tool call treated as final.
- [ ] **`tool_call_cap`**: overflow calls get a legible error result (spec §5.5).
- [ ] **Loop detection** (spec §6.3): third consecutive identical call or A-B-A-B is not executed and gets a corrective error; recurrence stops the loop.
- [ ] **Truncation** (spec §7.8): `finish_reason=length` mid tool call (args `{}`, error result, partial text as artifact, second consecutive stops) and mid prose (final message plus trace).
- [ ] **Logged traces**: every `repair:`, `cut:`, `warn:`, `stop:` is a logged `trace` event.
- [ ] **Compare `usage.prompt_tokens` with the count**; emit `warn:` if the server's figure is higher (spec §7.3).

Done when: agent tests with scripted completions (length, empty, malformed, repeated) all pass.

**Gate:** approval prompts are now rare for normal work.

---

## M3. Context compiler (folds)

Pull this forward if dogfooding hits "context full" often.

- [ ] **Per-fragment token count cache** stored next to the mirrored events (D11).
- [ ] **Masking rules** (spec §7.5): old tool results become one line (tool, short args, outcome, size, artifact ID, error first line up to 120 characters); old `edit`/`write` calls become one line; masked file reads point to path and range.
- [ ] **Protected set**: pinned current user request, latest turn group, recent groups up to the tail size. Turn-group integrity: never leave a call without a result.
- [ ] **`PlanFold`**: trigger above `floor(0.80*Wq) - R`, target `floor(0.55*Wq) - R`; estimate savings from cached fragment counts, confirm with one real count, loop if still over target. Returns a `Fold` event listing exactly what was masked.
- [ ] **`Compile` applies recorded folds** and stays pure and byte-deterministic. Golden tests: same log with folds gives the same bytes; prefix of the request is stable between folds.
- [ ] **Cache-cost estimate** (arch §6): render old and new request, find first differing byte, tokenize the common prefix once, `cost = new - prefix`, seconds from last measured prefill t/s. Shared helper for fold, `/reload` and resume.
- [ ] **Fold trace**: `fold: 22.4k -> 13.1k (mask) · about 9k tokens to re-prefill, ~40s`.
- [ ] **Exhaustion** (spec §7.7): still over P after a fold, or nothing maskable, stops with `context full`; one-time warning when a fold becomes a no-op while under P.
- [ ] **Best-effort at 16k**: a test where head, tail, pinned message and masked lines exceed the target must not loop or crash.

Done when: a long scripted session with a fake model folds correctly, never orphans a call, and recompiles to identical bytes from the log alone.

**Gate:** a long real session survives past the first fold and keeps working.

---

## M4. Session lifecycle

- [ ] **Lockfile**: per session directory, PID-based, stale detection, clear refusal message.
- [ ] **Resume load**: replay `events.jsonl`, drop a torn last line.
- [ ] **Interrupted sessions**: on resume, unpaired tool calls get synthetic `interrupted before completion; the command may or may not have run` results, logged.
- [ ] **`Agent.New()`**: near-instant fresh session, `BuildHead` closure from `main` (D16).
- [ ] **`Agent.Sessions()`**: listing derived from the log (start time, model, first user line truncated, peak tokens).
- [ ] **`Agent.Resume(id)`**: refuse if W < session's Wq, naming the value needed; warn and log on model-name change; ignore ceiling changes; `Ask{confirm}` with the re-prefill cost from the M3 helper.
- [ ] **`Agent.Reload()`**: rebuild head, log a new head snapshot, `Ask{confirm}` with cost (head, ceiling and reasoning mode refreeze here, spec §10.5).
- [ ] **Full startup checks**: head cap with breakdown (harness-owned vs user-owned remainder), W minimum, tool-bearing request probe, all with specific error text.
- [ ] **UI**: `/new`, `/resume` (list and pick), `/reload`, confirm modal. Resume renders replayed events with the live block code.
- [ ] **Quit while running** does the interrupt path then releases the lock.

Done when: kill -9 mid-turn, relaunch, resume: transcript rebuilds, unpaired call is closed, and the first request is announced and confirmed.

---

## M5. Extension

- [ ] **`skill` discovery**: `.mu/skills/<name>/SKILL.md` and `~/.config/mu/skills/<name>/SKILL.md`, frontmatter (`description`, `index: false`), project wins, built-ins beat both, collisions reported at startup, description over 100 chars is a startup error naming the file.
- [ ] **Head index**: `name: description` lines for indexed skills, part of the frozen head.
- [ ] **`read skill:<name>`** through the `Resolver` (first result line states the skill's directory).
- [ ] **`/name args`** expansion in the UI: `$ARGUMENTS` only, expanded text logged, transcript shows `/name args · N tok`, input cap applies. Live at invocation (spec §10.5).
- [ ] **User-level `AGENTS.md`** (`~/.config/mu/AGENTS.md`, user-level first) in the head.
- [ ] **`Agent.Stats(path)` and `/stats`**: head breakdown, per-schema cost, per-skill index cost, biggest history items, fold status, Wq and trigger, token count of a typed path, flag skill bodies over the per-result cap.
- [ ] Write the first real workflow skills you want (plan, implement) as the end-to-end test of this milestone.

Done when: a `/implement TICKET.md` style skill runs a full task in a fresh session.

---

## M6. UX completion

- [ ] **Footer row 1**: directory and git branch (`git rev-parse` as a Cmd when the agent goes idle).
- [ ] **Footer row 2**: from `Metrics`: prefill and generation t/s, context bar spanning 0 to P with the fixed fold-trigger tick, `used/P (pct)`, cache-hit ratio, model name and quant, `Wq`. ASCII fallback for the bar.
- [ ] **`Metrics` event** emitted after every completion.
- [ ] **Transcript performance**: cache rendered strings for finished blocks, re-render only the in-flight block, invalidate on resize, follow-bottom unless scrolled up (arch §7).
- [ ] **Input**: history across sessions, `@path` completion (inserts text only), paste handling under the input cap with the "stored as artifact" notice.
- [ ] **State indicator** with all four states.
- [ ] UI smoke test.

---

## M7. Reasoning mode

- [ ] Use the parameter names captured in M0. If unsupported, refuse at startup.
- [ ] `B = min(4096, floor(min(W, ceiling)/8))` (user can only lower), `Wq = min(W - B, ceiling)`, refuse if Wq < 16,384 naming the window needed. `max_tokens = R + B`.
- [ ] Fixed non-empty "answer now" message sent each request; `chat_template_kwargs` off by default.
- [ ] `ReasoningProgress` events and the collapsed live block with token count against B; expandable for the current turn; **never logged, never sent back**.
- [ ] Backstop: past `1.25 x B` cancel, discard the turn, stop with a trace.
- [ ] Test that a compiled request never contains reasoning text.

---

## M8. Tuning and hardening

- [ ] Measure the **16k tier** fold behavior (spec §12.6): how often folds are productive, how often the head, tail and pins exceed the target. Adjust constants in the single constants file.
- [ ] Re-evaluate the `grep`/`glob` removal question using `/stats` at 16k (spec §12.1).
- [ ] Iterate the core system prompt and tool descriptions against real failure transcripts; add each failure as a repair or agent-test fixture.
- [ ] Verify that the cache-hit ratio stays high between folds on real sessions (principle 5); fix any non-determinism found in `Compile`.
- [ ] Audit every reduction, truncation, repair and stop for a visible one-line trace (principle 9).
- [ ] README: install, server flags (`--jinja`), config reference, `AGENTS.md` guidance (mention `rg`/`fd` availability).

---

## Cross-cutting rules

- Keep the dependency direction of arch §3: `core` imports nothing; only `ui` imports bubbletea; only `server` knows the wire format.
- No mutexes in `session` or `ctxmgr` (D7). If a task seems to need one, the state-ownership rule is being broken.
- Any new log event field must be backward compatible; never rewrite old logs.
- Every new tool error message gets a test asserting *what happened, why, one next step*.
- Defer anything on the arch §10 "left out" list and spec §1.3 non-goals.
