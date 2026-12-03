---
id: AGED-US-0069
type: story
title: "Team core: roster groups, channel group, group ledger statements and verification"
status: done
priority: high
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p1, model:opus, core]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T21:45:31Z
closed: 2026-12-03T21:45:31Z
---

## Description
`internal/team`: roster body groups + channel `group` + policy, validation; group ledger statements (canonical form, sign/verify, per-user chain), `GroupState` fold (roster head + ledger → effective membership), join-mode rules, admin overrides; ACL helpers (`CanSeeBoard`, channel read with groups).

## Acceptance Criteria
- Pure package, table tests for every rule, vectors from the contract story pass.
