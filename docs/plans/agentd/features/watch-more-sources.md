---
created_at: 2026-12-30T12:09:12.443473826Z
updated_at: 2026-12-30T12:09:12.443473826Z
tags:
    - feature
    - watch
---
# Watch: Outlook, Teams, WhatsApp, Slack, Discord

Implements [[agentd/plans/watch-more-sources_plan.md]] on top of [[agentd/features/watch-extensions.md]] (AGED-US-0100 to 0104).

**What changed.** Five extensions (`outlook`, `teams`, `whatsapp`, `slack`, `discord`), `agentd-watch login|logout microsoft`, and
webhook sources with `format: whatsapp` + `secret` for Meta's Cloud API.

**Files.** `watchext/{outlook,teams,whatsapp,slack,discord}`, `watchext/internal/{msgraph,webapi}`, `watchext/watchmain/login.go`,
`internal/watch/{webhook,whatsapp,def,ext,engine}.go`, `internal/proto/watch.go`, `cmd/agentd/watch.go`, `internal/mcpserver/watch.go`.

**Why.** Agents should not poll these services; see the plan for the reasons of each choice.

**Verified.** Tests with fake servers and a fake `wacli`. Without an account, against the real services: error answers of Slack,
Discord and the Microsoft sign-in. `whatsapp` against the real wacli 0.31.0 binary with a temporary store and invented
messages. Not verified: a real Microsoft, Slack, Discord or WhatsApp account, and Meta's real webhook.

**Limits.** The release pipeline sets `msgraph.DefaultClientID` from the repository variable `AGENTD_MICROSOFT_CLIENT_ID` (Entra app "agentd", created 2026-12-30); source builds need `--client`.
Slack thread replies and Teams channels are not read. After a very long pause, only the newest messages of a busy channel are
read (2000 in Slack, 500 in a Teams chat). A WhatsApp message whose content wacli cannot show is reported as unreadable.
