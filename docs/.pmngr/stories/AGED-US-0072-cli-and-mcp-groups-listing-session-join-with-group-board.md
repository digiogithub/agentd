---
id: AGED-US-0072
type: story
title: "CLI and MCP: groups listing, session join with --group, board --group"
status: backlog
priority: medium
parent: AGED-EP-0009
author: mcp
labels: [team, groups, plan:p1, model:sonnet, cli, mcp]
created: 2026-12-03T21:24:27Z
updated: 2026-12-03T21:24:27Z
---

## Description
`agentd team groups [TEAM] [--json]`, `agentd team add SESSION --group G`, `agentd run ... --team T --group G`, `agentd team board --group G|--all`; MCP `agentd_team_roster` shows the session's group and its channels. Membership changes are app-signed (CLI prints how to do it in the apps).

## Acceptance Criteria
- CLI tests against the daemon test harness; help texts; no signing in the CLI.
