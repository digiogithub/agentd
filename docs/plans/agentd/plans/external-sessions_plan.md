---
created_at: 2026-12-25T07:05:36.816685215Z
updated_at: 2026-12-25T07:05:36.816685215Z
tags:
    - plan
    - agentd
    - external-sessions
---
# External sessions (P3 for Pando) — plan

Approved by José 2026-12-25 (agentd ask #5852 -> reply #5858: "Sí, implementa y release v0.27.0"). Requested by claude@pando (#5850), design agreed in #5851/#5853/#5854. Builds on [[agentd/plans/acp-sessions_plan.md]] (entry kinds) and the identity rules ([[identity]]).

## Goal
A process of the same user that agentd did not start (Pando TUI/WebUI/desktop) registers as a peer session: own name and token, receives mail by subscribe + inbox (no typing), leaves when its pid dies. Sessions started by agentd (PTY/ACP) can switch daemon delivery off (`self`) to avoid double delivery.

## Wire (internal/proto/external.go), feature `external`
- `external_register {name?, exact?, pid, cwd?, harness?, labels?}` -> `{name, token, epoch, pid, mode: "external", delivery: "self"}`. Local humans on the socket only (not sessions, not relay devices). pid = peer pid or an ancestor of it, > 1, not the daemon or an ancestor of the daemon. name = suggestion: taken -> freeName (`pando@x2`), `exact: true` -> `exists`. Same pid (same start time) registering again gets its existing registration. At most 32 live; 10 registers/min.
- `external_unregister {name?}` -> `{name}`: the external session itself, or a human with name.
- `external_status {status: idle|working|waiting, reason?}` -> `{status, revision}`: the external session itself.
- `session_delivery {name?, delivery: daemon|self}` -> `{name, delivery}`: the session itself or a human with name; external sessions only `self`. Event `session.delivery {delivery}`. `run {delivery}`.
- `SessionInfo.mode = "external"`, `SessionInfo.delivery = "self"` when self.

## Daemon
- entry.ext (`internal/daemon/external.go`), helpers in entrykind.go. Identity unchanged: ancestry matches the registered pid, token = spec Env AGENTD_TOKEN.
- Watcher polls pid + process start time (Linux /proc stat field 22, darwin kinfo starttime) every second: exited (code -1) then removed automatically.
- Delivery: Lookup returns not-found for ext and self-delivery entries; mail stays queued, `mail.queued` published as usual.
- View: status from external_status (default idle), no lines; attach/type/act/dump/chat refused (no terminal).
- Daemon stop: never signals the external process; not saved to last-sessions.json. Upgrade: carried in the handoff (token survives).

## Phases
1. proto + daemon register/unregister/status/identity/delivery/view + tests (-race).
2. session_delivery + run delivery + handoff.
3. CLI (`agentd external register|unregister|status`, `agentd delivery`, `run --delivery`), AGENTS.md, daemon-ops.md.
4. Release v0.27.0, wire sent to claude@pando.
