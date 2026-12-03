---
id: AGED-US-0054
type: story
title: "agentd-hub server: relay link, admission, invites, pending members, roster, subscribe"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f1, model:opus, hub]
created: 2026-12-02T22:10:40Z
updated: 2026-12-02T22:36:34Z
started: 2026-12-02T22:23:48Z
closed: 2026-12-02T22:36:34Z
---

## Goal
Design §3, §7, §8. `cmd/agentd-hub` (init, serve, status), `internal/hubstore` (SQLite WAL 0600, schema v1), `internal/hub` (Noise pair/connect admission against roster hosts, invites with relay limits, pending members/devices, roster_propose verify + push, hello, subscribe with event ring and resync).

## Acceptance
- In-process relay + hub + fake member tests (-race). Never imports daemon/session/mailbox/desktopui.
