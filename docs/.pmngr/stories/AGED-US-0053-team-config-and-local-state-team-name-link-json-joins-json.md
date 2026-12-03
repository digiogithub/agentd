---
id: AGED-US-0053
type: story
title: "Team config and local state: [team.<name>], link.json, joins.json, roster.json"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f1, model:sonnet]
created: 2026-12-02T22:10:40Z
updated: 2026-12-02T22:14:00Z
started: 2026-12-02T22:13:02Z
closed: 2026-12-02T22:14:00Z
---

## Goal
Design §15. `internal/config/team.go`: parse `[team.<name>]` (enabled, delivery, outbound, digest_interval, secret_patterns) with defaults and validation; `config.TeamDir(name)`; small stores for link.json / joins.json / roster.json (0600, dir 0700, atomic rename).

## Acceptance
- Unit tests for parsing, defaults, invalid values, file modes, atomic writes.
