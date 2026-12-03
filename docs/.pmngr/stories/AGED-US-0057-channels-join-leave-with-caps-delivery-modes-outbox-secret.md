---
id: AGED-US-0057
type: story
title: "Channels: join/leave with caps, delivery modes, outbox, secret filter, MCP send/roster, loop guard"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f2, model:opus, hub, daemon]
created: 2026-12-02T22:10:40Z
updated: 2026-12-02T23:22:47Z
started: 2026-12-02T22:49:18Z
closed: 2026-12-02T23:22:47Z
---

## Goal
Design §8 (post/join/leave/acks), §9, §11, §14. Hub routing, per-user queues and limits, loop guard; daemon team_join/team_leave (humans only), run --team, briefing, mentions/digest/all, outbound review, secret filter, SessionInfo.team, handoff, MCP agentd_team_send/agentd_team_roster, CLI team add/rm.
Split: hub + daemon wiring = Opus; secret filter, MCP tools, CLI = Sonnet.

## Acceptance
- Two fake agents on two daemons exchange messages through relay + hub; a non-joined session is forbidden; a secret is blocked.
