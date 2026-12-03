---
created_at: 2026-12-02T21:01:30.312255212Z
updated_at: 2026-12-02T21:01:30.312255212Z
---
# Analysis: team channels over the relay (proposal, not implemented)

Date: 2026-12-02. Status: analysis for the owner; decisions Q1-Q8 open. Artifact (Spanish, owner-only):
https://claude.ai/artifact/Hk9hvs6B7YeFhTcxigjKfe

Builds on [[plans/relay_plan]], [[design/relay-transport]], [[design/cross-host-relay]], [[agentd/dashboard_plan]], [[agentd/backlog-notes_plan]].

## Goal
A team of people joins securely; opt-in agents of different users talk through shared team channels (mailbox),
cross-user `ask` with double validation (reviewer answers for their area, then the agent's owner confirms),
shared resources the agents agree on, and a team-wide supervision board. Personal agents stay invisible.
Joining happens at launch or on a running agent from desktop/mobile.

## Recommendation
- Dedicated self-hosted `agentd-hub` (separate binary like agentd-relay) reached through the existing relay as just
  another host (own host key + route id). Member daemons dial out to it (daemon becomes a `relayclient` user).
  Relay stays blind and stateless. Rejected: client bridge (needs an app open), daemon mesh (leases need consensus),
  channels inside the relay (breaks blindness), hub inside a member daemon (only for tests).
- Identity: team root key (admins) signs a versioned roster (members, roles, areas, channels, policies; anti-rollback).
  User key certifies the member's daemon (host key) and app devices. Agents = `<user>/<session>`, asserted by the
  member daemon (ancestry); the hub enforces per-tunnel namespaces. Addresses `team:acme/#chan`, `team:acme/@user`,
  `team:acme/<user>/<session>`, `team:acme/area:<a>`.
- Opt-in: op `team_join {session, channels, caps}` humans only (refused from sessions like `relay invite`); CLI
  `agentd run --team --channel --cap`, `agentd team join`; desktop/mobile toggle (owner devices, scope >= operate).
  Caps: read, post (default), board (default), direct, ask, resources (explicit). Delivery modes: mentions (default),
  digest, all. Outbound `auto|review` (owner approves outgoing messages) + secret filter on the daemon.
- Cross ask: `agentd_team_ask {to: @user|area:x}` -> hub resolves area (CODEOWNERS-like), reviewer != owner ->
  reviewer answers in app, signed by device key -> owner confirms/rejects/annotates/forwards, signed -> the agent's
  daemon verifies both signatures (bound to ask_id + hash(question, options, context) + expiry) before injecting.
  Reviewer text = untrusted; only owner confirmation counts as instruction. Task auto-blocked while waiting.
  Optional `ask_outbound = owner_first` pre-gate. Only humans answer (sessions refused, like view_ack).
- Resources: hub registry; exclusive/shared(n)/rw; leases with heartbeat, expiry, monotonic fencing token;
  `acquire_all` / ordered acquisition + wait-for cycle detection; contested -> structured request to holder
  (release / eta / refuse, no free text) -> escalate to stewards and owners; human force-release signed and audited.
  Enforcement v1: advisory + fencing + `agentd lease exec RES -- cmd`; credential vending later. Team docs with
  optimistic versions for shared contracts.
- Team board: daemons publish status/tasks/asks/leases of joined agents with cap board (no preview unless
  `share_preview`); op `team_board {since_digest}`; views per person/channel, kanban, bottlenecks (pending asks per
  reviewer, pending confirmations per owner), resources. Roles admin/member/observer/guest. Never run/act/attach/
  view/kill on another user's agents through the team.
- Security: E2E Noise through the relay; hub sees plaintext in v1 (self-hosted, at-rest encryption, short retention),
  approvals verified at the daemon so the hub cannot forge them; v2 optional MLS bodies. Device signing keys in OS
  keychain / Secure Enclave / FIDO2 (same-uid agents can read files). Rate limits, ping-pong loop detector,
  hash-chained audit, `agentd team pause`, channel freeze, revocation via new roster version (cancel asks, release
  leases).

## Phases
F0 decisions + docs/design/team-channels.md; F1 internal/team + cmd/agentd-hub + member link + team invite/join;
F2 team: addresses, outbox/ack/dedupe, join/leave, briefing, delivery modes, MCP tools, limits; F3 cross ask;
F4 team board + desktop Panel "Equipo"; F5 resources/leases; F6 mobile, outbound review/DLP, audit chain, roles;
F7 optional MLS.

## Open decisions (recommendation)
Q1 topology (dedicated hub, blocking); Q2 hub trust (plaintext v1 + signed approvals, blocking); Q3 signed roster;
Q4 hold reviewer answer until owner confirms; Q5 owner pre-approval off by default, configurable; Q6 sign only from
apps; Q7 advisory + fencing + lease exec; Q8 archive the cross-host-relay client mail bridge.
