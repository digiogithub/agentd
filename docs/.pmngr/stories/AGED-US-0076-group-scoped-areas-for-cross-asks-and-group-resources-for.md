---
id: AGED-US-0076
type: story
title: Group-scoped areas for cross asks and group resources for leases
status: backlog
priority: low
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p3, model:opus, hub, daemon]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T21:24:27Z
---

## Description
`area:` targets resolve inside the asker's group first, then team-wide areas; roster resources may carry `group` (visible/leasable by that group; team-wide otherwise); board resources view filtered accordingly.

## Acceptance Criteria
- Hub + daemon tests for resolution order and resource visibility.
