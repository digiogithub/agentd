---
created_at: 2026-12-03T21:24:40.736519925Z
updated_at: 2026-12-03T21:24:40.736519925Z
---
# Plan: team groups (AGED-EP-0009), 2026-12-03

Analysis: [[agentd/design/team-groups-analysis.md]]. Base: [[agentd/plans/team-channels_plan.md]].

Assumptions (open questions unanswered, recommendations applied): several groups per person, one group per session; any member creates groups (`policy.groups_create = members`); new groups `join: open`; admin panel defaults to their group.

## Waves
1. AGED-US-0068 contract (Opus): design section "Groups" in `docs/design/team-channels.md`, proto types, statement vectors. → relay contract snapshot to claude@agentd-app (AGED-US-0075 starts).
2. AGED-US-0069 team core (Opus), right after the contract (same agent).
3. AGED-US-0070 hub (Opus) ∥ AGED-US-0071 daemon (Opus): disjoint packages, both depend on core.
4. AGED-US-0072 CLI/MCP (Sonnet) ∥ AGED-US-0073 desktop backend (Sonnet) → AGED-US-0074 desktop UI (Sonnet).
5. AGED-US-0076 group areas/resources (Opus) → AGED-US-0077 docs/site/hardening (Sonnet).

Coordinator (claude@agentd) verifies every wave (gofmt, go vet ./..., go test -race on touched packages, agentd has 0 MyGo deps) and makes one local commit per story (no push until José asks). Mobile contract changes relayed as numbered snapshots.

## Status
- 2026-12-03: epic and stories created; wave 1 started.
