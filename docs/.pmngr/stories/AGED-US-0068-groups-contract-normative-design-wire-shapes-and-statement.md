---
id: AGED-US-0068
type: story
title: "Groups contract: normative design, wire shapes and statement vectors"
status: done
priority: high
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p0, model:opus, design, contract]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T21:45:31Z
closed: 2026-12-03T21:45:31Z
---

## Description
Pin the contract every other story (and the mobile app) builds on, in `docs/design/team-channels.md` (new section "Groups") with "Pinned by implementation" style precision:
- Roster body: `groups: [{name, display, owners[], members[], join: open|approval|closed}]`, channel `group` field (empty = team-wide), `policy.groups_create: members|admins`.
- Group ledger: member-signed statements `group_create`, `group_join`, `group_leave`, `group_approve` (canonical fixed lines like `roster`/`review`; per-user monotonic `seq`, `prev` hash per user chain), validity rules against the roster head, admin overrides (roster wins), GC on member removal.
- Board scope: rows carry `group`; visibility = groups of the viewer; team-wide channels never widen it; admin `scope: team`.
- Daemon ops (args → results), hub protocol messages, events (`team.group`), push reason `team_group_request`, errors.
- `internal/team/testdata/statements.json` vectors for the new statements.

## Acceptance Criteria
- Design section merged; ops and shapes exact enough for agentd-app to implement without reading Go.
- Vectors generated and checked by tests.
