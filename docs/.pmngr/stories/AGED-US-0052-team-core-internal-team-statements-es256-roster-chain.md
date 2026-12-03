---
id: AGED-US-0052
type: story
title: "Team core: internal/team (statements, ES256, roster chain, addresses, hub wire types, vectors)"
status: done
priority: high
parent: AGED-EP-0008
author: mcp
labels: [team, plan:f1, model:opus]
created: 2026-12-02T22:10:40Z
updated: 2026-12-02T22:21:43Z
started: 2026-12-02T22:13:02Z
closed: 2026-12-02T22:21:43Z
---

## Goal
Pure package shared by hub, daemon, CLI and desktop. Design §4-§6, §8 (wire types), §9 (addresses), §14 (limits).

## Acceptance
- Statement builders (roster, review, confirm, force_release, ask qhash), ES256 sign/verify (DER, b64url), kid.
- Roster body parse/validate, chain verification (genesis, prev, body hash, admin signer of N-1).
- `ParseAddress` for team: forms; hub op arg/result and event types.
- `testdata/statements.json` vectors (AGENTD_WRITE_VECTORS=1), consumed by agentd-app (M1).
- go test -race, gofmt, go vet clean.
