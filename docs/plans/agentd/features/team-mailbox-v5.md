---
created_at: 2026-12-02T22:15:13.625224443Z
updated_at: 2026-12-02T22:15:13.625224443Z
---
# Mailbox schema v5 and team notice (AGED-US-0056)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §9. Date 2026-12-02. Not committed yet.

## What changed
- Migration v5 (plain ADD COLUMNs, ids/AUTOINCREMENT kept): `messages.origin`, `gid` (partial UNIQUE index
  `messages_gid`), `team_state` (pending|review|sent|failed); table `team_outbox(id → messages ON DELETE CASCADE, team,
  attempts, next_at, last_error)` + index. `Message.Origin/GID/TeamState` (omitempty JSON).
- `internal/mailbox/team.go`: `TeamPrefix`, `OutboxItem`, `EnqueueTeam` (sender copy `delivered`, gid NULL until
  `SetTeamGID`), `SetTeamGID`, `DueTeam` (limit<=0 → 100), `MarkTeamSent` (deletes outbox row), `MarkTeamAttempt`,
  `MarkTeamFailed`, `ReviewTeam` ("dropped by owner"), `InsertTeamInbound` (dedupe on gid, returns existing + false;
  requires gid; kind "" or question; reply_to must exist locally → the daemon must map remote replies to local ids).
- `internal/delivery/format.go`: `FormatTeamNotice(m, from, channel, profile)` (same inline/pointer/sanitize rules as
  `FormatNotice`, shared helper); not yet wired into the loop.

## Verification
Sonnet subagent; re-verified: gofmt clean, vet, `go test -race ./internal/mailbox/ ./internal/delivery/` ok, `go build ./...` ok.
