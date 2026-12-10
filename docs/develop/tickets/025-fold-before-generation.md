# Fold context before generation

- Context
  - `docs/plan.md:8`, `docs/spec.md:177–226,244–271,290–309,333–336`, and `docs/architecture.md:17–19,149–185,218–225`
  - `internal/ctxmgr/compile.go:12–51,91–151` derives budgets and projects recorded fold substitutions.
  - `internal/config/budget.go` defines the trigger, target, tail, and prompt ceiling for the frozen working window.
  - `internal/agent/turn.go:79–125,260–278` measures the effective request before streaming and records traces. `internal/agent/prefill.go:51–68` provides request token pieces and the token-prefix comparison.
  - `internal/agent/calls.go:185–239` records the model-visible result and its outcome, size and retrieval information. `internal/tool/file.go:276–310` emits source-numbered file lines. `internal/core/event.go:65–93` defines the persisted results and mask references.
- Scope
  - `internal/ctxmgr/fold.go` and the Agent preflight in `internal/agent/turn.go`, with Agent state in `internal/agent/agent.go`. Use the existing compiler, model client, artifact resolver, and trace path.
  - Public fold-planner and Agent acceptance tests. Update the architecture’s runtime pseudocode if needed to reflect which component counts the rendered request.

## Implementation tasks

- Implement `ctxmgr.PlanFold` as a read-only planner over an ordered event slice and a measured prompt size. Return an empty fold at or below target. Reuse `FoldMeter.Counts` for repeated fragment texts and tokenize unseen fragments with `FoldMeter.Pieces`. Keep the cache in memory with the Agent's session. Consider the effective contents of prior masks when sizing the tail. Carry counting errors back to the caller.
- Identify each group by its assistant event and matching tool-result events. Resolve call IDs within their own groups. Protect the latest group unconditionally, then walk recent complete groups backward until the tail budget would be exceeded. Preserve user messages and assistant prose throughout. Use event indexes for substitutions, preserving the original order of events and of sibling calls.
- Choose useful masks oldest first. Mask results and the arguments of repaired `write` and `edit` calls. Keep the tool, short arguments, outcome and original size in result masks. Keep the tool, path and paired outcome in the write or edit call mask. Include the first error line up to 120 characters. Preserve artifact aliases and storage paths when available, and live file read paths and source ranges. Use existing summaries, truncation markers, repaired arguments, and line-numbered output for legacy records. If a necessary detail is absent in an older record, use the available evidence.
- Preflight every live iteration using the existing request render and tokenizer. Start folding only when the exact count exceeds the trigger. Estimate enough savings to reach the target, compile the candidate with the same request defaults, then render and tokenize it for confirmation. Continue from the candidate when the exact count remains over target and further useful masks are available. Finish successful counting before committing masks. Apply the prompt ceiling to the final count and use that count and request for generation and accounting.
- Append the fold and emit a logged `fold` trace before generation. Report prompt sizes before and after the fold and estimate re-prefill from the first differing token ID, using the existing rate when available. Use the existing cancellation, counting and persistence stop paths when folding fails. When useful masks are exhausted above target at or below the ceiling, log and emit one warning per session with the remaining prompt room. If the final count exceeds the ceiling, emit the context-full stop with that count and the ceiling.

## Acceptance tests

- `internal/ctxmgr/fold_test.go`, `TestPlanFoldMasksOldestEligibleFragments` checks the target boundary, oldest useful results and edit or write arguments, stable planning, intact history, the protected tail and latest group, exclusion of previously masked targets, fragment count reuse, and outcome, file and artifact retrieval details.
- `internal/ctxmgr/fold_test.go`, `TestPlanFoldProtectsLatestGroupBeyondTail` checks the latest group is protected even when it exceeds the whole tail budget. `TestPlanFoldReturnsFragmentCountingError` checks the original metering failure is returned without masks.
- `internal/agent/fold_test.go`, `TestAgentFoldsInPreflight` uses Agent submission and the real HTTP client against a scripted llama-server API. It checks the exact trigger boundary, verifies the final render and request tokenization precede generation, corrects an above-target recount, persists replayable masks and a live cost trace, continues with a best-effort 16k fold and one warning across two turns, and stops without generation when the final folded count exceeds the ceiling.

## Acceptance criteria

- Requests at or below the trigger take the existing preflight path. Above the trigger, useful masks outside the protected set are selected in log order until the exact count reaches the target or eligibility is exhausted. Repeated planning can reuse fragment counts from the same running session.
- The current request, every user message, assistant prose, the latest group, and the budgeted tail remain intact. Historical masks preserve call IDs, pairing, outcomes and available retrieval details. Previously masked fragments stay masked during subsequent folds. Original events and artifacts remain readable.
- The last rendered and tokenized effective request is the request sent to generation. No generation follows a failure to count or commit the preflight. Usage accounting uses the final counted size.
- Reopened logs reproduce committed masks and fold traces. The trace announces the exact before and after measurements, formatted for display, and the token suffix to prefill with a duration when the harness has a valid rate.
- At a 16,384-token working window, an exhausted fold may continue above the target through the 14,336-token prompt ceiling, with a single remaining-room warning. Above the ceiling, the Agent reports the final count and stops before generation.

## Decisions

- A group has one assistant message and its results, including the case of assistant prose with no tools. The protected tail covers whole groups and charges the latest group's size toward the tail. If that group alone exceeds the tail, it stays protected. Pairing is bounded by the assistant group even when IDs recur elsewhere in the log.
- The Agent owns the trigger and the exact rendered request measurements. The planner uses the target and fragment estimates, so a retry can keep folding between the trigger and target without rendering every possible mask individually.
- Skip substitutions with no estimated savings. A clipped result mask uses the stored original size when present and retains the available retrieval reference. A successful live file read remains retrievable by its numbered lines. Cost seconds can be omitted if the rate is unknown.
- The exhaustion warning is scoped to the session. A previously recorded exhaustion warning can suppress repeats on replay. The existing `fold` and `trace` records are sufficient for replay.
