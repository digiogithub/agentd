---
created_at: 2026-12-21T22:53:25.453943074Z
updated_at: 2026-12-21T22:53:25.453943074Z
tags:
    - feature
    - agentd
    - approval
---
# Typed approval transport (SEN-US-0099)

Part of [[agentd/plans/approval-transport_plan]]; contract [[design/api/approvals]] (`docs/design/api/approvals.md`). Consumer stories: alchemai-sentinel SEN-US-0099 (broker, `sentinel` client), agentd-app (phone card that answers). Date 2026-12-21. Committed locally, not pushed, not released.

## What changed
- agentd carries an opaque approval request (envelope, JSON object <= 128 KiB, byte for byte) from an agent session to the owner's app and the app's opaque response (<= 16 KiB) back to the requester. Never parsed, logged or typed into a terminal; memory only.
- Ops `approval_submit` (sessions), `approval_wait` (long poll <= 300 s), `approval_cancel`, `approvals` (humans/owner devices operate+, envelope included), `approval_answer` (humans/owner devices operate+, never sessions). States pending/answered/expired/cancelled; per-record expiry timer; session exit/rm cancels; closed records dropped after 10 min. Limits 4 pending, 20 submits/10 min per session.
- Event `approval.changed {id, state, reason?}` (requester sees only its own); `board.approvals[]`; `info.features` `approval`.
- Push reason `approval` in default `[push] on`: ids only, one push per id, `resolved` for data tokens on close.
- CLI `agentd approval request|wait|cancel|ls|answer`, JSON on stdout, exit 0/3/4/5/2/1.
- Desktop Panel: read-only card "Aprobación pendiente … apruébala en tu móvil", counted in AttentionCount, notifier; host config label for the new push reason.

## Files & symbols
- `internal/proto/approval.go` (types, limits, `FeatureApproval`, `EvApprovalChanged`, `PushApproval`), `internal/proto/board.go` (`BoardResult.Approvals`).
- `internal/daemon/approval.go` (`approvalStore`, `approvalSubmit/Wait/Cancel/List/Answer`, `approvalsSessionGone`, `boardApprovals`, `approvalOp`), `approval_push.go` (`pushApprovalJob`, `resolveApproval`, `approvalMessage`), `push.go` (job field `approval`, debounce key), `handlers.go` (dispatch, longer timeout), `events.go`, `relaygate.go`, `board.go`, `info.go`, `upgrade.go` (`watchExit`), `server.go`.
- `internal/config/push.go`, `edit.go` (`DefaultPushOn`, `PushReasons`).
- `internal/client/approval.go`; `cmd/agentd/approval.go`, `main.go`.
- Desktop: `internal/desktopui/app/panel/approvals.go`, `model.go`, `panel.go`, `app/notify.go`, `backend/fake/board.go` (`SeedApproval`), `fake/config.go`, `app/hostconfig/hostconfig.go`.
- Docs: `docs/design/api/approvals.md`, AGENTS.md ("Typed approvals", ops, events, relay gate, push default, desktop Panel), README.md, `internal/desktopui/README.md`.

## Why
alchemai-sentinel needs a courier between its broker (another unix user, verifies an ES256 device signature) and the phone for time-limited secret grants; agentd must not judge or hold secrets.

## Verification
- `go vet ./...`, gofmt clean; `go test -race ./internal/daemon ./internal/proto ./internal/client ./cmd/agentd` ok; `go test ./...` ok after the config test updates.
- New tests: `internal/daemon/approval_test.go` (lifecycle, byte-for-byte envelope/response, permissions, expiry, cancel, session exit, limits, relay devices view/guest/globs), `approval_push_internal_test.go`, `cmd/agentd/approval_test.go`, desktop `app/panel/approvals_test.go`, `TestNotifierApprovals`.
- `go list -deps ./cmd/agentd | grep -c mygo` = 0.
- Not verified: real FCM delivery, agentd-app card, end to end with the real broker, behaviour on a live daemon (not restarted by request).
