---
created_at: 2026-12-03T10:44:24.808003532Z
updated_at: 2026-12-03T10:44:24.808003532Z
---
# Desktop UX batch plan (2026-12-03)

Phases, each testable with go test -race ./internal/desktopui/...:
1. Colour schemes from the mobile app (kit/schemes.go, Settings.DarkScheme/LightScheme, Ajustes > Apariencia).
2. Ctrl+Enter newline in chat composer + broadcast composer.
3. Image attach: file dialog + clipboard paste, backend.Upload (op upload), path appended to the draft.
4. Drafts per host+session in app.Context (survive navigation).
5. Preguntas window: tray icon menu, second MyGo window, always-on-top pin, bottom-right auto popup, questions + team asks only (panel.QuestionsView, panel.StartQuestionsWindow).

Links: [[agentd/plans/dashboard_plan]] [[desktop_plan]]
