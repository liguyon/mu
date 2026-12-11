# Terminal UI architecture

`internal/ui` implements mu's terminal interface with Bubble Tea and Lip Gloss. Keep one Bubble Tea program and root model in one Go package. Keep interaction state and rendering close to the feature that owns them. Preserve the single-column screen and its keyboard workflows as the interface grows.

## Package boundary

`cmd/mu` constructs the agent, resolves startup dependencies, and starts the UI. The UI calls the public agent facade and consumes its events. It may read skill metadata and bodies for slash completion and invocation. Keep session storage, tool execution, policy, context management, and server protocol handling behind their existing package boundaries. Bubble Tea and Lip Gloss belong at the terminal edge.

Give the UI separate inputs for skill lookup and footer metadata. The footer receives information to display, such as workspace, model, and budget. Prompt handling receives the skill lookup it needs. Keep interfaces local to the consumer and small enough to describe the actual dependency.

## Ownership

| Area | Owns |
| --- | --- |
| Root model | Bubble Tea entry points, event subscription, active interaction, screen dimensions, and transitions that affect multiple features |
| Prompt, editor, and completion | Draft and cursor, paste, slash dispatch, skill lookup results, and completion selection |
| Session UI | Session list and selection, lifecycle commands, confirmation, and application of session outcomes |
| Approval | Pending tool decision, preview, denial reason, and delivery of the reply |
| Transcript | Display blocks, live and replay projection, tool call pairing, reasoning display, scrolling, and wrapped-row bookkeeping |
| Layout | Region placement, row priorities, and the conversion from component-local coordinates to terminal coordinates |
| Theme and footer | Semantic styles, terminal background adaptation, and presentation of workspace and measurements |

Components can be ordinary Go types and functions. Give a component its own model only when it needs to own state. The root handles screen-wide transitions and calls component methods for local changes.

## Interaction and effects

Represent the active interaction explicitly. An editing prompt, a running turn, a session picker, and a running operation each have a clear input owner. A tool approval belongs to a running turn. A lifecycle confirmation belongs to a running operation. Keep the draft and transcript outside the active interaction so transitions can preserve them when the workflow calls for it.

- Route keys and paste through the same interaction state. Handle global shortcuts such as paging and interrupts at the root, with behavior defined for each applicable state.
- Keep model changes in `Update` and its transition methods. Execute filesystem work, subprocesses, and slow agent requests in `tea.Cmd` functions. Commands capture the request inputs and report typed messages back to `Update`. Short, bounded facade calls such as accepting a turn or delivering a one-shot reply may happen in the transition when the facade guarantees their behavior.
- Keep one outstanding read from the agent event stream. Preserve event order across turn start, tool prompts, interruption, and completion. End the subscription when its context is canceled or the stream closes.
- Associate asynchronous results with the request that owns them. For example, a completion result may update the menu only while its lookup still applies to the current draft. Canceling a running operation keeps its interaction active until the result arrives.
- Treat prompts as one-shot requests. An answer, denial, or cancellation consumes the prompt once. Preserve the agent's reply-channel contract and clear the associated UI state on terminal outcomes.
- Use the lifecycle outcome supplied by the agent to decide whether to apply a session. An operation can commit a new session and still report a cleanup error. Apply the committed view and surface the error. A declined confirmation keeps the existing session.
- Tie the event wait and owned command contexts to the program lifetime. Shutdown cancels pending work and lets the agent release its resources.

## Layout and rendering

Compute a single layout plan from terminal dimensions, the active interaction, and component row requirements. Components measure content at the available cell width and render within the rows they receive. The plan describes geometry without styled strings. Rendering, input routing that depends on visibility, and paging use the same region sizes.

- Reserve space for the active prompt or decision controls. Give the transcript the remaining height after allocating visible controls and status. Drop decorative spacing and secondary measurements as space gets tight. Keep priorities in the layout policy so adding one panel does not require relearning the sizing rules in several renderers.
- Keep the action under approval inspectable at compact sizes. Drop optional chrome first. When space requires separate inspection and decision views, make the controls reflect the current step. Provide a clear path to inspect, deny, or cancel, and keep acceptance unavailable when the action cannot be inspected.
- Let components return cursor positions in their own coordinates. The root translates the active cursor once, using the layout plan. Keep it within the allocated input area.
- Measure with terminal cell widths and use grapheme boundaries for editor movement and deletion. Escape terminal controls in external text before measuring, wrapping, or styling it. Preserve line breaks where the component supports them.
- Keep `View` read-only. Maintain transcript wrapping and viewport bookkeeping when content or geometry changes. Select visible rows from the prepared transcript and avoid flattening all history for each frame. Keep color-dependent styling out of geometry so a palette change can repaint without rewrapping text.

## Styling

Resolve a small set of semantic styles from the terminal background and pass them to the renderers. Use roles such as input, selected, muted, and meter accent. Geometry owns padding and width. Style roles own color and emphasis. Keep selection, success, failure, and approval recognizable through text or markers in addition to styling.

## Verification

Exercise transitions through Bubble Tea messages and their command results. Include late results, cancellation, confirmation, and asynchronous ordering where they can change what the user sees. For layout, assert focused behavior such as visible actions, row bounds, cursor position, and selection across resize. Cover narrow widths, short heights, wide and combining characters, and light and dark backgrounds where they affect the feature. Keep palette-specific assertions near the theme tests.

The [UI refactor plan](ui-refac.md) describes how to move the existing code to this architecture. Follow the repository's [verification instructions](../AGENTS.md#verification) for Go changes.
