---
created_at: 2026-12-02T23:49:52.22883094Z
updated_at: 2026-12-02T23:49:52.22883094Z
---
# Team cross ask with double validation (AGED-US-0058)

Part of [[agentd/plans/team-channels_plan]], design [[design/team-channels]] §8, §10, §16.1. Builds on [[agentd/features/team-channels-messaging]] and [[agentd/features/team-core]]. Date 2026-12-03. Not committed yet.

## What changed
- Hub (`internal/hub/asks.go`, `internal/hubstore/asks.go`, schema v3 `asks`): ops ask, ask_answer, ask_confirm, ask_cancel, asks. Ask id `a`+16 hex, gid dedupe per user, cap `ask` required, separation of duties (owner never reviewer), rate limits (10/h per agent, 20/24 h per reviewer from one owner), ask_ttl, owner_first (`pending_owner_pre`), approvals_require_hw. Every review/confirm statement field checked against the stored ask; confirm's review hash must equal StatementHash of the stored review. Events ask.created/answered/confirmed/rejected (new)/cancelled/expired carry no text; reviewer view blanks confirm_text and pre_text. 30 s expiry sweep, cancel on session leave/prune, owner removal, no reviewer left; retention purge; audit with hashes only.
- Daemon (`internal/daemon/teamask.go`, `teamask_push.go`): `team_ask` (sessions only; joined with cap ask; link online else not_ready; secret filter; local question record in the mailbox, never injected; named task -> blocked "waiting for @x", back to in_progress on delivery). Human ops team_asks (raw AskInfo passthrough), team_ask_answer, team_ask_confirm, team_ask_forward (keeps the local id, no cancel notice). Delivery only after `team.VerifyAsk` + binding to the local record (qhash, roster, signatures pre/review/confirm, hw policy, state consistency, identical question); stored as reply kind `team_answer`, gid `<ask>/<state>`. Notice: reviewer text marked untrusted, owner decision marked as the owner's; strconv.Quote. Verify failure: nothing injected, audit `ask_verify_failed`, bus `team.ask` state verify_failed. Bus `team.ask {team, ask, state, role}` humans only. Push reasons team_ask / team_confirm (data only, no text), not in default `on`.
- MCP `agentd_team_ask`; CLI `agentd ask --team --to`, `agentd team asks`.
- Decisions: agent task origin unchanged; asks not queued while offline; ask.rejected new kind; pre_text in AskInfo.

## Verification
Opus subagent. Coordinator: gofmt clean, `go build ./...`, `go vet ./...`, full `go test -race -skip TestChatFromClaudeTranscript ./...` ok (incl. TestTeamAskDoubleValidation, TestTeamAskOwnerFirst with real hub + two daemons); agentd links 0 MyGo.
