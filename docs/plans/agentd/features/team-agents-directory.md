---
created_at: 2026-12-16T10:53:19.161898551Z
updated_at: 2026-12-16T11:00:28.710660376Z
tags:
    - agentd
    - feature
    - team
importance: 0.5
---
# Team agents directory (AGED-US-0078, 2026-12-16)

Builds on [[agentd/plans/team-agents-assign_plan]], [[docs/design/team-channels.md]] §8, §13, §18.8. Commit c2923d7.

## What changed
An agent joined to a team (and humans / owner relay devices) can list the agents (joined sessions) of other team
members, so it can send a direct message to `team:<team>/<user>/<session>`.

- Hub op `agents {}` → `{agents[]}`: every joined session, any caps, with the board visibility rule (admins: scope
  `team`; others: default scope). Status, attention and updated_at from board rows. No preview/cwd/title/screen text.
- Daemon op `team_agents {team?}` → `{team, agents[], partial?}`; entries add `self` and (session callers) `can_direct`.
  Older hub (`unknown op`) falls back to hub `board` rows with `partial: true`.
- Client `TeamAgents`, MCP `agentd_team_agents`, CLI `agentd team agents [TEAM] [--json]`, briefing mention,
  `info.features` += `team_agents`, relayGate (owner, operate, not session-limited).

## Files and symbols
`internal/team/wire.go` (`OpAgents`, `AgentsArgs`, `AgentInfo`, `AgentsResult`), `internal/hub/agents.go` (`Server.agents`),
`internal/hub/ops.go`, `internal/proto/teamagents.go`, `internal/daemon/teamagents.go` (`teamAgentsDispatch`),
`internal/daemon/handlers.go`, `relaygate.go`, `info.go`, `teamchan.go` (briefing), `internal/client/teamboard.go`,
`internal/mcpserver/teamagents.go`, `cmd/agentd/teamagents.go`, `cmd/agentd/team.go`; docs AGENTS.md, README.md,
`docs/design/team-channels.md`.

## Why
Agents could not discover other members' sessions, so they could not address direct messages (user request 2026-12-16).

## Verification
`internal/hub` agents tests (admin, member, channel and group visibility, ordering); `internal/daemon` tests with two
real daemons + real hub (human, session self/can_direct, not joined), board fallback on a fake hub, relayGate; MCP tool
list. gofmt, go vet, `go test -race` of team, hub, daemon, mcpserver, cmd/agentd.
