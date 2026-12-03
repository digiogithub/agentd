---
id: AGED-US-0056
type: story
title: "Mailbox schema v5: origin, gid, team_state, team_outbox and team notice"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f2, model:sonnet, mailbox]
created: 2026-12-02T22:10:40Z
updated: 2026-12-02T22:15:13Z
started: 2026-12-02T22:13:02Z
closed: 2026-12-02T22:15:13Z
---

## Goal
Design §9. Plain ADD COLUMNs (origin, gid with partial UNIQUE index, team_state), table team_outbox; store methods: enqueue outbound, due items, mark sent/failed/attempt, insert inbound deduped on gid; team notice text.

## Acceptance
- Migration test from v4 keeps ids and AUTOINCREMENT; dedupe and outbox tests.
