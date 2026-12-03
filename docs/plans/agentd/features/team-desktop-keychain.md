---
created_at: 2026-12-03T06:13:21.527386265Z
updated_at: 2026-12-03T06:13:21.527386265Z
---
# Desktop device key in the OS keychain (AGED-US-0067)

Decided by José 2026-12-03 (agentd ask #2528). Follows [[agentd/features/team-desktop-admin]] and [[agentd/features/team-desktop-ask-cards]]; plan [[agentd/plans/team-channels_plan]].

## What changed
- `internal/desktopui/devicekey/keyring.go`: `Keyring` store (github.com/zalando/go-keyring v0.2.8; service `agentd-desktop`, account `team-device-key`, same PKCS#8 PEM as the file), `Default(dir) Store` (probe with Get: ErrNotFound = available), `Located{Backend() (kind, reason)}`, `BackendKeychain|BackendFile`.
- Migration: keychain empty + valid `team_device_key.pem` → Set, read back, compare, then remove the file; keychain key wins over a leftover file (file untouched); invalid file never migrated nor removed. No keychain (headless Linux without Secret Service) → File store with reason.
- cmd/agentd-desktop uses `devicekey.Default`; Ajustes > Equipos shows where the key lives.
- AGENTS.md pinned deps (go-keyring + godbus/dbus/v5 + danieljoos/wincred, desktop only), devicekey row, desktop device-key line; `go list -deps ./cmd/agentd` excludes go-keyring/godbus.

## Verification
Sonnet subagent; coordinator: gofmt, build, `go vet ./...`, `go test -race ./internal/desktopui/... ./cmd/agentd-desktop/` ok (tests use keyring.MockInit/MockInitWithError, never the real keychain); CGO_ENABLED=0 linux/darwin ok; windows desktop build fails on HEAD already (client.go Setsid, remote/local.go Setpgid/Kill), Windows is out of scope.
