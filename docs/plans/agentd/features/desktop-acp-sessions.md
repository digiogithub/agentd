---
created_at: 2026-12-17T23:02:39.169983182Z
updated_at: 2026-12-17T23:02:39.169983182Z
tags:
    - feature
    - desktop
    - acp
---
# Desktop: ACP sessions (AGED-US-0084), 2026-12-18

Builds on [[agentd/plans/acp-sessions_plan.md]] (section Clients), epic [[AGED-EP-0011]], wire types in internal/proto/acp.go.

## What changed
- backend contract: `LaunchSpec.Mode` (proto.RunModeTerminal|RunModeACP), `Session.Mode` (only "acp" kept) + `Session.ACP()`.
- core: `runMode(spec)` -> RunArgs.Mode (never for TerminalOnly), local and relay launch; `agentdSession` maps SessionInfo.Mode via `sessionMode`.
- newsession: MODO Terminal|ACP for agentd agents only; ACP disabled with reason (no feature `acp`: "El daemon no soporta ACP: actualiza agentd."; harness without acp_available: "<agente> no tiene adaptador ACP en el host."); default from `Settings.LaunchMode`; mode sent explicitly (also terminal) only when the daemon lists `acp`; "Se creará" names the mode.
- app: `Settings.LaunchMode` (`launch_mode`), `LaunchTerminal`/`LaunchACP`, `LaunchModeOrDefault`; Ajustes new section "Agentes" > "Modo de lanzamiento por defecto" (own section: it is about how the agent runs, not chat looks).
- session view: ACP = no Chat/Terminal selector, no Terminal tab (?tab=terminal and SetTab fall back), chat from op chat source acp (`ViewItems`), header `ACP · <agent> <version>`, `Detener` (working) = act interrupt; permissions via the usual option card (act choose).
- agents list: `ACP` pill on rows (`sessionTitle`).
- fake: estudio serves `acp` + harness_bins (claude/codex acp_available, pando not), `SeedACPSession` (claude@agentd, permission open; not in New, called by AGENTD_DESKTOP_FAKE), `SetACP`, Launch honours Mode, Terminal refused for ACP, chat mirrors new view lines.

## Files
internal/desktopui/backend/backend.go, backend/fake/{fake.go,acp.go}, core/{agentd.go,sessions.go,acpmode_internal_test.go}, app/prefs.go, app/newsession/{newsession.go,acp_test.go,newsession_test.go}, app/session/{session.go,chat.go,acp_test.go}, app/settings/{settings.go,settings_test.go}, app/agents/{agents.go,broadcast.go}, cmd/agentd-desktop/main.go, AGENTS.md, internal/desktopui/README.md.

## Daemon expectations
Permission options kind `permission` with allow/deny-like labels for inline Permitir/Denegar; SessionInfo.Mode = "acp"; ACP.Agent for the header; attach refused.

## Verified
gofmt, go vet, `go test ./internal/desktopui/...` green; `go list -deps ./cmd/agentd | grep -c mygo` = 0.
