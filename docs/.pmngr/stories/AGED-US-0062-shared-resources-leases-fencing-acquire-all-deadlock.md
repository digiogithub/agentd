---
id: AGED-US-0062
type: story
title: "Shared resources: leases, fencing, acquire_all, deadlock detection, negotiation, lease exec"
status: done
priority: medium
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f5, model:opus, hub, daemon]
created: 2026-12-02T22:10:58Z
updated: 2026-12-03T00:29:21Z
started: 2026-12-02T23:51:08Z
closed: 2026-12-03T00:29:21Z
---

## Goal
Design §12. Hub leases with monotonic fencing tokens, expiry on disconnect, acquire_all, wait-for cycle detection, structured negotiation (release|eta|refuse), app-signed force_release; daemon ops, MCP agentd_lease_*, agentd lease exec.

## Acceptance
- Contention, expiry, partition and deadlock tests.
