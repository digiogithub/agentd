---
created_at: 2026-12-15T19:07:04.063410135Z
updated_at: 2026-12-15T19:07:04.063410135Z
tags:
    - agentd
    - desktop
    - feature
---
# Desktop chat: hide tool calls (2026-12-15)

**What changed**: the desktop chat can hide tool calls, reasoning and status notes and show only user prompts and agent prose (code blocks included).
- Default: `Settings.ChatHideTools` (`chat_hide_tools` in settings.json), Ajustes > Vista chat > toggle "Ocultar herramientas". Default false = shown (previous behaviour).
- Per view: chat header "Más acciones" (…) > checked item "Mostrar herramientas" (`View.showTools *bool`, memory only, never saved). The … menu now exists for every agentd chat, view-only relay devices included (it only holds this display item for them).
- While `working` and the chat ends in hidden entries, a muted spinner row shows the last hidden tool title (`session.HiddenTail`) so the chat does not look stalled.

**Files & symbols**: `internal/desktopui/app/prefs.go` (`ChatHideTools`), `app/session/chat.go` (`toolsShown`, `ToolItem`, `HiddenTail`, `workingRow`, filter in `chatTab`), `app/session/session.go` (menu, `showTools`), `app/settings/settings.go` (`chatFont` toggle), tests `session_test.go` (`TestHideToolsDefaultAndViewOverride`, `TestHiddenTail`), `relay_test.go` (view device menu), `settings_test.go` (`TestHideToolsSetting`); AGENTS.md "Hidden tools", `internal/desktopui/README.md`.

**Why**: tool cards are visual noise for most reading; the user wanted only the answer text by default, with a quick way to see them.

**Verified**: gofmt, go vet, `go test ./internal/desktopui/...` all pass; sluice verify.

**Pending**: mobile app (agentd-app, separate repo) has no equivalent yet.

Related: [[agentd/plans/desktop_plan]], [[chat-transcript_plan]].
