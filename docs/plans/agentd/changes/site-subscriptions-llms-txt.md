---
created_at: 2026-12-30T15:01:45.085398735Z
updated_at: 2026-12-30T15:01:45.085398735Z
tags:
    - change
    - website
---
# Website: subscriptions, new features and llms.txt (2026-12-30)

**What**
- New section `#sources` (Subscriptions / Suscripciones) between Control and the dashboard: 14 stamps (one per kind of source), six cards, a command snippet, limits note (gwork, Teams accounts, wacli is unofficial). Nav: Sources replaces Harnesses.
- Control: cards for ACP sessions, upgrade / restore, and an agent per message (`[delivery]`). External sessions under the harness stamps.
- Apps: Subscriptions screen, ACP launch mode, account colours (desktop); ACP, accounts, demo mode (Android). The Android app is not said to have a subscriptions screen: only the approval question reaches it.
- Team: agents directory, messages to a person handed to an agent, groups, several teams per hub. MCP: thirteen tools.
- Download: "Let your agent install it" (a prompt that points to llms.txt) and the install script; packages now say they carry agentd-watch.
- `pages/llms.txt`: guide for language models (rules, install, upgrade, use, MCP, sources, extensions, troubleshooting). `pages.yml` serves it also as `LLM.txt`.

**Files**: `pages/index.html`, `pages/es/index.html`, `pages/llms.txt`, `pages/assets/site.css`, `pages/README.md`, `.github/workflows/pages.yml`.

**Why**: José asked for the site to tell everything new since 2026-12-23 and for an LLM.txt.

**Verified**: every `agentd watch source add` / `watch add` of the guide and both pages (32) accepted by an isolated daemon and agentd-watch built from main; `task` and `ask` examples run inside a session; package contents checked against the v0.32.0 assets; tag balance, ids, anchors and equal EN/ES tag count; Chrome renders at 1440 and 390 px.

Mail `from` fields are `Name <address>`: a `--where` glob needs `*` on both sides.

Related: [[agentd/plans/watch-more-sources_plan.md]], [[agentd/changes/site-team-mode.md]], [[agentd/changes/brand-icon-light-and-site-downloads.md]], [[website]]
