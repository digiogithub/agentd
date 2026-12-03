---
created_at: 2026-12-02T22:58:03.045861995Z
updated_at: 2026-12-02T22:58:03.045861995Z
---
# Desktop team administration, part A of AGED-US-0059

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §4, §7, §16.1. Builds on [[agentd/features/team-daemon-link]]. Date 2026-12-02. Not committed yet.

## What changed
- `internal/desktopui/devicekey`: `Store{Load, Create}`, `Info{KID, PubSPKI, HW, Level, Name}`; `File` store `team_device_key.pem` (PKCS#8 0600, hw false, level software) — placeholder until an OS-keychain store (needs a pinned dep, decision pending with José); `Memory` for tests/fake.
- `internal/desktopui/teamadmin` (pure): ParseHead, CheckAdmin (Spanish explanations), AddMember/AddDevice/GenesisBody, Sign (roster N+1 statement), OwnHostKey.
- `internal/desktopui/app/teams`: Ajustes > Equipos (`/settings/teams`): teams per host, members table, join link, register device, invite (copyable link, no QR helper in desktop), pause/resume, pending approvals signing roster N+1, Crear equipo (genesis).
- backend: `CapTeam` + 9 Team* methods; fake team state verifying like the hub; core calls daemon ops.

## Known follow-ups
- Daemon must expose its own host key: team_status gains host_key/host_label (being added within 0057); then replace the pending lookup.
- Roster N+1 currently round-trips the body through team.RosterBody, dropping unknown future fields: patch raw JSON instead.

## Verification
Sonnet subagent; coordinator re-ran gofmt, vet, `go test -race ./internal/desktopui/... ./cmd/agentd-desktop/` all ok.
