---
id: AGED-US-0070
type: story
title: "Hub: group ledger store, statement acceptance, group-scoped board and events"
status: done
priority: high
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p1, model:opus, hub]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T21:55:26Z
closed: 2026-12-03T21:55:26Z
---

## Description
`internal/hubstore` schema version for the ledger; `internal/hub`: accept/verify group statements, distribute ledger to members, pending approvals, board filtered by the viewer's groups (`scope: group|mine|team`), group channels ACL, events, audit, GC on roster changes.

## Acceptance Criteria
- Hub tests: join open/approval/closed, create (policy), leave, admin override, board visibility (shared channel does not leak), digest per viewer.
