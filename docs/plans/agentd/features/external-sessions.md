---
created_at: 2026-12-25T07:14:00.3845081Z
updated_at: 2026-12-25T07:14:00.3845081Z
tags:
    - feature
    - agentd
    - external-sessions
    - pando
---
# External sessions and delivery mode (agentd 0.27.0)

Implements [[agentd/plans/external-sessions_plan.md]] (P3 requested by claude@pando, approved by José 2026-12-25 via ask #5852 / reply #5858). Builds on [[agentd/plans/acp-sessions_plan.md]] (entry kinds).

## What changed
- New wire `internal/proto/external.go`: ops `external_register`, `external_unregister`, `external_status`, `session_delivery`; `RunModeExternal`, `DeliveryDaemon|DeliverySelf`, event `session.delivery`, feature `external`. `RunArgs.Delivery`, `SessionInfo.Delivery`.
- Daemon `internal/daemon/external.go`: third registry entry kind `entry.ext` (`extSession`: pid + process start time, token in memory, reported status, watcher polling every second). Registration only by a human on the socket, pid = peer or an ancestor, not the daemon. Name = suggestion, numbered when taken unless `exact`. Same process re-registering gets the same token. Max 32 live, 10/min.
- Identity unchanged in code: ancestry matches `entry.pid()`, token = spec env `AGENTD_TOKEN`.
- `entry.selfDelivery` (atomic): `Server.Lookup` returns not found for external and self-delivery sessions, so mail stays queued; `session_delivery` and `run {delivery}` set it; back to daemon kicks delivery.
- `entrykind.go` helpers serve ext; terminal/chat ops refuse (`errExternalNoTerminal`): attach, type, act, dump, chat. View: status-only (`watchExternal`, `refreshExternalLocked`, reuses `applyACPView`).
- Process start time helper `procStart` in `peercred_linux.go` (/proc stat field 22), `peercred_darwin.go` (kinfo p_starttime), `peercred_other.go`.
- Shutdown: ext entries end in the registry only (never signalled), skipped by `saveLastSessions`. Upgrade: `handoffSession.External` + `SelfDelivery`; `adoptExternal`.
- Client `internal/client/external.go`; CLI `cmd/agentd/external.go` (`agentd external register|unregister|status`, `agentd delivery daemon|self`), `agentd run --self-delivery` (`--delivery` was taken by team join flags).
- Docs: AGENTS.md "External sessions" (+ registry contract, features, events, ops list), `docs/design/api/daemon-ops.md` §6b, README section.

## Decision during implementation
The plan refused pids that are ancestors of the daemon. The end-to-end test showed the program that auto-starts the daemon is its parent while it lives (and a native client such as Pando could stay its parent), so registration failed for the normal case. Relaxed to "not the daemon itself": the ancestry walk takes the nearest session, so processes inside run sessions keep their own identity.

## Verification
- `internal/daemon/external_internal_test.go`: register/identity/info, names, refusals, mail not delivered + inbox, status + no-terminal refusals, death removal + token invalid + name free again, unregister keeps the process, session_delivery for a run session, upgrade handoff keeps token/status/self delivery. `go test -race -count=3` OK.
- End-to-end with a temp daemon over the real socket (SO_PEERCRED): register from a bash, `whoami` = session via process, status, send from outside stays queued, `ls` mode external, view status/reason, attach refused, inbox in the registered shell, delivery daemon refused, removal after the shell dies.
