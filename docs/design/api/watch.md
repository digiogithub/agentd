# Watch subscriptions for clients (op `watch`)

What a client (desktop, mobile) needs to show and manage agentd-watch. Wire types: `internal/proto/watch.go`. Behaviour of
the service: AGENTS.md "Watch subscriptions".

## Access

One op, `watch {action, ...}` → `WatchResult`. Humans on the socket (local, SSH): every action. Relay devices: **owner devices
with scope >= operate that are not limited to sessions**; everything else is `forbidden`. A daemon older than this contract
answers `forbidden` over the relay and `invalid` ("unknown op") when it does not know `watch`: the client hides the feature.
`not_ready` = the daemon knows it but the `agentd-watch` service is not running on that host.

| Action | Arguments | Relay | Answer |
|---|---|---|---|
| `status` | | yes | `version`, `webhook` |
| `sources` | | yes | `sources[]`, the built-in `agentd` first; `def.script` left out |
| `source_show` | `source` | yes | `sources[0]` with the whole `def`, `hash`, `review`; `hook_token` never over the relay |
| `source_approve`, `source_reject` | `source`, `hash` | yes, `hash` required | `sources[0]`; `conflict` = the proposal changed or was already decided: show it again |
| `source_rm` | `source` | yes | `note`; its subscriptions go too |
| `source_add` | `source`, `def` | **no** | a source added by a human is approved at once, so it is only possible on the host |
| `exts` | | yes | `exts[]`: extensions and their options |
| `ls` | `session?`, `source?` | yes | `subs[]` |
| `add` | `source`, `session`, `match?`, `exclude?`, `where?`, `batch_sec?`, `max_per_hour?`, `ttl_sec?`, `once?` | yes | `subs[0]` |
| `pause`, `resume`, `renew`, `rm` | `id` (`renew`: `ttl_sec?`) | yes | `subs[0]` or `note` |
| `test` | `source`, `match?`, `exclude?`, `where?` | yes | `seen`, `matched`, `samples[]` (untrusted external text), `note` |

## Approving

A proposal is a source with `state: "pending"`, or an approved one with `update_pending: true` (its definition or one of its
program files changed; the approved version is what runs meanwhile, or nothing if a file changed).

1. Call `source_show`. `review` is the text to show, whole and as plain text (monospace, no Markdown, no links): it was
   written by the service in Spanish and contains what the agent proposed, with control characters escaped.
2. The user decides after seeing it. Send the `hash` **of that same answer**.
3. `conflict`: load it again, never retry with the new hash on your own.

Approving means running that command unattended with the user's permissions. The list (`sources`) carries the hash of the version
that runs, not the one of the proposal: do not use it to approve.

The same decision is also a mailbox question (`Aprobar` / `Rechazar`) from the proposing session, so it is already in the board
and in the pushes; deciding in one place closes the other. `question_id` (in `sources` and `source_show`) is the mailbox id of
that open question: use it to avoid showing or counting both. A script too long for the
question (over 3000 bytes) is cut there: such a question has only the option `Rechazar`, and answering `Aprobar` returns a
`warning`, closes the question and leaves the proposal pending; approve it with `source_approve`. `question_id` is absent for a moment after the proposal, until the question
is stored, and when nothing is pending.

## Fields worth showing

- Source: `name`, `def.type` (`exec http prometheus webhook lua ext agentd`), `state` (`approved pending rejected`), `running`,
  `down` + `last_error`, `last_run`, `events` (since the service started), `subs`, `proposed_by`.
- Subscription: `id`, `session`, `source`, `match`, `exclude`, `where`, `once`, `state` (`active paused`) + `reason`,
  `expires_at`, `matched`, `unread_events` + `oldest_unread`. The built-in source `agentd` cannot be removed.
- A webhook `def` may have `format` (`whatsapp`) and `secret` (a `${env:}` / `${file:}` reference, never a value); `review` shows both.

## Changes

Event `watch.changed {linked}` (no session; humans and the relay devices above): the service linked or unlinked, or a source, a
proposal or a subscription changed state. It is not published for each event read, so counters (`events`, `matched`,
`unread_events`, `last_run`) need a refresh while the page is open (every 10 s is enough). Subscribing with `kinds: ["watch"]`
is `invalid` on older daemons.
