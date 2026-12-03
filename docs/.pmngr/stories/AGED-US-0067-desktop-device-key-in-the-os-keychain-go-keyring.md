---
id: AGED-US-0067
type: story
title: Desktop device key in the OS keychain (go-keyring)
status: done
priority: medium
parent: AGED-EP-0008
author: mcp
labels: [team, desktop, model:sonnet]
created: 2026-12-03T06:10:19Z
updated: 2026-12-03T06:13:21Z
started: 2026-12-03T06:10:19Z
closed: 2026-12-03T06:13:21Z
---

## Description
José decided 2026-12-03 (agentd ask #2528): store the agentd-desktop team device key (P-256) in the OS keychain with github.com/zalando/go-keyring, in its own story. Today it is a 0600 PEM file (`devicekey.File`, `team_device_key.pem`).

Scope:
- `devicekey.Keyring` store (service `agentd-desktop`), selected by default in cmd/agentd-desktop; falls back to the file store when no keychain is available (headless Linux without Secret Service), with a visible note in Ajustes > Equipos.
- One-time migration of an existing PEM file into the keychain (read back, then remove the file).
- Desktop only: `go list -deps ./cmd/agentd` must not include go-keyring. AGENTS.md pinned deps + desktop section updated.

## Acceptance Criteria
- Tests with keyring.MockInit (create, load, migrate, fallback).
- Builds with CGO_ENABLED=0 on linux/darwin/windows.
