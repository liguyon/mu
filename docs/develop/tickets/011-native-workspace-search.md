# Add native workspace grep and glob

- Context
  - `docs/plan.md:1`
  - `docs/spec.md:83-97,114-119,124-134,227-243,337-351`
  - `docs/architecture.md:28-29,99-104,218-225`
  - `internal/tool/tool.go:57-149`, `internal/tool/file.go:72-156`
  - `internal/agent/agent.go:52-60`, `internal/agent/calls.go:67-85`
- Scope
  - `internal/tool/tool.go` and a shared file enumerator and search implementation under `internal/tool/`
  - `internal/agent/agent.go` for the current approval rule
  - Acceptance tests under `internal/tool/`, `internal/agent/`, and `cmd/mu/`

## Implementation tasks

- Register `grep(pattern, path?)` and `glob(pattern?, path?)` in the runner. Describe both tools and include them in the existing unknown-tool result.
- Share file enumeration between grep and glob. In a repository, use context-aware `git ls-files -z -co --exclude-standard` scoped to the validated directory, deduplicate results, and check that each candidate still exists as a regular file. Outside a repository, walk a root-scoped filesystem and skip `.git` entries. Emit paths in lexical order relative to the workspace root.
- Match grep's regular expression against individual lines in Go. Emit one result per matching line, with its path and one-based source line number. Detect when there is a match beyond the 100 returned lines and add a marker asking the caller to narrow the pattern or directory.
- List files recursively for glob. When a pattern is present, apply `filepath.Match` to paths relative to the selected directory.
- Use the existing result ingestion path and return one-line result summaries with counts. Allow both tools without prompting under the current policy.

## Acceptance tests

- `internal/tool/search_test.go` — `TestGlob` covers default and scoped listing, lexical order, pattern filtering, and skipping `.git`. `TestGrep` covers regex matching and source line numbers. `TestGrepCap` checks at-cap and over-cap results. `TestSearchGitFiles` checks that both tools share Git enumeration from a subdirectory workspace. `TestSearchErrors` and `TestSearchCancellation` cover actionable errors, confinement, and canceled calls.
- `internal/tool/contract_test.go` — `TestSchemas`, `TestDescribe`, and `TestToolErrors` cover registration, call summaries, and the available names on an unknown-tool result.
- `internal/agent/approval_ingest_test.go` — `TestPromptPolicy` checks that grep and glob are allowed.
- `cmd/mu/startup_test.go` — `TestStartupWiresWorkspaceTurn` checks that the tools appear in model requests.

## Acceptance criteria

- Both tools accept an optional workspace directory and default to the workspace root. Results use workspace-relative paths in lexical order, with grep results in source order within each file.
- Git enumeration lists tracked and non-ignored untracked regular files even when the workspace starts below the repository root. Files outside the workspace never appear. The non-Git walk skips `.git`.
- Glob lists all eligible files recursively when the pattern is omitted and filters them using the supplied pattern when present.
- Grep returns lines as `path:line:text`. A line with multiple matches is returned once. It returns up to 100 lines and reports when more exist. No matches is a successful result.
- Both tools skip symlink entries and reject a directory that escapes the workspace. Invalid patterns, bad directories, and cancellation return short, actionable errors.
- Both tools are advertised to the model and run without approval. Their results use the existing artifact and preview handling, and their call descriptions and result summaries each fit on one transcript line.

## Decisions

- `path` selects a directory and accepts workspace-relative paths and absolute paths inside the workspace. A supplied pattern must be nonempty. Use Go regular-expression syntax for grep and Go `filepath.Match` syntax for glob.
- Call descriptions show the tool name, pattern when supplied, and normalized directory when supplied. Separate result records with newlines and return empty raw output for zero results. Include the number of files or matches in the result summary.
- The grep cap is fixed at 100 matching lines. When additional matches exist, advise narrowing the pattern or path. The ingestion gate handles any additional preview clipping.
- Use `ToolOutputOther` for both tools. The acceptance commit contains runner stubs and intentionally failing tests.
- Reject explicit search directories that pass through symlinks, including links to directories inside the workspace. Skip Git entries whose files are missing or whose parent directories were replaced by symlinks.
- Grep treats LF and CRLF as line endings and searches the final line even when it has no terminator. It has no fixed per-line length limit.
- Use Git's worktree detection before enumeration. If Git is unavailable, use the filesystem walk unless an ancestor has a Git worktree marker.
