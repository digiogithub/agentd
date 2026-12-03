---
created_at: 2026-12-03T21:40:16.952642948Z
updated_at: 2026-12-03T21:40:16.952642948Z
tags:
    - feature
    - team
    - groups
    - core
---
# Team groups: team core (AGED-US-0069, 2026-12-03)

Implements [[agentd/features/team-groups-contract.md]] (design §18) in `internal/team`; plan [[agentd/plans/team-groups_plan.md]].

## What
- `group.go`: `GroupStatement` (field `Kind`, JSON `type`; `Bytes`, `Hash`, `CheckFresh`), `SignedGroupStatement`, `LedgerEntry`, `ChainHead.Next`, constants (types, join modes, decisions, states, limits), errors `ErrLedgerStale`, `ErrLedgerChain`, `ErrGroupNotFound`, `ErrGroupConflict`, `ErrGroupDenied`, `ErrGroupLimit`.
- `roster.go`: `Group`, `RosterBody.Groups`, `Channel.Group`, `Member.Since`, `Policy.GroupsCreate` (+ `EffectiveGroupsCreate`, `GroupByName`, `Group.EffectiveJoin`), validation of all of them.
- `groupstate.go`: `FoldGroups(body, entries)` (integrity pass with removed-device endorsement, effects pass), `GroupState.Check(st, now)` (acceptance, no mutation), `Append(entry, now)` (incremental), queries `Groups`, `Group`, `IsMember`, `IsOwner`, `GroupsOf`, `PendingOf`, `Approvers`, `CanCreate`, `Head`, `LSeq`, `Problems`; ACL `ChannelByName` (implicit channel), `ChannelGroup`, `GroupChannels`, `CanRead`, `CanPost`, `CheckSessionJoin`, `BoardQuery`, `CheckBoardQuery`, `BoardVisible`; `GroupErrorCode` (→ proto codes).
- `groupwire.go`: `GroupsResult`, `GroupsSelf`, `SelfOf`, `Result`, ledger and statement args/results, `GroupEvent`.

## Tests
`group_test.go`: canonical bytes and malformed fields; roster validation table; ledger rule table (27 steps: create/join/leave/dissolve/approve/deny/withdraw, every refusal code); fold == incremental; chain checks (stale, foreign key, tamper, unknown key, other team, freshness); admin overrides (tightened join, roster definition wins, admins-only create, removed member, since); removed device endorsement; integrity truncation; channel ACL, session join and board visibility tables. `vectors_test.go` replays the `group_ledger` vector incrementally and in one fold.

## Verification
`gofmt -l internal cmd` empty, `go vet ./...` clean, `go test -race ./internal/team/... ./internal/proto/...` ok; hub/daemon/mailbox tests run unchanged (no behaviour change there).

## Open for later stories
Hub must purge a removed user's ledger chain; admin apps (AGED-US-0073) set `members[].since` on add and copy members/removed creators' groups into the roster when tightening; hub join pruning when a user leaves the session's group.
