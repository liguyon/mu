# Local Coding-Agent Harness: Specification

Status: v1 core spec.

---

## 1. Purpose and scope

### 1.1 Purpose

A minimal harness that lets an open-weight language model served locally by llama.cpp act as a coding agent. It is designed around the capabilities and failure modes of models of roughly 30B parameters on consumer hardware, and trades generality for predictability.

The harness is a **bare runtime**. It has one mode and no phases. Workflow (specify, plan, implement, verify, hand off) lives entirely in user-owned skills, `AGENTS.md` and artifacts.

### 1.2 Operating envelope

| Dimension | Supported |
| --- | --- |
| Models | Open-weight, about 30B parameters (dense or MoE), quantized. Chat template must support native tool calls. |
| Hardware | Laptop or small desktop: one consumer GPU, unified memory, or CPU |
| Context window | 16,384 to 65,536 tokens (working window Wq) |
| Interface | Full-screen TUI |
| Inference | `llama-server` serving one model, reached over HTTP, started with `--jinja` |
| Extension | User-owned skills, `AGENTS.md`, allowlist and config |
| Implementation | Go 1.27+, `charm.land/bubbletea/v2` |

### 1.3 Non-goals

- Hosted or commercial providers, authentication, billing, cost reporting.
- Starting, stopping, restarting or configuring the inference server.
- Other inference servers (including other OpenAI-compatible ones) and `llama-server`'s multi-model router mode.
- Models whose chat template lacks tool-call support.
- Context windows outside the supported range.
- Concurrent requests, background agents, multi-agent orchestration.
- Built-in web access, dynamic tool catalogs, user-defined tools in the core.
- Non-interactive mode (no `--prompt`, no stdin mode, no stdout transcript).
- Positional command-line arguments and seeded or initial prompts. Flags and options are allowed only where a real need appears; none are specified for v1.
- Harness-owned workflow: plan, ticket, progress or verification state; scope or task-size gating; retry budgets; replanning.
- Model-driven summarization, dropped turn groups, automatic session restarts.
- Server or connection failure handling (retries, backoff, restart).
- Checkpoints, undo, fork, or any carry-over between sessions.
- Hooks.
- Project-level configuration.
- Image input.
- Optimization for models outside the envelope.

---

## 2. Design principles

1. **Narrow the action channel.** A small, fixed tool surface in the model's native tool-call format, with deterministic repair of malformed arguments.
2. **Make every failure legible.** Every error returned to the model says what happened, why, and exactly one next step.
3. **Context is compiled, not accumulated.** An append-only log is the source of truth. Each request is compiled from it under a hard budget. Reduction is deterministic and never depends on the model.
4. **Make the fresh start cheap.** Restarts are a user action, and the harness never decides to restart. Session creation is near-instant.
5. **Keep the prefix stable.** Between folds, each request equals the previous request plus new events, so the server's KV cache is reused.
6. **Make the budget visible.** The harness measures and displays; the user designs the workflow. Metrics and traces are the only steering.
7. **Non-thinking is the default; reasoning is a budgeted, discardable resource.** It is capped, collapsed in display and never carried in history.
8. **Model output is data, not control.** Anything the model produces is validated and bounded, with a deterministic fallback.
9. **Never silently degrade.** Every reduction, truncation, repair or stop leaves a visible one-line trace, and what was elided stays retrievable.
10. **Lean core, user-owned edges.** Anything not essential to the principles above is a skill or `AGENTS.md` entry the user owns. This is the governing principle.

---

## 3. Architecture (see architecture.md)


## 4. Workflow

There is none.

- One mode, no phases. The **session is the unit of work**.
- The harness never parses, validates or owns plan, ticket or progress artifacts. Handoff between sessions is whatever files the user's skills read and write.
- "Done" is defined by the user's instructions (`AGENTS.md`, skills). No harness-run verifiers, no step state.
- No scope refusal or task-size gating. Guidance comes only from visible metrics (context use, token counts per file and result) and traces.
- No retry budgets or replanning. Loop-level failure handling is mechanical (section 6).

Typical user-owned workflow, for illustration only: a plan skill produces a ticket; the user starts a new session and invokes an implementation skill with the ticket as input.

---

## 5. Tools

### 5.1 Surface

Six tools, all workspace-scoped:

| Tool | Contract |
| --- | --- |
| `read` | Path plus optional line range, returned with line numbers. Also accepts the read-only aliases `@aN` (artifact) and `skill:<name>` (skill body; first result line states the skill's directory). |
| `edit` | Exact `old_string` to `new_string` replacement in one file; must match uniquely. The only modification primitive besides `write`. |
| `write` | Create a file or fully overwrite one (overwrite is flagged in the trace). |
| `grep` | Regex search with a result cap. |
| `glob` | List files by pattern or directory. |
| `bash` | Run a command with a timeout. |

Cut: diff/patch formats, multi-edit, line-number edits, todo/task tools, sub-agent tools. `grep`/`glob` removal is an open item (12.2).

### 5.2 Native tool calling

`/v1/chat/completions` with `--jinja` and `cache_prompt` on. The harness ships no grammar and no prompt templating. Startup verifies that a tool-bearing request is accepted.

### 5.3 Repair

Mechanical only:

- JSON syntax (trailing commas, single quotes, unescaped newlines in strings).
- Scalar coercion (`"10"` to `10`, `"true"` to `true`).
- Unknown parameters stripped, with a trace.
- Path normalization (`./`, absolute paths inside the workspace).
- `edit` whitespace tolerance (trailing whitespace, CRLF, uniform indent shift) only when the result is unambiguous.

Anything semantic (guessing a tool name, choosing among candidates, inventing arguments) is returned to the model as an error.

### 5.4 Error contract

Every error states *what happened, why, and one next step*. Short, no stack traces.
Example: `old_string matches 3 places (lines 12, 48, 91). Add surrounding lines to make it unique.`
An unknown tool returns the tool list. A user deny at the approval prompt arrives in this shape, carrying the user's reason.

### 5.5 Calls per turn

Up to 4 tool calls per assistant turn (configurable), executed sequentially in order. Overflow calls receive a legible error result.

### 5.6 Bounds and approval

- `read`, `grep`, `glob`: free inside the workspace root.
- `edit`, `write`: confined to the workspace root; approval per user setting (auto-approve or prompt).
- `bash`: unconfined; prompts unless allowlisted.
- Allowlist matching is on the **parsed command**. Every segment of a pipe, `;`, `&&`, redirect or substitution must match; an unparseable command always prompts. A redirect to a file prompts, except to `/dev/null`.
- Default allowlist, as argument patterns: `ls`, `cat`, `head`, `tail`, `wc`, `pwd`, `rg`, `fd`, `git status`, `git diff`, `git log`, `git show`. Flags that execute or mutate fall outside the patterns (`find -exec/-delete`, `rg --pre`).
- Output caps: see 7.4. Every truncation leaves a one-line marker naming its retrieval route.

---

## 6. Agent loop

### 6.1 Iteration

Build request from the log, stream the completion, parse content and tool calls, repair, execute calls sequentially, append all events to the log, repeat. The loop ends when the model produces an assistant message with no tool calls; control returns to the user.

### 6.2 Stops

Each stop leaves a one-line `stop:` trace and returns control to the user:

- Model finished.
- User interrupt.
- Iteration cap per user message (default 50, configurable).
- Context exhausted (7.7).
- Server error: the request fails, the loop stops with a trace including the error. No retries; the server is never started or restarted.
- Token-count failure (7.3).
- Repeated truncation (7.8) and reasoning overrun (7.9).

No wall-clock limit.

### 6.3 Loop detection

Identical tool name and identical normalized arguments: on the third consecutive repeat, or an A-B-A-B pattern, the call is not executed and the model receives a corrective error. If it recurs afterward, the loop stops. No semantic detection.

### 6.4 Malformed output

- Unparseable tool call after repair: error returned as the tool result, with that tool's expected schema.
- Empty response: one automatic re-request; recurrence stops the loop with a trace.
- Tool call emitted as plain text: treated as a final message. No detection.

### 6.5 Model-visible state

Only the system prompt (with `AGENTS.md` and skill index), the log-compiled history, tool results and errors. No injected reminders, nudges or iteration counters.

### 6.6 Interrupt and input

Interrupt cancels the in-flight request and kills any running `bash` command. The log records the interrupted state and keeps completed calls; unpaired calls receive synthetic error results. No input queueing: the TUI accepts input only when the loop is idle.

---

## 7. Context

### 7.1 Model
An append-only event log is the source of truth. Each request is compiled from it:

```
head      core prompt, tool schemas, AGENTS.md, skill index   (frozen per session)
history   current user request, earlier exchanges, turn groups
```

A **turn group** is one assistant message with its tool calls and all their results. It is the unit of history: no reduction may leave a call without a result or a result without its call.

### 7.2 Window and budget

| Symbol | Meaning |
| --- | --- |
| W | Per-slot context window reported by `/props` |
| Wq | Working window: `min(W - B, ceiling)`; **frozen per session at creation** |
| R | Output reserve: `min(4096, floor(Wq/8))` |
| B | Reasoning budget held outside Wq (0 when reasoning is off) |
| P | Prompt ceiling: `Wq - R` |

- If W is below 16,384, startup fails, naming the value and the server's `--ctx-size` (divided across slots).
- `ceiling`: default 32,768, configurable 16,384 to 65,536. It is the only user-configurable budget constant; the rest are named defaults in one place.
- Head cap: `floor(0.15 * Wq)`, one total. Harness-owned parts (core prompt, tool schemas) are measured at startup and the user-owned remainder is displayed. If the head exceeds the cap, startup fails with the breakdown; user instructions are never silently truncated.
- Per-result cap: `floor(Wq/16)` for every tool. Input cap (one user message): twice that.
- Protected tail: `min(floor(0.25 * Wq), fold target - head cap)`.
- Fold trigger: prompt tokens above `floor(0.80 * Wq) - R`. Fold target: `floor(0.55 * Wq) - R`. The gap is deliberate: each fold invalidates the cache for the changed region, so folds are rare and free substantial space.
- Each request sets `max_tokens = R + B`.

Starting values (to be tuned):

| Wq | R | P | Head cap | Per-result cap | Input cap | Fold trigger | Fold target | Tail |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 16,384 | 2,048 | 14,336 | 2,457 | 1,024 | 2,048 | 11,059 | 6,963 | 4,096 |
| 32,768 | 4,096 | 28,672 | 4,915 | 2,048 | 4,096 | 22,118 | 13,926 | 8,192 |
| 65,536 | 4,096 | 61,440 | 9,830 | 4,096 | 8,192 | 48,332 | 31,948 | 16,384 |

At 16k the head, tail, pinned user message and accumulated masked lines can exceed the fold target, so **fold is best-effort**; exhaustion is defined by P (7.7). The harness expects few productive folds at that tier.

### 7.3 Token meter and cache discipline

- **Request count:** before sending, post the request's messages, tool schemas and template arguments to `/apply-template`, then post the rendered prompt to `/tokenize` (`add_special` and `parse_special` true). All budget decisions use that count.
- The render and the generation request MUST be built from the same object.
- **Fragments** (a tool result or file) are counted by tokenizing alone; clipping cuts on a token boundary using the returned pieces.
- **Check:** every response's `usage.prompt_tokens` is compared with the count; if the server's figure is higher, emit a warning.
- **Failure:** if counting fails, the request is not sent and the loop stops with a trace.
- Requests set `cache_prompt` and pin one slot with `id_slot`.
- Compilation is a deterministic function of the log: the same log yields the same bytes, with no clock, random value or per-request content in the prompt.
- Tool schemas, sampling parameters and reasoning mode are fixed for the session.
- The harness tracks prefill and generation speed and cache-hit ratio from `timings`. Any cache-invalidating action announces its estimated cost, computed from the first position where the old and new token sequences differ (for example `about 9k tokens to re-prefill, ~40s`).

### 7.4 Ingestion gate

All content from tools and the user passes the gate before the model sees it.

- **Artifacts:** the full output of every non-file tool is stored as `@a1`, `@a2`, ... whatever its size. IDs are never reused. File reads are not stored; the file can be read again.
- **Caps:** a result within the per-result cap enters unchanged. A larger one becomes a preview cut on line boundaries where possible:

| Kind | Preview |
| --- | --- |
| File read | Window of whole lines, always stating `lines a-b of N` |
| Command | About 25% from the start and 75% from the end, always with the exit code |
| Other | About 70% from the start and 30% from the end |

- Every preview states what was elided and how to get it, including the real artifact path so `bash` can search it, for example `[212 lines elided · @a17 lines 40-251 · .mu/sessions/.../artifacts/a17]`.
- **User input** over the input cap is stored as an artifact and previewed, and the user is told.
- The log stores the exact model-visible text of each event.

### 7.5 Fold

Before sending, the harness counts the request. Above the fold trigger it masks, oldest first, outside the protected set:

- Old tool results become one line: tool, short arguments, outcome, size, artifact ID. Errors keep their first line, up to 120 characters.
- Old `write` and `edit` calls become one line: tool, file, outcome.
- A masked file read points to path and range and is re-read from the live file, which may have changed.

Protected set: the pinned current user request, the latest turn group, then recent groups up to the tail size. Assistant prose and user messages are never reduced. Each fold is a logged event listing what it masked. The trace announces and proceeds:

```
fold: 22.4k -> 13.1k (mask) · about 9k tokens to re-prefill, ~40s
```

### 7.6 Never done

Summarization by the model, dropping turn groups, automatic restart, any reduction tier beyond masking.

### 7.7 Exhaustion

If the prompt still exceeds P after a fold, or nothing is maskable, the harness stops before sending:

```
context full: N/P tokens · start a new session
```

When a fold becomes a no-op while the prompt is still under P, a one-time warning shows the remaining room, so the user can run their own handoff skill.

### 7.8 Truncation

On `finish_reason = length`:

- **Mid tool call:** the call stays in compiled history with arguments `{}`. Its result is the error `output cut off at N tokens before the arguments were complete; split the content across smaller calls`. The partial text is stored as an artifact. A second consecutive truncation stops the loop.
- **Mid prose:** treated as the final message, with a trace.

### 7.9 Reasoning mode

Off by default (`chat_template_kwargs` disables reasoning where supported). Opt-in for hard problems; nothing in the core depends on it.

- `B = min(4096, floor(min(W, ceiling)/8))`; the user setting can only lower it. Fixed per session. `Wq = min(W - B, ceiling)`; if that falls below 16,384, reasoning mode is refused with a message naming the window needed.
- Each request sends the budget parameter and a short, fixed, non-empty message telling the model to answer now. **Parameter names must be verified against the pinned llama-server version**; if unsupported, reasoning mode refuses at startup.
- Reasoning streams to the display, collapsed by default, and is never written to the log or sent back in later requests.
- Backstop: the harness counts reasoning tokens in the stream; past 1.25 x B it cancels, discards the turn and stops the loop with a trace.

---

## 8. Sessions

- **Location**: per workspace, `.mu/sessions/<timestamp>-<short id>/` containing `events.jsonl` and `artifacts/`. No global index, no mutable metadata file. Listings are derived from the log: start time, model, first user line (truncated), peak tokens.
- **Log**: JSON lines, one event per line, flushed per event, never rewritten. A torn last line is dropped on load. Events:
  - `session_start`: model name, W, ceiling, Wq, frozen head text, tool schema hash.
  - `user`
  - `assistant`: raw content and tool calls as received, plus the repaired calls.
  - `tool_result`: exact model-visible text, artifact ID, truncation marker.
  - `fold`: what was masked.
  - `trace`: stops, warnings, interrupts, resume and reload notices.
- **Frozen head**: `session_start` snapshots the system prompt, `AGENTS.md` and skill index. Mid-session edits have no effect until `/reload`, which logs a new head snapshot and announces the re-prefill cost.
- **Resume**: replay the log, recompile, fully re-prefill on the first request with the cost announced and confirmed. W below the session's Wq: refuse, naming the value needed. Ceiling changes in config: ignored. Model name differs: allowed with a warning and a logged event.
- **Interrupted sessions**: on resume, unpaired tool calls receive synthetic error results (`interrupted before completion; the command may or may not have run`), logged as events. The live interrupt path writes the same events.
- **Fresh start**: `/new` creates an empty session near-instantly. No carry-over, fork or summary. With no CLI arguments, the user types any handoff after launch (`/implement TICKET.md`).
- **Artifacts**: plain files in the session directory, IDs never reused, no auto-cleanup. The user deletes sessions with ordinary file tools.
- **Locking**: one lockfile per session directory; refused with a clear message if held. Concurrent instances against one server slot are unsupported.
- **No undo**: rely on git. The log keeps every edit's old and new strings, but the harness provides no revert.

---

## 9. UX

### 9.1 Layout

The transcript starts at the top and fills downward. The viewport follows new output at the bottom and holds its position while paged back. Below the transcript, a dedicated state row shows the full activity label when it fits (`idle`, `generating`, `running bash`, `awaiting approval`). The multiline prompt and two-row footer stay pinned at the bottom. The textarea stays visible during a turn with editing disabled and its cursor hidden. It shares a full-width, theme-aware background with submitted user messages. Other transcript rows use the ordinary terminal background.

During approval, the call preview is scrollable in the transcript. The approval choices or denial editor take the prompt's place. On short terminals, the active controls take priority, followed by at least one transcript row when space permits. The state row and footer can disappear to make room.

### 9.2 Footer

Illustration at the 32k tier:

```
my-llm-project (main)
↑142.5 t/s ↓38.2 t/s • ██████░░░░░░░░░░┃░░░ 8.2K/28.0K (29%) • hit 94%     Qwen4-35B-A3B (IQ4_XS) · Wq 32.0K
```

- Row 1: workspace directory name and git branch.
- The left side of row 2 shows live prefill (`↑`) and generation (`↓`) speeds in tokens per second, a context bar, `used/P (pct)`, and the last measured cache-hit ratio from a completed request. The speeds average the current turn's model requests, weighted by the server-measured duration of each phase.
- During prefill, used context includes cached tokens and follows the server's processed count. During generation, it includes the full prompt and generated tokens. The server's total token count takes precedence when available. Streams without live measurements update the footer on completion.
- The right side of row 2 shows the model name and quant reported by the server and the working window `Wq`.
- The bar spans 0 to the prompt ceiling `P`. The numeric usage can exceed `P` as generation consumes the output reserve, and the bar stays full above `P`. A fixed tick marks the fold trigger. The bar uses Unicode block characters with an ASCII fallback (`#`, `-`, `|`).

### 9.3 Traces

Every trace is one dim transcript line with a fixed kind prefix (`fold:`, `cut:`, `repair:`, `stop:`, `warn:`), costs inline. Traces are logged events and survive resume. Folds announce and proceed. User-initiated cache-invalidating actions (`/reload`, resume) wait for confirmation after announcing their cost.

### 9.4 Tool rendering

Each tool call is two lines and never shows content: line 1 summarizes the call and arguments; line 2 summarizes the result (outcome, sizes, exit status, artifact ID). No expansion.

```
read src/a.py 120-180
  61 lines
bash pytest -x
  exit 1 · 2.1k tok · cut → @a7
edit src/a.py
  1 replacement · +4 −2
```

A long `bash` command is truncated to terminal width. An error result line carries the error's first line (up to 120 characters). Assistant prose and expanded reasoning are shown.

### 9.5 Approval

The scrollable approval preview shows the exact call (the full `bash` command, or the `edit` as a diff). Full call content appears here. Choices: allow once; allow always for this exact pattern (written to the user config, effective immediately); deny with an optional reason returned to the model as an error.

### 9.6 Reasoning display

Collapsed dim block with a live token count against B; expandable for the current turn; never logged.

### 9.7 Slash commands

`/new`, `/resume`, `/reload`, `/stats`, `/quit`, plus user skills (section 10). Interrupt is a key. `/stats` shows the head breakdown, per-schema token cost, per-skill index cost, the biggest history items, fold status, Wq and the fold trigger, and the token count of any typed path (`/stats src/a.py`). There is no manual `/fold`.

### 9.8 Input

Multiline editing, input history across sessions, `@path` completion (inserts text only), and paste handling under the input cap.

---

## 10. Extension

### 10.1 Skills and commands

One concept: a markdown file with optional frontmatter (`description`, `index: false`), at `.mu/skills/<name>/SKILL.md` (project) or `~/.config/harness/skills/<name>/SKILL.md` (user). Project wins collisions; built-in commands beat both; collisions are reported at startup.

- **User path:** `/name args` expands the body into the user message. `$ARGUMENTS` is the only substitution. The log stores the expanded text; the transcript shows `/name args · N tok`; the input cap applies.
- **Model path:** the head index lists `name: description` for skills not marked `index: false`. The model loads a body with `read skill:<name>`.
- Descriptions are one line of at most 100 characters; longer is a startup error naming the file. `index: false` is the head-saving lever. `/stats` flags bodies larger than the per-result cap.
- Cut: shell or file inclusion in bodies, per-skill tool restrictions or model overrides, nested skills, a separate command type.

### 10.2 AGENTS.md

Workspace-root `AGENTS.md` plus optional `~/.config/harness/AGENTS.md`, user-level first, both inline in the head and snapshotted. No nested per-directory files, no includes. It is where the user states the definition of done and which tools exist (for example whether `rg` and `fd` are installed).

### 10.3 Hooks

None. Approval is gated only by the allowlist, the `edit`/`write` setting and the interactive prompt. A user wanting a stop notification adds it to a skill or their shell.

### 10.4 Configuration trust

One user-level file; no project-level config, so a cloned repo cannot grant itself execution or approval. Projects contribute only skills, `AGENTS.md` and artifacts (instruction text: a prompt-injection surface, not an execution one).

### 10.5 What takes effect when

- **Frozen until `/reload`:** head (`AGENTS.md`, skill index), ceiling, reasoning mode.
- **Live:** allowlist, approval settings, "allow always" entries.
- **At invocation:** skill bodies; a new or edited skill works with `/name` immediately and joins the model-visible index after `/reload`.

---

## 11. Configuration reference

`~/.config/mu/config.toml`:

| Key | Default | Notes |
| --- | --- | --- |
| `ceiling` | 32768 | 16384 to 65536; frozen per session |
| `reasoning` | `"off"` | `"off"` or `"budget"`; frozen per session |
| `reasoning_cap` | unset | defaults to B and can only lower it |
| `iteration_cap` | 50 | per user message |
| `tool_call_cap` | 4 | per assistant turn |
| `edit_write_approval` | `"prompt"` | `"prompt"` or `"auto"` |
| `bash_allowlist` | see 5.6 | argument patterns; "allow always" appends here |
| `server_url` | `http://127.0.0.1:9931` | loopback `llama-server` |

All other budget constants (7.2) are named defaults in one source location, not user-configurable.

---

## 12. Open items

Milestone 0 captured the [llama-server request shapes and reasoning parameters](../internal/server/testdata/llama-server/README.md).

All locked content is v1 except:

1. **`grep`/`glob` removal (v2 candidate).** Stays six tools until `/stats` at the 16k tier shows the head is the problem. If removed, follow-ups: the shipped allowlist matters more (every search goes through it); `bash` previews are tail-heavy (25/75), which suits tests but not search results, so a command-kind exception may be needed; `rg`/`fd` availability must be documented in `AGENTS.md` or a skill; the unknown-tool error should point to `bash` with `rg`/`fd`.
5. **Architecture wiring** (3.4) is deferred pending evaluation of bubbletea v2.
6. **Tuning:** budget constants are starting values; the 16k tier's fold behavior needs measurement.
