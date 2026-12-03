---
created_at: 2026-12-03T23:02:49.981226346Z
updated_at: 2026-12-03T23:02:49.981226346Z
tags:
    - feature
    - agentd
    - cli
    - team
---
# Team groups: CLI and MCP (AGED-US-0072, 2026-12-04)

## What changed
Commit a94f904 on main (cherry-picked from a subagent worktree):
- `agentd team groups [TEAM] [--json]` (cmd/agentd/teamgroups.go) prints group, display, join, owners, members, pinned and pending. Marks: `*` = member, `?` = requested. A hint line says membership changes are signed in the apps (Ajustes > Equipos > Grupos); the CLI never signs.
- `--group G` on `team add` and `run --team` sets TeamJoinSpec.Group. New command `team leave SESSION --group` leaves only the current group: it resolves the group via `ls` SessionInfo.Team.Group, then calls TeamLeave{Group}.
- `team board --group G | --all`: `--all` sends scope=team (admins only; the daemon refuses others).
- MCP `agentd_team_roster` returns `group` and `group_channels`.
- AGENTS.md and README were updated.

## Why
Groups epic [[team-groups_plan]]. Builds on the daemon side [[team-groups-daemon]].

## Verified
`go test -race` passes on cmd/agentd and internal/mcpserver. The tests cover printing and argument building only; there is no linked-team harness in cmd/agentd, so the MCP group field has no test.