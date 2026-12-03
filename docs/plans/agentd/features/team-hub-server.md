---
created_at: 2026-12-02T22:36:34.525338874Z
updated_at: 2026-12-02T22:36:34.525338874Z
---
# agentd-hub server F1 (AGED-US-0054)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §3, §7, §8. Date 2026-12-02. Not committed yet.

## What changed
- `internal/hubstore`: SQLite WAL 0600 (meta, rosters with exact body bytes, pending members/devices, invites), `AcceptRoster` in one tx (head+1 or ErrConflict).
- `internal/hub`: Init/Open/Start/Close, relay host link, `ServeTunnel` (Noise pair/connect), ops hello/subscribe/invite/pending/roster_propose/device_add, event ring 4096 in memory (new random epoch per start), hash-chained audit (hosts as DeviceID, never keys/codes/sigs), hub.lock flock.
- `cmd/agentd-hub`: init (bootstrap invite + QR), serve, status [--json], version. `make hub`.
- `internal/team/wire.go`: additive fields (HelloResult.Pending/Rosters/More, PendingMember.Display/HostLabel, PendingDevice.User/Since, PendingResult.Devices, DeviceAddResult.State, MemberChangedEvent.Pending/Device).

## Decisions beyond the design
- Invite codes sealed with AES-256-GCM (key = HKDF of the hub X25519 private key, AD = invite id), because the code is the Noise psk and must be recoverable; 5-failure burn persisted, 20/10min lock in memory.
- Bootstrap invite valid only before any roster; genesis only from the bootstrap pending member, listing its host key as admin, signed by its own device.
- Chain restored at start by replaying every stored version (all signatures rechecked).
- Pending members see no roster content; identity re-checked per request; tunnels of unlisted hosts closed after a roster.
- hello caps roster bodies at 4 MiB (`more: true`).

## Verification
Opus subagent; re-verified: gofmt, vet, `go test -race` hub/hubstore/team ok; agentd-hub imports no daemon/session/mailbox/desktopui/MyGo.
