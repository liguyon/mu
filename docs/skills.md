# Skills

Save a repeatable workflow in `.mu/skills/<name>/SKILL.md` for one project
or `~/.mu/skills/<name>/SKILL.md` to share across projects.

Optional YAML frontmatter starts on the first line. Use a one-line
`description` of up to 100 characters to tell the model when to use the skill.
Set `index: false` to hide it from the model's skill list while keeping it
available by name.

Example: `.mu/skills/summarize-diff/SKILL.md`.

```markdown
---
description: Summarize the current Git diff for review.
index: false
---

Inspect the staged and unstaged Git diffs. Summarize the changes in three
bullets, using this optional focus: $ARGUMENTS
```

In the terminal UI, enter `/summarize-diff tests`. mu submits the Markdown
body as your prompt, replacing `$ARGUMENTS` with `tests` (or an empty string
when omitted). You can also ask the model to read `skill:summarize-diff` in
an ordinary prompt, including with `mu run`.

## Supporting files

Put supporting files beside `SKILL.md` or in a subdirectory. List each file
under `resources` in the frontmatter and put the full read alias in the
instructions so the model can copy it into a tool call.

```text
.mu/skills/issue/SKILL.md
.mu/skills/issue/ticket-template.md
```

```markdown
---
description: Draft an issue using the team template.
resources:
  - ticket-template.md
---

Before drafting the issue, call read with {"path":"skill:issue/ticket-template.md"}.
```
