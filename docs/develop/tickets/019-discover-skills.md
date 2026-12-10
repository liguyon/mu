# Discover skills and expose live bodies

- Context
  - `docs/plan.md:2`, `docs/spec.md:83–97,360–363,372–380,393–400`, and `docs/architecture.md:23,32–69`
  - `cmd/mu/startup.go` creates the session and injects its artifact resolver into the tool runner.
  - `internal/tool/file.go:18–65,219–252` resolves file reads and renders numbered lines. `internal/tool/repair.go:147–192` preserves read aliases.
  - `internal/agent/calls.go:182–215` and `internal/agent/ingest.go:31–65` fit tool results to the cap and retain artifact-backed output.
- Scope
  - `internal/skill/skill.go` for discovery, validation, index metadata, and live lookup.
  - `cmd/mu/startup.go` and `cmd/mu/main.go` for validation, collision diagnostics, and resolver composition.
  - `internal/tool/tool.go` and `internal/tool/file.go` for the injected skill lookup, read schema text, and alias handling.
  - Acceptance tests in `internal/skill/skill_test.go`, `internal/tool/skill_read_test.go`, `internal/agent/skill_read_test.go`, and `cmd/mu/startup_skills_test.go`.

## Implementation tasks

- Implement `skill.New(workspace, userSkillsDir)` and `Registry.Scan`. Scan immediate `<name>/SKILL.md` files in `.mu/skills` and the user skills directory. Validate optional frontmatter with a string `description` and boolean `index`. Include the actual file path in validation errors.
- Return index entries in name order. Resolve duplicates in favor of the project and reserve `new`, `resume`, `reload`, `stats`, and `quit` for built-ins. Produce a diagnostic for each collision identifying both contenders and which one takes precedence.
- Implement `Registry.SkillBody` for slash invocation and tool reads. Resolve the name against the current files with the same precedence. Return the skill directory and Markdown body with any frontmatter removed. Confine lookup to the configured roots and reject traversal and escaping links.
- At startup, scan before creating a session and output collisions to standard error. Combine the live skill lookup with the session's artifact resolver. Make it available to the runner through an optional `SkillBody` resolver method so existing artifact-only callers still work.
- Advertise `skill:<name>` in the `read` schema. Render the skill directory on the first result line, followed by numbered body lines and a one-line body count summary. Apply the existing inclusive read bounds to the body. Return actionable errors for failed lookup and reserved alias mutations. Use artifact-backed tool result ingestion so a clipped result has a usable retrieval reference.

## Acceptance tests

- `internal/skill/skill_test.go` covers discovery in both roots, project and built-in precedence, collision diagnostics, optional frontmatter, `index: false`, malformed metadata, and the 100- and 101-character Unicode boundaries. It verifies live edits, new skills, a newly shadowed skill, snapshot stability, and confinement.
- `internal/tool/skill_read_test.go` exercises the runner against an injected resolver. It checks the directory header, line bounds, missing or malformed aliases, and rejection of alias mutations even when an ordinary file has the same spelling.
- `internal/agent/skill_read_test.go` drives a clipped skill read through the real runner and the agent. It checks the result cap and that the artifact alias retrieves stored body text.
- `cmd/mu/startup_skills_test.go` uses a fake llama-server to verify startup collision diagnostics and a live user skill read. It checks that invalid metadata reports the filename and stops before creating a session.

## Acceptance criteria

- Startup discovers workspace and user skills. Missing roots and absent frontmatter are valid. Invalid frontmatter or a description longer than 100 Unicode characters produces an error naming the offending file.
- Each collision identifies the competing sources and the winner. Built-ins take precedence over project skills, which take precedence over user skills. The returned index omits reserved names and skills with `index: false`. An unindexed skill still resolves by name.
- Index metadata reflects the scan that produced it. A new or edited skill is available through live lookup immediately, with current precedence. A lookup can only load a skill inside its configured root.
- `read skill:<name>` returns a directory header followed by the requested numbered body lines. Missing names and invalid aliases yield tool errors. `edit` and `write` reject skill aliases. Workspace and artifact reads retain their existing behavior.
- Clipped skill reads respect the existing result cap and refer to an artifact that recovers the omitted result.

## Decisions

- Use `~/.config/harness/skills` for user skills, as specified in §10.1. The settings file keeps its existing path under `~/.config/mu`.
- Use YAML frontmatter between leading `---` delimiters. The description defaults to an empty string and indexing defaults to enabled. Count Unicode code points in the decoded description and require a single line.
- Body numbering starts after frontmatter. The directory header sits outside the requested line range. Artifact retrieval refers to numbered lines of the stored result, including its header.
- Item 10 consumes the scanned metadata in head assembly. Item 19 consumes live lookup for slash invocation, including `$ARGUMENTS` substitution and ingestion.
- Validate metadata in shadowed skills as well. A project skill with `index: false` still takes precedence over a user skill with the same name.
- Treat the opened skills directory as the filesystem boundary. Allow relative symlinks within that root and report an error for links that escape it. An empty user skills directory argument disables user discovery.
- Accept empty YAML frontmatter and ignore fields other than `description` and `index`. Require unique string keys in a single mapping when metadata is present.
- Reserve the bare `skill:` prefix. A workspace file with that prefix remains addressable by an explicit path such as `./skill:guide`.
