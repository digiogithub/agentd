---
id: AGED-US-0055
type: story
title: "Daemon team link: team join, link manager, roster persistence, human team ops and CLI"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f1, model:opus, daemon]
created: 2026-12-02T22:10:40Z
updated: 2026-12-02T22:48:03Z
started: 2026-12-02T22:23:48Z
closed: 2026-12-02T22:48:03Z
---

## Goal
Design §3, §6, §7, §15, §16. `agentd team join LINK` (IKpsk2 pair), one reconnecting tunnel per team (relayclient), hello/subscribe, roster chain verified and persisted, ops team_status/team_invite/team_pending/team_roster_propose/team_device_add (humans only; sessions forbidden), CLI team join|invite|status|members|pause|resume.

## Acceptance
- Integration test: daemon + in-process relay + hub; session callers refused.
