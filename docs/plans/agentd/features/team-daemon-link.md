---
created_at: 2026-12-02T22:47:55.6071466Z
updated_at: 2026-12-02T22:47:55.6071466Z
---
# Daemon team link F1 (AGED-US-0055)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §7, §15, §16.1. Builds on [[agentd/features/team-hub-server]], [[agentd/features/team-core]], [[agentd/features/team-config-state]]. Date 2026-12-02. Not committed yet.

## What changed
- internal/daemon/team.go: link manager (one goroutine per linked team, relayclient connect with the daemon relay X25519 key, backoff 1-60 s, hello → accept rosters in order (more loop ≤64) → subscribe; roster/member.changed/resync/bye handling; state online|pending|offline|connecting|paused, roster-based). Started after startRelay, stopped after stopPush (also in upgrade); not in the handoff (re-reads link.json/roster.json).
- internal/daemon/teamops.go: ops team_status, team_join_link, team_members, team_invite, team_pending, team_roster_propose (verified locally first), team_device_add, team_pause/team_resume (extra, flag file `$STATE/team/<name>/paused`). Socket humans; relay owner devices scope ≥ operate not session-limited; admin checks from the roster. Hub error codes mapped.
- Bus events team.status, team.roster (humans only, never sessions). relayGate + audit list updated.
- internal/proto/team.go, internal/client Team* methods, cmd/agentd/team.go (join, status, members, invite with QR, pending, pause, resume).
- Bootstrap TOFU: without genesis in the link, the first v1 is trusted only if validly self-signed by an admin device and lists this daemon's host key as admin; its hash is then stored in link.json.

## Verification
Opus subagent; coordinator re-ran gofmt, `go vet ./...`, `go test -race ./...`: all pass except TestChatFromClaudeTranscript, which also fails on a clean HEAD worktree (pre-existing, from the op chat change, unrelated). E2E TestTeamWithRealHub (real hub through in-process relay) passes. agentd binary still has 0 MyGo deps.
