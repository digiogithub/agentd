# In-place daemon upgrade keeping sessions

Date: 2026-11-29. Plan: [[plans/agentd/daemon-upgrade_plan]] (docs/plans/agentd/daemon-upgrade_plan.md).

## What changed

`agentd daemon upgrade` (op `upgrade`, systemd `ExecReload`) makes the running daemon exec a new binary in the
same process and hand it every session: PTY masters, the listening socket and the daemon lock pass across
exec(2) by descriptor, the rest of the state in an unlinked 0600 handoff file (`AGENTD_HANDOFF_FD`). Agents keep
running (same pid, still children of the daemon), keep their screen, tasks, labels, turns, attention and
`AGENTD_TOKEN`; config.toml and aliases are reloaded. Clients are disconnected and see a new epoch.

## Files and symbols

- `internal/session/handoff.go` (new): `State`, `Session.Detach`, `Adopt`, `dupNoCloexec`.
- `internal/session/session.go`: `exec.Cmd` replaced by `*os.Process` (`proc`), `startLoops`, `detaching` flag
  (reader stops at its read deadline, waiter leaves the PTY, `Close` is a no-op), `paintLocked` factored out of
  `SubscribeWithHistory`.
- `internal/daemon/upgrade.go` (new): `HandoffVersion`, `upgradeOp`, `upgradeAfterReply`, `upgrade`,
  `execHandoff`, `keepPrevBinary` (`$STATE/daemon-prev`), `writeHandoff`, `readHandoff`, `adoptListener`,
  `restoreSessions`, `watchExit`, `fallbackExec`.
- `internal/daemon/main.go` (handoff path), `handlers.go` (dispatch, run uses `watchExit`), `server.go`
  (`upgradeBin`), `info.go` (feature `upgrade`).
- `internal/proto/upgrade.go` (new), `internal/client/client.go` (`Upgrade`), `cmd/agentd/upgrade.go` (new CLI),
  `cmd/agentd/main.go` (`daemon handoff-version`, hint), `packaging/agentd.service` (`ExecReload`).
- Docs: AGENTS.md ("In-place upgrade", ops, session contract), README, ROADMAP, docs/release.md.

## Why

Installing a release meant restarting the daemon, which kills every agent session (José had 15 agents running
and push stayed off because the daemon only reads its FCM key at start).

## Verification

- `internal/session` handoff tests (detach/adopt through JSON, unread output kept, exited sessions, modes).
- `internal/daemon` `TestUpgradeOnlyForHumansOnTheSocket`, `TestHandoffFileRoundTrip`.
- `cmd/agentd` `TestDaemonUpgradeKeepsSessions`: built binary, real exec twice, the `sh` session keeps its pid
  and screen, input works, `whoami` from the child still resolves the session, mailbox delivery works after the
  upgrade, its exit is observed; a binary without handoff support is refused.
- `go vet ./...`, `go test ./...`, `go test -race` for session/daemon/delivery.

The first release with this (0.13.0) still needs one restart to get onto it.
