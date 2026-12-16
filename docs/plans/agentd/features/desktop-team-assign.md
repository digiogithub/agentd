---
created_at: 2026-12-16T11:24:34.40808111Z
updated_at: 2026-12-16T11:26:31.071402818Z
tags:
    - agentd
    - feature
    - desktop
    - team
importance: 0.5
---
# Desktop: team message cards, assign selector, remembered projects (AGED-US-0081)

Continues [[agentd/plans/team-agents-assign_plan]] (section D), on top of [[agentd/features/team-message-assign]]
(AGED-US-0080) and [[agentd/features/team-project-rejoin]] (AGED-US-0079). Commit 81a8722 (2026-12-16).

## What changed
- Backend contract: `TeamMessageAssign`, `TeamMessageDismiss`, `TeamProjects`, `TeamProjectSet`, `TeamProjectForget`,
  `TeamAgents`; `HostBoard.Board.TeamMessages` already came through op board.
- Panel "Necesita tu atención" and the Preguntas window: `Mensaje de equipo` card (sender, team, subject, body labelled as
  another person's text, `Asignar a` selector with team members first, channel pills for agents outside the team,
  `Asignar` / `Descartar`); counted in `AttentionCount`, the tile and the orb; notifier `Mensaje de equipo`.
- Equipo page: `PROYECTOS RECORDADOS` per team with `Recordar` toggle and `Olvidar` (confirm dialog).
- The rejoin question (`Sí` / `Sí y recordar` / `No`) needs no new UI (tested).
- Fake push reasons and default `on` include `team_direct`; hostconfig labels it.

## Files and symbols
`internal/desktopui/backend/backend.go`; `core/teamassign.go`; `backend/fake/teamassign.go` (+ `board.go`, `config.go`,
`fake.go`); `app/panel/teammsg.go` (`TeamMessageItems`, `teamMessageCard`, `channelPicker`), `panel.go`, `model.go`,
`questions.go` (`Questions` now returns three lists); `app/notify.go` (`onTeamMessages`); `app/teams/projects.go`,
`teams.go`; `app/hostconfig/hostconfig.go`.

## Why
A message to a person otherwise sat in the mailbox with no way to answer it from the apps.

## Decisions
- A non-joined agent whose directory has a remembered project is assigned with NO channels, so the daemon applies the whole
  memory (group, caps, delivery); touching a channel pill sends the explicit set. The op has no `group` argument, so the
  picker lists team-wide channels plus the project's own channels only (a group channel picked by hand may be refused by the daemon; shown inline).
- The default fake has no team message (it would shift every Panel layout test); tests seed one.

## Verification
`gofmt`, `go vet ./...`, `go test ./internal/desktopui/...`, `go test -race ./internal/desktopui/core`,
`go build ./cmd/agentd-desktop`, `go list -deps ./cmd/agentd | grep -c mygo` = 0.
