# Complete session storage

- Context:
  - `docs/plan.md`, item 16
  - `docs/spec.md:290–307` and `docs/architecture.md:15–16,29,39`
  - `internal/session/session.go` creates, opens, and mirrors the event log.
  - `internal/session/artifact.go` reserves IDs using files that survive reopening.
  - `internal/core/event.go:29–57` defines the events used in listings.
- Scope:
  - `internal/session/`
  - `cmd/mu/startup.go` for lock release if recording the initial event fails.

## Implementation tasks

- Acquire an exclusive `session.lock` with `O_EXCL` during both `Create` and `Open`, before initializing or recovering the log. Store the owning PID in the file. Refuse a live owner with a diagnostic identifying the session and its lock. Reclaim a lock only when its PID is known to have exited. Make concurrent stale-lock recovery safe so one contender cannot remove another contender's replacement lock.
- Implement `(*Session).Close() error` to release the writer lock. Make repeated calls safe, and reject append, artifact reservation, and artifact writes through a closed handle. Release an acquired lock if opening or initializing storage fails, including failure to record the first startup event.
- Read the log up to the last newline and replay all complete records in order. With the writer lock held, remove any unterminated suffix before appending. Report malformed complete records as errors and preserve their bytes. Keep artifact payloads and recover the highest reservation from disk as before, including empty reservations.
- Implement `List(workspace string) ([]Info, error)` using read-only log scans. Use the first session start event, the first line of the first user's recorded text, and the maximum recorded `RequestMetrics.UsedContext`. Truncate the preview to 80 Unicode code points including the ellipsis when clipped. Return absolute session directories and order by recorded start time, newest first, with a deterministic tie break.

## Acceptance tests

- `internal/session/storage_test.go`, `TestSessionWriterLock` checks the PID file, a clear refusal on contention, release and reacquisition, and writes from an old handle.
- `internal/session/storage_test.go`, `TestSessionReclaimsAbandonedLockOnce` uses a process that exits without closing a session and checks concurrent openers produce one winner.
- `internal/session/storage_test.go`, `TestSessionRecoversTornTail` checks typed replay, exact preservation of complete bytes, artifact payload and numbering, and replay after a new append.
- `internal/session/storage_test.go`, `TestSessionKeepsCorruptCompleteRecord` checks refusal, preserved bytes, and lock release on a malformed complete record.
- `internal/session/storage_test.go`, `TestSessionListing` checks a new workspace, two sessions in recorded start order, bounded Unicode preview, peak accounting, and a read-only scan of a locked session and a torn log.
- Run `go test -race ./internal/session` for the focused acceptance tests and `make check` for integration.

## Acceptance criteria

- A writer owns the session from successful creation or opening until close. Other writers receive a clear lock error. Concurrent openers can recover a lock left by an exited process, with at most one writer acquiring it. Repeated close cannot affect a successor, and closed handles cannot change the log or artifacts.
- Opening a log with a torn tail removes only unframed bytes. New appends remain separate complete records and replay in order. Existing artifact data survives, and the next reservation advances past both written and empty files. A malformed complete record causes a replay error and survives byte for byte.
- Calls to `List` can include active sessions without acquiring writer locks or changing the logs. Start time, recorded model, first user line, and peak come from complete records. Sessions without user or usage events have an empty preview and a zero peak.

## Decisions

- Newline terminates a record. A final JSON value without its newline is an uncommitted suffix. A complete line that fails to decode is corruption.
- Treat missing or invalid PID data in an existing lock as uncertain ownership. Preserve the lock and report the problem. A concurrent opener can see a lock just before its PID is written.
- An absent sessions directory lists as empty. Skip unrelated entries with no event log and session logs without a start event. Surface unreadable logs and malformed complete events with their session paths.
- Use the first logged user text for the preview. The slash command UI and shutdown behavior are covered by later plan items.
- Serialize stale-lock reclamation with an advisory lock on the lockfile inode, then recheck the path identity before removing it. Existing agent history checks use the live event mirror when the session remains active; reopening now correctly requires releasing the writer first.
