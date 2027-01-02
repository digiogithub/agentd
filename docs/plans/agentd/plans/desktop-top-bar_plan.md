---
created_at: 2027-01-02T14:11:12.71997034Z
updated_at: 2027-01-02T14:11:12.71997034Z
tags:
    - agentd
    - desktop
    - plan
---
# Plan: desktop top bar (island) for notifications and control (2027-01-02)

Status: implemented 2027-01-02 (see [[desktop-top-bar]]). Decisions: replaces the orb, opens on click, off by default. Builds on [[desktop-orb-drag]] and [[desktop-ux-batch]] (orb = floating questions window) and [[agentd/plans/desktop_plan.md]].

## Reference: OpenBar (wrr-studio/OpenBar, Tauri app windows/)
- "Island" window: built in code, frameless, transparent, no shadow, always on top, all workspaces, skip taskbar, never focused. It covers the whole monitor as one transparent canvas and is click-through except for hit rects the page sends each frame (16 ms Rust polling thread toggles click-through).
- Linux X11: GTK Dock hint + XShape cut to the drawn rows. Wayland: libgtk-layer-shell by dlopen, Overlay layer, 4 anchors, exclusive_zone -1, input region = hit rects.
- Shape: black SVG path (notch or capsule). Closed 135x24 + wings >= 44 px with counts. Open 480/560 wide, header + 180/264 content. Springs animate the path, not the OS window.
- Collapsed: most urgent phase mark + counts per phase (waiting #FFC747, finished #5CD685, limited #FF756B). Open: sessions list, permission card (Allow/Deny/Always, options, text reply). Attention auto-opens once per request, notices auto-dismiss, sound once per permission/question.
- Position: fractions {x,y} of the work area, default {0.5,0}. Dragging happens only on a preview in Settings, not on the live island. `island.enabled` toggles it.

## Constraint in MyGo v0.7.1
There is no input-region or shape API. `SetIgnoreMouseEvents` covers the whole window, and there is no global cursor position. So the OpenBar design (fullscreen canvas + hit rects) cannot be copied. What MyGo has: Panel windows (layer-shell top+left anchors + margins on Wayland), SetSize, SetPosition, ShowInactive, Transparent. The orb already uses these.

## Design
- New shell window `topbar` (shell/topbar.go, same pattern as orb.go): Panel, Frameless, Transparent, AlwaysOnTop, SkipTaskbar, ShowInactive, primary display, y = work area top (0 margin).
- The window is sized to the drawn shape:
  - Collapsed pill about 200x30: app icon, counts (questions, waiting, blocked, approvals) with the colours above, and a pulse when something new arrives.
  - Expanded about 520 x up to 420: the Preguntas items (question cards, team asks, team messages), waiting sessions with their menu options (act choose), approvals (read only, like the Panel), "Abrir agente" and "Abrir agentd".
- Open and close: resize the window to the open size first and animate the shape inside it (spring). To close, animate the shape and then shrink the window. No per-frame OS resize, because a layer surface commits late.
- Opening: click (default) or hover. It auto-opens on a new question or permission when the main window has no focus (same rule as the orb); Esc or a click outside (focus-out) closes it.
- Drag: horizontal only. A press that moves more than 4 DIP drags (reuse orbDrag). x is clamped to the work area and snaps to the centre within 16 px. It is saved as a fraction `Settings.TopBarX` (0..1, default 0.5) so it follows resolution changes. A double click resets it to the centre.
- Settings (Ajustes > Apariencia or Notificaciones):
  - `top_bar` bool (default off until verified).
  - Opening mode click|hover.
  - "Restaurar posición".
  - When the bar is on, the orb is not shown (one floating surface).
- Limits: GNOME and Wayland without layer-shell. The compositor places the window and drag does nothing; say so in Ajustes, as the orb does. On X11 SetPosition works.

## Phases (each tested headless: ui.NewTester + apptest on fake backend)
1. Settings keys + Ajustes toggle + shell window show/hide + placement math (clamp, snap, fraction) with unit tests.
2. Collapsed pill view (counts from Live.Boards/Sessions, reuse panel.Questions/AttentionCount) + horizontal drag + persistence.
3. Expanded view with the cards (reuse panel question/ask/team-message cards, act choose for waiting menus) + open/close animation + auto-open policy.
4. Docs: AGENTS.md desktop section, internal/desktopui/README.md, KB change note. Manual check on COSMIC (needs libgtk-layer-shell0).
