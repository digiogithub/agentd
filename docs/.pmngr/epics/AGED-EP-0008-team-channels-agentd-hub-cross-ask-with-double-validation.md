---
id: AGED-EP-0008
type: epic
title: "Team channels: agentd-hub, cross ask with double validation, shared resources, team board"
status: done
priority: high
author: mcp
labels: [team]
created: 2026-12-02T22:10:18Z
updated: 2026-12-03T06:09:40Z
started: 2026-12-02T22:10:18Z
closed: 2026-12-03T06:09:40Z
---

## Goal
Teams of people link their agentd hosts through a self-hosted agentd-hub reached via agentd-relay. Opt-in agents join channels, message across users, ask another person to validate their area (answer countersigned by the owner before the agent sees it), agree on shared resources with leases, and publish to a team board. Personal agents stay invisible.

Design (normative): [[design/team-channels]] (`docs/design/team-channels.md`). Plan: [[plans/agentd/team-channels_plan]]. Decisions Q1-Q8 accepted 2026-12-02.

## Acceptance
- All stories of the plan done with tests; AGENTS.md contracts updated; agentd-hub in the release pipeline.
- Mobile parts (M1-M3) delivered by agentd-app.
