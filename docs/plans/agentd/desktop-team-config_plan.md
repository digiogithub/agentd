# Desktop: team area, join detection, host config editing (plan, 2026-12-04)

Request (José, 2026-12-04): team/group/channel management must be simple; a sidebar icon above Ajustes
when the user is in a team instead of the Ajustes section; detect when a device or user asks to join so it
can be validated; edit the config.toml options of [relay], [push] and [team.*] from the desktop; drag & drop
or browse for the push credentials file.

## Decisions
- Wire contract `internal/proto/config.go`: ops `config_get` / `config_set`, feature `config_edit`.
- The daemon rewrites only the [relay], [push] and [team.<name>] tables (in-place key merge: every comment kept, also inside
  the managed tables; José 2026-12-04 "conserva los comentarios del toml"), backup `config.toml.bak` (0600), new file must load (`config.Load`) before the atomic rename,
  mode kept (0600 when new). No new TOML library.
- Secrets never returned. A join token typed in the app goes to `join_token_file` (default
  `~/.config/agentd/relay-join-token`, 0600), never inline. Push credentials JSON validated as a service account
  and written 0600 to `credentials_file`.
- Apply = op `upgrade` (in-place, keeps sessions). `config_view.apply_needed` compares the file with what the
  running daemon loaded. Relay hosts cannot call upgrade: the UI says to run `agentd daemon upgrade` there.
- Permissions: humans on the socket; owner relay devices scope admin not session-limited may change [push] and
  [team.*] only (not [relay] or the join token). Audited (relay audit for devices; daemon.log otherwise), never
  values of secrets.
- Desktop: new sidebar area `Equipo` (SectionBottom, above Ajustes) shown while any host has a linked team, badge =
  pending members/devices (admins) + group requests I approve. Ajustes keeps an entry to create/join a team only
  when there is none. `/settings/teams` redirects to the new path.
- Join detection: notifier (desktop notification "Solicitud de acceso" when a pending member/device appears;
  `Settings.NotifyTeamPending`, default on, baseline on first load) + Panel attention card with "Revisar" that opens
  the Equipo area on that team.
- Ajustes > `Configuración del host`: per host, Relay / Push / Equipos forms; push credentials via a drop zone
  (Window.OnFileDrop) or Examinar (Context.PickFile); Guardar = config_set; banner with `Aplicar` (op upgrade) when
  apply_needed and can_apply.

## Phases
1. Daemon: config writer (internal/config), ops + relayGate + audit + info feature; tests (-race).
2. Desktop backend/core/fake: ConfigGet/ConfigSet/ApplyConfig, CapConfig; tests.
3. Desktop UI: Equipo sidebar area, pending notifier + Panel card, Configuración del host page with drop zone; tests.
4. Docs: AGENTS.md, README, KB.

Links: [[desktop-team-ux-0.17.3]] [[team-groups-desktop]] [[push-fcm_plan]] [[relay_plan]]
