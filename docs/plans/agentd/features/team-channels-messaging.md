---
created_at: 2026-12-02T23:22:47.162636997Z
updated_at: 2026-12-02T23:22:47.162636997Z
---
# Team channels messaging (AGED-US-0057)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §8, §9, §11, §14, §16. Builds on [[agentd/features/team-daemon-link]], [[agentd/features/team-hub-server]], [[agentd/features/team-mailbox-v5]]. Date 2026-12-03. Not committed yet.

## What changed
- Hub (schema v2: joins, msgs, posts): ops join/leave, post (namespace, caps, channel ACL, frozen, dedupe 24 h, 30/min/session, 300/min/user, loop guard >20 copies/10 min pauses the pair 10 min), ack {seqs}, pending_msgs {after_seq} (500 per page); copies `h<epoch>-<seq>` persisted until acked; reply_to translated to the poster's gid; events msg (MsgEvent) and loop.paused; hourly retention purge.
- Daemon: team_join/team_leave (humans/owner devices, one team per session, persisted joins.json, re-sent on reconnect, left on exit/rm), briefing local message, run {team} / CLI --team; send to team: from joined sessions with caps + secret filter (internal/team/secret.go) + outbox (review mode, worker 1 s tick, backoff 2 s→5 min, TTL 24 h, hub refusal fails at once); inbound dedupe/ack, delivery modes all/mentions/digest, @user → human mailbox, self-heal leave; team_outbox/team_outbox_review; team_roster op; team_status host_key/host_label; SessionInfo.team; bus events team.outbox, team.loop. Mailbox schema v6 (`channel`); wire Message gains origin/channel/team_state. FormatTeamNotice wired in the delivery loop.
- MCP: agentd_team_send, agentd_team_roster. CLI: team add/rm/outbox/approve/drop, run --team.
- Fixed F1 bug: outbox/joins/pending fetch never started when the daemon became listed via a roster event (genesis path); now afterConnect runs once per connection when online.

## Verification
Opus subagent; coordinator re-ran gofmt, `go vet ./...`, `go test -race -skip TestChatFromClaudeTranscript ./...` all ok (that test fails on clean HEAD too). TestTeamChannelsTwoDaemons (real hub, two daemons) passes. agentd 0 MyGo deps.
