# mu

WIP

## Configuration


| Purpose | User level | Project level |
| --- | --- | --- |
| Server, model request, and approval settings | `~/.mu/config.toml` | — |
| Additional Bash rules and saved approvals | `~/.mu/allow.toml` | — |
| Agent instructions | `~/.mu/AGENTS.md` | `AGENTS.md` |
| Skills | `~/.mu/skills/<name>/SKILL.md` | `.mu/skills/<name>/SKILL.md` |


mu includes both `AGENTS.md` files when present, with user instructions
first. A project skill takes precedence over a user skill with the same
name. Invoke skills in the terminal UI with `/<name>`.
See the [skill authoring guide](docs/skills.md).

Run `bin/mu generate-config` to write `config.example.toml` and
`allow.example.toml` to the current directory.
