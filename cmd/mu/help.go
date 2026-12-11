package main

const rootHelp = `mu - local coding agent

Usage
  mu                                Open the interactive terminal UI
  mu run [--resume ID] [--] [TASK]  Delegate one task and exit
  mu help [run]                     Show help
  mu --help, mu -h                  Show this help

Launch mu from the intended workspace directory. Mu uses that directory
for files, instructions, and sessions. In the terminal UI, /resume opens
the session picker and /quit exits.

For automation, use mu run. See mu run --help for task input, the JSON
result format, session storage, and approval stops.

Configuration
  ~/.config/mu/config.toml is optional. Missing keys retain defaults.

  Key                  Default                 Description
  server_url           http://127.0.0.1:9931   llama-server address.
  ceiling              32768                   Context limit in tokens.
  temperature          server default          Sampling temperature, 0 for greedy.
  top_p                server default          Nucleus threshold from 0 to 1.
  top_k                server default          Candidate limit, 0 disables it.
  min_p                server default          Relative threshold from 0 to 1.
  seed                 server default          Unsigned 32-bit seed, -1 or
                                               4294967295 for a random seed.
  reasoning            off                     Off or budget reasoning tokens.
  reasoning_effort     unset                   Template effort in budget mode.
  reasoning_cap        unset                   Uses the computed budget when
                                               unset. Set to cap it in tokens.
                                               Unset uses the template default.
  iteration_cap        50                      Max model iterations per turn.
  tool_call_cap        4                       Max tool calls per model reply.
  edit_write_approval  prompt                  Prompt or auto-approve edits
                                               and writes.
  bash_allowlist       Built-in rules          Bash commands eligible to run
                                               without prompting.

  Built-in Bash rules cover ls, cat, head, tail, wc, pwd, rg, fd,
  git status, git diff, git log, and git show, with argument restrictions.
  ~/.config/mu/allow.toml holds additional Bash rules and saved exact
  approvals. Approval settings are checked at tool-call time.

  Generation settings are recorded when a session starts and reused on
  resume and /reload. Omitted sampling keys use the server's current
  defaults. Explicit zeros are sent to the server.

  Use llama-server --reasoning auto when serving sessions in both modes.
  Explicit reasoning effort requires support from the server template.
  The reasoning cap controls the token reservation and stream meter.

  A fresh session requires at least 16384 tokens per server slot,
  with additional room when reserving reasoning tokens.

  A fresh session reads AGENTS.md from ~/.config/mu/ and the workspace
  root when present. Skills are discovered under .mu/skills/ in the
  workspace and ~/.config/mu/skills/. Mention a skill by name in your
  task so the delegated agent can read it.
`

const runHelp = `mu run - delegate one turn to the local coding agent

Usage
  mu run [--resume ID] [--] [TASK]
  mu run --help
  mu run -h
  mu help run

Launch from the intended workspace directory. Pass TASK as one argument,
or omit it to read the entire task from stdin through EOF. The task must
contain non-whitespace text. Input is passed through verbatim, including
leading slashes and trailing newlines. Use -- before a task that starts
with a hyphen. Slash commands belong to the interactive UI.

Give the delegated agent a concrete goal, the relevant paths or symptoms,
any limits on changes, and what you want back. See mu --help for server
setup, configuration, and skill discovery.

Examples
  mu run 'Find the cause of the failing parser test and report file paths.'
  mu run < task.txt
  mu run --resume "$session_id" 'Check whether the same bug affects stdin.'

Results
  A task invocation writes one newline-terminated JSON object to stdout.
  Capture stderr separately for diagnostics. Parse stdout even on exit 1.
  Every result has an outcome and includes session_id once a session is active.

  finished           Exit 0. answer is the final model response.
                     truncated is a boolean and is always present.
  approval_required  Exit 1. action has string fields id, name, and
                     arguments. arguments contains the prepared tool
                     arguments as JSON text. explanation describes the stop.
  failed             Exit 1. reason is a machine-readable string.

  CLI and session reasons include invalid_input, stdin_error,
  workspace_error, startup_error, session_not_found, session_busy,
  submit_error, shutdown_error, and internal_error.
  Turn reasons include cancelled, iteration_cap, context_full,
  server_error, token_count_error, persistence_error, tool_loop,
  empty_response, repeated_truncation, and reasoning_overrun.

  SIGINT and SIGTERM request cancellation. Mu finalizes pending turn
  records and closes the session before publishing the result. If stdout
  cannot be written, mu reports the write error on stderr and exits 1.

Sessions
  A fresh run creates a session. Save its opaque session_id and pass it
  with --resume from the same workspace to send one new message. Passing
  the ID authorizes activation and any prefill. Resume replays history
  with recorded request settings and uses the current approval policy.

  The event log is .mu/sessions/<id>/events.jsonl. Saved tool output
  artifacts live in .mu/sessions/<id>/artifacts/ and have names like a1.
  An artifact reference such as @a1 refers to that file in the session.

  One process can own a session at a time. session_busy means a writer
  still holds it, which can include an idle TUI. session_not_found means
  the requested session is absent from the current workspace.
  The interactive /resume picker can open delegated sessions.

Approvals
  Read, grep, and glob are allowed by policy. Edit and write require
  approval by default. Bash calls are checked against the allowlist,
  saved exact approvals, and shell safety checks. The default allowlist
  covers common inspection commands such as rg and git diff, with
  restrictions on arguments and shell syntax.

  A delegated turn stops when a call requires approval. The blocked
  call and later calls in its batch remain unexecuted. Earlier allowed
  calls may already have changed files. Inspect the result and workspace
  before retrying. Resume can ask for a different approach. A blocked
  call never runs automatically on resume. Permission to launch mu
  grants process launch only. Interactive tool approvals are available
  in the TUI.
`

func commandHelp(args []string) string {
	switch len(args) {
	case 1:
		switch args[0] {
		case "help", "--help", "-h":
			return rootHelp
		}
	case 2:
		switch args[0] {
		case "help":
			if args[1] == "run" {
				return runHelp
			}
		case "run":
			if args[1] == "--help" || args[1] == "-h" {
				return runHelp
			}
		}
	}
	return ""
}
