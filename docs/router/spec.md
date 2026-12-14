# Router mode and model lifecycle

mu requires llama-server in router mode. Each session is tied to one canonical model ID. Interactive startup shows the terminal UI after router discovery and prepares the selected model in the background. Switching models starts a fresh session.

See the [router API reference](llama-server-README.md), [deployment cheatsheet](cheatsheet.md), and [UI contract](../ui.md).

Keep mu out of normal use until all four router stages are complete.

## Discovery and selection

Validate CLI arguments, tool selection, workspace, and local configuration. Use bounded, model-independent requests to verify `role: "router"` in the unqualified `GET /props` response and fetch the catalog from `GET /models`. Use the ordinary catalog request, without forcing a server-side refresh. Report a direct error for single-model deployments, an unreachable router, or an empty catalog.

For a new session, select the model in this order.

1. Use the optional configured model ID (`model` in the TOML configuration). Match it exactly against the catalog and report an invalid setting if it is absent. A configured model may be unloaded.
2. With no configured model, select the sole catalog entry whose status is loaded.
3. With zero or multiple loaded entries, report that an explicit model ID must be configured. Starting in Stage 3, open the model picker for interactive startup in this case.

A catalog entry named `default` follows the same rules as every other entry. Model load state can change between launches. A resume operation selects the recorded model independently of the default selection rules.

## Request routing and model preparation

Bind each model client to a canonical ID from `GET /models`. The unqualified router probe is separate from the model client's properties request. URL-encode the ID in the `model` query parameter for model-specific `GET /props`. Put the ID in the JSON `model` field for `POST /apply-template`, `POST /tokenize`, and `POST /v1/chat/completions`. This includes reasoning tokenization, the generation probe, context counting, and prefill estimates. Keep the display alias and quantization separate from the routing ID.

Use the same readiness path for interactive startup, switching, resume, and reloading an evicted model before a turn. Consult the current catalog. Proceed if the model is loaded, wait if it is already loading, and explicitly call `POST /models/load` with its ID if it is unloaded. Wait for loaded status with cancellable, bounded catalog polling. Treat a concurrent load by another client as a reason to recheck status. An accepted load request alone does not establish readiness. This path also works with `--no-models-autoload`.

Stage 2 gives readiness five minutes overall, limits each router request to five seconds, and waits 250 ms between polls. Properties have a five-second limit. Head checks, the generation probe, and the resume prefill estimate each have a separate 30-second limit. Report the model and failed phase when a load or check fails. llama-server manages eviction under `--models-max`. mu does not issue unload requests. Cancellation stops mu's wait and prevents a canceled candidate from activating. A server-side load that was already accepted can still finish.

For a fresh runtime, read the selected model's properties and validate its per-slot context window. Derive generation settings, reasoning support, working window, and context limits. Render and count the session head with the selected model and the requested tool schemas. Enforce the head cap and run the existing generation probe, including reasoning validation when enabled. Use its prefill measurement to initialize the candidate's metrics. Create and activate the session only after preparation succeeds.

## Interactive startup

Start Bubble Tea after local validation and router discovery. The first draw shows the selected canonical ID and **Loading model**. First draw means submission of the initial view to Bubble Tea's renderer, which flushes asynchronously. Dispatch readiness after that submission and show **Checking model** during model-specific preparation. Stage 3 adds the inline picker.

Keep the composer editable during preparation. Enter preserves the draft and reports that the model is still preparing. The user must press Enter again once ready. On failure, keep the UI open, show the error, and offer `Ctrl+R` to retry the same ID. `Ctrl+C` cancels preparation. Quitting cancels pending work and releases any session resources. Late results belong to their original operation and cannot activate a session after cancellation or replacement.

Delegated execution uses the same router validation, selection, and model preparation synchronously. Preserve its structured error reporting and existing task and tool selection behavior.

## Inline model picker and switching

Use the same picker for startup selection and the built-in `/model` command. Opening `/model` fetches the current catalog. `/model <id>` selects an exact catalog ID directly. Selecting the active model returns to the composer without creating a session. A missing ID produces an error in the interaction area.

The picker occupies the existing single-column interaction area. It takes the composer's place while open and expands into rows otherwise available to the transcript. Measure it with the shared layout plan. Scroll the visible entries as needed to keep the selection in view on small terminals. Follow the slash picker for compact rows, selection marker, highlight, and spacing. Show canonical IDs, router status, and a marker for the active model. Sanitize model IDs before rendering and measure them in terminal cells.

Up and Down move the selection, Enter chooses it, and Esc closes the picker and restores the draft. If startup still needs a selection, closing the picker returns to an unready composer where `/model` can reopen it. The picker owns its keys while open, and the draft and transcript survive the interaction.

A switch is a lifecycle operation available between turns. Keep the current transcript and footer model visible while preparing the target. During preparation, the composer can accept edits and Enter preserves the draft. Use the current tool selection for the fresh session. On success, activate the new session, show its transcript, refresh the footer and context metrics, and carry the draft forward. The previous session remains available through `/resume`. On failure or cancellation, keep it selected. The router may already have evicted its model. Apply any committed lifecycle outcome even if closing the previous session reports a cleanup error.

## Session operations and eviction

Record the canonical ID in new session start records. `/new` and `/reload` use the active model. Reload keeps the current session and its existing head-change confirmation. Both interactive and delegated resume require the saved model ID to match a catalog entry exactly. Report a specific error when it is missing. Legacy logs and alias migration are outside scope.

On resume, resolve and prepare the recorded model before rendering or estimating prefill. Validate the recorded settings and working window against the current instance, including its reasoning reservation. Use the recorded head, tool schemas, settings, and conversation for compilation. Preserve interactive resume's confirmation and delegated resume's synchronous activation behavior. Model load or reload does not imply that the router retained the previous KV cache.

Before accepting a turn, check whether the selected model needs to load again. Run readiness and revalidate the session's window against the model instance if it has reloaded. If this fails, surface the error, retain the draft, and leave the session log untouched. During this check, keep the submission tied to the draft the user authorized. If the draft changes, require a fresh Enter before sending the revised text. Once a turn has started, use the existing failure handling. Automatic turn replay could repeat tool calls.

Keep the router wire protocol in `internal/server`. The composition root supplies startup dependencies. The agent facade owns model and session lifecycle operations and serializes them with turns. The UI owns input routing, operation progress, and rendering. Treat cached template, token, budget, and prefill state as model-specific. Revalidate instance-dependent limits after reload and avoid carrying cache-hit assumptions across model changes or eviction.

## Implementation order

1. **Router client and model identity.** Require router mode, discover the catalog, implement selection, and route all model-specific requests by canonical ID. Persist the ID and require an exact catalog match on resume.
2. **Model readiness and responsive startup.** Add explicit loading, bounded polling, and readiness checks for startup and resume. Draw the UI after cheap discovery, then prepare the model asynchronously. Preserve drafts and require a fresh Enter when ready. Keep delegated execution synchronous.
3. **Inline picker and session switch.** Share the expandable picker between startup and `/model`. Allow selection of another model after preparation fails. Use the existing slash picker styling and activate a fresh session only after the candidate is ready.
4. **Eviction recovery.** Reload the selected model before accepting a turn when needed. Preserve the draft on failure and use existing handling once a turn has started.

## Verification

- Verify request routing for properties, rendering, ordinary and reasoning tokenization, probes, and generation. Include a canonical ID with characters that require URL encoding.
- Exercise configured and sole-loaded selection, zero and multiple loaded entries, unknown model IDs, an empty catalog, and single-model rejection. Check delegated errors when selection or preparation fails.
- Measure time from launch to first draw separately from time to readiness for a loaded model and for a cold model. Confirm that the first draw precedes model-specific checks and the generation probe.
- Verify that early Enter keeps the draft, failed preparation allows recovery, and quitting or canceling prevents late activation. Exercise picker scrolling and draft restoration at compact terminal sizes.
- Exercise switching successfully, selecting the active model, and failing or canceling a switch. Check `/new`, `/reload`, and both resume paths, including a missing recorded model and an incompatible context window.
- Exercise cold loading with autoload disabled, router eviction under `--models-max`, and the first turn after eviction. Verify that a failed readiness check records no user turn and that a started turn is never automatically replayed.
