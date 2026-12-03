---
created_at: 2026-12-03T21:56:02.809356732Z
updated_at: 2026-12-03T22:02:18.555889817Z
tags:
    - agentd
    - feature
    - team
    - groups
    - daemon
importance: 0.5
---
# Team groups: daemon side (AGED-US-0071, 2026-12-03)

Builds on [[agentd/plans/team-groups_plan.md]], design §18 of team-channels, contract [[team-groups-contract]] and core [[team-groups-core]]. Hub side: AGED-US-0070.

## What changed
- Group ledger kept in memory per team link (`teamLink.ledger`, `groups *team.GroupState`, `ledgerLoaded`): full `group_ledger` fetch after every connection (start of `teamAfterConnect`, before joins are re-sent) and on a hub `{type: roster}` group event; incremental sync (`after_lseq`) on entry events with `GroupState.Append` (any error refolds); refold on every accepted roster (`teamAccept`) and on `teamLoad`. A hub answering "unknown op" = empty ledger. Before the first fetch group checks answer `not_ready`.
- Ops `team_groups` (own fold, `self` = this daemon's team user; each group carries `pinned` = roster-listed owners+members, `[]` for ledger groups, from new `team.GroupState.Pinned`), `team_group_statement` (user must be ours, `GroupState.Check(now)` locally, refused statements never reach the hub; audit `group_statement` / `group_statement_refused`, never sig; publishes `team.group`; syncs ledger; prunes), `team_group_ledger` (hub raw entries passthrough). Humans and owner relay devices (operate, not session-limited); sessions forbidden.
- `team_join {group}`: `teamJoinChannels` uses `CheckSessionJoin`; omitted group keeps current, a new group drops the old group's channels; `config.TeamJoin.Group` (joins.json), hub `JoinArgs.Group` (`teamHubJoin`), `SessionInfo.team.group`, `team_roster` `group`/`group_channels`, briefing line "Group: ...".
- `team_leave {group}` (proto `TeamLeaveArgs.Group`, design §18.7 pinned 2026-12-03): the session's current group (else `conflict`) is left alone: its channels go, team-wide stay, hub join re-sent with group empty; none left = full leave.
- Prune (`teamGroupsPrune`): owner no longer member of a session's group → group + its channels removed (team-wide kept; none left = leave), hub join/leave re-sent best effort, `team_notice` "[agentd team group G left] ...", audit `group_pruned`. Runs after group events, own statements, roster accepts and on connect; only with a loaded ledger.
- `team_board` passes `scope`/`group`; bad scope invalid, scope team by non-admin forbidden locally; result scope defaults.
- Push `team_group_request` (`teamgroup_push.go`): to approvers (`GroupState.Approvers`) on `team.group` join pending; key `team/<team>/group/<group>/<user>`; resolved on approve/deny/withdraw or roster change. Config reason added to `config/push.go`.
- relayGate: three ops in the host-wide owner list; `team_group_statement` audited.
- Client: `TeamGroups`, `TeamGroupStatement`, `TeamGroupLedger` (`internal/client/teamgroup.go`).

## Files
internal/daemon/teamgroup.go, teamgroup_push.go, team.go, teamchan.go, teamboard.go, relaygate.go, handlers.go, push.go; internal/config/teamstate.go, push.go; internal/team/groupstate.go (Pinned); internal/proto/teamgroup.go (TeamGroup.Pinned), team.go (TeamLeaveArgs.Group); internal/client/teamgroup.go; tests teamgroup_test.go (fakeHub group ops in team_test.go), teamgroup_push_internal_test.go; docs/design/team-channels.md §18.7/§18.10; AGENTS.md.

## Verification
gofmt clean, go vet ./..., go build ./cmd/agentd; go test -race ./internal/daemon/... (only the known TestChatFromClaudeTranscript failure), ./internal/client, ./internal/config, ./internal/team, ./internal/proto, ./internal/hub pass.
