---
created_at: 2026-12-29T23:20:19.896690729Z
updated_at: 2026-12-29T23:20:19.896690729Z
tags:
    - fix
    - watch
---
# A cut script is not approved from the mailbox question

Continues [[agentd/features/watch-desktop.md]] and [[agentd/plans/watch-subscriptions_plan.md]] (AGED-US-0099).

- **What changed**: the approval question of a script over 3000 bytes offers only `Rechazar`. Answering `Aprobar` anyway returns a warning, closes the question and leaves the proposal pending. It is approved with `source_approve` (Suscripciones in the apps, `agentd watch source approve`), after seeing it whole.
- **Files**: `internal/watch/def.go` (`askScript`, `scriptCut`, `describe`), `internal/watch/engine.go` (`askApprovals`), `internal/watch/ops.go` (`Answer`).
- **Why**: a question (also from Android Auto or CarPlay) approved text the user could not see.
- **Verified**: `TestCutScriptNeedsTheReview`, `go test -race ./internal/watch`.