# Complete startup and freeze request settings

- Context
  - `docs/plan.md:4`, `docs/spec.md:98–101,187–226,279–309`, and `docs/architecture.md:17–26,70–130`
  - `cmd/mu/startup.go:26–89` reads server properties, measures the head, and starts a session.
  - `internal/config/budget.go:21–43` computes the reasoning allowance, working window, and output reserve.
  - `internal/server/request.go:26–65` shares the wire encoder for template rendering and generation. `internal/server/testdata/llama-server/README.md:3–31` documents the behavior captured from build `b13016-fac2b1567`.
  - `internal/agent/turn.go:80–93` preflights each request. `internal/core/event.go:16–38` defines the persisted head and startup record.
- Scope
  - Startup and head wiring in `cmd/mu/startup.go`
  - Probe handling in `internal/server/client.go` and `internal/server/stream.go`
  - Frozen settings in `internal/core/event.go` and request wiring in `internal/agent/turn.go`
  - Acceptance coverage in `cmd/mu/startup_requests_test.go` and probe responses in the existing command test fixtures

## Implementation tasks

- Keep the initial `/props` check for the raw per-slot window and derive `B` using `Config.ReasoningBudget`. Reject budget mode when `Wq = min(W - B, ceiling)` is below 16,384. Include the reported window, the needed window after accounting for the reserve, and the server's `--ctx-size` and slot guidance in window failures.
- Build one frozen settings value from the selected mode and limits. Keep slot zero and the existing cache and sampling wire behavior. Set `enable_thinking` explicitly. In budget mode, send the top-level `reasoning_budget_tokens` and `reasoning_budget_message` fields established by the pinned capture. Use the existing working-window budgets for prompt, head, tool and ingestion limits and use `R + B` for the completion limit.
- Use the full frozen settings for head measurement. Once the head passes validation, render and tokenize a tool-bearing startup probe and send the same probe request to chat completions. Reuse the server's request encoding and SSE handling. Bound the probe with a timeout. It uses the assembled system head, the production tool schemas, and a fixed synthetic user message. A successful stream can end with `length`; discard its result.
- For budget mode, verify the supplied answer-now message in the concatenated `reasoning_content` received from the bounded probe, including when it spans SSE fragments. A chat error or absent marker fails startup with probe and reasoning context. Keep this evidence transient inside the server client.
- Finish all checks before creating a session. Persist the frozen params and completion limit alongside the existing head text and schema hash via the optional `HeadSnapshot.RequestSettings` field. Pass the same params and completion limit to live generation. Older records without request settings keep the existing decoding behavior.

## Acceptance tests

- `cmd/mu/startup_requests_test.go`
  - `TestStartupFreezesRequestSettings` covers default off, default reasoning at the exact working minimum, a lowered cap, and an explicit zero cap. It compares head measurement, probe preflight and generation, and the first real turn after rewriting the config. It checks the fixed slot, cached generation, tool schemas, output limits, and settings reopened from the recorded session.
  - `TestStartupRejectsProbeFailure` covers tool rejection, an HTTP rejection of the budget setting, and successful HTTP that silently ignores it. The ignored case includes the marker in ordinary content to verify that the evidence comes from reasoning deltas. Every failure leaves no session.
  - `TestStartupRejectsWindowAfterReservingReasoning` covers a raw window one token below the budget-mode minimum while still above the raw minimum. It checks the diagnostic and verifies that startup stops before rendering or generating.
- Existing `cmd/mu/startup_test.go` coverage checks that a small raw per-slot window stops startup before probing. Existing `internal/core/event_test.go` coverage checks decoding the old startup and head records.

## Acceptance criteria

- A supported server accepts one short tool-bearing startup completion probe, rendered and counted before generation. The probe runs before any session exists and leaves no probe output or history in the session. A rejected or malformed probe stops startup with the failure detail.
- The default keeps thinking disabled and omits the reasoning budget and message. Budget mode uses the configured allowance, enables thinking, and sends the fixed `Answer now.` message. An explicit zero remains a supplied budget in budget mode. Startup detects servers that reject or ignore the reasoning budget.
- Startup rejects W below 16,384 and budget mode also rejects Wq below 16,384. Exact-minimum valid configurations succeed. The footer and the head cap use Wq after the reasoning reserve. Head measurement and real turns share the frozen settings, with `max_tokens = R + B`.
- A newly reopened session-start record contains the original head, schema identity and frozen params and completion limit. Editing config after startup leaves the first turn settings unchanged. Existing startup records are readable.

## Decisions

- Use the pinned fixture's `What is 2 + 2?` prompt and `Answer now.` marker. Give the default-off probe a one-token output limit. In budget mode reserve one reasoning token for capability detection and allow up to 48 completion tokens, as in the pinned capture. Both probe modes use slot zero and the actual tool schemas. The short probe settings are diagnostic and are discarded before live generation.
- Keep the existing sampling overrides unset so the wire request preserves server defaults. Record the request settings as supplied by the harness. Preserve the existing schema fingerprint encoding and the flat head and schema hash fields in session-start JSON.
- Bound the full startup probe render, tokenization and completion sequence to 30 seconds, using the caller's context as the parent.
- Calculate the minimum raw window for a valid budget configuration to a fixed point because the reasoning allowance can grow with the required raw window.
- Item 12 covers live reasoning display and enforcement. Item 13 covers broader replay compilation and folds. Item 17 covers lifecycle callers.
