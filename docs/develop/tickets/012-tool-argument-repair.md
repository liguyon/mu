# Repair tool arguments and tolerate whitespace in unique edits

- Context
  - `docs/plan.md:2`
  - `docs/spec.md:102-119,159-163`
  - `docs/architecture.md:98-103,218-225`
  - `internal/core/model.go:22-35`
  - `internal/tool/tool.go:60-103,142-205` and `internal/tool/file.go:20-108,261-314`
- Scope
  - `internal/tool/repair.go` and the existing schema, path, and edit helpers under `internal/tool/`
  - Acceptance tests under `internal/tool/`

## Implementation tasks

- Implement `Runner.Repair(core.ToolCall) (core.ToolCall, []string, error)`. Use the registered schemas for allowed and required fields, expected types, and error guidance.
- Accept strict JSON first. For malformed arguments, repair trailing commas, single-quoted strings, and literal newlines inside strings, preserving decoded string contents. Validate the result as a JSON object and reject duplicate keys.
- Convert quoted integers and booleans only when the schema expects the corresponding type. Strip unknown fields and return stable notes describing syntax repairs, conversions, removed fields, and path changes.
- Normalize leading `./` and absolute in-workspace paths through the existing workspace path rules. Preserve read aliases and filesystem path semantics, including parent steps after symlinks. Keep the existing root-scoped execution checks.
- Return short errors that identify the problem and a next step. Include the registered parameter schema for irreparable calls to known tools and list the registered names for unknown tools.
- Keep exact edit matching first. When there are zero exact matches, compare whole-line spans for trailing spaces or tabs, LF versus CRLF, and a single uniform indentation shift. Use the original byte span to replace one unique match, applying the indentation shift and matched line endings to the replacement. Reuse the existing atomic write and ambiguity diagnostic.

## Acceptance tests

- `internal/tool/repair_test.go` — `TestRepairArguments` covers syntax and scalar repairs, preservation of string values, unknown fields, deterministic output and notes, and execution of the repaired call. `TestRepairPaths` covers normalization, read aliases, and symlink-sensitive parent steps. `TestRepairErrors` covers schema guidance, unsafe paths, and available tool names.
- `internal/tool/edit_whitespace_test.go` — `TestEditWhitespace` covers trailing whitespace, CRLF, uniform indentation, exact-match precedence, ambiguous matches, and rejection of internal whitespace changes, inconsistent indentation, and partial-line matches.

## Acceptance criteria

- Supported repairs produce valid arguments for the tool and preserve the call ID and name. Repeating repair on the same input produces the same call and notes. Already valid arguments require no repair notes.
- Known calls that cannot be repaired return a reason, a corrective step, and the expected schema. Unknown names return a corrective step and the names of all registered tools.
- Path normalization preserves the target of an equivalent direct call. A file named like a read alias remains a file when explicitly addressed by path. Absolute paths outside the workspace are rejected.
- A unique exact match retains existing replacement behavior. A unique whitespace-tolerant match changes only the matched span and applies the file's line endings and the matching indentation shift to the replacement. Multiple matches report their starting lines and leave the file untouched.
- Changes to internal whitespace and nonuniform indentation do not qualify for whitespace-tolerant matching. A failed edit leaves the file untouched.

## Decisions

- The current schemas expose integer and string arguments. Boolean coercion applies when a tool declares a boolean parameter.
- A read path that would turn into an alias when normalized keeps an explicit filesystem path prefix. Preserve parent traversal components where lexical cleaning could change which file is opened.
- The tolerant edit match considers whole lines and uses literal spaces and tabs for indentation. Existing exact substring matching retains priority, including its ambiguity errors.
- Item 3 wires repair into approval, execution, and tracing. This ticket exposes the repair operation and tests it through the runner.
- Repair leaves valid, unchanged argument JSON byte-for-byte intact. Integer coercion accepts base-10 strings that fit in a signed 64-bit integer and boolean coercion accepts lowercase `true` and `false`. Tool-specific value checks stay in execution.
- Repair rejects a parent step at the start of a workspace-relative path. Execution still resolves later steps and checks workspace boundaries using the root-scoped filesystem.
- Blank lines do not determine the indentation shift, and blank replacement lines retain their spaces and tabs. A replacement line with less indentation than the removed prefix loses only its matching leading bytes.
- A tolerant match consumes the final line ending only when the old text includes one. Replacement line breaks use the corresponding file line endings, with extra breaks reusing the last available ending. At an unterminated first and only file line, new breaks use LF.
