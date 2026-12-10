# Check Bash commands against the live approval policy

- Context
  - `docs/plan.md:1`, `docs/spec.md:124-133,389-417`, and `docs/architecture.md:24-25,98-107,218-225`
  - `internal/agent/calls.go:52-83` checks the repaired call before prompting or executing.
  - `internal/tool/file.go:20-65` and `internal/tool/search.go:91-117` enforce workspace bounds.
- Scope
  - `internal/policy/`, `internal/config/config.go`, and `cmd/mu/startup.go:28-79`
  - `internal/agent/agent.go:36-64` and the existing agent test fixtures if needed
  - The Bash runner and its wiring if needed to keep default-approved invocations from executing helpers
  - `go.mod` and `go.sum` for the Bash parser dependency

## Implementation tasks

- Wire the new policy through the existing `agent.Policy` interface at startup. Keep approval events in the agent and workspace bounds in the runner.
- Parse the repaired command with `mvdan.cc/sh/v3/syntax` in Bash mode. Check each segment recursively, including those in command substitutions. Apply approval to the whole call if any segment needs it. Prompt when parsing fails or the policy cannot establish the command name, option positions, or redirect target.
- Define argument rules for the twelve defaults. Handle option values, combined short options, and the end-of-options marker where the command supports them. Exclude options that execute commands or write files. Check that Git and ripgrep configuration cannot launch helpers through default-approved calls.
- Load approval settings from the user's `config.toml` and sibling `allow.toml`. Check both files before policy decisions and reload changed files, including additions, replacements, and deletions. Require approval for settings-dependent calls when their settings cannot be read or parsed. Keep the existing startup settings in effect for the running session.

## Acceptance tests

- `internal/policy/policy_test.go`, `TestDefaultBashPolicy` checks all default commands, compound commands, quoted words, nested substitutions, redirects, malformed input, and executable or mutating options.
- `cmd/mu/approval_policy_test.go`, `TestStartupReloadsApprovalPolicy` checks live settings through approval events and tool results, workspace configuration trust, and workspace bounds with the scripted startup model.
- `cmd/mu/approval_policy_test.go`, `TestStartupDefaultPolicyDoesNotRunConfiguredHelpers` checks that default-approved Git and ripgrep commands cannot invoke configured helpers.

## Acceptance criteria

- Every segment of a compound Bash command must qualify for automatic approval, including segments nested in substitutions. Quoted and escaped text is interpreted as Bash syntax. An unparseable command or an expansion that can change command or option selection prompts.
- A file redirect prompts unless its target is the literal `/dev/null`. The policy can allow descriptor duplication when no file is opened.
- The default allowlist permits read-only invocations of `ls`, `cat`, `head`, `tail`, `wc`, `pwd`, `rg`, `fd`, `git status`, `git diff`, `git log`, and `git show`. Executable or mutating options prompt under the defaults. Git and ripgrep settings that enable helper execution cannot cause an automatic invocation of those helpers.
- Within one session, user changes to `bash_allowlist` and `edit_write_approval`, and additions to or removals from `allow.toml`, apply on the next relevant call. Invalid live approval configuration prompts. Files in the workspace cannot grant approval.
- Workspace `read`, `grep`, and `glob` run without an approval event. The file and search tools enforce workspace bounds regardless of approval.

## Decisions

- Existing default names in the user allowlist select their built-in argument rules. Other entries match exact literal argument vectors after Bash quoting is parsed. The `config.toml` list replaces the defaults when set, including when empty. The `bash_allowlist` list in `allow.toml` adds exact argument vectors.
- A substitution can qualify when its commands qualify and the containing argument is confined to an operand position, such as a quoted operand after a supported `--`.
- Item 5 handles persisting allow-always entries and changing approval answers.
- Reload reads both user files on each settings-dependent call. Only approval fields are decoded live. Invalid exact entries and user approval files that resolve into the workspace require approval.
- Built-in rules recognize a finite set of options. Globs and quoted command substitutions can be operands after `--`. Assignments, process and arithmetic substitutions, here-documents, and shell constructs outside simple commands, pipelines, lists, groups, subshells, and conditionals require approval.
- Exact entries take precedence over built-in rules. A compound call that combines an exact entry with default Git or ripgrep rules requires approval because the exact command can change the environment those defaults rely on.
- Default ripgrep calls prompt when `RIPGREP_CONFIG_PATH` is set. Default Git calls preflight configuration keys and the index from the workspace. Includes, unrecognized keys, and submodules prompt. Bash children disable Git's optional index writes. The Git preflight observes configuration at approval time and does not lock it against concurrent changes.
- Shell startup overrides and workspace or relative PATH entries require approval because they can change which command Bash runs.
