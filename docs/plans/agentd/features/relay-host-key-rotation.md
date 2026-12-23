---
created_at: 2026-12-23T00:52:55.629457974Z
updated_at: 2026-12-23T00:52:55.629457974Z
tags:
    - feature
    - agentd
    - relay
    - team
---
# Feature: relay host key rotation that keeps team membership

Date: 2026-12-23. Builds on [[agentd/relay_plan.md]], [[design/relay-transport]] and [[agentd/team-channels_plan.md]].

## Why
The owner's `relay/host_key.json` was printed by mistake in an agent transcript, so it has to be treated as exposed. The same X25519 key is the member daemon's static Noise key toward every team hub, and the roster lists it under `hosts[].key`. There was no rotation command. A blind rotation (move the file, upgrade, unlink, join again) would leave the owner outside his own team:
- The hub only lets the bootstrap pending host propose a roster.
- The desktop's `teamadmin.AddMember` refuses a user that is already in the roster.

## Change
- Daemon (`internal/daemon/relayrekey.go`): op `relay` gets the actions `rekey_prepare`, `rekey_status`, `rekey_commit` and `rekey_cancel`. They are for humans on the socket only: `relayDeviceOp` forbids them to devices and sessions get `forbidden`.
  - `prepare` writes `relay/host_key.next.json` (0600). It is idempotent.
  - `team_status` gains `next_host_key`.
  - `commit` answers `conflict` while a linked team's head roster does not list the next key under the link's user, unless `force`.
  - On commit the current key is written to `host_key.prev.json`, next is renamed over `host_key.json`, then `stopRelay` runs, `r.key` is set to the new key and `startRelay` runs. Every team link is stopped and restarted (`l.stop` + `teamMaybeStart`). Sessions are not touched.
  - Audit records `rekey_prepare`, `rekey_commit` and `rekey_cancel` with routes only.
  - `relayRekeyMu` serializes the steps.
  - Wire (`internal/proto/relay.go`): `RelayRekey*` actions, `RelayArgs.Force`, `RelayResult.Rekey` (`RelayRekeyInfo`, `RelayRekeyTeam`).
- CLI (`cmd/agentd/relay.go`): `agentd relay rekey [prepare|status|commit|cancel] [--force] [--json]`.
- Desktop:
  - `teamadmin.AddHost` and `teamadmin.RemoveHost` patch the raw member hosts and keep unknown fields. They refuse duplicate keys, bad keys and removing a member's last host.
  - `app/teams/rekey.go` adds the button "Añadir la clave nueva" (when `next_host_key` is not listed) and "Quitar del roster" for the member's other hosts.
  - Fake backend: `SetTeamHostKeys`.
- Docs: AGENTS.md (relay paragraph, package contracts), README "Rotating the host key", `docs/design/relay-transport.md`, `internal/desktopui/README.md`.

## Procedure (owner)
1. `agentd relay rekey prepare`.
2. agentd-desktop > Equipo: "Añadir la clave nueva" on each team.
3. `agentd relay rekey status`: every team shows the next key as listed.
4. `agentd relay rekey commit`.
5. Revoke the paired devices and pair them again: the relay route changed.
6. In Equipo, "Quitar del roster" on the previous key.
7. Delete `relay/host_key.prev.json`.

## Verified
- `TestRelayRekeyKeepsTeam` uses the real hub behind an in-process relay. It covers: join + genesis; commit refused with nothing prepared; prepare (idempotent, status `next_host_key`); commit refused before the roster lists the key; roster v2 with both keys; commit (files swapped, prev kept, the team relinks online as admin with the new key); roster v3 without the old key, proposed through the new link.
- `TestAddAndRemoveHost` (teamadmin) and `TestHostKeyRotation` (desktop on the fake backend) pass.
