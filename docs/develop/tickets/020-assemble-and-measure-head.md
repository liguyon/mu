# Assemble and measure the session head

- Context
  - `docs/plan.md:3`, `docs/spec.md:187–226,372–384,393–400`, and `docs/architecture.md:26,70–130`
  - `cmd/mu/startup.go:40–122` scans skills, derives the working budget, and records the head and schema hash.
  - `internal/skill/skill.go:20–81` returns the sorted model-visible index and collision diagnostics.
  - `internal/server/client.go:63–89` renders requests and tokenizes prompts. `internal/agent/turn.go:79–94` applies the generation settings before rendering.
- Scope
  - `cmd/mu/head.go` and `cmd/mu/startup.go`
  - Startup tests in `cmd/mu/startup_head_test.go` and the existing fake server in `cmd/mu/startup_test.go`

## Implementation tasks

- Extract a reusable builder in `cmd/mu` that returns the assembled system message, deterministic tool schema identity, and token breakdown. Use the existing skill registry for a fresh index when building and retain its live resolver for tool reads. Report scan collisions through the startup diagnostics writer.
- Start the system message with the core prompt. Append optional user and workspace-root instruction files in that order, preserving their contents. Append the scanned skill index as `name: description` lines. Pass the runner's tool schemas in the request's tools field.
- Use the startup context and generation template settings to render and tokenize the core-only, core-with-schemas, and full head requests. Compute the core cost from the first count, schema cost from the second minus the first, and combined instruction and index cost from the full minus the second. Use the direct full count for cap enforcement.
- Display the core, schema, and user-content costs, total, cap, and user allowance. Compute the allowance as the cap minus the rendered core-with-schemas count. Include the same breakdown in the over-cap error. Wrap instruction I/O and measurement errors with the failing path or operation.
- Complete head validation before creating the session. Record the measured system text and schema hash in the existing session-start fields. Share generation template settings between startup measurement and the agent.
- Update the workspace-turn test server to accept system-only template requests during startup while still checking user-turn requests. Keep the existing footer and turn assertions.

## Acceptance tests

- `cmd/mu/startup_head_test.go`
  - `TestStartupAssemblesFrozenHead` checks prompt order, selected skill descriptions, the stored head, and the head, tool schemas, and template settings used on the first turn after source files are edited.
  - `TestStartupEnforcesRenderedHeadCap` scripts different rendered token counts for the three head requests. It checks the harness and user costs, available allowance, exact-cap success, and refusal one token over the cap without a session.
  - `TestStartupRejectsHeadMeasurementFailure` verifies that render and tokenize errors surface before session creation.
  - `TestStartupRejectsUnreadableHeadInstructions` verifies that a read failure for an optional instruction file names its path and stops startup.

## Acceptance criteria

- The frozen system message contains the core prompt, optional `~/.config/harness/AGENTS.md`, optional workspace-root `AGENTS.md`, and the ordered skill index. The index respects the registry's precedence and exclusions and contains descriptions only. Tool schemas are supplied in the tools field and match those used for generation.
- Startup reports the rendered token breakdown and user allowance. A total at `floor(0.15 × Wq)` succeeds. A total above that cap fails with the breakdown and creates no session. Instructions are preserved in full.
- Startup accepts missing instruction files. Other instruction read failures report the path. Render and tokenize failures identify the failing operation. Each failure leaves no session.
- Editing instruction files or skill descriptions after startup leaves the stored head and the first turn's head unchanged.

## Decisions

- Use the startup diagnostics writer for successful budget reporting.
- Attribute template framing to the core count and charge the incremental schema rendering to the harness. Group user and workspace instructions and the skill index as user content. The user allowance is the full allowance after harness costs, before subtracting user content.
- Head measurement uses system-only requests. Item 11 covers probing generation and expanding the frozen request settings. Item 17 covers lifecycle callers, and item 20 covers per-schema and per-skill statistics.
- Label the user and workspace instruction sections separately and omit the skill section when the index is empty. Follow instruction symlinks to regular files and treat dangling symlinks as read errors.
- Keep the existing deterministic schema hash encoding. Use the same generation parameters and output reserve for the three head measurements and the agent.
- Abort startup if writing the budget report fails, as with skill collision diagnostics.
