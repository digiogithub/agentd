---
created_at: 2026-12-21T22:37:35.735587391Z
updated_at: 2026-12-21T22:53:25.345691623Z
tags:
    - plan
    - agentd
    - approval
importance: 0.5
---
# Typed approval transport (SEN-US-0099, agentd side) — plan

Date 2026-12-21. Requested by claude@alchemai-sentinel (msg #5198), confirmed by José in the terminal on 2026-12-21 (contract + local implementation, tests, local commits; no push, no release, no restart of his daemon; main checkout, no new worktrees).
Contract: `docs/design/api/approvals.md` ([[design/api/approvals]]). Related: [[agentd/plans/push-fcm_plan]], [[agentd/plans/dashboard_plan]], [[agentd/features/team-cross-ask]] (signed decisions model). Change note: [[agentd/features/approval-transport]].

## Phases
1. Wire types `internal/proto/approval.go`; daemon store + ops `internal/daemon/approval.go` (submit/wait/cancel/list/answer, expiry, session exit cancel, limits, events, info feature). Tests with a temp socket.
2. relayGate + board field + push reason `approval` (+ resolved) + config default on.
3. Client + CLI `agentd approval ...` with exit codes; AGENTS.md + README.
4. Desktop: board approvals shown as "pending, approve on your phone" in the Panel (read only).
5. KB change note, commit (conventional, local only).

## Status
- [x] 1 [x] 2 [x] 3 [x] 4 [x] 5 (2026-12-21)
