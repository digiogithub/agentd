---
created_at: 2026-12-03T06:09:40.067010826Z
updated_at: 2026-12-03T06:09:40.067010826Z
---
# Team channels committed locally (2026-12-03)

Closes [[agentd/plans/team-channels_plan]] (epic AGED-EP-0008). José answered agentd ask #2527 on 2026-12-03: local commits per story, no push.

## What changed
- 11 local commits on main (49753fc..70d93c8), split by component in dependency order (docs/backlog, proto, team+auditlog, config, mailbox+delivery, hub, client, daemon, CLI+MCP, desktop, AGENTS.md/README/release) instead of strictly one per story: ~40 shared files (handlers.go, relaygate.go, team/wire.go, desktop backend.go…) carry hunks of several stories, so a per-story split would need hunk surgery. Each commit body lists the story ids it contains. Every commit was checked in a clean worktree with `go build ./...` and `go vet ./...`.
- 91e10da test(daemon): TestPurgeOlderThanUsesDaemonClock fixed (fake clock caught up with the real time elapsed during server start; store stamps created_at with real time). Applied on the coordinator's recommendation (question not answered; assumption).
- Not pushed. Desktop device key stays a 0600 PEM file (keychain question #2528 unanswered: recommendation kept).
- agentd-app committed its side separately (8b63211, 1.16.0+38, local only).

## Verification
Full `go test -race ./...` green on the committed tree before splitting (skips: TestChatFromClaudeTranscript, pre-existing on clean HEAD); purge tests -race -count=3 ok after the fix.
