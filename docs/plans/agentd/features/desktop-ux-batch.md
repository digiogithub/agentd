---
created_at: 2026-12-03T10:50:00.385955345Z
updated_at: 2026-12-03T15:09:45.837374433Z
importance: 0.5
---
# Desktop UX batch (2026-12-03)

Implements [[agentd/plans/desktop-ux-batch_plan]].

- Colour schemes: kit/schemes.go (ResolveScheme, SetSchemes, Apply(c,mode,dark,light)), Settings.DarkScheme/LightScheme, Ajustes > Apariencia tiles. Same schemes as agentd-app theme.dart.
- Ctrl+Enter newline: app/session/chat.go (OnTextKey, InsertNewline), app/agents/broadcast.go.
- Images: backend.Backend.Upload (core, fake), app/session/attach.go, Context.PickFile wired in desktopui.Run; clipboard via temp file in user cache (0600), removed after upload; path appended to draft.
- Drafts: app.Drafts in Context, synced by session.View.
- Preguntas window: panel.QuestionsView, shell/questions.go (tray, second window, always-on-top), Settings.QuestionsPinned, kit pin icon, app.QuestionsHost.

## Update: questions orb
A new question no longer opens the window by itself. With the app in the background and QuestionsPinned on, a 64 px transparent, frameless, always-on-top, non-activating orb (shell/orb.go, panel.QuestionsWindow.BuildOrb, kit/icons/agentd-orb.svg) shows the pending count bottom-right (draggable; Settings.OrbX/OrbY). Click = window beside the orb (placeNear); context menu Ocultar dismisses until the next new question; answering all removes orb and window; unpinning disables the orb. Tests: TestOrbPolicy, TestOrbClickOpensWindowAndAnsweringAllHidesBoth, shell TestPlaceNear. Limits: Wayland ignores positions/always-on-top; click-after-drag and transparency not verified on a real display.

Verified: gofmt, go vet ./..., go test -race ./internal/desktopui/..., builds, mygo deps of cmd/agentd = 0.
