---
created_at: 2026-12-04T08:37:04.297270754Z
updated_at: 2026-12-04T08:42:30.589719977Z
tags:
    - feature
    - agentd
    - team
    - leases
importance: 0.5
---
# Team lease escalation: push, hub fields, owner answers (2026-12-04)

## What changed
Commits 08c23c3, 8fce5bd, 2b1f8de, c490f7c and 7775751 (local, not pushed).
- B1: push reason `team_lease`, opt-in (not in the default `[push] on`). Fired on lease.requested with reason refused, unanswered, eta_passed or deadlock, to the holder's owner and to the roster stewards.
  - data: {v, host, host_ref, reason, team, resource, lease, cause, user, by}. Key: team/<team>/lease/<lease>.
  - Data-mode tokens get `resolved` when the lease is released, expires or is forced.
  - Code: internal/daemon/teamlease_push.go. The bus event team.lease gains holder_user and by_user.
- B2 (hub): team.LeaseInfo gains requested_at, escalated and escalated_at (RFC3339, omitempty). hubstore schema v7 adds column leases.escalation. When an escalated lease ends, the hub also sends lease.released/expired/forced to the stewards and to the requester's owner.
- B3: team_lease_respond takes `name`. A human on the socket or an owner relay device (scope operate or higher, within its session globs) answers for its own local holder session. Audited as team_lease_respond_by_owner. The holder session gets a team_notice. CLI: `agentd lease respond --session`.

## Why
Lease escalation card in the mobile app, agreed with claude@agentd-app; José approved B1+B2+B3. Continues [[team-channels_plan]].

## Known gap
A requester who withdraws while the holder keeps the lease clears the escalation without an event, so an open team_lease push stays until the lease ends.

## Verified
go vet is clean. go test -race passes on hub, hubstore, team, config and cmd, and on the daemon's Lease/Push tests. Only the known TestChatFromClaudeTranscript fails.
Deploying needs a new hub on dkh.