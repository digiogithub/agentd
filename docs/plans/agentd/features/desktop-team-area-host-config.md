---
created_at: 2026-12-04T16:48:05.26389268Z
updated_at: 2026-12-04T16:48:05.26389268Z
---
# Desktop Equipo area, access requests, host config editing (2026-12-04)

Implements [[desktop-team-config_plan]]; continues [[desktop-team-ux-0.17.3]] and [[team-groups-desktop]]. Daemon side: [[config-edit-ops]].

## What changed
- Daemon ops `config_get`/`config_set` (aa847fb): edit [relay], [push], [team.*] of config.toml by table splice (internal/config/edit.go RewriteTables/EditFile), backup config.toml.bak, validated load before rename; secrets never returned (join token -> join_token_file 0600, push credentials validated + 0600). Relay devices (owner admin, not session-limited) only push/team. Feature `config_edit`.
- Desktop (7f61695): sidebar area `Equipo` (/team, above Ajustes, Area.Visible = HasTeams, badge TeamAttention); access-request notifier (Settings.NotifyTeamPending) + Panel card "Solicitud de acceso" -> Revisar; Ajustes > Configuración del host (app/hostconfig, /settings/config) with Relay/Push/Equipos cards, push credentials drop zone (Context.OnFileDrop from window) or Examinar, apply via op upgrade (Backend.ApplyConfig, local/SSH only). backend: ConfigGet/ConfigSet/ApplyConfig, CapConfig, ErrConfigUnsupported; core/config.go; fake/config.go.
- Docs (AGENTS.md "Config editing" + desktop bullet, READMEs).

## Why
José 2026-12-04: simpler team management via a sidebar icon, detect join requests to validate them, edit relay/push/team TOML from the desktop, drag & drop / browse push credentials.

## Verified
gofmt clean, go vet ./... clean, go test -race ./internal/config ./internal/daemon (only the known local TestChatFromClaudeTranscript fails), go test -race ./internal/desktopui/... ok, go list -deps ./cmd/agentd | grep -c mygo = 0, screenshots of /team and /settings/config with the fake backend (AGENTD_DESKTOP_CAPTURE). Not tested end to end against a live daemon.