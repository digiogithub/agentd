---
created_at: 2026-12-02T22:14:00.167594517Z
updated_at: 2026-12-02T22:14:00.167594517Z
---
# Team config and local state (AGED-US-0053)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §15. Date 2026-12-02. Not committed yet.

## What changed
- `[team.<name>]` tables: `Config.Team map[string]TeamConfig` (`Enabled *bool` default true via `IsEnabled()`,
  `Delivery` mentions|digest|all, `Outbound` auto|review, `DigestInterval` (config `Duration`, default 30m, min 1m),
  `SecretPatterns` (must compile)). `ValidTeamName` ([a-z0-9._-]{1,64}). Validation in `config.init()`.
- Paths: `TeamRootDir()` = `<state>/team`, `TeamDir(name)` (rejects invalid names), `LinkFile`, `RosterFile`, `JoinsFile`.
- Stores (0600 files, 0700 dirs, temp + fsync + rename + dir fsync, `checkPrivateDir/File` on read):
  `TeamLink` (link.json), opaque roster JSON (roster.json; `internal/team` owns semantics), `TeamJoinsFile` (joins.json).

## Files
internal/config/team.go, teamstate.go, team_test.go; config.go and paths.go (small edits).

## Verification
Sonnet subagent; re-verified by the coordinator: gofmt clean, `go vet ./internal/config/`, `go test -race ./internal/config/` ok.
