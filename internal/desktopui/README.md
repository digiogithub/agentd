# agentd-desktop (MyGo)

`cmd/agentd-desktop` is the native desktop client of agentd: the agents of every host (agentd
sessions, zellij/tmux sessions, plain SSH shells; hosts reached over SSH or, paired with an invite
link, through agentd-relay), their Chat (semantic view + act) and Terminal
(attach), the Panel (what every agent is doing, its tasks and what needs your answer), hosts and
provisioning, the mailbox and work queues, settings. Plan:
`docs/plans/agentd/desktop_plan.md`; normative rules: "Desktop client" in `AGENTS.md`. Design: the
validated mockups linked from the plan (phone layout adapted to a window). Reference implementation:
Pando's `internal/nativeui` (same toolkit, same patterns).

Toolkit: [MyGo](https://github.com/egoist/mygo) **v0.7.1, pinned exactly** (pure Go via purego, GPU
rendered with OpenGL, immediate mode with keyed retained state). It needs Go >= 1.27.3:
`GOTOOLCHAIN=go1.27.3 go ...` (the `Makefile` exports it). MyGo docs:
`$(go env GOMODCACHE)/github.com/egoist/mygo@v0.7.1/docs/ui/*.md`.

The daemon and the `agentd` CLI never import anything here:
`GOTOOLCHAIN=go1.27.3 go list -deps ./cmd/agentd | grep -c mygo` must print `0`.

## Packages

| Package | Role | Imports MyGo |
|---|---|---|
| `backend/` | Contract between the UI and the code that reaches hosts (`Backend`, `Shell`, `PTY`, `Session`, `Host` with its transport: SSH or `Relay *RelayTarget`, `Host.Allows(Capability)` from the relay device scope, `PairRelay`, provisioning types, `HostBoard` + `WatchBoard` + `Reply` for the Panel). Change it only together with every implementation | **no** |
| `backend/fake/` | In-memory `Backend` with the mockup data (hosts estudio, vps-hetzner, portatil, raspberry, and nube over the relay with an `operate` device; a permission dialog, a question with options, a working session...). Act bumps revisions, the PTY echoes, provisioning streams events, `PairRelay` accepts `fake.InviteLink`, task lists and an open question for the Panel (`WatchBoard`, `Reply`, `SetTasks`, `Ask`); never runs a program | no |
| `remote/` | `backend.Shell` over SSH (`golang.org/x/crypto/ssh`) and on this computer, `DialUnix` (direct-streamlocal), app key, relay device key (`RelayKey`), TOFU host keys, `hosts.json` (SSH and relay hosts), `~/.ssh/config` import, connection pool. `remote/sshtest/`: in-process SSH server for tests | no |
| `core/` | The real `Backend`: hosts + shells, daemon socket probe, session aggregation (agentd `ls` + `subscribe`, zellij/tmux polling, plain shells), views, mailbox, act, attach, run, kill, the board per host (`board.go`: op `board {since_digest}` after the host's `task.*`/`mail.*`/`status.*`/`attention.*`/`session.*` events, debounced 300 ms). Every daemon op on a fresh `client.Client` (`client.Dial` locally, `client.NewConn` over a direct-streamlocal channel for SSH hosts, over a stream of the host's relay tunnel for relay hosts: `relay.go`, `internal/relayclient`) | no |
| `dirlist/` | Folder browser, host side: the sh script that lists the directories under a path (run through `Shell.Exec`) and the parser of its NUL-separated output; tested under a real `sh` | **no** |
| `mux/` | zellij and tmux adapters over a `Shell` (port of agentd-app `lib/src/mux`). `mux/muxtest/`: fake Shell | no |
| `provision/` | Detect script, install plan and steps (agentd `install.sh` + `SHA256SUMS`, systemd user unit, `[herdr] listen`, MCP snippets, agent CLIs); port of agentd-app `lib/src/provision` | no |
| `natives/` | libghostty-vt embedded per platform (go:embed); `Install` extracts it to `<user cache>/agentd-desktop/natives/<sha>/` and sets `$MYGO_GHOSTTY_VT` before the terminal loads | no |
| `devicekey/` | This computer's team device key (ES256 / P-256): `Store` interface (`Load`, `Create`), `Keyring` store (OS keychain via go-keyring, service `agentd-desktop`, account `team-device-key`), `Default(dir)` (keychain, else the `File` store `team_device_key.pem`, PKCS#8, 0600, in `remote.Dir()`; `Located.Backend()` says which and why; a legacy file is migrated into the keychain once, removed only after a verified read-back), `Memory` store for tests and the fake mode. HW=false, level `software` | **no** |
| `teamadmin/` | Pure roster work of Ajustes > Equipos: `ParseHead` (team_members answer to a verified roster), `CheckAdmin` (why this device cannot sign), `AddMember`/`AddDevice`/`AddChannel`/`RemoveChannel` (roster N+1), `GenesisBody`, `Sign` (roster statement with the device key; exact compact `json.Marshal` bytes kept for hashing and sending) | **no** |
| `teamgroup/` | Pure signing of group statements (design team-channels §18): `Env{Priv, Head, Entries}` with `Create` / `Join` / `Leave` (also withdraws a request) / `Approve` (approve or deny a request, `request` = hash of the requester's group_join); seq/prev come from the signer's chain in the hub ledger, and each statement is checked with `team.GroupState.Check` against the roster head + ledger before returning | **no** |
| `teamask/` | Pure signing of cross-ask decisions (design team-channels §5, §10): `SignReview` (approve / changes / reject over a `pending_reviewer` ask) and `SignConfirm` (owner confirmation over the stored review, or the `owner_first` pre-approval with review `-`), both with the device key and checked with `team.CheckReview` / `CheckConfirm` against the head roster before returning; `ErrKeyNotInRoster` / `ErrExpired` / `ErrStale` have Spanish UI messages | **no** |
| `chatfmt/` | Pure Chat text parsing, no MyGo: `Split` finds tables in an assistant block (box-drawing light/heavy/double, columns from the border junctions, wrapped cell fragments joined with a space, header = first row before a separator, markdown pipe tables with alignment; anything inconsistent stays plain text), `Linkify`/`TrimURL` (http/https, trailing punctuation trimmed unless balanced), `OpenURL` (xdg-open / open, replaceable in tests) | no |
| `kit/` | Palette of the mockups -> `ui.Theme`, embedded fonts (Inter, JetBrains Mono, Atkinson Hyperlegible Next, Literata; OFL 1.1, license texts in `kit/fonts/OFL-*.txt`, embedded too), lucide icon subset (`kit/icons`, ISC), base components | yes |
| `shell/` | `mygo.App`, main window, application menu, desktop notifications; owns the event loop (main goroutine) | yes |
| `app/` | `Context`, area registry (`Area.Badge` = sidebar count), router, layout (sidebar + content), `Live` hosts/sessions/boards, `Views` cache, notifier (sessions and boards), prefs (`settings.json`). `app/apptest/`: headless harness on the fake backend | yes |
| `app/<area>/` | `panel` (Panel: Por agente / Tablero), `agents`, `session` (Chat + Terminal), `newsession`, `hosts`, `addhost`, `provision`, `mailbox`, `settings` | yes |
| `desktopui.go` | `Run(Options)`: context, natives, root view, shell; blank-imports the areas; dev aids | yes |

## Relay hosts

Añadir host > Relay (invitación): paste the link printed by `agentd relay invite` on the host
(`agentd://relay?v=1&…`), optionally name this device (default: the hostname), and wait while the host
owner approves it (`Backend.PairRelay` blocks; Cancelar abandons it). The host is then saved in
`hosts.json` with its relay URL, route, pinned host key (X25519), device id, scope, session globs and
kind; the device key is `relay_key` (one per install, shared by every relay host). `core` keeps one
tunnel per relay host and opens a fresh stream per daemon op; the host's welcome refreshes the stored
scope (a downgrade on the host shows at once). Errors: `ErrRelayHostOffline` (host not linked to its
relay) and `ErrDeviceRevoked` (revoked, unknown or expired device) are host errors
(`relay_host_offline`, `device_revoked`).

No shell over the relay: no zellij/tmux/plain shells, no folder browser, no Preparar host (`ErrNeedsSSH`).
Solo terminal works through the daemon (`run {harness: "shell"}`, feature `run_shell`). Areas hide what the
device scope would make the daemon refuse (`Live.Allows(host, cap)`): `view` = read only (no composer, no
answers, no Interrumpir, the terminal only observes, no mailbox), owner `operate` = also Nueva sesión,
Terminar and kill, `admin` = everything a relay allows; guests have no mailbox and never launch or terminate.
Nueva sesión marks agent CLIs from the daemon's `info.harness_bins` (`Backend.LaunchInfo`) when it reports
them (relay: "no encontrado en el host" for a missing one, no install link), else from the shell detection. The link carries a one-time code: never log it (nor the key).

Only `kit`, `shell`, `app`, `app/<area>` and the root import MyGo. Areas talk to hosts only through
`backend.Backend` (never `remote`, `core` or `mux` directly); `cmd/agentd-desktop` picks the backend.

New session also takes `?project=<alias|path>` (the `+` of a project group in the agents list).

Chat text (Ajustes > Vista chat and the chat header's "Texto del chat" menu, same saved settings in
`settings.json`): size (`chat_font_size`), font (`chat_font`: `sans` Inter, `serif` system serif, `mono`
JetBrains Mono, `legible` Atkinson Hyperlegible Next, `reading` Literata; the last two are embedded static
Regular + Bold TTFs) and line spacing (`chat_line_height`: `compact` | `normal` | `wide`, a 0.87 / 1 / 1.2
scale of the agent prose line height 1.5, the user messages' 1.45 and the paragraph gaps). Unknown values
fall back to `sans` / `normal`.

Hidden tools (`app/session/chat.go`): with `chat_hide_tools` (Ajustes > Vista chat > "Ocultar herramientas",
default off) every chat starts showing only user prompts and agent prose with its code blocks; tool calls,
reasoning and status notes (`session.ToolItem`) are left out. While the agent works and the chat ends in
hidden entries, one muted spinner row names the last hidden tool call (`session.HiddenTail`). Each session view
overrides the default from "Más acciones" > "Mostrar herramientas" (memory only, never saved); that menu is
there for every agentd chat, view-only relay devices included.

## ACP sessions (AGED-US-0084)

The daemon can launch an agent over the Agent Client Protocol instead of a PTY (plan
`docs/plans/agentd/plans/acp-sessions_plan.md`). Nueva sesión has `MODO` = `Terminal` | `ACP` for agentd
agents (hidden for Solo terminal, zellij, tmux and SSH). ACP is disabled, with the reason under the control,
when the host's `LaunchInfo` has no feature `acp` or the agent's `harness_bins` entry has no `acp_available`.
The first value is `Settings.LaunchMode` (Ajustes > Agentes "Modo de lanzamiento por defecto"; `terminal`
default), falling back to Terminal where ACP is unavailable. `LaunchSpec.Mode` goes to op run `mode` and is
set (also to `terminal`) only for daemons that list `acp`: older ones reject the field.

`backend.Session.Mode` / `ACP()` mark an ACP session (core maps `SessionInfo.Mode`). Its view has no
Chat/Terminal selector and no Terminal tab (`?tab=terminal` falls back to the chat), the chat is op chat with
source `acp`, permission requests use the normal option card (act choose with revision + epoch), `Detener`
(header, while working) is act interrupt and the header subtitle names `ACP · <agent> <version>`. The
agents list tags ACP rows `ACP`. Fake: `estudio` serves `acp` (claude and codex have an adapter, pando not),
`SeedACPSession` adds `claude@agentd` with chat items and an open permission (the fake desktop seeds it;
`fake.New` does not, the tests pin its session counts), `SetACP` toggles the feature.

## Revisar novedades (`app/agents/review.go`, `/agents/revisar`)

Same feature as agentd-app 1.34.0's review screen, with keyboard and mouse
instead of swipes. Client only.

- The Agentes list shows `Revisar novedades · N` under the filter chips when
  N > 0 (first two names, "a, b y N más"; hidden in selection mode).
- Queue (`agents.ReviewQueue`, `HasNews`): agentd sessions not exited with
  `Attention` or status `waiting`; waiting ones first, then newest `Updated`.
  While the screen is open the queue only grows: new sessions with news are
  appended at the end, indexes never change, a reviewed one is not moved.
- One agent at a time with its live chat (`session.View`, composer and
  pending question/permission included); showing it acks it exactly as
  opening the session does. Header: Cerrar, "i de N · host · proyecto · hace
  X", status, key hint, Anterior / Abrir sesión / Siguiente, a progress bar
  with one segment per agent. Wide windows (>= `WideWidth`) add a queue
  column (current, seen = check); a click jumps there. After the last agent:
  `Al día` and `Volver a Agentes`.
- Keys (window-wide through `app.WindowShortcutter`): J / → next, K / ←
  previous, Enter = open the full session, Esc = close; Alt+←/→ also while
  typing (not on macOS, where Alt+arrows move by words). A focused text
  field keeps letters, arrows and Enter.
- Each card of the Agentes list starts a new review (route query `n`).

## Panel

`app/panel` (first sidebar entry, badge = items needing attention on every host): one screen built from
`Live.Boards` (`Backend.WatchBoard`, op `board` per host) joined with the session list. "Por agente"
(default) shows four tiles (esperan tu respuesta, tareas en curso, pendientes, hechas hoy), "Necesita tu
atención" (open questions: an option or free text answered with `Backend.Reply` (Buzón) or act `prompt`
with the view's revision + epoch, forced while working (Prompt); menus of `waiting` sessions: act
`choose` with revision + epoch, a conflict refreshes the cached view and toasts; blocked tasks: Responder
= `Backend.Send` to the agent, Abrir agente) and one card per agent (current task, progress, next
pending, footer; agents that report no tasks show status + preview, "Sin tareas informadas"). "Tablero"
shows four columns from every task list (Pendiente, En curso, Bloqueada, Hecha hoy = done with
`updated_at` on today's local date). The view is saved as `panel_view` in `settings.json`
(`/panel?view=tablero|agente` sets it too); "Todos los hosts" filters by host. Relay devices follow
`Host.Allows`: no mailbox = no Buzón/options/Responder, no operate = no Prompt/menu choices. The human
never adds or edits tasks. Notifications: a new open question ("<sesión> pregunta") and a task newly
blocked, behind Ajustes toggles "Preguntas" / "Tareas bloqueadas" (default on); a click opens the Panel.

Pending typed approvals (`BoardResult.Approvals`, `app/panel/approvals.go`) appear as read-only cards ("Aprobación
pendiente", answered on the phone; no approve/deny here), counted in the badge and the tile, not in the Preguntas
window; the notifier says `Aprobación pendiente`.

Routes: panel `/panel`, agents `/agents` (+ `/agents/s/{host}/{source}/{name}`), hosts `/hosts`, addhost `/hosts/add`,
provision `/hosts/provision/{host}`, newsession `/new` (+ `/new/{host}`), mailbox `/mailbox`
(+ `/mailbox/{host}`), settings `/settings`. UI copy is Spanish, as in the mockups.

## Preguntas del agente (chat header, `app/panel/agentasks.go`)

The session header shows a button with the number of decisions that agent waits for (`Live.AgentQuestionCount`: its open
mailbox questions + team asks it raised waiting for my decision as owner; hidden at 0). It opens
`/agents/preguntas/{host}/{session}` (hidden area `agentasks`, parent Agentes) with only those, as the Panel's own cards.
A desktop notification of a new question of an agent (or its owner ask) opens this screen (`Notifier.sendAgent`);
blocked tasks and reviews still open the Panel. The Panel is unchanged. Plan `docs/plans/agentd/plans/agent-asks-screen_plan.md`.

## Session account (AGED-US-0088)

The daemon reports which account (harness profile: a cma profile, a `CLAUDE_CONFIG_DIR`, ...) each agentd session runs
under (`SessionInfo.Account`, kept fresh by `core` on `session.account`). The UI shows it with `app.AccountOf/Name/Color/Chip`
(`app/account.go`) and `kit.AccountColor`/`AccountChip`/`AccountStripe` (`kit/account.go`):

- Agentes list: a 4 px stripe in the account colour on the left edge of every card and a chip with the name (Label, else ID)
  beside the title. Grouping `Proyecto | Estado | Perfil` (`GroupAccount`, persisted): host + account, `Sin perfil` last.
  With two or more accounts listed, filter chips `Todos los perfiles` and `<name> · N` (view state only).
- Session view: the chip next to the name and a subtle tint of the colour on the header; the Terminal tab gets a 2 px
  border in the colour.
- Colour: `Account.Color` (`#RRGGBB`) when set, else a hash of the id into 8 hues that read on dark and light themes;
  the same id has the same colour everywhere. The chip always carries text.
- Fake backend: `claude@webapp`, `claude@docs` = `trabajo` (Trabajo, `#E67E22`); `pando@agentd` = `personal`.

## Chat composer, images, colour schemes, Preguntas window

- Composer (`app/session/chat.go`): Enter sends, Ctrl/Cmd+Enter breaks the line; same in the broadcast composer. Drafts live in `app.Context.Drafts` per host+session (memory) and survive navigation.
- Images (`app/session/attach.go`): `+` > `Elegir imagen…` (`Context.PickFile`) or `Pegar imagen del portapapeles` (also Ctrl/Cmd+V); `Backend.Upload` (op `upload`) returns the host path, appended to the draft. Clipboard images pass through `<user cache>/agentd-desktop/paste/` (0600) and are deleted after the upload.
- Colour schemes (`kit/schemes.go`): the mobile app's dark/light schemes, chosen in Ajustes > Apariencia (`Settings.DarkScheme`/`LightScheme`).
- Preguntas window (`app/panel/questions.go`, `shell/questions.go`): tray menu item, second OS window with only questions and team asks, pin = always on top (`Settings.QuestionsPinned`), a small always-on-top orb (`shell/orb.go`) with the count appears when a question arrives while the app is in the background (centred on the primary display until dragged; drag = press and move, saved where dropped, back to the centre when that place is off every display; on Wayland it needs `libgtk-layer-shell0`); clicking it opens the window beside it; `Ocultar` dismisses it. See AGENTS.md for the exact rules and platform limits.

## Barra superior (`app/panel/topbar.go`, `shell/topbar.go`)

`Settings.TopBar` (`top_bar`, Ajustes > "Barra superior", default off). A notch-like window hanging from the top edge of
the primary display (Panel, frameless, transparent, always on top, shown inactive), inspired by OpenBar's "island".
Closed: a 260x34 pill with coloured counts (esperan tu respuesta, bloqueadas, aprobaciones, trabajando;
`panel.BarCountsOf`). A click opens it into a 540x480 panel with the Panel's "Necesita tu atención" cards for every
host, "Abrir agentd" and a close button; Esc closes it. Opening grows the window first (`TopBarHost.SetTopBarOpen(true)`)
and springs the shape inside; closing springs the shape and shrinks the window once it rests (no per-frame OS
resize: a layer surface commits late). MyGo has no input region API, so unlike OpenBar the window is sized to the
shape instead of a full-screen click-through canvas. It opens by itself on a new item (not of a muted session) while
the main window has no focus, and closes when nothing is left. Drag: a press that moves drags it along the top edge
only (`Controller.TopBarInput`, orb drag rules); the centre is saved as a fraction of the work area's width
(`Settings.TopBarX`, 0 = centre), snapped to the centre within 16 DIPs; "Posición de la barra" in Ajustes resets it.
With the bar on, the questions orb never shows (`app.ApplyTopBar`, `QuestionsWindow.refresh`). Same Wayland limits as
the orb (placement and drag need libgtk-layer-shell; a click gives the layer surface the keyboard, so answers can be
typed).

## Suscripciones (`app/watches`, `/watch`)

Sources and subscriptions of agentd-watch per host (contract `docs/design/api/watch.md`, rules in AGENTS.md). Data:
`HostBoard.Watch` (nil = the host does not serve them); every action goes through `Backend.Watch`, which refreshes it. The
fake seeds one proposal, two sources and two subscriptions on `estudio`, and a stopped service on `nube`.

## Adding an area

1. Create `internal/desktopui/app/<area>/` with a type implementing `app.View`
   (`Build(c *ui.Context, r *ui.Route)`).
2. Register it from `init()`:

   ```go
   func init() {
       app.Register(app.Area{
           ID: "mailbox", Path: "/mailbox", Patterns: []string{"/mailbox", "/mailbox/{host}"},
           Title: "Buzón", Icon: kit.IconMailbox, Section: app.SectionMain, Order: 2, Shortcut: 3,
           New: func(a *app.Context) app.View { return newView(a) },
       })
   }
   ```

   `SectionHidden` + `Parent` for routable pages without a sidebar entry (new session, add host).
3. Blank-import the package in `desktopui.go`.
4. Implement `app.Closer` when the view owns goroutines or streams.
5. Add a headless test with `app/apptest` (see below).

## Rules

- **UI thread only.** View state is touched only in `Build`, or from goroutines through
  `a.Update(func(){...})` (`app.Context.Update` -> `mygo.Window.Update`).
- **Streams feed the UI in batches**: `app.NewBatch(a.Update, apply)` turns many `Push` calls into one
  update per frame.
- **Background work** goes through `a.Go(func(ctx){...})`: a panic becomes an error toast, `ctx` ends
  at shutdown. Errors to the user: `a.Toasts.Error(title, detail)` (safe from any goroutine).
- **Acts** carry the view's `revision` and `epoch` (`choose` requires them); a `conflict` shows the view it
  carries (`app.ConflictView`, `Views.Set`) instead of retrying blindly.
- **One session view per content area**: no pane/split UI (AGENTS.md Rules). On wide windows the
  agents list shows beside the open session; that is not a split of sessions.
- **Look and feel** comes from `kit` (tokens, components); add new shared components there. Icons are
  lucide SVGs in `kit/icons` with a constant in `kit/icons.go`.
- **Keys**: elements built in loops that keep state need `c.Key(id)`.
- **Secrets**: never log passwords, passphrases, private keys, tokens, prompt text or message bodies.
  Passwords are asked through callbacks and never stored.

## State files

`remote.Dir()`: `$AGENTD_DESKTOP_DIR`, else `$XDG_CONFIG_HOME/agentd/desktop`, else
`~/.config/agentd/desktop`:

| File | Content |
|---|---|
| `hosts.json` | Saved hosts (0600, atomic writes) |
| `known_hosts` | Host keys accepted on first use (`~/.ssh/known_hosts` is read too, never written) |
| `id_ed25519`, `id_ed25519.pub` | The app's own SSH key (0600), generated on first use |
| `relay_key` | The relay device key (X25519 private half, base64url, 0600), generated on the first pairing; one per install |
| `settings.json` | UI preferences: notifications, muted sessions, theme, agents grouping, Panel view (0600; `app.DefaultPrefsPath`) |

## Tests

```sh
GOTOOLCHAIN=go1.27.3 go test -race ./internal/desktopui/...
```

- Headless UI with `ui.NewTester` through `app/apptest` (`apptest.New(t, path, w, h)`, `Click`, `Fill`,
  `Has`, `Settle`, `Eventually`) on `backend/fake`; goroutine updates land through
  `app.QueueDispatcher`.
- Terminal tests call `apptest.UseGhosttyVT(t)` and skip without a fetched library
  (`make desktop-natives-host`).
- SSH against `remote/sshtest` (runs only `sh`, `cat`, `stty`...), zellij/tmux and provisioning against
  `mux/muxtest`, the daemon against a fake socket in `core`. Never a real agent CLI, never a real host.

## Development aids

| Variable | Effect |
|---|---|
| `AGENTD_DESKTOP_FAKE=1` | Run on `backend/fake` (mockup data, settings kept in memory, nothing contacted); `make desktop-run-fake` |
| `AGENTD_DESKTOP_PATH=/hosts` | Route opened at start (default `/agents`) |
| `AGENTD_DESKTOP_SIZE=1600x900` | Initial window size |
| `AGENTD_DESKTOP_CAPTURE=<dir>` | Write `<dir>/capture-<n>s.png` with MyGo's renderer at the seconds in `AGENTD_DESKTOP_CAPTURE_AT` (default `6`); works where compositor screenshots are refused |
| `AGENTD_DESKTOP_CAPTURE_PATHS=/agents,/hosts,/settings` | With `AGENTD_DESKTOP_CAPTURE`: visit each route in turn (`AGENTD_DESKTOP_CAPTURE_STEP` seconds apart, default 3) and write `capture-<route slug>.png` |
| `AGENTD_DESKTOP_DIR=<dir>` | State directory (hosts, keys, known hosts) |
| `MYGO_GHOSTTY_VT=<path>` | Use this libghostty-vt instead of the embedded one |
| `MYGO_FRAME_STATS=all` | MyGo frame timings in the log |

## Natives (libghostty-vt)

The terminal (MyGo `plugins/terminal`) loads libghostty-vt with purego. The Makefile embeds it:

```sh
make desktop-natives-host                # host platform (make desktop does this first)
make desktop-natives-linux-arm64         # one target: linux|darwin|windows - amd64|arm64
make desktop-natives                     # every target
make desktop-natives-clean               # remove fetched files (keeps .keep)
```

`scripts/fetch-ghostty-vt <goos>-<goarch> <dir>` reads URL, file name and SHA-256 from
`plugins/terminal/mygo-plugin.json` of the MyGo version in `go.mod`, verifies the download, caches it
(`$AGENTD_NATIVES_CACHE`, default `<user cache>/agentd-build/natives/<sha256>/`) and copies it into
`natives/<goos>-<goarch>/`. Fetched files are gitignored. On darwin the dylib is signed there with the
Developer ID (`scripts/codesign-macos`, hardened runtime, timestamp) before `go build`, so the
hardened-runtime binary loads it without `disable-library-validation`: `NATIVES_SIGN=auto` (sign when
`SIGNING_IDENTITY`/`MACOS_SIGN_IDENTITY` is set), `required` (release builds) or `off`. A binary built
without the library falls back to MyGo's lookup (executable dir, download into the user cache).

## Equipo (sidebar, `app/teams`, `/team`; `/settings/teams` kept)

The sidebar entry `Equipo` sits above Ajustes and shows only while some host has a linked team (`Area.Visible` =
`app.HasTeams`); its badge is `app.TeamAttention` (pending members and devices of teams where I am admin + group requests
I own). New pending members/devices raise a desktop notification `Solicitud de acceso` (`Settings.NotifyTeamPending`,
first load = baseline) and a Panel card with `Revisar` (`app/panel/access.go`), which opens `/team?team=host/team`.

## Configuración del host (`app/hostconfig`, `/settings/config`)

Edits `[relay]`, `[push]` and `[team.<name>]` of each host's config.toml through `Backend.ConfigGet`/`ConfigSet`
(daemon ops `config_get`/`config_set`), one Guardar per card. The push credentials JSON comes from a drop on the window
(`Context.OnFileDrop`, wired from the MyGo window in `desktopui.Run`) or `Examinar…` (`PickFile`), is checked as a service
account locally and sent as `push_credentials`; it is never displayed or logged. `Aplicar ahora` = `Backend.ApplyConfig`
(op upgrade, sessions kept; local and SSH hosts only). Daemons older than 0.18 = `ErrConfigUnsupported`.

### Team details

Per host with a daemon up (relay devices need `CapTeam`: owner, operate or admin, not session-limited): its linked
teams (state, role, roster version, members with devices, hosts and areas), `Unirse con enlace` (`TeamJoinLink`),
`Registrar este equipo` (creates the device key if missing, `TeamDeviceAdd`), `Invitar` (admins: role + validity, the
link is shown as copyable text), `Pausar` / `Reanudar`. Admins see the pending members and devices; `Aprobar` builds
roster N+1, signs it with this computer's device key (which must be an admin device of the current roster, else the
dialog explains why) and calls `TeamRosterPropose`. `Crear equipo` signs the genesis roster of a team that has none
(this user as admin, this daemon's host key, this computer as admin device, plus a team-wide `#general` channel with
members and post `*`, the same genesis as the mobile app). **Canales**: under the members, the roster channels (`#name`,
"todo el equipo" or the member list, grupo, congelado); admins get `Añadir canal` (name `[a-z0-9._-]{1,64}`, unique),
which builds roster N+1 with `teamadmin.AddChannel` and signs and proposes it like `Aprobar`; others see the list
read-only. Known gap: the daemon does not expose its
own host key (`team_pending` is admin-only and a team without roster has no admin), so `Crear equipo` reports that
instead of guessing. Ask cards come with the cross-ask story.

Fixes 0.17.3 (`docs/plans/agentd/fixes/desktop-team-ux-0.17.3.md`): each team card says the state of this computer's
device key (`teamadmin.KeyState`: no key, not registered, pending approval, member device, admin device);
`Registrar este equipo` shows only when it helps. `Aprobar` and `Añadir canal` run `teamadmin.CheckAdminPending` before
signing and explain the fix (register, ask an admin device to approve, or `Hacer administrador`: an admin promotes a
non-admin device of an admin member with `teamadmin.PromoteDevice`; the mobile app approves every device as non-admin).
Host key rotation (`app/teams/rekey.go`): when `team_status.next_host_key` is set and the roster does not list it under
this daemon's user, the card offers `Añadir la clave nueva` (`teamadmin.AddHost`, roster N+1); once the daemon uses the
new key, the member's other hosts get `Quitar del roster` (`teamadmin.RemoveHost`, never the last host).
Approvals carry `since` = N+1 and optional areas. Pending members/devices come with `HostTeam.Pending` (daemon event
`team.pending`), and the page reloads on a teams fingerprint change and every 15 s while open (`PollInterval`). The
Canales section lists group channels (implicit `#<group>` and roster channels with `group`) under each group. Errors use
`app.TeamErrorText`; when the daemon sees the app as a session (`HostStatus.AsSession`) a banner says to reopen it
outside agentd. The session's Equipo sheet works for sessions not yet in a team (roster from `team_members`, team picker).

## Consultas de equipo (cross asks, Panel and Equipo view)

`backend.Backend.TeamAsks / TeamAskAnswer / TeamAskConfirm / TeamAskForward` (design team-channels §10, §16.1).
`core` BUILDS and SIGNS the statement with `Options.DeviceKey` from the ask as the daemon has it now plus the head
roster (`teamask`), and refuses before any op when the key is not a device of the right user ("este equipo no tiene
registrada la clave..."). `WatchTeams` carries `HostTeam.Asks` (`backend.HostAsk`: role + `team.AskInfo`; reviewer
`pending_reviewer`, owner `pending_owner_pre` / `pending_owner`) and `AsksErr`, refreshed on every `team.*` event
while someone watches (debounced like the boards; an older daemon without op `team_asks` = `AsksErr`, no retries).
The Panel shows one card per ask under "Necesita tu atención" and "Esperan tu decisión" in Equipo > Cuellos de
botella (`app/panel/asks.go`): reviewer Aprobar / Pedir cambios / Rechazar + text; owner Confirmar / Rechazar +
instruction, `Aprobar envío` for the pre-approval, Reenviar. Text from the other person is labelled as such. Errors stay
inline on the card. Relay devices need `CapOperate` + `CapTeam`. `AttentionCount` adds the asks waiting for me (once
per host/team/ask); the notifier (`Live.OnTeams`, `Settings.NotifyQuestion`) announces new ones after the baseline.
Fake: `SeedTeamAsk`, `FailTeamAsk`, `TeamAskCalls` (the fake never signs).

## Mensajes de equipo y proyectos recordados (AGED-US-0081)

`backend.Backend.TeamMessageAssign / TeamMessageDismiss` (ops `team_message_assign` / `team_message_dismiss`),
`TeamProjects / TeamProjectSet / TeamProjectForget` and `TeamAgents`. The unread team messages of the user's human
mailbox arrive in `HostBoard.Board.TeamMessages` (op board). **Panel and Preguntas window** (`app/panel/teammsg.go`): a
`Mensaje de equipo` card per message (text labelled as another person's), `Asignar a` selector (agentd sessions of the
host, those already in the team first), channel pills only when the agent is not in the team (default = the remembered
project of its directory, sent as no channels so the daemon applies group and caps too), `Asignar` / `Descartar`.
Counted by `AttentionCount`; the notifier says `Mensaje de equipo` (`<user> te escribe en <team>`). **Equipo page**
(`app/teams/projects.go`): `PROYECTOS RECORDADOS` with `Recordar` and `Olvidar`. An older daemon (unknown op /
forbidden) = no section, no toast. Fake: `SeedTeamMessage`, `SeedQuestion`, `MessageAssignCalls`, `ProjectCalls`.

## Grupos de equipo (backend; design team-channels §18)

`backend.Backend.TeamGroups / TeamGroupCreate / TeamGroupJoin / TeamGroupLeave / TeamGroupApprove`. `core` fetches the
hub ledger (`team_group_ledger`, paged), folds it with the head roster, BUILDS and SIGNS the statement with
`Options.DeviceKey` (`teamgroup`), refuses before any op what the daemon would refuse (conflict, forbidden, invalid;
a key that is not a roster device = "este equipo no tiene registrada la clave...") and sends it with
`team_group_statement`. `WatchTeams` carries `HostTeam.Groups` (op `team_groups`, refreshed on `team.group` events like
the other `team.*` ones; a daemon without the op = `GroupsErr`, no retries) and `HostTeam.GroupRequests()` (open join
requests of groups I own). `TeamBoard(…, scope, group, sinceDigest)` asks one board (`groups` default, `team` for team
admins, or one group I belong to); `TeamBoardView` chooses the board `WatchTeams` keeps fresh for a team (the next
`HostTeam.Board` is that view). `TeamJoin` takes `Group` (the session's group; its channels plus the team-wide ones) and
`TeamLeaveGroup` takes a session out of its group only. Relay devices need `CapOperate` + `CapTeam` (the daemon enforces
it). Fake: see the AGENTS.md row of `backend/fake`.

## Grupos de equipo (UI; design team-channels §18)

* **Panel > Equipo** (`app/panel/groups.go`): selector `Grupo` under the header: `Mis grupos` (default board), one pill per
  group I belong to, `Todo el equipo` (team admins only). The choice is saved per team in `settings.json`
  (`team_board_views`) and sent with `Backend.TeamBoardView` once per change; a saved group the user left (or the team
  view for a non-admin) is ignored. The line under the selector says what the board covers.
* **Solicitudes de grupo**: join requests of groups I own are cards with `Aprobar` / `Denegar` (backend signs a
  `group_approve`) in the Panel's attention list and in Equipo > Cuellos de botella; `AttentionCount`, the "Esperan tu
  respuesta" tile and the notifier ("Solicitud de grupo") include them. The Preguntas window does not list them.
* **Ajustes > Equipos > GRUPOS** (`app/teams/groups.go`): list, Unirme / Solicitar unirme / Salir / Retirar solicitud,
  `Crear grupo` (when `can_create`), Aprobar / Denegar for owners and admins.
* **Sheet Equipo de la sesión** (`app/session/team.go`): `Grupo` selector; channels offered = team-wide + the group's.
Shared Spanish texts: `app/groups.go`. Headless tests on the fake backend (`backend/fake` seeds backend, docs and
plataforma in `acme`).
