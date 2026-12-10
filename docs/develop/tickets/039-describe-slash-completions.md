# Show descriptions in slash completions

- Context
  - `internal/ui/completion.go:18` builds and filters the slash menu snapshot.
  - `internal/ui/layout.go:65` renders the shared command and skill rows.
  - `internal/skill/skill.go:90` lists winning skills and `internal/skill/skill.go:193` defines reserved command names.
- Scope
  - `internal/skill/skill.go`, `cmd/mu/startup.go`, `internal/ui/ui.go`, `internal/ui/completion.go`, and `internal/ui/layout.go`

## Implementation tasks

- Share the winning-skill lookup between the existing body listing and a metadata listing that includes unindexed skills. Read descriptions from the parsed skill frontmatter. Define short built-in descriptions alongside the reserved command names, such as “Start a new session” for `/new`.
- Wire the metadata listing through the startup resolver and `ui.FooterInfo`. Move the completion snapshot and matches to name/description entries. Keep sorting, prefix filtering, and insertion keyed on the name. Preserve built-in precedence and built-in availability after a skill discovery error.
- Compute the description column from the widest rendered slash label in all current matches using `ansi.StringWidth`. Include the leading slash and measure after escaping terminal controls. Pad described rows to that width plus three cells. Truncate each description to its remaining width on a single line and keep the existing selection styling.

## Acceptance tests

- `internal/ui/completion_test.go`, `TestCompletionDescriptionsAlign` checks the combined built-in and skill menu through the public UI, including a wide-character skill name, an off-screen widest match, filtering, and a narrow viewport.
- Manually open `/` with a described skill, an unindexed described skill, and a skill without a description. Scroll through the menu, filter to a shorter prefix match, resize, and accept a row with Tab. Verify that only the slash name and a trailing space enter the prompt.

## Acceptance criteria

- Built-in commands and skills with descriptions show them in one shared column. It begins three terminal cells after the widest label in the filtered set and stays fixed while scrolling.
- Skills with no description show only their label. Narrow terminals show as much of the name as fits and omit the description when its column falls outside the available width.
- Unindexed skills remain eligible and skill collisions resolve with the same precedence as dispatch.

## Decisions

- Use the full filtered set as the alignment reference so the column stays fixed when scrolling. Recompute it when filtering changes the set.
- Prefer the metadata provider when configured. Retain the names-only footer callback as a fallback for existing callers.
