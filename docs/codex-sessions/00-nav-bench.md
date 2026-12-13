# Codex conversation

## User

With a 32k context window and my low tg/pp speeds, codebase navigation tasks are very painful in mu. I'm planning to integrate tree-sitter for outline/skeleton view and symbol based search tools. But before that, I think it would be a good idea to implement a benchmark tool so we can make informed decisions. When benchmarking, I'll remove access to the bash tool so we don't have to deal with approvals. Help me design that tool. It should be modular enough so we don't need to rebuild it from scrach for every breaking change we add to mu. Pure core, imperative shell. Python is fine. See `./bin/mu help run`.

## Assistant

Build the benchmark as a small Python CLI around `mu run`. Use **correct answers within a wall-clock budget** as the primary result. Track prompt prefill, generation, and context pressure to explain the result. An outline tool can save tokens on one call while adding schema tokens to every request, so measure the whole task.

## Architecture

| Layer | Responsibility |
|---|---|
| Pure core | Validate cases, build a seeded run schedule, grade answers, aggregate observations, and compare paired trials. Takes data in and returns data out. |
| Mu adapter | Build the `mu run` invocation, decode its result, and translate `events.jsonl` into benchmark-owned records. Keep knowledge of mu’s CLI, config layout, event names, and field names here. |
| Imperative shell | Materialize pinned checkouts, launch processes, enforce deadlines, capture raw evidence, and write reports. |

Version the case format and the normalized observation format independently. Save raw stdout, stderr, and the session log alongside each observation. If a mu revision changes its log shape, update the adapter and reprocess captured runs without spending model time. Keep one captured run per supported format as an adapter test fixture. A short fake `mu` executable can cover exit handling and timeouts.

## What to run

Start with six single-turn cases on a pinned mu checkout. Include direct definition lookup, lookup by behavior, call-path tracing, and a broad question that requires inspecting a large file or several packages. Keep a couple of easy grep-friendly cases to catch regressions from added schemas or worse tool selection. For example, ask where a fresh delegated run’s system message gets its workspace instructions, and where that message is frozen for the session. Grade the requested `path` and `symbol` pairs against the pinned checkout. [Head assembly](/home/lgn/shared/mu/cmd/mu/head.go:58) · [Session startup](/home/lgn/shared/mu/cmd/mu/startup.go:215)

Each case should contain a prompt, fixture revision, timeout, and rubric made of named facts with explicit accepted values. Use compact JSON for the answer and score required facts independently. Record malformed or truncated answers separately from wrong facts. Keep prompts, answer keys, binaries, and reports outside the agent’s checkout. Build each mu variant separately and run it against the **same** source fixture.

For tool access, start with `read`, `grep`, and `glob`. Compare that baseline against the same set plus outline, symbol search, or both. The current CLI exposes no tool selector, and schema advertisement and dispatch are separate code paths. For the first comparison, use binaries built with the intended tools. If you add a selector later, have it govern both paths and verify the advertised set from the session’s frozen schemas. Keeping the suite read-only also removes edit and write approval stops. [Tool schemas and dispatch](/home/lgn/shared/mu/internal/tool/tool.go:65) · [Frozen session metadata](/home/lgn/shared/mu/internal/core/event.go:60)

## What to record

- **Outcome and quality.** Capture `finished`, `approval_required`, mu failure reason, and benchmark timeout separately. Score the final answer and report the fraction of all scheduled trials that were correct within budget. Keep startup and infrastructure failures visible. `mu run` can emit a meaningful result on exit 1, so parse stdout before interpreting the exit status. [Delegated result contract](/home/lgn/shared/mu/cmd/mu/delegated.go:15)
- **Time and token cost.** Measure wall time around the process. Aggregate prefill milliseconds and tokens, cached tokens, generation milliseconds and tokens, and peak recorded context. Report the first request separately so schema cost is visible. Wall time includes startup and its probe, and the log’s request metrics cover completed turn requests. A failed or interrupted run can therefore have partial accounting. Preserve unavailable measurements as missing. [Startup probe](/home/lgn/shared/mu/cmd/mu/startup.go:247) · [Request accounting](/home/lgn/shared/mu/internal/agent/turn.go:161)
- **Navigation behavior.** Count model requests, proposed calls by tool, logged tool errors, and folds. The session distinguishes raw from repaired calls, and some logged tool results describe skipped calls. Keep those counts distinct from confirmed executions. [Session events](/home/lgn/shared/mu/internal/core/event.go:79) · [Pending call results](/home/lgn/shared/mu/internal/agent/calls.go:264)

Run sequentially on a dedicated slot. Pair trials by case and seed, hold model, quantization, context, reasoning, and sampling settings fixed, and alternate which variant runs first in each pair. Use a fresh session per trial. Mu enables prompt caching, so fresh sessions can still share server cache state. Record cache hits and the cache policy in the run manifest. [Server request settings](/home/lgn/shared/mu/internal/server/request.go:44)

For the first version, support `run` and `compare`, with a per-case table showing pass or fail, seconds, prefill tokens, generated tokens, and peak context. Run the baseline against itself first to see how much latency and correctness vary on your machine. Then compare `baseline`, `+outline`, `+symbols`, and `+both` on the same cases. That gives you a way to see whether either tool earns its prompt cost and which navigation tasks benefit.
