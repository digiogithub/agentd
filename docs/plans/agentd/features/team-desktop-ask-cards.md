---
created_at: 2026-12-02T23:58:44.095425617Z
updated_at: 2026-12-02T23:58:44.095425617Z
---
# Desktop signed cross-ask cards (AGED-US-0059 part B)

Part of [[agentd/plans/team-channels_plan]]. Builds on [[agentd/features/team-cross-ask]], [[agentd/features/team-desktop-admin]] and [[agentd/features/team-desktop-board]]. Date 2026-12-03. Not committed yet.

## What changed
- New `internal/desktopui/teamask` (MyGo-free): `SignReview`, `SignConfirm` (PreReview in pending_owner_pre, StatementHash of the stored review in pending_owner), self-checked with team.CheckReview/CheckConfirm (approvals_require_hw enforced).
- Backend: TeamAsks, TeamAskAnswer, TeamAskConfirm, TeamAskForward; HostAsk{Role, AskInfo}.WaitingForMe(); HostTeam.Asks/AsksErr; decision constants. core signs after fetching the ask fresh and the head roster (team_members + teamadmin.ParseHead); refuses before any op when the device key is not in the roster, belongs to another user, the ask expired or changed, or no key exists (`core.ErrNoDeviceKey`). `core.Options.DeviceKey` wired in cmd/agentd-desktop. Asks refreshed on team.* events while WatchTeams has consumers; reviewer = pending_reviewer, owner = pending_owner_pre + pending_owner.
- UI: cards in Panel "Necesita tu atención" and Equipo > Cuellos de botella ("Esperan tu decisión"); reviewer Aprobar / Pedir cambios / Rechazar + text; owner Confirmar / Rechazar + instruction, pre-approval "Aprobar envío"; Reenviar; inline errors; read only without CapOperate+CapTeam; badge + tile count deduplicated; notifier (reviewer ask, owner answer, owner_first pre-approval) with baseline and mutes.

## Open
- Device key still a 0600 PEM file; OS keychain waits for José (#2528).
- Owner asks in pending_reviewer are not listed (possible follow-up).

## Verification
Sonnet subagent; coordinator: gofmt, `go build ./...`, `go vet` + `go test -race` of internal/desktopui/... and cmd/agentd-desktop ok; agentd still 0 MyGo deps.
