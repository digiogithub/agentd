---
created_at: 2026-12-30T11:45:31.716107689Z
updated_at: 2026-12-30T11:45:31.716107689Z
tags:
    - plan
    - watch
---
# Watch: Outlook, WhatsApp and more chat sources

Continues [[agentd/plans/watch-subscriptions_plan.md]] and [[agentd/features/watch-extensions.md]]. Analysed 2026-12-30.
"Notification channels" are new input sources. Approved by the user on 2026-12-30, all five phases; done: [[agentd/features/watch-more-sources.md]].

## Fit

All are `watchext` extensions (poll, state <= 64 KiB, baseline at the first look). The daemon, relay gate, approvals and
desktop form need no change. One gap: `Option.Secret` is a read-only reference, and OAuth refresh tokens rotate, so an
extension needs a private writable credential store and a login command.

## Outlook / Microsoft 365

- The `imap` extension cannot be used: password login over IMAP is off in Exchange Online and Outlook.com. OAuth is required.
- Choice: Microsoft Graph, not IMAP + XOAUTH2. `GET /me/mailFolders/{id}/messages/delta?changeType=created`, delegated
  `Mail.Read`, work and personal accounts. The deltaLink is the state. Skip `@removed` entries and read-state changes; key = message id.
- Login: `agentd-watch login microsoft [--account NAME] [--client ID] [--tenant T] [--device]`. Authorization code + PKCE on
  a loopback redirect by default; device code only as an option, a Microsoft-managed policy blocks it in many tenants.
- Tokens: `$STATE/watch/credentials/` (dir 0700, file 0600), replaced atomically on rotation, never logged.
- Needs an app registration (public client, no secret). Tenants on the Microsoft-managed consent policy require an
  administrator to approve Mail.Read (also Chat.Read and IMAP.AccessAsUser.All) for third-party apps.

## Teams

Same login plus `Chat.Read`; work accounts only. The all-chats delta is application-only, so list `/me/chats` ordered by
`lastMessagePreview/createdDateTime`, then read messages of the chats that moved (same pattern as google-chat).

## WhatsApp

- Personal number: extension `whatsapp` over the user's `wacli` CLI (MIT, whatsmeow, linked device), as `gmail` uses `gwork`.
  `wacli --read-only --json messages changes --since CHECKPOINT` gives a cursor that is our state. Needs `wacli sync --follow
  --presence-mode quiet` running as its own user service; the extension must fail when sync is not healthy.
  Option `chats` required. Do not link whatsmeow into agentd-watch (cgo-free build, protocol breakage, pairing keys).
- Risk: unofficial client, against WhatsApp terms. whatsmeow issue 810 has reports of warnings and bans, one about idle accounts.
- Business number: Cloud API webhook. Official, but needs public HTTPS, the GET `hub.challenge` handshake, a secret chosen by
  Meta (ours is generated) and deduplication by message id. Terms restrict AI providers; status in the EEA not confirmed.

## Others

- Slack: internal app + `conversations.history` by polling (Tier 3; internal apps are exempt from the 1/min limit).
- Discord: bot + `GET /channels/{id}/messages?after=`; needs the MESSAGE_CONTENT intent.

## Proposed order

1. Credential store + login + `outlook`. 2. `whatsapp` over wacli. 3. `slack`. 4. `teams`. 5. `discord` and WhatsApp Cloud API on demand.

## Decisions (user, 2026-12-30)

Input sources; the Microsoft app registration is one of Digio, included in the binary, with `--client` for another; the WhatsApp
account risk is accepted for the personal number.
