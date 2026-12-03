---
created_at: 2026-12-02T23:33:44.240753479Z
updated_at: 2026-12-02T23:33:44.240753479Z
---
# Team board (AGED-US-0060)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §13, §16.1. Builds on [[agentd/features/team-channels-messaging]]. Date 2026-12-03. Not committed yet.

## What changed
- Hub schema v4 board_sessions; ops publish {sessions} → {accepted} (only sessions joined with cap board; sanitized, ≤50 tasks) and board {since_digest?} → {members[{user, display, sessions[{name, status, attention, turn, tasks, counts, channels, updated_at}]}], asks[{ask, from, to, state, age}], leases[], digest, not_modified?}; per-viewer digest; event board.changed debounced 500 ms per member; boardGC on leave/cap loss/removal. Visibility: admins all; others own sessions + sessions in readable channels.
- Daemon: publish on reconnect, join/leave/session end and 1 s after task/status/attention/session events (never preview/cwd/title/screen; task notes do go out); op team_board (humans, owner relay devices ≥ operate); bus event team.board; CLI agentd team board.

## Caveats
- Asks on the board read the asks table generically; integration with the real asks code (0058) to be verified when it lands.
- First board right after a join may show status starting.

## Verification
Sonnet subagent; coordinator re-ran gofmt, build, `go test -race` hub/hubstore and TestTeamBoard* in daemon: ok.
