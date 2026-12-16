# Plan: team agents directory, project rejoin question, assigning @user messages (2026-12-16)

Request (José, 2026-12-16), from real use of team mode:
1. My agents cannot list the agents of another team member, so they cannot send them a direct message
   (`team:<t>/<user>/<session>`) to get work done. agentd must list the agents joined to a team.
2. A new agent started in a project whose earlier agents were in team X / group Y: ask quickly (an ask
   notification) "Este proyecto ha tenido agentes en tu team X y grupo Y, ¿quieres introducir este agente al
   team y al grupo?" with `Sí`, `Sí y recordar`, `No`; remember = never ask again for that project, join it.
3. A message to a person (`team:<t>/@user`) lands in the human mailbox with no way to act on it. It must notify
   and let the user assign it to an agent of their host, which joins that agent to the team/channel if needed and
   lets it answer. Desktop and mobile apps.
Then a release.

Builds on [[docs/design/team-channels.md]] §8, §9, §11, §13, §18, [[agentd/plans/team-channels_plan]],
[[agentd/plans/team-groups_plan]]. Epic AGED-EP-0010: stories A = AGED-US-0078, B = AGED-US-0079, C = AGED-US-0080, D = AGED-US-0081.

## Contract (pinned here; implementation may add "Pinned by implementation" notes)

### A. Team agents directory (story A)
- `internal/team/wire.go`: `OpAgents = "agents"`; `AgentsArgs {}`; `AgentsResult {agents []AgentInfo}`;
  `AgentInfo {user, display?, session, address, channels[], caps[], group?, status?, attention?, updated_at?}`
  (`address` = `team:<team>/<user>/<session>`; status/attention/updated_at from the board row when the session
  publishes one).
- Hub op `agents`: every joined session (all caps, not only `board`) visible to the caller with the board rule of
  the default query (admins everything; others their own sessions, sessions joined to a channel they may read, and
  group visibility per `GroupState.BoardVisible` with the default scope). Sorted by user, session. No preview,
  cwd, title, screen text.
- Daemon op `team_agents {team?}` → `{team, agents[]}`; each entry adds `self` (the entry is the caller session
  itself) and, for session callers, `can_direct` (caller joined with
  cap `direct` and shares a channel with the entry, or entry is the caller's own user). Callers: joined sessions
  (any cap), humans on the socket, owner relay devices (scope >= operate, not session-limited). A session not
  joined: `forbidden` "not joined to a team". Link not online: `not_ready`. A hub without op `agents`
  (unknown op) → fall back to the hub `board` rows (board-cap sessions only), `partial: true`.
- MCP `agentd_team_agents {}` (joined sessions); CLI `agentd team agents [TEAM] [--json]`; the join briefing names
  the tool. `info.features` += `team_agents`.

### B. Project team memory and rejoin question (story B)
- State `$STATE/team/projects.json` (0600, atomic): `{projects: {<cwd>: {team, group?, channels[], caps[],
  delivery?, outbound?, remember, last_session, updated_at}}, pending: {<message id>: {dir, session}}}`.
  Written on every successful join of a session (op `team_join`, `run --team`, story C assign, auto rejoin) with
  the session's cwd; leave does not erase it; `team_unlink` drops the team's entries.
- On `run` (not `restore`; no `team` in the args; not `harness: shell`; cwd has an entry; the team is linked):
  - `remember: true` → join automatically with the stored spec once the session runs and the link is online
    (wait up to 60 s); a failure → a plain local message from the session to `human:<user>` subject
    `Team <team>: auto join failed`, body = the cause.
  - otherwise a question (mailbox `kind: question`) from the session to `human:<user>`, options `Sí`,
    `Sí y recordar`, `No`, subject `Team <team>: ¿unir este agente?`, body
    `Este proyecto ha tenido agentes en tu team <team> y grupo <group>, ¿quieres introducir este agente al team y al grupo?`
    (no group: `... en tu team <team> (canales #a, #b), ¿quieres introducir este agente al team?`). Its id goes to
    `pending`.
- `reply` to a pending id (any caller allowed to reply to it): stored quiet (`notify=false`, never typed into the
  agent), then `Sí` → join; `Sí y recordar` → join + `remember: true`; `No` or any other text → nothing
  (comparison trimmed, case-insensitive, accents tolerant). Join failure → reply answer `warning`. The pending
  entry is removed; a session that exits closes its pending question quietly (reply "(sesión terminada)",
  notify=false).
- Ops (humans, owner relay devices operate not session-limited; sessions `forbidden`): `team_projects {team?}` →
  `{projects:[{dir, team, group?, channels, caps, remember, last_session, updated_at}]}`, `team_project_set {dir,
  remember}`, `team_project_forget {dir}`. CLI `agentd team projects [--json]`, `agentd team projects forget DIR`,
  `agentd team projects remember DIR on|off`. `info.features` += `team_projects`.

### C. Assign `@user` messages to an agent (story C)
- Hub: a `post` whose `reply_to` is an `@<caller user>` copy (copy session `""`) is accepted as a reply from any
  joined session of that user (today only the copy's own session).
- `board` result gains `team_messages: [{id, team, from, from_user, from_session, subject?, body, created_at}]`
  (owner callers only, like questions): local messages with a team origin in the caller's human mailbox, state
  `queued|delivered`, oldest first, at most 50; the digest covers their ids.
- Op `team_message_assign {id, name, channels?[]}` → `{id, session, joined, channels, warning?}`: humans and owner
  relay devices (scope >= operate, `name` within session globs; audited). The message must be a team-origin message
  in the caller's human mailbox, not read/replied (`not_found`/`conflict`); `name` a running agentd session
  (`not_found`/`exited`/`starting`). Not joined → `team_join` with the message's team, channels = `channels` or
  the project memory's for the session's cwd (none = `invalid` "channels required"), caps default + `direct`
  (old hubs need it to reply); joined to another team → `conflict`; joined without `direct` → `direct` added.
  Then the message is re-addressed to the session (`mailbox.Store.Reassign`: recipient = session, state `queued`),
  the delivery loop types the team notice, and the session may `reply` (goes to the origin through the outbox with
  `reply_to` = the copy gid). Events `mail.*`; audit `team_message_assign`.
- Op `team_message_dismiss {id}` → `{id}`: marks it read (same callers, no session).
- Push reason `team_direct` (in the default `[push] on`): title `<from_user> te escribe`, body `<host_label> ·
  equipo <team>` (+ text only with include_preview), data `{v, host, host_ref, reason, team, message_id, link}`;
  data tokens get `resolved` on assign/dismiss. `[notify]` reason `team_direct` too (default on).
- `info.features` += `team_assign`.

### D. Desktop (story D)
- Backend: `HostBoard.Board.TeamMessages` (from op board), `TeamMessageAssign`, `TeamMessageDismiss`,
  `TeamProjects`, `TeamProjectSet`, `TeamProjectForget`; fake + core.
- Panel "Necesita tu atención" (and the Preguntas window and the agent questions screen of nobody): card
  `Mensaje de equipo` (from user/session, team, subject, body labelled as another person's text), selector
  `Asignar a` (running agentd sessions of that host; joined ones first, marked), channel picker when the chosen
  session is not joined (default: remembered project channels, else the first channel), `Asignar`, `Descartar`.
  Counted in `AttentionCount`; notifier `Mensaje de equipo` (Settings.NotifyQuestion), click opens the Panel.
- Rejoin question: the existing question card (options) already answers it; nothing new.
- Equipo page: section `Proyectos recordados` per team: dir, group, channels, `Recordar` toggle, `Olvidar`.

### E. Mobile (agentd-app, delegated to its agent)
Same as D on the app (team message card with assign selector + dismiss, push `team_direct` handling, projects
list). Brief sent once A–C wire is pinned (this document).

## Phases
1. A and B in parallel (disjoint files), C after A (hub post change + board), D after C, docs, release v0.22.0.
Each: gofmt, go vet, go test (-race for daemon), KB change note, one commit per story.
