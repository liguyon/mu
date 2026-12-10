# Show footer metrics from startup

- Context
  - `docs/spec.md:316-329`
  - `docs/architecture.md:194-204`
  - `docs/develop/tickets/007-pinned-footer.md`
  - `internal/agent/turn.go:102-105`
- Scope
  - `cmd/mu/startup.go`, `cmd/mu/startup_test.go`
  - `internal/ui/ui.go`, `internal/ui/footer.go`, `internal/ui/footer_startup_test.go`

## Implementation tasks

- Pass the prompt capacity and fold trigger from startup to the UI with the existing model metadata. Use the same session budget and fold trigger calculation as the agent.
- Render zero placeholders for throughput, used prompt tokens and cache hit until the first metrics event. Use the startup budget to render the real capacity and fold tick on the empty meter.
- Switch to the existing measured values on receipt of a metrics event. Reuse the current meter sizing and footer fit rules.

## Acceptance tests

- `internal/ui/footer_startup_test.go` checks the startup status row at wide and narrow widths, then checks the update after a metrics event and the fold tick's alignment at the original width in `TestFooterMetricsFromStartup`.
- `cmd/mu/startup_test.go` checks that the first rendered view of the configured workspace shows the capacity and fold tick in `TestStartupWiresWorkspaceTurn`.

### Terminal verification checklist

- [ ] Launch in a wide terminal and read the full footer before entering a prompt. Submit a prompt and check that the measurements update.
- [ ] Repeat with `MU_ASCII=1`. Resize through widths where the bar, speeds, and cache hit are successively omitted.

## Acceptance criteria

- Before a prompt is submitted, a wide terminal shows `↑0.0 t/s ↓0.0 t/s`, an empty meter with the configured fold tick, `0/<prompt capacity> (0%)`, and `hit 0%`. The model, quant and working window remain on the right.
- After the first metrics event, the footer displays the measured values. The tick remains in the same column at the same width when the full status fits.
- The meter uses the existing Unicode and ASCII forms. The status fits on one line and preserves numeric usage and the working window when both fit on a narrow terminal.

## Decisions

- Zero values stand in for the first request's measurements. For later requests, keep the current rendering behavior for unavailable timings.
- Keep footer alignment and field priorities as they are. This ticket can be implemented independently of ticket 008.
- When a metrics event has no speeds and the meter fits, leave the speed columns blank so the fold tick stays in place. Show startup placeholders when startup supplies a positive prompt capacity.
