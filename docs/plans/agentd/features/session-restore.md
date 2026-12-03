---
created_at: 2026-12-03T22:34:28.54630153Z
updated_at: 2026-12-03T22:34:28.54630153Z
tags:
    - feature
    - agentd
    - daemon
---
# Session restore after a daemon stop + relay join_token_file (2026-12-03)

## Why
Incident 2026-12-03 23:08 CET: after installing agentd-full 0.16.0 the user ran `systemctl --user restart agentd` twice. KillMode=control-group SIGTERMs every child: 14 claude sessions died (exit 143/137). `reload` (= `agentd daemon upgrade`, [[daemon-upgrade_plan]]) would have kept them. The README sent users to `restart` after adding the relay join token env var.

## What changed
- Commit 53aa4d6 `feat(daemon): session restore after a daemon stop`. On a normal shutdown (not the upgrade handoff), the daemon writes `$STATE/last-sessions.json` (0600, atomic). It contains name, argv, cwd, profile, explicit size, labels, team join and the harness conversation id: claude = transcript basename, codex = session_meta id. No env and no tokens. Merge rule: the new stop wins by name; entries younger than 7 days are kept; a stop with no running sessions keeps the file. Sessions killed by a signal within 15 s before Shutdown (not by op kill) count too. Op `restore {names?, dry_run?}` is for humans only; `info.features` lists `restore`. CLI `agentd restore [NAME...] [--dry-run] [--json]` rewrites the resume argument: claude `--resume <id>` (works through `env -u` / `cma claude --` wrappers), codex `resume <id>`. Files: internal/daemon/restore.go (+test), internal/proto/restore.go, cmd/agentd/restore.go, config.LastSessionsPath; `Server.LastSessionsFile` is set only by daemon.Main.
- Commit b18b8a1 `feat(relay): join_token_file`. `[relay] join_token_file` is a user-owned file with no group/other bits. Precedence: env > file > plain. It is picked up by `reload`, so no restart is needed. Function: `config.RelayConfig.ResolveToken`.
- README: reload keeps sessions; restart/stop end them; then use `agentd restore`.

## Verified
gofmt/vet clean. `go test -race` passes on config, cmd/agentd, proto, client and the daemon's Restore/Resume/Relay tests. In the daemon package only the pre-existing TestChatFromClaudeTranscript fails.

Links: [[relay_plan]], [[team-groups_plan]]