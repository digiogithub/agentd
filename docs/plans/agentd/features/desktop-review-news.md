---
created_at: 2026-12-23T09:18:47.555554111Z
updated_at: 2026-12-23T09:18:47.555554111Z
tags:
    - feature
    - desktop
    - agentd
---
# Desktop: Revisar novedades (2026-12-23)

Desktop port of agentd-app 1.34.0's review screen, asked by José through claude@agentd-app (msg #5479) and confirmed by him directly. Keyboard and mouse, no swipes. Client only: no daemon, wire or protocol change. Related: [[desktop_plan]], [[workspace-ux_plan]].

## What changed
- Agentes list: card `Revisar novedades · N` under the filter chips when N > 0 (first two names, "a, b y N más"; hidden in selection mode). Each click starts a new review (route `/agents/revisar?n=<nanos>`).
- New hidden area `review` (`/agents/revisar`, parent Agentes) in `internal/desktopui/app/agents/review.go`:
  - `HasNews` / `ReviewQueue`: agentd sessions not exited with `Attention` or status `waiting`; waiting first, then newest `Updated`, key as tie breaker.
  - The queue only grows while open: new sessions with news are appended, indexes never change.
  - One agent at a time with its live chat (`session.View`); showing a card acks it the way opening the session does (attention cleared unless waiting).
  - Header: Cerrar, "i de N · host · proyecto · hace X", status, key hint, Anterior / Abrir sesión / Siguiente, progress bar with one segment per agent. Wide windows (>= `WideWidth`) add a queue column (current, seen with a check, click to jump). After the last one: `Al día` and `Volver a Agentes`.
  - Keys: J/→ next, K/← previous, Enter opens the full session, Esc closes; Alt+←/→ also while typing (not on macOS, where Alt+arrows move by words).
- `app.WindowShortcutter` (`internal/desktopui/app/registry.go`, called from `Root.shortcuts` in `layout.go`): window-wide keys for an area view. Shortcuts registered inside an area's `Build` are element-scoped and act only while the focus is inside the area. A focused text field keeps letters, arrows and Enter, so the composer is never hijacked.

## Files
`internal/desktopui/app/agents/review.go` (new), `review_test.go` (new), `agents.go` (`reviewCard` call), `agents_test.go` (TestFilterChips: the card names claude@webapp, so the check uses `Permiso`), `app/registry.go`, `app/layout.go`, `AGENTS.md`, `internal/desktopui/README.md`.

## Verification
- `go vet ./internal/desktopui/...` and gofmt are clean.
- `go test ./internal/desktopui/...` passes.
- New tests:
  - `TestReviewQueueOrder`
  - `TestReviewWalksTheAgentsWithNews` (J/→/K, the ack of claude@docs, `Al día`, Esc back to /agents)
  - `TestReviewEnterOpensTheSession`
  - `TestReviewKeysLeaveTheComposerAlone`
  - `TestReviewQueueGrowsAtTheEnd`
