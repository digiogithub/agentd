# Plan: team channels (agentd-hub)

Design (normative): [[design/team-channels]]. Analysis: [[agentd/design/team-channels-analysis]].
Epic: `AGED-EP-0008` (stories AGED-US-0052..0066: 0052 team core, 0053 config, 0054 hub, 0055 daemon link, 0056 mailbox v5, 0057 channels, 0058 cross ask, 0059 desktop approvals, 0060 team board, 0061 desktop board, 0062 leases, 0063 hardening/docs, 0064-0066 mobile M1-M3). Decisions Q1-Q8 accepted 2026-12-02. Status (2026-12-03): F0-F6 and M1-M3 implemented and verified (full `go test -race` green except two pre-existing failures), mobile live-tested against snapshot 4; nothing committed yet.

Each story is independently testable (`go test` of the packages touched, `-race` for hub/daemon/delivery).
Never a real agent CLI in tests: fake agent, in-process relay and hub. Model column = who implements it
(Opus subagent: protocol, security, state machines; Sonnet subagent: well-specified mechanical work;
agentd-app: the mobile repository's own agent).

| Phase | Story | Scope | Depends on | Model |
|---|---|---|---|---|
| F0 | design + plan | `docs/design/team-channels.md`, this plan, gintrack epic | - | coordinator |
| F1 | team core | `internal/team`: statements, ES256 sign/verify, kid, roster chain verify, addresses, hub wire types, limits, vectors `testdata/statements.json` | F0 | Opus |
| F1 | team config/state | `internal/config/team.go` (`[team.<name>]`), `config.TeamDir`, `link.json` / `joins.json` / `roster.json` stores (0600, atomic) | F0 | Sonnet |
| F1 | hub server | `cmd/agentd-hub`, `internal/hubstore` (SQLite schema v1), `internal/hub`: relay host link, Noise admission (pair/connect), invites, pending members/devices, roster propose/verify/push, `hello`, `subscribe` + event ring | team core | Opus |
| F1 | daemon team link | `team join` (IKpsk2 pair), link manager per team (`relayclient`, reconnect), roster chain persistence, ops `team_status/team_invite/team_pending/team_roster_propose/team_device_add` (humans), CLI `agentd team join|invite|status|members|pause|resume` | team core, config, hub server | Opus |
| F2 | mailbox v5 + outbox | schema v5 columns + `team_outbox`, store methods (enqueue, due, mark sent/failed, inbound insert with gid dedupe), team notice text | F0 | Sonnet |
| F2 | channels | hub `post`/`join`/`leave`/per-user queues/acks/limits/loop guard; daemon ops `team_join/team_leave`, `run --team`, briefing, delivery modes (mentions/digest/all), outbound review, secret filter, MCP `agentd_team_send/roster`, `SessionInfo.team`, handoff | F1, mailbox v5 | Opus (hub + daemon wiring), Sonnet (secret filter, MCP tools, CLI) |
| F3 | cross ask | hub ask state machine (owner_first, ttl, cancel), daemon verification + local reply + injection, task auto-block, ops `team_ask_answer/confirm/asks`, MCP `agentd_team_ask`, CLI | F2 | Opus |
| F3 | desktop approvals | device key in OS keychain (P-256), statement signing, ask cards (reviewer/owner), pending members + genesis/roster signing, outbox review | F3 cross ask, team core | Sonnet |
| F4 | team board | daemon publish + hub `board` + `team_board` proxy + CLI | F2 | Sonnet |
| F4 | desktop team board | Panel "Equipo": per person/channel, kanban, bottlenecks, resources | team board | Sonnet |
| F5 | leases | hub leases, fencing, acquire_all, deadlock detection, negotiation, force_release; daemon ops + MCP + `agentd lease exec` | F2 | Opus |
| F6 | hardening | hash-chained audit (hub + daemon), retention, `team pause`, channel freeze, `approvals_require_hw` | F3 | Sonnet |
| F6 | docs/release | AGENTS.md contracts + key behaviours, README, release pipeline builds `agentd-hub` | all | Sonnet |
| M1 | mobile keys | agentd-app: hardware P-256 device key, statements (Dart), pass Go vectors, Dart client for `team_*` ops | team core vectors | agentd-app |
| M2 | mobile approvals | reviewer and owner ask cards, push actions, pending members + roster signing | F3 | agentd-app |
| M3 | mobile team | join toggle in session, team board tab, outbox review, lease force-release | F4, F5 | agentd-app |

## Execution notes
- Subagents work in git worktrees; the coordinator reviews, runs `gofmt`/`go vet`/`go test`, merges into main
  locally and records each change under `agentd/changes/` in the KB. No push without the owner.
- A story is done only with tests passing and the design doc updated if the contract moved (and AGENTS.md
  at F6, or earlier when a package contract appears).
