# Add the four workspace tools

- Context:
  - `docs/plan.md:58-76,196-202`
  - `docs/spec.md:81-134,227-243,334-348`
  - `docs/architecture.md:21-23,27-29,97-103,153-177,218-225`
  - `internal/core/model.go:22-35`, `internal/session/artifact.go:49-55`, and `internal/ctxmgr/ingest.go:24-42`
- Scope:
  - `internal/tool/`
  - `internal/core/tool.go`

## Implementation tasks

- Implement `tool.New(root string, resolver Resolver) *Runner` and the runner's `Schemas`, `Describe`, and `Run` methods using `core.ToolSchema`, `core.ToolCall`, and `core.ToolOutput`. Define schemas for `read(path, start_line?, end_line?)`, `edit(path, old_string, new_string)`, `write(path, content)`, and `bash(command, timeout_ms?)`.
- Normalize workspace paths and use root-scoped filesystem operations to keep reads and mutations inside the root, including symlink traversal. Resolve `@aN` for `read` with `Resolver.ArtifactPath`, passing the bare ID.
- Return numbered file lines and source metadata. Replace a single exact match in `edit` and report every starting line if there are multiple matches. Create or replace whole files in `write` and flag overwrites in the summary.
- Run Bash in the workspace with combined output and an exit status. Use its own process group and terminate the group on context cancellation or timeout.
- Produce one-line call descriptions and result summaries. Return short error results that explain what happened, why, and one next step.

## Acceptance tests

- `internal/tool/tool_test.go` — `TestRead` covers path normalization, line bounds and numbering, an empty file, internal symlinks, and artifact resolution with retrieval metadata. `TestEdit` checks inline and multiline replacement and deletion. `TestWrite` checks creation, overwrite, and truncation to an empty file.
- `internal/tool/contract_test.go` — `TestWorkspaceConfinement` covers relative and absolute escapes, an escaping symlink, an external artifact path, and preservation of outside files. `TestToolErrors` covers actionable errors and preservation of files on failure. `TestSchemas` checks tool names, argument types, required arguments, and descriptions. `TestDescribe` checks the one-line transcript descriptions.
- `internal/tool/bash_test.go` — `TestBash` checks the working directory, combined stdout and stderr, result kind, and exit status. `TestBashTimeout` checks that the tool timeout takes effect before a longer caller deadline.
- `internal/tool/process_linux_test.go` — `TestBashCancelKillsProcessGroup` verifies that the shell leads its own group and cancellation stops both the shell and a running child.

## Acceptance criteria

- File tools accept workspace-relative paths, paths with a leading `./`, and absolute paths inside the root. Paths and symlinks that escape the workspace produce an actionable error. Rejected edits and writes leave files intact.
- A read returns the requested lines with source numbering and supplies the workspace-relative retrieval path and first source line. A resolved artifact alias behaves like a file read and follows the same confinement rules.
- An edit replaces exactly one occurrence of a nonempty `old_string`. Missing or ambiguous matches preserve the file. The ambiguous-match error names all starting line numbers and asks the caller to add surrounding text.
- A write accepts empty content, creates a new file under an existing parent directory, or replaces an existing file completely. The result summary flags an overwrite.
- Bash executes with the workspace as its working directory and preserves combined output on nonzero exit. The result includes an exit code when available. Timeout and context cancellation stop the process group and return promptly with actionable errors.
- The tool catalog contains the four documented schemas. Call descriptions and result summaries each fit on one transcript line. Tool errors state what happened, why, and one next step. Unknown-tool errors list all four available tools.

## Decisions

- Use one ticket and the existing shared types in `core`. `ToolOutput` carries raw output, result kind, summary, error status, and read or command metadata. The acceptance commit contains compiling stubs and intentionally failing tests.
- Read bounds are one-based and inclusive. Omitted bounds take the start or end of the file. Clamp an end past EOF. A start past EOF is an error, with a default read of an empty file returning zero lines. Emit each line as `N: text\n`, including an unterminated final line.
- Use `ArtifactPath` as the resolver method to match the session API. A nil resolver disables alias lookup. A resolver may return a workspace-relative or in-workspace absolute path. The file result supplies a normalized workspace-relative path so clipped output can refer to the real file.
- Write requires an existing parent directory. Overwrite is indicated in `ToolOutput.Summary`, which the later agent wiring can use for display and logging.
- Bash defaults to 30 seconds. An explicit `timeout_ms` must be a positive integer. An interrupted or timed-out command has exit code `-1` when no numeric exit status is available. The process-group acceptance test uses Linux process metadata.
- File confinement applies to `read`, `edit`, and `write`. Bash starts in the workspace and follows the approval contract in spec §5.6. Approval and ingestion wiring belong to M1.5. Call repair and additional tools are covered by M2, and skill aliases are covered by M5.
- File access uses root-scoped operations, follows internal symlinks to their targets, and checks parent steps after symlink resolution. Replacements are staged in the destination directory before renaming. New files use mode `0600` and replacements carry over the existing file's permission bits. Exact matching counts overlapping occurrences.
- Line bounds and timeouts accept integer JSON literals. Extra arguments are ignored. A start-only read is displayed as `start-EOF` and an end-only read as `1-end`. Bash process groups use Unix support.
- The supplied `TestSchemas` correction tags the nested decoder field with `json:"type"` so it matches the JSON Schema key under the case-sensitive matching of `encoding/json/v2`.
- The Linux acceptance test treats `ESRCH` from reading `/proc/<pid>/stat` as an exited process, alongside `os.ErrNotExist`. This handles a child being reaped during the read.
