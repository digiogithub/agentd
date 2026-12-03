---
created_at: 2026-12-03T22:02:57.022689796Z
updated_at: 2026-12-03T22:03:02.503959789Z
tags:
    - fix
    - desktop
    - team
importance: 0.5
---
# Fix: desktop team genesis had no channels, no UI to add them (2026-12-03)

**What**: `teamadmin.GenesisBody` now declares a team-wide `#general` (members ["*"], post ["*"], same JSON as the mobile app's genesis). New `teamadmin.AddChannel(head, name, opts...)` / `RemoveChannel` build roster N+1 through the raw-object `patch` (unknown fields kept). Ajustes > Equipos has a "Canales" section (list for everyone, "Añadir canal" dialog for admins: signs with the device key and calls `TeamRosterPropose`, toast on success/error).

**Why**: `agentd team add S --channel general` failed with `team_join: no channel #general` for teams created in the desktop; nobody could add channels.

**Files**: internal/desktopui/teamadmin/teamadmin.go (+test), internal/desktopui/app/teams/teams.go (+test), internal/desktopui/README.md (Equipos), docs/plans/agentd/fixes/desktop-team-channels.md.

**Verification**: go vet and go test -race ./internal/desktopui/... pass; go build ./cmd/agentd-desktop. Teams created before the fix need "Añadir canal" > general.

Related: [[agentd/plans/team-channels_plan.md]]
