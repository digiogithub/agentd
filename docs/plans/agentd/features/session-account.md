---
created_at: 2026-12-26T22:23:19.576250205Z
updated_at: 2026-12-26T22:23:19.576250205Z
tags:
    - feature
    - agentd
    - daemon
    - desktop
---
# Feature: session account (which profile an agent runs under)

Date: 2026-12-26. Story AGED-US-0088 (daemon + desktop); mobile AGED-US-0089 delegated to claude@agentd-app (brief #6456 + palette addendum). Plan [[agentd/plans/session-account_plan.md]]. Builds on [[agentd/fixes/chat-transcript-wrapper-config-dir.md]].

## What changed
- Daemon detects per session the account (harness profile) and reports `SessionInfo.account {id, label?, color?, source}` + event `session.account`.
- Layers: label `agentd.account` > marker vars in the process tree env (`CMA_ACTIVE_PROFILE`, `AGENTD_ACCOUNT`) > config dir vars (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`: `.../profiles/<id>`, `.claude-x`, default dir = none) > `--profile X` before `--`.
- cma needed no change: it already exports `CMA_ACTIVE_PROFILE` (non-secret) for config-dir and token profiles.
- Config `[accounts]` env/dirs/argv_flags + `[accounts.<id>]` match/label/color; secret-looking var names refused.
- Refresh: 3 s after session.started, sweep 10 s (one /proc scan per sweep), on label change, on first ls/info.
- Desktop: chip + 4 px stripe on agent cards, group mode `Perfil`, account filter chips, header chip + 8 % tint, 2 px terminal border; colour = configured or FNV-1a(id) % 8 hue palette (`kit.AccountColor`).

## Files & symbols
- internal/config/accounts.go (AccountsConfig, UnmarshalTOML, Resolve, ValidAccountID), accounts_test.go; config.go field `Accounts`.
- internal/proto/account.go (SessionAccount, AccountData, sources), proto.go (SessionInfo.Account, EvSessionAccount).
- internal/daemon/account.go (detectAccount, dirAccountID, refreshAccount, accountOf, startAccounts), procenv_linux/other.go (procChildren, descendantsIn, procEnvValues), handlers.go (info wraps infoOf), meta.go (refresh on label), server.go (entry.account), events.go (known kind); tests account_internal_test.go, account_test.go.
- Desktop: core/monitor.go (event), kit/account.go, app/account.go, app/agents/accounts.go + agents.go/projects.go, app/prefs.go GroupAccount, app/session/session.go + terminal.go, backend/fake seeds.
- Docs: AGENTS.md (Session account, event list, desktop bullet), README section, internal/desktopui/README.md.

## Why
José runs claude under several cma profiles and could not tell from the apps which account each remote agent uses.

## Verified
gofmt/vet clean; go test -race internal/daemon, config, proto, client, cmd/agentd; go test internal/desktopui/...; e2e test runs a session with `CMA_ACTIVE_PROFILE` set only in a descendant process and gets the event with source env.
