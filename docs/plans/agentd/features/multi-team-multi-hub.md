---
created_at: 2026-12-12T13:37:01.952275629Z
updated_at: 2026-12-12T13:37:01.952275629Z
tags:
    - feature
    - team
    - hub
---
# Several teams per hub, several hubs per daemon, team_unlink (2026-12-12, v0.21.0)

Implements [[agentd/design/multi-team-hub-analysis.md]]; builds on [[agentd/plans/team-channels_plan.md]] and [[agentd/plans/team-groups_plan.md]].

## What changed
- **Hub**: one `agentd-hub` process serves N private teams (`internal/hub/multi.go`: `Multi`, `OpenMulti`, `TeamDirs`, `FindTeam`, `InitDir`, `TeamName`). First team in the state dir itself (old layout, no migration), others in `<state>/teams/<name>/`. Each team has its own host key, relay route, hub.db, lock and audit log; no wire change. `init` with another `--team` adds one, a running hub picks it up within 5 s; broken teams are retried and never stop the others. CLI `ls`, `--team` on `status` and `audit verify`.
- **Decision**: the analysis proposed a separate `--root` flag; dropped, because extending `--state` gives existing installs (deb, image, chart) the feature with no migration and no flag to mirror.
- **Daemon**: op `team_unlink {team, force?}` (feature `team_unlink`, event `team.status` state `unlinked`), `team_status.teams[].relay_url`, CLI `agentd team unlink`, RELAY column in `team status`. Mailbox schema v7 scopes gids by team (`gid_team`); `DueTeam` reads the outbox per team, so one team's backlog no longer starves another; lease waiters keyed by team.
- **Hub**: a host still in the roster is admitted again with a new invite for the same user (audit `pair_again`), so unlink is reversible.
- **Desktop**: `Backend.TeamUnlink`, button `Desvincular` with a second confirmation on `conflict`, hub shown as `<route> en <relay host>`.
- **Packaging**: chart value `hub.extraTeams`, unit comments, docs.

## Files
`internal/hub/{multi,tunnel}.go`, `cmd/agentd-hub/main.go`, `internal/mailbox/*`, `internal/daemon/{teamunlink,teamchan,teamops,teamlease,teamask,push,teamask_push,relaygate,info}.go`, `internal/proto/team.go`, `internal/client/client.go`, `cmd/agentd/team.go`, `internal/desktopui/{backend,core,app/teams}`, `deploy/helm/agentd-servers`.

## Why
Private teams needed one hub host each, and a daemon could not leave a team.

## Verification
`go vet`, `gofmt`, `go test -race ./...`; new tests `TestMultiServesTeamsApart`, `TestPairAgain`, `TestSeveralTeamsInOneState`, `TestTeamsOnSeveralHubs`, `TestTeamUnlinkDropsPendingWork`, `TestTeamGIDsAreScoped`, `TestMigrateV6GIDScope`, `TestUnlink`; `helm lint` and `helm template` with and without `hub.extraTeams`.
