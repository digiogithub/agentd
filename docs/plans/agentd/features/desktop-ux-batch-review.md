---
created_at: 2026-12-03T10:51:32.950549054Z
updated_at: 2026-12-03T10:51:32.950549054Z
---
# Desktop UX batch: review fix

Builds on [[agentd/features/desktop-ux-batch.md]] and [[agentd/plans/desktop-ux-batch_plan.md]].

- What: `app/session/chat.go` (prompt sent) and `app/session/attach.go` (image uploaded) write the draft back to `app.Drafts` in their async callbacks.
- Why: those callbacks can finish after the user left the chat view; `View.Build` (which syncs the draft) no longer runs, so a sent prompt reappeared on return or the uploaded image path was lost.
- Verified: gofmt clean, `go vet ./...`, `go test -race ./internal/desktopui/...` all ok, `go list -deps ./cmd/agentd | grep -c mygo` = 0.
- Date: 2026-12-03. Not committed (awaiting José).
