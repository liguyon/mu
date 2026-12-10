# Invoke live skills from slash commands

- Context:
  - `docs/plan.md` item 19
  - `docs/spec.md` §§7.4, 9.7, 10.1 and 10.5
  - `docs/architecture.md` §§4 and 7
- Scope:
  - `cmd/mu/startup.go` for the registry wiring
  - `internal/ui/ui.go` and `internal/ui/transcript.go` for slash dispatch and display
  - `internal/agent/agent.go`, `internal/agent/ingest.go` and `internal/agent/event.go` for counted input display

## Implementation tasks

- Give the UI the existing startup registry's live body lookup. Dispatch built-ins first, reserving `/stats` for item 20. For an idle input starting with `/name`, split off the argument text and use `SkillBody` to resolve the current definition with existing precedence and validation. Report lookup errors in the transcript and keep the editor usable.
- Replace every literal `$ARGUMENTS` in the body in one pass. Pass the expansion as `agent.Input.Text` and carry the invocation as display metadata. Follow the existing input path for plain messages.
- Format the skill display as `/name args · N tok`, using the gate's `Preview.OriginalTokens` for N, and keep it in `core.User.Display`. Let the agent notify the UI after the record is appended so the live renderer uses the same display text as replay and inserts one user block before assistant output.
- Keep `core.User.Text` as the exact submitted expansion or its capped preview. Keep the existing artifact and cut notice for oversized input. Session replay can use the saved display without consulting the skill file or tokenizer.

## Acceptance tests

- `cmd/mu/slash_skills_test.go` `TestSlashSkillLiveAndReplay` submits a project skill created after startup over an indexed user skill, edits and invokes it again, checks literal argument substitution, verifies the wire request and persisted display, checks a missing skill leaves the prompt usable, and resumes through the TUI after removing the skill file.
- `cmd/mu/slash_skills_test.go` `TestSlashSkillInputCap` submits an oversized expansion and verifies the capped request, recorded display, full stored artifact, and live cut notice.

## Acceptance criteria

- `/name args` reads the current body at invocation, including a new or unindexed skill, and uses the existing project and built-in precedence. No index change occurs through invocation.
- `$ARGUMENTS` is the only substitution. Missing arguments substitute an empty string. Preserve the argument text after the separating whitespace and replace each body occurrence in one pass.
- A failed lookup gives the user a warning without submitting a turn. Ordinary input and built-in dispatch still work.
- Model requests and the log contain the exact text that passed the gate. Oversized expansions use the existing preview, artifact and cut trace.
- The live and resumed transcript show a single invocation with its original expanded token count and keep the expansion out of the user block. Resume works even if the body has changed or disappeared.

## Terminal verification

- Invoke a skill and check that its invocation and token count occupy one user block before the reply. Resume the session and check that the same block appears.

## Decisions
