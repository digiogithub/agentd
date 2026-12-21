# Typed approval transport (op `approval_*`)

Status: implemented 2026-12-21 (local, not released). Story SEN-US-0099 (alchemai-sentinel), agentd side.
Consumers: the `sentinel` client (requester: inside an agentd session, or as the user outside any session) and
agentd-app (answers). Revision 2 (2026-12-21, asked by sentinel): local human requesters, response 32 KiB.
Broker protocol (envelope contents): `/www/MCP/Alchemai/alchemai-sentinel/docs/broker-protocol.md`.

agentd is a courier. It never parses, judges or stores the envelope beyond the life of the request,
never types anything into the agent's terminal and never holds a secret. Who approved is decided by the
broker, which verifies the device signature inside the response; agentd only restricts who may *deliver*
a response.

## Model

An approval is held in daemon memory only:

| Field | Type | Notes |
|---|---|---|
| `id` | string | `[A-Za-z0-9._-]{1,64}`, chosen by the requester (sentinel: the request id, 24 hex). Unique per daemon while the record lives. |
| `requester` | string | the caller identity set by the daemon: a session name or `human:<user>` (socket or SSH; never a relay device) |
| `session` | string | the requester session; omitted for a human requester |
| `state` | string | `pending`, `answered`, `expired`, `cancelled` |
| `envelope` | string | the requester's JSON object text, **byte for byte** (a JSON string on the wire, never re-encoded) |
| `response` | string | the answer's JSON object text, byte for byte; only in state `answered` |
| `created_at` | RFC 3339 | |
| `expires_at` | RFC 3339 | from the request; after it no answer is accepted |
| `closed_at` | RFC 3339 | when it left `pending` |
| `reason` | string | for `cancelled`: `requester` (op cancel), `session_exited`, `session_removed`; for `expired`: `expires` |
| `by` | string | for `answered`: `human:<user>` or `device:<id>` (relay device) |

Limits: envelope 1..131072 bytes and a JSON object (`{` after leading whitespace, valid JSON); response
1..32768 bytes and a JSON object; `expires_at` must be in the future and at most 24 h ahead.
Per requester: at most 4 `pending` approvals and 20 submits per 10 minutes (`busy` beyond, data
`{reason: "rate"}` / `{reason: "pending"}`).

Lifecycle: `pending` → `answered` | `expired` (at `expires_at`, swept every second) | `cancelled`
(requester op `approval_cancel`, requester session exited or removed). A closed record stays readable for
10 minutes, then is dropped (`not_found`). Records are lost on daemon stop **and on `agentd daemon
upgrade`**: a requester that gets `not_found` for an id it submitted must treat it as cancelled.

## Ops

Answers of `approval_submit`, `approval_wait`, `approval_cancel` and `approval_answer` never carry the
envelope (the caller already has it, or reads it with `approvals`); `response` is present only in the
answers of `approval_submit` and `approval_wait`, i.e. to the requester (and to a human on the socket).

All ops use the normal socket protocol (`{"op", "args"}` → `{"ok", "data"}` / `{"ok": false, "error",
"code"}`). `info.features` lists `approval`; an older daemon answers `invalid` "unknown op" on the socket and
`forbidden` over the relay.

### `approval_submit {id, envelope, expires_at, wait_ms?}` → `Approval`

Caller: a running session or a local human (socket or SSH); relay devices `forbidden`. Creates the record, publishes
`approval.changed`, sends the push. `wait_ms` (0..300000, default 0) blocks until the record closes or the
wait ends, then answers the current record. Resubmitting an existing id from the same requester with the
identical envelope and `expires_at` is idempotent (returns the record, waits if asked); anything else with
that id is `exists`. Errors: `invalid` (id, envelope, expires), `busy` (limits), `exists`.

### `approval_wait {id, wait_ms}` → `Approval`

Caller: the requester session, or a human on the socket (any id); relay devices `forbidden`. Long poll, `wait_ms` 0..300000 (0 = get).
Returns when the record is no longer `pending` or the wait ends (state still `pending`). `not_found` for an
unknown or dropped id. The request is abandoned when the client disconnects.

### `approval_cancel {id}` → `Approval`

Caller: the requester session or a human on the socket. `pending` → `cancelled` (reason `requester`);
an already closed record is `conflict`.

### `approvals {states?[], since_digest?}` → `{approvals: [Approval], digest, not_modified?}`

Caller: humans on the socket and owner relay devices (not guests), any scope ≥ `operate`; session-limited
devices see only sessions inside their globs (and no human-requested record). Sessions `forbidden`. Default `states` = `["pending"]`.
Order: oldest first. `envelope` is included byte for byte; `response` is **never** listed (only the
requester reads it). `digest` = `a` + 16 hex of SHA-256 over `(id, state)` pairs; a matching
`since_digest` answers `{approvals: [], digest, not_modified: true}`.

### `approval_answer {id, response}` → `Approval` (without `envelope` and `response`)

Caller: humans on the socket and owner relay devices with scope ≥ `operate`, not guests, id's session
inside the device's globs. Sessions `forbidden` (also with `[security] agent_type`). Only a `pending`,
unexpired record: otherwise `conflict` (data `{state}`), unknown `not_found`. First answer wins. The
response is stored byte for byte and handed to the requester; nothing is typed into any terminal.

## Event

`approval.changed` — `session` = requester session (none for a human requester), data `{id, requester, state,
reason?}`. Never the envelope or the response.
Visibility: humans (socket and owner devices within their globs) and the requester session itself.
`subscribe {kinds: ["approval"]}` filters them. Published on submit and on every state change.

## Board

`board` gains `approvals: [{id, requester, session?, created_at, expires_at}]` (pending only, oldest first, owner callers
only, like `questions`; no envelope). The board digest covers their ids. Desktop shows "pending, approve on
your phone" from this and never answers.

## Push

Reason `approval`, added to the default `[push] on` (`["question","permission","team_direct","approval"]`;
a config with its own `on` list must add it). Never any content from the envelope, whatever
`include_preview` says.

- Notification: title `<session> pide aprobación` (`Aprobación pendiente` for a human requester), body
  `<host_label>`, tag `<host>/<requester>/approval/<id>`, collapse key = requester, Android channel `agentd_attention`, high priority.
- Data: `{v, host, host_ref, requester, session?, reason: "approval", approval_id, link}`;
  `link` = `agentd://open?h=<host_label>[&s=<session>]&approval=<id>`.
- Not debounced per session (each id is its own push); the per-requester submit limit bounds the rate.
- Data-mode tokens get `resolved` (`resolves: "approval"`, same tag, `approval_id`) when the record closes.

## CLI

All JSON goes to stdout, diagnostics to stderr.

```
agentd approval request --id ID (--expires RFC3339 | --ttl 5m) [--wait 5m] < envelope.json
agentd approval wait ID [--wait 5m]
agentd approval cancel ID
agentd approval ls [--all] [--json]
agentd approval answer ID < response.json        # humans; for tests and scripts
```

`request` reads the envelope from stdin and strips one trailing newline (`\n` or `\r\n`); every other
byte is kept. `request` and `wait` print the `Approval` JSON (one line) and exit:

| Exit | Meaning |
|---|---|
| 0 | `answered` (response in the printed JSON, field `response`) |
| 3 | `expired` |
| 4 | `cancelled` (or `not_found` for `wait`, see Lifecycle) |
| 5 | still `pending` when `--wait` ran out (default for `request` without `--wait`) |
| 2 | usage or `invalid` |
| 1 | any other error (daemon unreachable, `forbidden`, `busy`, `exists`) with the daemon code on stderr |

A `--wait` longer than 300 s loops on `approval_wait` until the deadline.

## MCP

None. Agents do not drive approvals through MCP; the `sentinel` binary uses the CLI or the socket.

## Audit

`daemon.log` lines `approval` with id, requester, state, reason, caller (`human:…`/`device:…`), sizes; the
relay audit records `approval_answer` by devices. Never the envelope or the response.

## Not in scope

Persistence across restarts, verification of any signature, any secret, MCP tools, the desktop answering.
