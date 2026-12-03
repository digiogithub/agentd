---
id: AGED-US-0073
type: story
title: "Desktop backend: sign group statements, backend contract, core and fake"
status: backlog
priority: medium
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p2, model:sonnet, desktop]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T21:24:27Z
---

## Description
New pure package `internal/desktopui/teamgroup` (sign create/join/leave/approve with the device key, checked against roster head + ledger); `backend` methods `TeamGroups`, `TeamGroupCreate/Join/Leave/Approve`, `TeamBoard` with group/scope, `HostTeam.Groups`; `core` implementation; `backend/fake` seeds groups.

## Acceptance Criteria
- Unit tests for signing; core tests against the fake daemon socket; fake mode shows groups.
