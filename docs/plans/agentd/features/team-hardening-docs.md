---
created_at: 2026-12-03T00:46:29.681664245Z
updated_at: 2026-12-03T00:46:29.681664245Z
---
# Team hardening, docs and release (AGED-US-0063)

Part of [[agentd/plans/team-channels_plan]], design [[design/team-channels]] §14 (pinned by implementation). Closes epic AGED-EP-0008 together with [[agentd/features/team-leases]], [[agentd/features/team-cross-ask]], [[agentd/features/team-desktop-ask-cards]]. Date 2026-12-03. Not committed yet.

## Hardening (Sonnet subagent)
- New `internal/auditlog` (Open/Write/Verify/VerifyEach), shared by hub (`internal/hub/audit.go` now an alias) and daemon `$STATE/team/audit.log` (fixed: chain broke after rotation + restart; review/confirm texts were audited in clear, now `team.TextHash`).
- CLI `agentd team audit verify [TEAM]`, `agentd-hub audit verify --state DIR`.
- Tests added for hub retention (messages, closed asks, ended leases; open asks never purged), outbox queuing while paused + flush on resume, `[team.x] enabled = false`, frozen channel end to end; `team_roster` gained `frozen_channels`.
- Logs grepped: clean.

## Docs/release (Sonnet subagent)
- AGENTS.md: toolchain (agentd-hub), package rows (team, auditlog, hub, hubstore, cmd/agentd-hub, desktop devicekey/teamadmin/teamask) and updated rows, paths, Key behaviours "Team channels" (+ hardening paragraph written by the coordinator), ops, MCP tools, desktop section.
- README "Team channels" section (commands checked against the built CLI by the coordinator).
- Release: linux job builds `agentd-hub_<v>_linux_<arch>.tar.gz` (binary, README, LICENSE, `packaging/agentd-hub.service`), in SHA256SUMS; docs/release.md table.

## Verification
Coordinator: gofmt, build, `go vet ./...`, full `go test -race ./...` ok, skipping two pre-existing failures that also fail on clean HEAD: TestChatFromClaudeTranscript and TestPurgeOlderThanUsesDaemonClock (timing: fake clock created before the ~1.5 s server start, only 1 s of slack). agentd 0 MyGo deps.
