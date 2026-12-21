---
created_at: 2026-12-21T22:53:25.491416245Z
updated_at: 2026-12-21T23:00:14.774797848Z
tags:
    - feature
    - agentd
    - approval
importance: 0.5
---
# Typed approval transport (SEN-US-0099)

Part of [[agentd/plans/approval-transport_plan]]; contract [[design/api/approvals]] (`docs/design/api/approvals.md`). Consumer stories: alchemai-sentinel SEN-US-0099 (broker, `sentinel` client), agentd-app (phone card that answers). Date 2026-12-21. Committed locally (3a2cd7d + revision 2), not pushed, not released.

## What changed
- agentd carries an opaque approval request (envelope, JSON object <= 128 KiB, byte for byte) from a requester to the owner's app and the app's opaque response (<= 32 KiB) back to the requester. Never parsed, logged or typed into a terminal; memory only.
- Requester = a running session or a local human (socket or SSH); never a relay device. Record fields `requester` (session or `human:<user>`) and `session` (only for sessions). Limits per requester: 4 pending, 20 submits/10 min.
- Ops `approval_submit`, `approval_wait` (long poll <= 300 s), `approval_cancel`, `approvals` (humans/owner devices operate+, envelope included; human-requested records only for devices not limited to sessions), `approval_answer` (humans/owner devices operate+, never sessions). States pending/answered/expired/cancelled; per-record expiry timer; session exit/rm cancels a session's records; closed records dropped after 10 min.
- Event `approval.changed {id, requester, state, reason?}` (session requester sees only its own); `board.approvals[{id, requester, session?, ...}]`; `info.features` `approval`.
- Push reason `approval` in default `[push] on`: ids only (`requester`, `session?`), one push per id, title `Aprobación pendiente` for a human requester, `resolved` for data tokens on close.
- CLI `agentd approval request|wait|cancel|ls|answer`, JSON on stdout, exit 0/3/4/5/2/1.
- Desktop Panel: read-only card "Aprobación pendiente … apruébala en tu móvil" (human requester: "tu usuario"), counted in AttentionCount, notifier; host config label for the new push reason.

## Revision 2 (2026-12-21, sentinel msg #5208)
Local human requesters (window opened from José's terminal, enrolment outside a session) and response limit 16 -> 32 KiB (attestation chain). Accepted note: "first answer wins" lets a same-uid process close a record with rubbish = denial of service only; the broker treats a refused answer as denied.

## Files & symbols
- `internal/proto/approval.go` (types, limits, `FeatureApproval`, `EvApprovalChanged`, `PushApproval`), `internal/proto/board.go` (`BoardResult.Approvals`).
- `internal/daemon/approval.go` (`approvalStore`, `approvalSubmit/Wait/Cancel/List/Answer`, `approvalsSessionGone`, `boardApprovals`, `approvalVisible`, `sessionOf`, `approvalOp`), `approval_push.go` (`pushApprovalJob`, `resolveApproval`, `approvalMessage`), `push.go` (job field `approval`, debounce key), `handlers.go` (dispatch, longer timeout), `events.go`, `relaygate.go`, `board.go`, `info.go`, `upgrade.go` (`watchExit`), `server.go`.
- `internal/config/push.go`, `edit.go` (`DefaultPushOn`, `PushReasons`).
- `internal/client/approval.go`; `cmd/agentd/approval.go`, `main.go`.
- Desktop: `internal/desktopui/app/panel/approvals.go`, `model.go`, `panel.go`, `app/notify.go` (`approvalWho`), `backend/fake/board.go` (`SeedApproval`), `fake/config.go`, `app/hostconfig/hostconfig.go`.
- Docs: `docs/design/api/approvals.md`, AGENTS.md ("Typed approvals", ops, events, relay gate, push default, desktop Panel), README.md, `internal/desktopui/README.md`.

## Why
alchemai-sentinel needs a courier between its broker (another unix user, verifies an ES256 device signature) and the phone for time-limited secret grants; agentd must not judge or hold secrets.

## Verification
- `go vet ./...`, gofmt clean; `go test -race ./internal/daemon ./internal/proto ./internal/client ./cmd/agentd` ok (rev 1); rev 2: `go test -race -run Approval ./internal/daemon ./cmd/agentd` ok and `go test ./...` ok.
- Tests: `internal/daemon/approval_test.go` (lifecycle, byte-for-byte envelope/response, permissions, expiry, cancel, session exit, limits, relay devices view/guest/globs, human requester incl. 30 KiB answer), `approval_push_internal_test.go` (incl. human requester), `cmd/agentd/approval_test.go`, desktop `app/panel/approvals_test.go`, `TestNotifierApprovals`.
- `go list -deps ./cmd/agentd | grep -c mygo` = 0.
- Not verified: real FCM delivery, agentd-app card, end to end with the real broker, behaviour on a live daemon (not restarted by request).
