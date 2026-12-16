---
created_at: 2026-12-16T10:55:52.798090068Z
updated_at: 2026-12-16T11:00:28.770112316Z
tags:
    - agentd
    - feature
    - team
importance: 0.5
---
# Project team memory and rejoin question (AGED-US-0079)

Links: [[agentd/plans/team-agents-assign_plan]] (section B), [[design/team-channels]] section 11. Commit c2923d7 (2026-12-16).

## What changed
- The daemon remembers, per project directory (the session's cwd), the team join of agents that ran there
  (`$STATE/team/projects.json`, 0600, atomic).
- A new agent started by op `run` in such a directory (not `restore`, not `run --team`, not `harness: shell`) either
  joins by itself (`remember: true`, waits up to 60 s for the link) or raises a normal mailbox question with the options
  `Sí`, `Sí y recordar`, `No`. The answer is a reply, intercepted: stored quiet, never typed into the agent.
- New ops `team_projects`, `team_project_set`, `team_project_forget`; CLI `agentd team projects [forget|remember]`;
  `info.features` += `team_projects`; relayGate: owner devices, operate, not session-limited.

## Files and symbols
- `internal/daemon/teamproject.go` (all logic: `teamProjectRecord`, `teamProjectOnRun`, `teamProjectAutoJoin`,
  `teamProjectAnswer`, `teamProjectSessionGone`, `teamProjectsDropTeam`, the three ops).
- Hooks: `teamJoinOp` (record), `dispatch` OpRun (handlers.go), `reply` (mailboxops.go), `teamSessionGone`
  (teamchan.go), `teamUnlink`, `teamDispatch`, `relayGate`, `infoOp`.
- `internal/config/teamstate.go` (`TeamProject`, `TeamProjectsFile`, `ProjectsFileIn`, Load/Save),
  `internal/proto/teamproject.go`, `internal/client/teamproject.go`, `cmd/agentd/teamprojects.go`.

## Why
Agents restarted the next day in the same project were never back in the team; the human had to rejoin them by hand.

## Verification
`go test -race ./internal/daemon/... ./internal/mailbox/... ./internal/config/... ./cmd/agentd/...`;
`TestTeamProjectMemory` (record, question, No / Sí / Sí y recordar, quiet reply, auto join, shell, exit closes the
question, forget/set errors, unlink, sessions forbidden) and `TestTeamProjectsOverRelayGate` against a real hub.
