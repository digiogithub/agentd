---
id: AGED-EP-0009
type: epic
title: "Team groups: self-service groups inside a team, group-scoped board and channels"
status: backlog
priority: high
author: mcp
labels: [team, groups]
created: 2026-12-03T21:23:54Z
updated: 2026-12-03T21:23:54Z
---

## Description
A team (e.g. `digio`, the whole development team) is split into groups. Members join/leave existing groups or create new ones without an admin signature (member-signed statements). The board and most communication are per group; team-wide channels stay shared by all groups. The panel only shows the viewer's group subset (admins get an explicit whole-team view).

Analysis: KB `agentd/design/team-groups-analysis.md`. Builds on AGED-EP-0008 and `docs/design/team-channels.md`.

## Assumptions (open questions not answered; recommendations applied 2026-12-03)
- A person may be in several groups; a session joins one group.
- Any member may create groups (`policy.groups_create` default `members`).
- New groups default to `join: open`.
- An admin's panel opens on their own group; "Todo el equipo" is an explicit admin view.

## Phases
P0 contract (design + vectors) → P1 core/hub/daemon/CLI → P2 desktop + mobile (agentd-app once the contract is pinned) → P3 group-scoped areas/resources, docs, hardening.

## Acceptance Criteria
- All stories done, verified (gofmt, go vet, go test -race), docs and AGENTS.md updated, local commits per story.
