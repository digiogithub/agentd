---
id: AGED-US-0058
type: story
title: "Cross ask with double validation: hub state machine, daemon verification, task auto-block"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f3, model:opus, hub, daemon]
created: 2026-12-02T22:10:58Z
updated: 2026-12-02T23:49:52Z
started: 2026-12-02T23:23:51Z
closed: 2026-12-02T23:49:52Z
---

## Goal
Design §10. Hub asks (area resolution, separation of duties, owner_first, rate limits, ttl, cancel); reviewer review statement and owner confirm statement (app-signed); owner daemon verifies both before injecting; task blocked while waiting; ops team_ask_answer/team_ask_confirm/team_asks (humans only), MCP agentd_team_ask, CLI.

## Acceptance
- Reviewer answer never reaches the agent before a verified confirmation; forged/replayed/expired statements rejected (tests).
