---
created_at: 2026-12-29T22:51:59.242639031Z
updated_at: 2026-12-29T22:52:48.060612878Z
tags:
    - feature
    - watch
    - desktop
importance: 0.5
---
# Watch subscriptions for clients: relay access and desktop screen

Phase 4 of [[agentd/plans/watch-subscriptions_plan.md]] (AGED-US-0097 daemon, AGED-US-0098 desktop).

## What changed

- Owner relay devices with operate and no session limit may call op `watch`, except `source_add`; approvals need the hash shown.
- Event `watch.changed`; `source_show.review` (whole approval text) and `question_id` (mailbox id of the open question).
- Desktop area Suscripciones: approve or reject proposals, subscriptions (pause, resume, renew, cancel), sources (subscribe an agent, test a filter, detail, remove) and a form for extension, command and HTTP sources on local and SSH hosts.

## Files

`internal/proto/watch.go`, `internal/watch/{engine,ops,def,link}.go`, `internal/daemon/{watch,relaygate,events}.go`, `internal/desktopui/{backend,core/watch.go,backend/fake/watch.go,app/watches}`, contract `docs/design/api/watch.md`.

## Why

A proposal was only a mailbox question or a CLI command, and nothing showed which sources and subscriptions existed. A device cannot add a source: one added by a human is approved at once, so it would run any command from a stolen phone.

## Verified

Tests: relay rules, event visibility, announcements only on state changes, daemon + service end to end over a real socket, core against a fake daemon (old daemon, service off, linked), UI on the fake backend (hash on screen, conflict without retry). The page and dialogs were looked at on the fake backend, not against a live host.