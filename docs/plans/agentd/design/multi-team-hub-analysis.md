---
created_at: 2026-12-12T12:03:40.867856566Z
updated_at: 2026-12-12T12:03:40.867856566Z
tags:
    - design
    - agentd
    - team
    - hub
---
# Several teams per hub, several hubs per client: analysis (2026-12-12)

Builds on [[agentd/design/team-channels-analysis.md]], [[agentd/design/team-groups-analysis.md]] and docs/design/team-channels.md. Status: implemented 2026-12-12, see [[agentd/features/multi-team-multi-hub.md]] (the hub extends `--state` with `teams/<name>/` instead of a new `--root` flag; the chart value is `hub.extraTeams`).

## Current behaviour
- Hub: one team per state dir. `hub.Init` refuses a second team; `hub.Server` has one team, host key (= relay route), `hub.db`, lock and audit log. Several hub processes with different state dirs can share one machine and one relay.
- Daemon: one `teamLink` per team (`teamState.links`), each with its own relay URL, route, hub key, roster chain, tunnel and backoff. So it can be in several teams, on different hubs and relays.
- One team per session (`team_join` = `conflict`). `--team` is required when several teams are linked.
- Team names are the local key: a second team with the same name on another hub is refused (`exists`).
- There is no op or CLI command to unlink a team (only pause).
- Desktop and mobile already list and select several teams per host. The mobile app has no flow to redeem a team invite link.

## Verification
Temporary test (go -overlay, not in the repo): one daemon, two real hubs (`acme`, `zeta`) on one relay. Both online at once, channel messages stay in their team, cross-team send `forbidden`, same-name team `exists`, second team for a session `conflict`. Passed. The repo has no test for this case.

## Recommendation
Multi-team hub = one process supervising N existing `hub.Server`, one state dir per team (`<root>/teams/<name>/`). Each team keeps its own key, route, database, roster, lock and audit. No wire protocol, daemon or app change.
Rejected: a team id inside one route and one database. It touches every table, op and limit, and weakens isolation.

## Phases
1. Hub: `--root` for init/serve/status, `team ls`, loading new teams without a restart, one broken team does not stop the others; systemd unit, Helm values (`hub.teams[]`), docs. Existing `--state` layout stays valid.
2. Daemon: op `team_unlink` (leave sessions, stop link, drop outbox, remove state), `relay_url` in `team_status`, regression test for two hubs, review of global `gid`/ask id lookups so that they are scoped by team.
3. Apps: redeem invite link on mobile (op `team_join_link` already exists), unlink, show the hub of each team.

## Not planned
- A session in several teams: it would let one agent carry content between private teams.
- Local aliases for equal team names: the name is in addresses and signed statements. Use distinct names (`digio-backend`).
- Creating teams on a hub remotely from an app: needs a hub operator identity that does not exist.
