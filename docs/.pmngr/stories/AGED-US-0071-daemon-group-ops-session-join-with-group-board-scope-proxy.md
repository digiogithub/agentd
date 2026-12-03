---
id: AGED-US-0071
type: story
title: "Daemon: group ops, session join with group, board scope proxy, events and push"
status: done
priority: high
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p1, model:opus, daemon]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T22:25:11Z
closed: 2026-12-03T22:25:11Z
---

## Description
`internal/daemon`: ops `team_groups`, `team_group_statement` (app-signed create/join/leave/approve, verified before forwarding), `team_join {group}` (one group per session, group channels + team-wide), `team_board {group?, scope?}`, briefing mentions the group, relayGate entries, bus `team.group`, push `team_group_request` (approval needed), audit. Proto types in `internal/proto`, client calls in `internal/client`.

## Acceptance Criteria
- Daemon tests with a fake hub (-race); a session can never join a group or widen caps; ledger verified locally.
