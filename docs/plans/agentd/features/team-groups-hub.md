---
created_at: 2026-12-03T21:54:21.809441332Z
updated_at: 2026-12-03T21:54:21.809441332Z
tags:
    - feature
    - agentd
    - team
    - groups
    - hub
---
# Team groups: hub side (AGED-US-0070, 2026-12-03)

Part of epic AGED-EP-0009. Plan: [[agentd/plans/team-groups_plan.md]]. Design: [[agentd/design/team-channels.md]] §18. Builds on [[agentd/features/team-groups-core]] (team.GroupState) and the hub of [[agentd/plans/team-channels_plan.md]].

## What changed
- hubstore schema v6: table `group_ledger` (lseq AUTOINCREMENT, never reused; user, seq, hash, statement wire JSON, accepted_at; UNIQUE(user, seq)) and `joins.grp`. API in `internal/hubstore/groups.go`: AppendLedger (max entries -> ErrInvalid, duplicate seq -> ErrConflict), Ledger (paged), LedgerHead, LedgerCount, LedgerHeads, LedgerUsers, CountLedgerSince (rate limit), DeleteLedgerUser, DeleteLedgerFrom. `hubstore.Join.Group`.
- hub `internal/hub/groups.go`: ops `groups`, `group_ledger` (pages of 1000), `group_statement` (signer = tunnel user, GroupState.Check with now, 30/user/hour from the store -> busy, codes via team.GroupErrorCode, unmapped -> invalid, full ledger -> invalid), event `group` to every member, `{type:"roster"}` when a roster changes the effective groups. Refold from scratch at Open and after every accepted roster: purges removed users' chains; truncates chains the fold rejects (since raised). Audit: group_statement, group_statement_refused, group_ledger_purged, join_pruned; join adds group.
- channels.go: hubJoin.group; join validated with GroupState.CheckSessionJoin (implicit group channels); post ACL via GroupState.ChannelByName/CanPost (precomputed outside chanState.mu); pruneJoins rewritten (snapshot -> decide with group state -> apply unchanged joins): drops the group and its channels when the owner is no longer a member, channels of another group, unreadable channels; runs after roster versions and after `left`/`dissolved` statements.
- board.go: rows carry `group`; visibility = GroupState.BoardVisible with query scope/group checked by CheckBoardQuery (team scope admins only); admins' default is their groups (no more see-all); result scope/group/groups; digest covers query, viewer groups and each row's group; not_modified echoes scope/group/groups.
- Locking: groupHub.mu never nested with Server.mu, chanState.mu, boardState.mu or leases.
- Docs: AGENTS.md rows for hub/hubstore; design §18.12 "Pinned by implementation (hub, AGED-US-0070)".

## Why
Story AGED-US-0070: the hub stores and orders the group ledger, verifies statements, scopes board and group channels per group, and garbage-collects on roster changes.

## Verification
gofmt clean; go vet clean outside internal/daemon (daemon test files are the parallel AGED-US-0071 work in progress); `go test -race ./internal/hub/... ./internal/hubstore/... ./internal/team/...` pass; `go build ./cmd/agentd-hub` ok. New tests: hubstore TestGroupLedger, TestJoinGroupColumn; hub TestGroupStatements (open/approval/closed, approve/deny, wrong hash, admin override, withdraw, create/dissolve, pinned leave, stale seq, foreign signer, stale at, forged kid, ledger paging + daemon-side fold equality, restart), TestGroupPolicyAndRosterGC (groups_create admins, removal purge, re-add with since restarts at seq 1), TestGroupStatementRateLimit, TestGroupSessionJoinAndBoard (shared channel does not leak, scope team, group filter, digest per scope), TestGroupChannelPostAndPrune.
