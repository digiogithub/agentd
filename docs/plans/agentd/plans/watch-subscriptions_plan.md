# Watch subscriptions: agentd-watch

Epic AGED-EP-0012. Related: [[agentd/plans/external-sessions_plan.md]], [[agentd/plans/dashboard_plan.md]].

## Goal

Agents stop polling (logs over SSH, scripts, chats, mail, metrics, peers). Software reads the source, filters it, and
wakes the agent through its mailbox only when something matches.

## Decisions (user, 2026-12-29)

1. Separate binary `agentd-watch`, same package as agentd: it restarts without touching sessions.
2. From the start the agent proposes sources and the user approves them.
3. Official extensions are part of the released binary.
4. Google is read by polling in code, without a gcloud project: through the user's `gwork` CLI, which holds the login.
5. A notice waits in the mailbox. If too much piles up unread the user is asked (launch the agent, wait, pause, cancel);
   without attention the subscription is paused.
6. Only the minimum is typed: source and count. The agent reads the rest, marked as untrusted data.

## Phases

1. **Done.** Service, link, sources `exec` and `agentd`, approval, filters, batching, backlog control, CLI, MCP, packages.
2. **Done.** Lua sources (gopher-lua, as in Pando, with an allow list per source), HTTP, Prometheus, webhook, JSON arrays.
3. **Done.** Public extension package `watchext` and `agentd-watch build --with MODULE` (xcaddy only builds Caddy); Google Chat, Gmail,
   IMAP, Telegram.
4. Desktop and mobile UI. Done: access to op `watch` over the relay, event `watch.changed`, contract
   `docs/design/api/watch.md`, desktop area ([[agentd/features/watch-desktop.md]]). Mobile: in agentd-app.

The contract is in AGENTS.md, "Watch subscriptions".

## Known limits

- An approved command runs with the user's permissions. The approval covers the code files named in the command, not
  files those open, nor programs found through PATH.
- The approval of an extension source covers its options, not the code of the extension: that is part of the binary.
- Chat and mail are read as "unread": what the user opens within the polling period is not reported.
- A Prometheus alert already firing when a second agent subscribes is not repeated to it: `agentd watch test SOURCE`.
- An approval question about a source the user added (its script changed) comes from `watch:agentd-watch`, not from a
  session, so the Panel does not list it; it is in the inbox and in `agentd watch sources`.
- gopher-lua has no memory limit and a single pattern match ignores the timeout: the systemd unit's `MemoryMax` is the cap.
