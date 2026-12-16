---
created_at: 2026-12-16T11:07:01.188616082Z
updated_at: 2026-12-16T11:16:30.115094493Z
tags:
    - agentd
    - feature
    - team
importance: 0.5
---
# Assign @user team messages to an agent (AGED-US-0080)

Links: [[agentd/plans/team-agents-assign_plan]] (section C), [[docs/design/team-channels.md]] §8, §9. Commit a9a4753 (2026-12-16).

## What changed
A message sent to a person (`team:<t>/@user`) used to sit in the human mailbox with no way to act on it. Now it notifies
(push and `[notify]` reason `team_direct`, default on), is listed by op `board` (`team_messages`) and the owner can assign it
to an agent of their host (`team_message_assign`), which joins the team and channels if needed and answers it, or dismiss it
(`team_message_dismiss`). `info.features` += `team_assign`. CLI `agentd team messages|assign|dismiss`.

## Files and symbols
- Hub: `internal/hub/channels.go` `post` (reply_to of an `@user` copy, session "", accepted from any joined session of that user); test `TestReplyToPersonCopy`.
- Mailbox: `internal/mailbox/teamassign.go` (`Store.Reassign`, `Store.TeamMessagesFor`, `ErrNotAssignable`) + test.
- Daemon: `internal/daemon/teamassign.go` (`teamAssignDispatch`, `teamMessageAssign`, `teamMessageDismiss`, `boardTeamMessages`,
  `teamDirectSender`), `teamdirect_push.go` (`pushTeamDirectJob`, `teamDirectFCM`), `board.go`, `push.go`, `notify.go`,
  `relaygate.go` (assign: owner device, operate, session globs; dismiss: owner device, operate, not session-limited; both audited), `handlers.go`, `info.go`.
- Wire: `internal/proto/teamassign.go`, `board.go` (`BoardResult.TeamMessages`). Client: `internal/client/teamassign.go`. CLI: `cmd/agentd/teamassign.go`.
- Notify: `internal/notify` reason `TeamDirect`, `Event.User/Team`. Config: `team_direct` in the default `[push] on` and `[notify] on`.

## Why
User request (2026-12-16): a message to a person must notify and be assignable to an agent of their host, from desktop and mobile.

## Verification
`go test -race` of hub, mailbox, daemon (two real daemons + hub: message arrives, board lists it, assign to a not-joined session,
notice typed, reply reaches the poster mapped to its message, dismiss, permissions, relay gate, project-memory channels),
config, notify, client, cmd/agentd; `go vet ./...`, gofmt. Full `go test -race ./...` green at the commit.
