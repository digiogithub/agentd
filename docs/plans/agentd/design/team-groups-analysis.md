---
created_at: 2026-12-03T20:56:03.265098189Z
updated_at: 2026-12-03T20:56:03.265098189Z
---
# Team groups: analysis (2026-12-03)

Request (José): the team `digio` is the whole development team, split into groups. Once in a team a person must be able to join or leave an existing group or create a new one. Board and communication are mostly per group; some team channels are shared by all groups. The panel must show only the subset of the group the viewer is in, not the whole team.

Builds on [[agentd/design/team-channels-analysis.md]], [[docs/design/team-channels.md]] (roster §6, joins §11, board §13) and [[agentd/features/team-desktop-board.md]].

## Current behaviour (v0.16.0)
- Roster (admin-signed chain) lists members, channels (`members`, `post`, `observers`), resources, areas. Any channel ACL change = roster N+1 signed by an admin device.
- Board visibility: admins see everything; others see their own sessions plus sessions joined to any channel they can read.
- Leases visible to every member; asks routed by `area:` team-wide.

## Why channels alone are not enough
1. Board leak: a session joined to a team-wide channel (members `*`) becomes visible to everyone, so "only my group" breaks as soon as a shared channel exists.
2. Self-service: channel membership lives in the admin-signed roster; joining/leaving/creating would need an admin signature each time.
3. A group bundles more than a channel: people, default channels, board scope, maybe areas and resources.

## Recommendation: first-class groups + channels as pipes
- Roster gains `groups: [{name, display, owners[], members[], join: open|approval|closed}]` and channels get an optional `group` (empty = team-wide channel).
- Board scope comes from groups, not channel read access: rows carry the session's group; a viewer sees sessions of the groups they belong to. Team-wide channels never widen board visibility. Admins get an explicit "whole team" view, default view is still the current group.
- A session joins one group (like one team per session) plus that group's channels and any team-wide channel.
- Self-service without making the hub trusted: member-signed statements (`group_join`, `group_leave`, `group_create`) with the member's device key, kept in a per-team group ledger (append-only, per-user sequence) next to the roster chain. Valid when: `join: open` (self), `approval` (co-signed by a group owner), creation allowed by `policy.groups_create = members|admins`; creator becomes owner. Hub and daemons verify like rosters. Admin roster updates can still override (remove member, close group).
- Asks: `area:` resolved inside the asker's group first, team-wide areas as fallback (optional, phase 3). Resources: optional `group` scope (visible/leasable by the group) or team-wide.
- UI: Panel > Equipo gets a group selector (current group default, "Todos mis grupos", admins "Todo el equipo"); Ajustes > Equipos > Grupos: list, join/leave, create, approve requests. Mobile same.

## Phases
1. Roster groups (admin-managed), channel `group`, board filtered by group, panel selector. Value fast, no new trust model.
2. Self-service ledger: member-signed join/leave/create, approval by group owners, hub + daemon verification, events, push for approval requests.
3. Group-scoped areas/asks and resources, per-group digest delivery, mobile parity.

## Open decisions
- Can a person be in several groups? (recommended yes; a session in one).
- Who may create groups (members or admins only)?
- Default join mode for new groups (recommended `open` inside a team: the team is already trusted).
- Should admins' default panel be their group (recommended) or the whole team?
