---
created_at: 2026-12-26T15:09:02.455034234Z
updated_at: 2026-12-26T15:09:12.883207811Z
tags:
    - agentd
    - feature
    - restore
importance: 0.5
---
# Restore after a daemon crash

Request from Custos (claude@custos, mailbox #6219, 2026-12-26), approved by José the same day. Released in v0.28.0.

## What changed
- `agentd restore` also works after a crash (SIGKILL, OOM, node failure). Before, `saveLastSessions` ran only from `Shutdown`.
- Running checkpoint `$STATE/live-sessions.json` (`internal/daemon/livesessions.go`): same `LastSession` entries and rules as Shutdown (`wasRunning`, no external sessions). Written only on content change: 2 s after session.started/exited/removed, session.labels, team.*; every 30 s (conversation id late, /clear); and when a signal-killed session's 15 s stop window ends.
- Start without handoff: `Server.RecoverLiveSessions` (daemon.Main after Listen) merges a leftover checkpoint into last-sessions.json (checkpoint wins by name, older < 7 days stay, stopped_at = checkpoint mtime), writes + fsyncs, then removes the checkpoint. Broken checkpoint: .bad + WARN. Broken last-sessions.json: kept as .bad.
- Normal stop: stopCheckpoint, saveLastSessions, removeLive. In-place upgrade: stopCheckpoint only; next daemon keeps writing.
- writeLastSessions fsyncs file and directory.
- Restore team rejoin: not_ready/timeout starts `teamJoinWhenOnline` (refactored from teamProjectAutoJoin, 60 s). run --team unchanged.
- CLI: `AGENTD_NO_AUTOSTART=1` / `--no-autostart` (client.NoAutostart; DialAuto only dials).
- teamJoinsLoad unchanged.

## Files
internal/daemon/livesessions.go (new), restore.go, server.go, upgrade.go, main.go, teamproject.go, internal/client/client.go, cmd/agentd/main.go; tests livesessions_test.go, client/noautostart_test.go; AGENTS.md, README, docs/plans/agentd/features/restore-after-crash.md.

## Verification
go vet, gofmt clean; go test -race daemon/client/cmd ok; full suite ok except load-flaky TestActAmbientAttachInputIsNotHuman (passes alone). Tests cover checkpoint contents, kill-op/self-exit drop, SIGKILL window keep, crash simulation merge, no duplicates after restore, broken checkpoint.

Related: [[session-restore]], [[daemon-upgrade_plan]], [[external-sessions]].