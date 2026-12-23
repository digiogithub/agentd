# agentd icon sources

The app icon, "light" variant: a blue mailbox with a `>_` prompt and an orange
flag on a white tile. Everything else is rendered from these files.

| File | Use |
|---|---|
| `agentd-icon.svg` | Full icon (256 grid). Copied to `packaging/agentd-desktop.svg`, `pages/assets/favicon.svg`, `pages/assets/app-icon.svg`; rendered to `internal/desktopui/shell/icon.png` (512) and `pages/assets/apple-touch-icon.png` (180). |
| `agentd-foreground.svg` | Android adaptive icon foreground: transparent, mark inside the 66/108 safe zone (background `#FFFFFF`). |
| `agentd-monochrome.svg` | Android 13 themed icon: one colour, prompt cut out. |

The desktop orb (`internal/desktopui/kit/icons/agentd-orb.svg`) is a line
version of the same mark. Render with
`inkscape agentd-icon.svg -w 512 -h 512 -o icon.png`.
