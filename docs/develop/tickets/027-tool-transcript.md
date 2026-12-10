# Render tool calls as status entries in the transcript

- Context:
  - `internal/ui/transcript.go`, `internal/ui/layout.go`, `internal/ui/approval.go`, `internal/ui/ui.go`
  - `internal/agent/event.go`, `internal/agent/calls.go`, `internal/tool/tool.go`
- Scope:
  - Transient tool events and terminal transcript rendering for every tool.

## Implementation tasks

- Use the tool call ID to update a single transcript entry through approval and completion. Move the full approval preview into that entry and anchor the viewport to its header while it fits. Preserve scrolling so all argument lines remain reachable in shorter terminals.
- Reuse the Bash command and edit/write preview formatting. Render decoded arguments in full, including multiline command text, both sides of edits, write content, and any additional arguments. Use the existing compact call descriptions in collapsed entries.
- Carry explicit denial information, original token count, and artifact ID through transient agent events. Format these fields in the UI and preserve existing session records and model-facing results.
- Replace the pending approval header as soon as the answer is submitted. Show an ellipsis while a result is pending. Keep controls and denial reason entry available while approval is pending.

## Acceptance tests

- `internal/ui/tool_transcript_test.go` checks expansion, collapse after approval, and success and error layout for a non-Bash tool through the public UI model.
- Extend the existing agent approval and result tests during implementation to verify that emitted events carry the denial reason and available output metadata.

### Terminal verification checklist

- [ ] Request approval for a long multiline command, an edit, and a write. Verify that the complete arguments appear beneath each header and can be scrolled in a short terminal. Check allow once, allow always when available, and denial with and without a reason.
- [ ] Check a Bash result with a nonzero exit code and a successful result with an artifact and a token count in the thousands.
- [ ] Resize a terminal with both expanded and collapsed entries. Check that long collapsed rows end in an ellipsis, pending arguments wrap, and the footer stays pinned.

## Acceptance criteria

- The awaiting-approval header is `? <tool> · needs approval`. Full arguments start on the next row with `  └ `. Continuation rows indent to the argument text where width permits. The transcript contains one copy of the arguments while approval is pending.
- After approval or denial is submitted, the first row returns to the compact form with the tool name and argument preview. Successful entries start with `✓`. Denied and failed entries start with `✗`. Use two spaces between the tool name and argument preview.
- A completed entry has a second row starting with `  └ `. Bash shows its exit status when known. Other tools show their outcome summary. Append available output size with ` · ` and an artifact reference in the form ` → @a4`. For example, `exit 0 · 1.7k tok → @a4`.
- A denied entry shows `denied by you`, followed by the quoted reason if supplied. For example, `denied by you: "stop here and wait for further instructions"`.
- Collapsed entries fit in two terminal rows. Expanded argument rows wrap. Terminal controls in arguments and results are rendered inert.

## Decisions

- Apply the same status layout to every tool. While approval is pending, the transcript entry itself hosts the full preview.
- Keep the entry expanded while the user is typing a denial reason. Collapse it when the reason is submitted.
- Use the tool name alone while a result is pending if the UI received an approval request without a call description. For a normal call, show the existing description with two spaces before the argument preview and an ellipsis on the result row.
- Show additional arguments after the tool-specific preview in alphabetical order with their field names. Decode string values and display other values as JSON.
- Round token counts of 1,000 or more to one decimal place in thousands. Omit the token size on denial rows because it measures the model-facing denial message. At widths below six columns, use all available columns for the expanded arguments.
- Keep preceding transcript rows visible whenever the expanded approval fits. Start at the approval header when the preview exceeds the available transcript height.
