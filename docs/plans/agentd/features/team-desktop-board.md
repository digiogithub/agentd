---
created_at: 2026-12-02T23:49:52.983187911Z
updated_at: 2026-12-02T23:49:52.983187911Z
---
# Desktop team board, join sheet, outbox review (AGED-US-0061)

Part of [[agentd/plans/team-channels_plan]]. Builds on [[agentd/features/team-board]] and [[agentd/features/team-desktop-admin]]. Date 2026-12-03. Not committed yet.

## What changed
- Backend contract: TeamBoard, TeamJoin, TeamLeave, TeamRoster, TeamOutbox, TeamOutboxReview, `WatchTeams(ctx, boards bool) <-chan []HostTeam` (HostTeam {HostID, Status, Board, Updated, Err}). core (`core/teamwatch.go`): team_status refreshed on team.*/resync/reconnect (300 ms debounce), boards only while a consumer asks, since_digest kept across not_modified; a daemon without team ops = host without teams. Fake seed `acme@estudio`.
- Panel third view "Equipo" (`Settings.PanelView = team`, `/panel?view=equipo`, only when a host has a linked team): Por persona, Por canal, Tablero, Cuellos de botella, Recursos; board lease via `Live.NeedTeamBoards()`, released ~1.5 s after leaving. Badge adds only my blocked team tasks not already counted.
- Session header "Equipo" sheet (`app/session/team.go`): channels, caps, delivery, outbound; join/leave; inline errors.
- Ajustes > Equipos: "Salida pendiente" approve/discard. teamadmin AddMember/AddDevice patch the raw head JSON (unknown fields kept), return `Update{Body, Raw}`.

## Verification
Sonnet subagent (headless tests on fake + fake daemon). Coordinator: full repo gofmt/build/vet and `go test -race ./...` ok. Not checked in a real window yet. AGENTS.md update pending (0063).
