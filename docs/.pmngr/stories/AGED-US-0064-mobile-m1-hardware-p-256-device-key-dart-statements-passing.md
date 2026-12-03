---
id: AGED-US-0064
type: story
title: "Mobile M1: hardware P-256 device key, Dart statements passing Go vectors, Dart client for team ops (agentd-app)"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, mobile, plan:m1, agent:agentd-app]
created: 2026-12-02T22:11:13Z
updated: 2026-12-02T22:41:04Z
started: 2026-12-02T22:16:48Z
closed: 2026-12-02T22:41:04Z
---

## Goal
Delegated to claude@agentd-app. Design §4, §5, §16. Device key in Secure Enclave / Android Keystore (report hw), statement builders and ES256 signing in Dart, pass `internal/team/testdata/statements.json` (from AGED-US-0052), Dart models/client for team_* daemon ops (contract in the design, ops land with F1-F3).

## Acceptance
- Vector tests pass in Dart; key never exported; fake daemon tests.
