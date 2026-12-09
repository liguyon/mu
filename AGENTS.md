# mu

`mu` is a minimal coding agent-harness for small models and local deployments.

## Documentation

- Read `docs/develop/plan.md` at the start of a planning session.
- Read `docs/develop/implement.md` at the start of an implementation session.

- `docs/spec.md` specifies the project and its scope.
- `docs/architecture.md` defines the architecture of the project.
- Prefer using `mdtoc --format json [FILE]` to locate relevant sections instead of fully reading `docs/spec.md`, `docs/architecture.md`, and `docs/plan.md`.

## Verification

- Run `make fmt` and `make check` before finishing if any Go code was written.

## Stack

- go1.27.4
- Use `encoding/json/v2` instead of the older version.

## Env

- llama-server serves at `http://192.168.122.1:9931`.
