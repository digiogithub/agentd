---
created_at: 2026-12-03T23:17:49.018055811Z
updated_at: 2026-12-03T23:17:49.018055811Z
tags:
    - feature
    - agentd
    - desktop
    - team
---
# Team groups in the desktop (AGED-US-0073 + 0074, 2026-12-04)

## What changed
- 058eb54 (backend). New pure package internal/desktopui/teamgroup: `Env{Priv, Head, Entries}` with Create/Join/Leave/Approve. seq/prev come from the signer's chain; each statement is checked with team.GroupState.Check before it is returned.
  - core/teamgroup.go: TeamGroups and TeamGroupCreate/Join/Leave/Approve. Fetches the paged ledger, signs with Options.DeviceKey and sends team_group_statement.
  - Backend signature changes: TeamBoard(ctx, host, team, scope, group, since). New TeamBoardView (sets the view WatchTeams keeps fresh) and TeamLeaveGroup.
  - HostTeam gains Groups, GroupsErr and GroupRequests(). The fake seeds groups backend (approval, one pending request), docs (open) and plataforma (closed, pinned).
- d9fdd32 (UI):
  - Panel > Equipo group selector (Mis grupos / per group / Todo el equipo for admins), saved per team in Settings.TeamBoardViews.
  - Group request cards with Aprobar/Denegar in "Necesita tu atención" and Cuellos de botella; they count in the badge. Notifier: "Solicitud de grupo".
  - Ajustes > Equipos > GRUPOS: list, Unirme/Solicitar/Salir/Retirar, Crear grupo, approvals.
  - Session Equipo sheet: Grupo selector; group channels are offered only after a group is chosen.

## Known gaps
The Preguntas window does not list group requests. Aprobar/Salir have no confirm dialog (the mobile app has one). Not checked by hand against a real daemon.

## Verified
gofmt and vet are clean. `go test -race ./internal/desktopui/... ./cmd/...` passes. `make desktop` builds. The agentd binary links no MyGo.

Links: [[team-groups_plan]], [[team-groups-daemon]], [[team-groups-cli]]