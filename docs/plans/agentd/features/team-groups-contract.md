---
created_at: 2026-12-03T21:40:16.173987721Z
updated_at: 2026-12-03T21:40:16.173987721Z
tags:
    - feature
    - team
    - groups
    - contract
---
# Team groups: contract (AGED-US-0068, 2026-12-03)

Builds on [[agentd/plans/team-groups_plan.md]] and [[agentd/design/team-groups-analysis.md]]. Core implementation: [[agentd/features/team-groups-core.md]].

## What
Normative section **§18 Groups** in `docs/design/team-channels.md` (plus short pointers in §6, §8, §8.1, §11, §13, §16.1):
- Roster: `groups[{name, display, owners[], members[], join: open|approval|closed}]` (pinned baseline), `channels[].group` (empty = team-wide), `members[].since` (roster version that (re)added the member; apps set N+1 on every add), `policy.groups_create: members|admins`.
- Statements (ES256, app device key, §5 canonical rules): `group_create` (team user seq prev roster group display join at), `group_join` / `group_leave` (team user seq prev roster group at), `group_approve` (team user seq prev roster group member request decision at). Per-user chain: seq 1.., prev = hash of previous, `-` for seq 1.
- Ledger: hub-ordered entries with `lseq`; purged per user when the roster removes them; daemons fetch whole on connect and refold on every roster version.
- Fold (§18.5): integrity pass (team, bytes, seq/prev, since, signature by a head device of the user; unknown kid = removed device, counts only when a later head-signed entry endorses it via the hash chain), then effects pass (no-ops skipped). Admin overrides fall out of folding against the head; admin apps copy members into the roster when tightening.
- Implicit group channel `#<group>`; group channels only for group members.
- Session joins at most one group (`team_join {group}`); board rows carry `group`; `scope: groups|team` (team = admins), `group` filter; team-wide channels never widen visibility; ungrouped rows keep the §13 channel rule.
- Hub ops `groups`, `group_ledger`, `group_statement`, event `group`; daemon ops `team_groups`, `team_group_statement`, `team_group_ledger`; bus `team.group`; push `team_group_request` to approvers (owners, else admins).
- Errors table and limits (128 groups/team, 32 per user, 30 statements/h/user, at window 1 h / +5 min).

## Files
- `docs/design/team-channels.md` §18 (+ cross refs)
- `internal/proto/teamgroup.go` (new: ops, event, push reason, `TeamGroup*` types, board scopes); `internal/proto/team.go` (`TeamJoinSpec.Group`, `TeamJoinResult.Group`, `TeamSessionInfo.Group`, `TeamRosterResult.Group/GroupChannels`); `internal/proto/teamboard.go` (`TeamBoardArgs.Scope/Group`, `TeamBoardSession.Group`, `TeamBoardResult.Scope/Group/Groups`)
- `internal/team/groupwire.go` (hub wire), `internal/team/wire.go` (`JoinArgs/JoinResult.Group`, `BoardSession.Group`, `BoardArgs.Scope/Group`, `BoardResult.Scope/Group/Groups`)
- `internal/team/testdata/statements.json`: additions only (3 keys, 6 group statements, 1 invalid, `group_ledger` section)
- `AGENTS.md`: `internal/team` contract row and a Groups note in the team channels paragraph

## Why
José's requirement: per-group board and communication, self-service join/leave/create without admin signatures, admin whole-team view.

## Decisions taken here (reversible, flagged to the coordinator)
- Implicit channel per group; groups and channels share a namespace.
- `group_approve` has `decision approve|deny`; team admins may approve any group.
- Roster-declared members/owners cannot leave via the ledger.
- Head-based fold; `members[].since` for replay protection after re-add.

## Verification
gofmt clean, `go vet ./...`, `go test -race ./internal/team/... ./internal/proto/...` pass; vectors regenerated with `AGENTD_WRITE_VECTORS=1` and checked by `TestVectors` (existing entries byte-identical).
