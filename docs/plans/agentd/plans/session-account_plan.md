# Plan: session account (which profile an agent runs under)

Date: 2026-12-26. Stories: AGED-US-0088 (daemon + desktop), AGED-US-0089 (mobile, agentd-app).
Builds on [[agentd/fixes/chat-transcript-wrapper-config-dir.md]] (the daemon already reads
`CLAUDE_CONFIG_DIR` from the session's process tree) and [[agentd/features/session-restore.md]].

## Goal
The human runs the same harness under several accounts (cma profiles `default`, `trabajo`; another
`CODEX_HOME`...). Every client must show, per agent, which account it uses: a coloured stripe + chip.
The daemon detects it; clients only paint.

## Contract
`SessionInfo.account` = `{id, label?, color?, source}` (omitted when unknown). `source` =
`label|env|dir|argv`. `id` charset `[A-Za-z0-9._-]{1,64}` (sanitized). Event `session.account {account}`
(nil = unknown) when it changes. Never paths, emails, organizations or env values beyond the id/label.

## Detection (first layer that answers wins)
1. Label `agentd.account` on the session (manual or set by a launcher script).
2. Marker env vars read from the session's process tree (`/proc/<pid>/environ`, child + up to 64
   descendants, nearest first): default `CMA_ACTIVE_PROFILE` (cma already exports it, also for token profiles that share a config dir), `AGENTD_ACCOUNT`. Then the session spec env. Labels come only from `[accounts.<id>]`.
3. Config dir vars (default `CLAUDE_CONFIG_DIR`, `CODEX_HOME`), same lookup: id = `<id>` when the path is
   `.../profiles/<id>`; `x` for a base name `.claude-x` / `.codex-x`; else the base name without a
   leading dot. The harness default dir (`~/.claude`, `~/.codex`) is NOT reported (no var = no account).
4. argv flags (default `--profile`, `--profile=X`) of the session command.
5. Nothing: no account.
Config `[accounts]`: `env`, `dirs`, `argv_flags` (override the lists; `[]` disables a layer);
`[accounts.<id>]`: `match` (ids or `~`-paths/globs of the config dir that map to this id), `label`,
`color` (`#RRGGBB`). Unknown ids get no colour (clients hash the id into their palette).

## Safety
Only named variables are read (never tokens/keys); values never logged; relay devices get the same
struct (no path). Linux only for layers 2-3 from the process tree (other OS: spec env, label, argv).

## Refresh
3 s after `session.started`, every 10 s for running sessions (one /proc scan per sweep), on `label`
changes and on first use. Not saved for restore or upgrade: recomputed.

## Phases
1. `internal/config/accounts.go` (parse, defaults, match) + tests.
2. `internal/daemon/account.go`: detection (pure func over env lookups + argv), cache in entry,
   refresh, event, SessionInfo + tests with fake env readers.
3. Docs: AGENTS.md (contract + config), README, KB feature doc.
4. Desktop: chip + stripe in agents list, session header tint, terminal border, group "Perfil",
   filter; colour from account or hash (`kit`). apptest on the fake backend.
5. Mobile (agentd-app agent): same rendering, push title suffix later.
6. cma: nothing to do, it exports `CMA_ACTIVE_PROFILE` (non-secret) to the claude it runs, and a `cma switch` relaunch updates it.

## Verification
go vet/gofmt, `go test -race ./internal/daemon ./internal/config`, desktop apptest, isolated e2e
with `env CMA_ACTIVE_PROFILE=trabajo sh`.
