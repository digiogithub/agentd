---
created_at: 2026-12-04T16:41:48.320434676Z
updated_at: 2026-12-04T16:41:48.320434676Z
tags:
    - agentd
    - feature
    - config
---
# Ops config_get / config_set (daemon side) — 2026-12-04

Phase 1 of [[desktop-team-config_plan]]. Wire contract: `internal/proto/config.go` (unchanged).

## What changed
- `internal/config/edit.go`: text editor of config.toml for the managed tables [relay], [push], [team.<name>].
  `scanHeaders` (small lexer: strings, multi-line strings, comments, multi-line arrays/inline tables) splits
  the file into tables; `RewriteTables(doc, TableEdit)` replaces edited blocks (trailing blank/comment lines of a
  block are kept, they usually describe the next table), appends missing ones, refuses keys of an edited table
  defined elsewhere (dotted keys, inline tables, sub-tables) and verifies that every other key decodes exactly
  as before (`reflect.DeepEqual` of decoded maps). `EditFile(path, e)`: validate (`TableEdit.Validate`, same rules
  as Load), write temp in same dir with old mode (0600 new; dir 0700), `Load` it, check the edited tables read back
  (`SameRelay/SamePush/SameTeam(s)`), backup `config.toml.bak` (0600, `WritePrivateFile`), rename.
  Structural refusals wrap `ErrUnmanageable`. Helpers: `WritePrivateFile`, `CheckJoinTokenFile`, `ExpandHome`,
  `PushReasons`, `TeamConfig.WithDefaults`.
- `internal/daemon/configedit.go`: `configGetOp`, `configSetOp`, `configView`, `configAllowed`, `checkPushCredentials`;
  `Server.ConfigFile` (main sets `cfg.Path`), `Server.configMu`. ApplyNeeded compares file vs `s.Cfg`. Join token →
  join_token_file (default `~/.config/agentd/relay-join-token`, 0600); push credentials validated with
  `push.ParseCredentials` and written 0600 to credentials_file; symlink destinations refused. Errors: invalid
  (validation), conflict (`ErrUnmanageable` / current file does not load), forbidden, internal. daemon.log `config_set`
  info line names sections only.
- `relaygate.go`: config_get/config_set for owner devices, admin scope, not session-limited; config_set with
  relay/join_token/clear_inline_join_token forbidden; config_set relay-audited. `handlers.go` dispatch;
  `info.go` adds `proto.FeatureConfigEdit`.

## Why
Desktop Ajustes > Configuración del host edits relay/push/team settings ([[push-fcm_plan]], [[relay_plan]]).

## Verified
`go vet` config/daemon/proto clean, gofmt clean; tests `internal/config/edit_test.go`,
`internal/daemon/configedit_internal_test.go`, `TestConfigOpsOverSocket` (info_test.go); `go test -race ./internal/config ./internal/daemon`.
