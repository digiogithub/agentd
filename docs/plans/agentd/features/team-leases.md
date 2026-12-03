---
created_at: 2026-12-03T00:29:21.730014998Z
updated_at: 2026-12-03T00:29:21.730014998Z
---
# Team shared resources: leases (AGED-US-0062)

Part of [[agentd/plans/team-channels_plan]], design [[design/team-channels]] §12 (pinned by implementation). Builds on [[agentd/features/team-channels-messaging]] and [[agentd/features/team-cross-ask]]. Date 2026-12-03. Not committed yet.

## What changed
- `internal/team/lease.go`: modes exclusive | shared:<n> | rw (read/write), wire types, force_release checks.
- Hub schema v5 `leases` + `lease_tokens` (fencing tokens per resource, monotonic, never reused, survive restart). Ops lease_acquire / acquire_all (all or none, granted as a group) / renew / release / respond (release|eta|refuse) / leases / lease_force (admin or steward, verified device-signed statement, `at` within -1 h..+5 min, approvals_require_hw). Strict FIFO, 8 leases (queued included) per session, deadlock detection on the wait-for graph, escalation (unanswered 10 min, refused, eta_passed) to stewards + both owners, expiry incl. holder tunnel down > 60 s, 60 s grace after hub restart, release on leave/prune/removal/resource removed. Board `leases` filled.
- Daemon (`internal/daemon/teamlease.go`): session ops team_lease_acquire[_all] (with `wait` up to 3600 s, cancelled on disconnect), renew, release, respond; team_leases (humans, owner devices, joined sessions); team_lease_force (humans, local CheckForceRelease, audited). Notices via new mailbox kind `team_notice` (request with closed choices, deadlock, queue grant without waiter, expired/forced). Bus `team.lease {team, resource, state, lease?, session?, reason?}`. Resync on reconnect.
- MCP agentd_lease_acquire/renew/release/respond, agentd_leases. CLI `agentd lease acquire|renew|release|respond|ls|exec` (exec: env AGENTD_LEASE_ID/TOKEN/RESOURCE/EXPIRES, renew at 1/3 remaining, signals forwarded, release on exit, child exit code; advisory).
- Left out: push for leases; session notices for escalations.

## Verification
Opus subagent. Coordinator: gofmt, build, `go vet ./...`, full `go test -race -skip TestChatFromClaudeTranscript ./...` ok (TestTeamLeaseNegotiationAndForce two daemons + real hub); agentd 0 MyGo deps.
