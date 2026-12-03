---
id: AGED-US-0075
type: story
title: "Mobile app (agentd-app): groups screen, group selector, signed group statements, approval push"
status: done
priority: medium
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p2, agentd-app, mobile]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T22:59:06Z
closed: 2026-12-03T22:59:06Z
---

## Description
Delegated to claude@agentd-app once the contract story is pinned: team screen group selector, groups list/join/leave/create/approve with device-key signatures (vectors in `internal/team/testdata/statements.json`), board by group, push `team_group_request`.

## Acceptance Criteria
- flutter analyze + tests green; interop with the vectors; live check against a daemon with the feature.
