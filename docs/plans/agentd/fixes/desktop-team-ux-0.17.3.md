---
created_at: 2026-12-04T11:34:16.471985091Z
updated_at: 2026-12-04T11:37:33.683270834Z
tags:
    - fix
    - desktop
    - team
importance: 0.5
---
# Desktop team UX fixes (0.17.3)

Date: 2026-12-04. Reported against agentd 0.17.2. Builds on [[agentd/features/team-desktop-admin]] and [[agentd/plans/team-channels_plan]]. Repo copy: docs/plans/agentd/fixes/desktop-team-ux-0.17.3.md.

## What changed (root cause -> fix, commit)
1. Version not visible: none anywhere -> window title, sidebar footer, Ajustes > Acerca de (app + each host's agentd version). 33c9f7f
2. Approving members fails on desktop but works on mobile: the mobile app admits every device with admin:false, so a desktop key approved from the phone can never sign roster N+1. The desktop also omitted `since` and gave no explanation -> teamadmin.KeyState, CheckAdminPending with actionable reasons, "Hacer administrador" (PromoteDevice), since=N+1 + areas. 997f25f
3. Pending members and group requests do not refresh: the daemon published nothing on hub member.changed{pending}, and the settings page never reloaded -> daemon event team.pending, HostTeam.Pending in WatchTeams, reload on fingerprint change and a 15 s poll. 7c1ab3d, 3f7dfcb
4. Unclear errors: team ops used the act-oriented ErrorText, and a desktop started from an agent terminal is a session to the daemon -> app.TeamErrorText, plus whoami per host and a banner (HostStatus.AsSession). fa70135
5. A new group has no channel: the implicit #<group> channel exists, but Canales listed only the team-wide roster channels -> group channels are now listed under each group. a15e8b5
6. Cannot join a session to a team: team_roster answers only joined sessions ("not joined to a team"), and the fake hid this -> the sheet falls back to the head roster via team_members and adds a team picker. The fake now refuses like the daemon. 4ba5fc8

## Files
internal/proto/team.go, internal/daemon/{events,team}.go, desktopui backend (HostStatus.AsSession, HostTeam.Pending), core/{monitor,teamwatch}.go, teamadmin, app/{teamerr,layout,groups}.go, app/teams/teams.go, app/session/team.go, app/settings/settings.go, desktopui.go, backend/fake.

## Open
The mobile app still admits devices as non-admin. It needs to admit devices of admin members as admin devices, or offer a promote action (agentd-app agent).

## Verified
gofmt, go vet, and go test -race for internal/daemon and internal/desktopui/... pass. make desktop builds. agentd has no mygo dependency (0).