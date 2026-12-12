# Skills

Save a repeatable workflow in `.mu/skills/<name>/SKILL.md` for one project or
`~/.config/mu/skills/<name>/SKILL.md` to share across projects. The directory
names the skill. Use a short name like `summarize-diff`. Project skills take
precedence over user skills with the same name.

Write the steps and expected output in Markdown. Optional YAML frontmatter
starts on the first line and is enclosed by `---` lines. Use a one-line
`description` of up to 100 characters to tell the model when to use the skill.
Set `index: false` to hide it from the model's skill list while keeping it
available by name.

Save this as `.mu/skills/summarize-diff/SKILL.md`.

```markdown
---
description: Summarize the current Git diff for review.
---

Inspect the staged and unstaged Git diffs. Summarize the changes in three
bullets, using this optional focus: $ARGUMENTS
```

In the terminal UI, enter `/summarize-diff tests`. mu submits the Markdown
body as your prompt, replacing `$ARGUMENTS` with `tests` (or an empty string
when omitted). You can also ask the model to read `skill:summarize-diff` in
an ordinary prompt, including with `mu run`.
