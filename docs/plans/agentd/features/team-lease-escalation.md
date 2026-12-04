# Team lease escalation: push, hub fields, owner answers

Three parts agreed with the mobile app agent. Design: `docs/design/team-channels.md` §12 ("Pinned by implementation").

## What changed
- **B1 push `team_lease`**: new `[push] on` reason (not default). Sent when a `lease.requested` escalation (cause refused | unanswered | eta_passed | deadlock) reaches a daemon whose user owns the held lease or stewards the resource. Data `{v, host, host_ref, reason, team, resource, lease, cause, user, by}`, tag/collapse `team/<team>/lease/<lease>`, title "<resource>: lease escalado". Data-mode tokens get `resolved` when the lease is released/expired/forced.
- **B2 hub `LeaseInfo`**: `requested_at`, `escalated`, `escalated_at` (hubstore schema v7 column `leases.escalation`; cleared on grant, eta answer, moot request). Hub also sends the ended event of an escalated lease to stewards and the requester so their daemons can resolve pushes.
- **B3 owner answers**: `team_lease_respond` accepts `name` and serves a human or an owner relay device (>= operate, globs) for a local running session; audit `team_lease_respond_by_owner`; the session gets a `team_notice`; relayGate case added; CLI `agentd lease respond --session`.

## Files and symbols
`internal/team/wire.go` (LeaseInfo), `internal/hubstore/{hubstore,leases}.go` (v7, Lease.Escalation), `internal/hub/leases.go` (escalate, end, leasesList), `internal/proto/teamlease.go` (PushTeamLease, TeamLeaseEventData.HolderUser/ByUser, TeamLeaseRespondArgs.Name), `internal/config/push.go`, `internal/daemon/{teamlease_push,teamlease,push,relaygate}.go`, `cmd/agentd/lease.go`.

## Why
The app needs to show and notify lease escalations and let an owner answer for a session that is not answering.

## Verified
`go test -race` on team, hub, hubstore, daemon, config, proto; tests: hub escalation fields and end events, hubstore roundtrip, daemon `TestPushTeamLease`, `TestTeamLeaseRespondByOwner` (real hub), `TestTeamLeaseRespondRelayGate`, config reason test.

## Limits
A request withdrawn without the holder's lease ending (moot) clears the escalation at the hub without an event, so an open `team_lease` push for it is not resolved until the lease ends. Testdata vectors unaffected.
