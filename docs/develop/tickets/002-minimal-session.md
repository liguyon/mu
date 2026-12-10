# Persist session events and artifacts

- Context:
  - `docs/plan.md:45-49,131-146,196-202`
  - `docs/architecture.md:15-16,20,91-97`
  - `docs/spec.md:290-307`
  - `internal/core/event.go`
- Scope:
  - `internal/session/`

## Implementation tasks

- Expose `session.Create(workspace string) (*Session, error)` and `session.Open(dir string) (*Session, error)`. Create the session directory, empty log, and artifact directory on creation. Load an existing log in order on open.
- Implement `Append(core.Event) error` and `Events() []core.Event`. Use the existing core JSON event format and decoder. Write each complete record to disk before adding it to the in-memory mirror.
- Implement `ReserveArtifact() (string, error)`, `WriteArtifact(id string, data []byte) error`, and `ArtifactPath(id string) string`. Record reservations on disk so reopening preserves the sequence even when a reserved artifact has no payload yet.

## Acceptance tests

- `internal/session/session_test.go` — `TestCreateSession` checks the workspace layout, empty log and mirror, and unique directories for successive creations.
- `internal/session/session_test.go` — `TestSessionEventReplay` checks immediately readable JSONL, the in-memory mirror, typed replay, and append after reopening.
- `internal/session/session_test.go` — `TestSessionArtifacts` checks sequential IDs, exact file bytes, path resolution after reopening, and persistence of an unwritten reservation.

## Acceptance criteria

- Creation under a supplied workspace produces a unique `.mu/sessions/<timestamp>-<id>/` directory with an empty `events.jsonl`, an empty `artifacts/` directory, and an empty event mirror.
- After each successful append, the log contains one newline-terminated JSON object per event and `Events()` returns the same ordered typed values. Reopening restores those values. An append after reopening preserves the existing records.
- Reservations in a fresh session return `a1`, then `a2`. Writing a reserved artifact stores its exact bytes at the path returned by `ArtifactPath`. Reopening preserves that path and payload, and the next reservation returns `a3` even if `a2` had no payload.

## Decisions

- Use the `.mu` directory specified by M1.2. The session section of the spec uses the older `.harness` name.
- Creation starts with an empty log. The caller appends the `core.SessionStart` event.
- `ReserveArtifact` returns an error because persisting an ID can fail. The architecture sketch shows a string-only return.
- Single-owner access applies in M1.2. Locking and torn-last-line recovery belong to M4.
- The acceptance tests reference the planned public API directly. The ticket-only commit is expected to fail to compile until that API exists.
- Use a UTC timestamp and a temporary-directory suffix for session names. Resolve session paths to absolute paths when creating or opening a session.
- Reserve an ID by creating its empty artifact file exclusively. On open, find the highest ID among regular artifact files. Write payloads by replacing reserved files atomically. An empty payload and an unwritten reservation both occupy the ID. Artifact IDs use canonical positive decimal numbers prefixed with `a`. Invalid IDs resolve to an empty path, and writes require an existing reservation.
- Mirror the decoded on-disk values and return a copy of the event slice with read-only entries. Reject malformed or unterminated log records on open. If an append reports an error after writing bytes, refuse further appends on that handle.

## Verification

- `go test -race ./...` passes. `make check` stops on three lint findings in the read-only acceptance test (`shadow`, `embedlit`, and `prealloc`). Lint passes for the session implementation with `golangci-lint run --tests=false ./internal/session`.
