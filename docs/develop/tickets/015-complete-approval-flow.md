# Complete tool call approvals

- Context
  - `docs/plan.md:2` describes roadmap item 5.
  - `docs/spec.md:114-118,124-130,352-354,393-397` defines the error, policy, prompt, and live settings requirements.
  - `docs/architecture.md:25,104-107,190-192` describes the policy interface and user-level persistence.
  - `docs/develop/tickets/014-parsed-approval-policy.md` records the existing parsed Bash policy.
- Scope
  - `internal/agent/calls.go`, `internal/agent/event.go`, and the policy interface in `internal/agent/agent.go`
  - `internal/policy/` for Bash eligibility and exact matching, and `internal/config/` for user-level TOML persistence
  - `internal/ui/approval.go`, `internal/ui/ui.go`, and `internal/ui/layout.go`

## Implementation tasks

- Have the policy determine whether the repaired call qualifies for permanent approval. Publish that capability with the approval event and carry the selected approval in the reply.
- Show `a allow always` for eligible calls in the existing scrollable prompt. Keep the existing allow-once and denial controls available, including on narrow terminals.
- Reuse the Bash parser to obtain the literal argument vector of a single foreground simple command. Use it for both persistence and matching. Apply the existing shell environment and configuration trust checks.
- Add a dedicated field to user-level `allow.toml` for approvals of whole Bash calls. Serialize the read, merge, and write across concurrent saves, deduplicate equivalent vectors, and replace the file atomically. Use the existing live policy read for the next check.
- Save before executing an allow-always choice. If saving fails, return a paired tool error with the cause and tell the model to request allow once. Route interruptions through the existing turn handling.
- Return a paired tool error for denial. Identify the user's decision, include the optional reason, and tell the model to ask the user how to proceed.

## Acceptance tests

- `cmd/mu/approval_flow_test.go`, `TestStartupSavesExactApproval` exercises both grant choices, equivalent quoting, changed arguments, eligibility, the existing allowlist, persistence across agent instances, and live removal.
- `cmd/mu/approval_flow_test.go`, `TestStartupApprovalSaveFailureLeavesCallUnrun` introduces invalid TOML while the prompt is open and checks the tool error, the untouched file, and the absence of the command's filesystem side effect.
- `internal/policy/approval_persistence_test.go`, `TestConcurrentExactApprovalSaves` saves two commands through separate policy instances sharing the user directory and checks both through a fresh policy instance.
- `internal/agent/approval_ingest_test.go`, `TestApprovalDenial` checks the paired result and the next model request with and without a reason, and checks that the denied edit leaves the file intact.
- `internal/ui/ui_test.go`, `TestAllowAlwaysChoice` checks that the control appears and sends the permanent approval reply when offered, and that pressing `a` has no effect when the control is absent.

Terminal verification after implementation

- [x] Request a long single Bash command with literal arguments that prompts. Shrink the terminal and confirm the preview still scrolls and the three approval keys remain visible.
- [x] Request a Bash pipeline that prompts and confirm that the prompt offers the allow-once and deny keys. Press `n` and submit an empty reason.

## Acceptance criteria

- Allow once runs the pending call and leaves the user allowlist unchanged. Denial skips execution and gives the model the user's decision, any supplied reason, and a next step.
- Permanent approval is available for a single Bash command with literal arguments. Pipelines, other compound commands, redirects, expansions, malformed Bash, edits, and writes use the existing approval choices.
- A saved approval matches equivalent quoting of the complete argument vector immediately and across sessions. Changed arguments, additions to the command, and use as a segment are subject to the existing policy check.
- Saving preserves existing allowlist entries and leaves `config.toml` intact. Concurrent saves retain both entries. Removing an entry takes effect on the next relevant call.
- A failed save leaves the command unrun and the existing file intact. The model receives an actionable tool error and can request allow once.

## Decisions

- Store permanent approvals separately from the existing `bash_allowlist` entries so whole-call approval does not grant segment approval.
- Signal a permanent approval with `Answer{Allow: true, AllowAlways: true}`. The prompt advertises the choice through `Ask.CanAllowAlways`.
- Store vectors as arrays of strings under `bash_exact_approvals` in `allow.toml`. Bash quoting and tool timeout do not enter the stored key. Apply the existing segment rules when no whole-call entry matches.
- Serialize saves across processes with a lock on the user settings directory. Encode the approval fields in a temporary file in that directory and atomically replace `allow.toml`. This normalizes TOML formatting and replaces a trusted `allow.toml` symlink at the user path if present.
- Apply the existing shell and settings trust checks when offering and saving a permanent approval. Check the nearest existing settings directory ancestor when the directory does not yet exist.
- Use `y/a/n` for eligible prompts when the full labels exceed the terminal width. Use `y/n` when only one-time approval is offered. At smaller widths, wrap the individual keys.
