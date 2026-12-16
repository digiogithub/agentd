---
created_at: 2026-12-16T10:49:41.276345665Z
updated_at: 2026-12-16T10:49:41.276345665Z
tags:
    - agentd
    - plan
    - team
---
Mirror of docs/plans/agentd/team-agents-assign_plan.md in the agentd repo (the repo file is normative). Epic AGED-EP-0010 (2026-12-16): A = AGED-US-0078 team agents directory (hub op `agents`, daemon op `team_agents`, MCP `agentd_team_agents`, CLI `agentd team agents`); B = AGED-US-0079 project team memory `$STATE/team/projects.json` + rejoin question on `run` (options Sí / Sí y recordar / No, mailbox question from the session to human, reply intercepted quiet) + ops `team_projects`/`team_project_set`/`team_project_forget`; C = AGED-US-0080 assign `@user` team messages to a local agent (board `team_messages`, ops `team_message_assign`/`team_message_dismiss`, `mailbox.Store.Reassign`, hub accepts replies to an `@user` copy from any session of that user, push/notify reason `team_direct`); D = AGED-US-0081 desktop (Panel card Mensaje de equipo with Asignar a selector + Descartar, Equipo > Proyectos recordados). Mobile (agentd-app) delegated to its agent. Release v0.22.0 after all.

Builds on [[docs/design/team-channels.md]], [[agentd/plans/team-channels_plan]], [[agentd/plans/team-groups_plan]].