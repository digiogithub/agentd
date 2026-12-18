---
created_at: 2026-12-17T22:54:43.367425467Z
updated_at: 2026-12-17T23:22:33.062569966Z
tags:
    - plan
    - agentd
    - acp
importance: 0.5
---
# Plan: ACP sessions (launch agents over the Agent Client Protocol)

Status: **in progress** (2026-12-17). Epic AGED-EP-0011. Request by José (2026-12-17): an agent can be launched in
normal (terminal / screen reading) mode or in ACP mode, chosen from the desktop and mobile apps; the user picks which
mode is the default; an ACP session has no terminal view and no Chat/Terminal selector, only the chat.

Builds on [[api-gateway-plan]] (semantic view, act), [[chat-transcript_plan]] (op chat), [[desktop_plan]],
[[relay-launch_plan]] (run over the relay, `harness_bins`), [[daemon-upgrade_plan]] (handoff), [[session-restore]].

## Research (2026-12-17)

ACP = JSON-RPC 2.0 over the agent's stdio, protocol version 1 (https://agentclientprotocol.com/protocol/overview).
Agent commands (registry https://agentclientprotocol.com/get-started/agents):

| harness | ACP command (profile default `acp_cmd`) |
|---|---|
| claude | `claude-agent-acp` if on PATH, else `npx -y @agentclientprotocol/claude-agent-acp` (wraps the Claude Agent SDK) |
| codex | `codex-acp` if on PATH, else `npx -y @agentclientprotocol/codex-acp` |
| pando | `pando acp` |
| opencode | `opencode acp` |
| gemini | `gemini --acp` |
| grok | `grok agent stdio` |
| agy | `agy acp` |

Client surface used: `initialize` (clientCapabilities: no fs, no terminal: the agent uses its own tools on disk),
`authenticate` (only reported, never driven: a session whose agent needs login fails with a clear error), `session/new
{cwd, mcpServers}`, `session/load` / `session/resume` when the agent advertises them (restore), `session/prompt`
(text + image blocks when `promptCapabilities.image`), `session/cancel`, notifications `session/update`
(`user_message_chunk`, `agent_message_chunk`, `agent_thought_chunk`, `tool_call`, `tool_call_update`, `plan`,
`available_commands_update`, `current_mode_update`; others ignored), agent request `session/request_permission`
(options `allow_once|allow_always|reject_once|reject_always`, outcome `selected|cancelled`). Unknown agent requests
answer JSON-RPC `-32601`.

Decision: **own small JSON-RPC client in `internal/acp`** (stdlib only) instead of `github.com/coder/acp-go-sdk`: the
in-place upgrade must carry in-flight request ids and the stream position across `exec`, which an SDK connection hides.
Only the subset above is typed; unknown fields are ignored.

## Contract

### Wire (`internal/proto`)
- `RunArgs.Mode` = `""` (profile default `run_mode`, built-in `terminal`) | `terminal` | `acp`. `acp` needs a harness
  with an `acp_cmd` and no explicit `cmd` (an explicit cmd = `invalid`); `harness: "shell"` + `acp` = `invalid`.
- `SessionInfo.Mode` = `acp` (omitted for terminal sessions), `SessionInfo.ACP` = `{agent?{name, version}, session_id,
  modes?[], mode?}`.
- `info.features` += `acp`; `harness_bins[]` entries gain `acp_available` + `acp_path` (resolved like the run command;
  npx counts when `npx` resolves).
- Op `chat` on an ACP session: `source: "acp"`, items from the ACP stream (same `proto.ChatItem` kinds: user, agent,
  tool with call/output/status, reasoning, note), same digest/after/output_max/id rules.
- Op `view` on an ACP session: built from the ACP state: `status` (`starting` until session/new answered, `working`
  while a prompt is in flight, `waiting` while a permission request is open, `idle`, `exited`), `lines` = chat items
  flattened, `options` = the open permission request's options (kind `permission`, ids = optionId hashed with the
  request), `dialog.question` = the tool call title, `input.state` `empty`. Revision/epoch rules unchanged.
- Act on an ACP session: `prompt` = `session/prompt` (`busy` reason `working` while a prompt is in flight unless
  `force`; force on a working session = cancel current turn, then prompt), `choose` = answer the permission request
  (revision + epoch required, `conflict` when it is no longer open), `interrupt`/`cancel` = `session/cancel` (and any
  open permission answered `cancelled`), `keys` = `invalid` "acp session has no terminal".
- PTY-only ops on an ACP session answer `invalid` "acp session has no terminal": `attach`, `type`, `dump` (dump text =
  the chat flattened is acceptable instead: decided: `dump` returns the chat as plain text, `ansi`/`cells` invalid),
  hc `terminal.attach`.

### Daemon
- `internal/acp`: framing (newline-delimited JSON), `Conn` (requests out with ids, notifications, agent→client requests,
  pending map exportable for handoff), typed messages, `State` (fold of updates into chat items, plan, modes,
  permission), pure fold tests with recorded vectors.
- `internal/testutil/fakeacp`: a fake ACP agent (Go test binary / `go run`) scripted by env: streams chunks, tool calls,
  asks permission, sleeps, exits. Tests never run real agents.
- `internal/daemon/acpsession.go`: an ACP session owns the process (pipes, own process group, env as `run`:
  `AGENTD_ID/SOCKET/TOKEN`, env_base, strip rules), the `acp.Conn`, the folded state and a log
  (`logs/<session>.log` = the JSON-RPC stream, size cap as PTY logs). The registry `entry` gets `acp *acpSession`
  (exactly one of `sess`/`acp` set); helpers `e.pid()`, `e.state()`, `e.done()` replace direct `e.sess` calls where
  both kinds apply.
- MCP: `session/new.mcpServers` = `[{name: "agentd", command: <agentd binary>, args: ["mcp"], env: AGENTD_*}]` so the
  agent has the mailbox/task/team tools (ancestry identity also works: the MCP server is a child of the agent).
- Identity: ancestry uses the agent pid; token = the session's `AGENTD_TOKEN`.
- Delivery: an ACP session is a `delivery.Target`; injection = `session/prompt` with the notice text when idle (no
  paste verification: the prompt is accepted or the request fails).
- Turns: one turn per prompt (origin act|mail|program), outcome from `stopReason` (`cancelled` = aborted).
- Tasks: a `plan` update replaces the session's task list (ids `p1..`, origin `acp`), unless the agent set tasks itself
  through agentd (then plan updates are ignored for that session).
- Events: same kinds (`status.changed`, `view.changed`, `attention.changed` on permission, `turn.completed`,
  `session.*`); push/notify `permission` and `waiting` work unchanged.
- kill/rm/Terminate: `session/cancel`, close stdin, SIGTERM the group, SIGKILL after 3 s.
- Restore: `last-sessions.json` entry gets `mode: acp` and `conversation_id` = ACP sessionId; `restore` uses
  `session/resume` (no replay) or `session/load` (replay folded into the chat) when advertised, else a new session.
- Upgrade handoff: pipe fds (stdin w, stdout r, stderr r) passed like PTY masters, plus `acp.Conn` state (next id,
  pending outbound requests with method, open inbound permission request id, partial line buffer) and the folded state.
- Relay: `run {mode}` allowed for the same devices as `run` (no cmd: the profile's `acp_cmd`).
- Config: profile keys `acp_cmd` (argv), `run_mode` (`terminal`|`acp`, default terminal); built-ins per the table.

### Clients
- Desktop: Nueva sesión gets `MODO` = `Terminal` | `ACP` (target agentd only; ACP disabled with a reason when the
  harness has no `acp_available`, or the daemon lacks feature `acp`); default from `Settings.LaunchMode`
  (`terminal`|`acp`, Ajustes > Agentes "Modo de lanzamiento por defecto"). An ACP session view: no Chat/Terminal
  selector, no Terminal tab, chat from op chat (source acp), permission requests as option buttons (act choose),
  "Detener" = act interrupt. Agents list rows marked `ACP`.
- Mobile (agentd-app, delegated): same behaviour.

## Phases (stories)

1. **AGED-US-0082 `internal/acp` + fakeacp + profile keys + harness_bins acp** (tests: framing, fold vectors, conn
   with the fake agent, handoff export/import). Done (e4c1bd6).
2. **AGED-US-0083 Daemon ACP sessions**: run mode, entry kind, ls, kill/rm, identity, view/chat/act, delivery, turns,
   tasks, events, refusals, restore, upgrade handoff, relay gate, CLI `agentd run --acp`, `agentd ls` MODE column,
   `agentd chat` works. `go test -race` of daemon/delivery/session.
3. **AGED-US-0084 Desktop**: launch mode + default setting + chat-only session view + fake backend. Done (3e86427).
4. **AGED-US-0085 Mobile** (agentd-app agent). Done in agentd-app 15c055c (not pushed).
5. **AGED-US-0086 Managed pinned adapters** and **AGED-US-0087 native Claude bridge prototype** (decision below).
6. Docs (AGENTS.md contract, README), change notes, release (needs José's OK).

## Open questions (proceeding on the recommendation)
- Q1 Default mode lives in each client's settings (recommended, as asked) plus the daemon profile `run_mode` for CLI
  runs; not synchronised between clients.
- Q2 claude/codex adapters through `npx` when no binary is installed (first launch downloads the package).
- Q3 Agents whose ACP adapter needs a login the CLI has not done: the session exits with the agent's auth error shown
  in the chat; agentd never drives a login.

## Decision 2026-12-18: Claude Code integration (José, answer to ask #4536)

"B ahora + prototipo C documentado detrás de flag". Analysis in [[acp-claude-analysis]].

- **B, AGED-US-0086 (default path)**: agentd manages pinned ACP adapters. `agentd acp install|update|ls [HARNESS]`
  installs `@agentclientprotocol/claude-agent-acp` (and codex-acp) at a pinned version (ACP registry version, npm
  `dist.integrity` checked) under `~/.local/share/agentd/acp/<harness>/<version>/` with a `current` pointer;
  `config.ResolveACP` prefers the managed install, then `acp_cmd` on PATH, then `acp_fallback` (npx, with a warning in
  `harness_bins`). The adapter version is recorded in the session's ACP info and in `last-sessions.json` so `restore`
  uses the same one while it is installed.
  Status 2026-12-18: implemented in `internal/acpinstall` + `cmd/agentd/acp.go` (`agentd acp install|update|ls|rm|use`),
  pins claude-agent-acp 0.118.1 and codex-acp 2.16.1 (ACP registry), `config.ResolveACPFrom` + `daemon.resolveACP`,
  `harness_bins` `acp_source`/`acp_version`/`acp_warning`, `SessionInfo.acp.adapter_version`, `last-sessions.json`
  `acp_adapter_version`. Change note [[agentd/features/acp-managed-adapters]].
- **C, AGED-US-0087 (prototype, opt-in)**: `agentd acp bridge claude`, an ACP agent written in Go inside agentd that
  drives the user's own `claude` CLI only through documented interfaces: `claude -p --input-format stream-json
  --output-format stream-json --verbose --include-partial-messages`, `--resume <id>` for load/resume, permissions through
  `--permission-prompt-tool` pointing at an MCP tool the bridge serves (it turns the call into
  `session/request_permission`), cancel by SIGINT. Enabled per profile (`acp_cmd = ["agentd", "acp", "bridge",
  "claude"]` or a profile flag `acp_native = true`); never the default. The daemon's ACP client is unchanged: the bridge
  is just another ACP agent.
  Status 2026-12-18: prototype implemented in `internal/acpbridge` + `cmd/agentd/acpbridge.go` (`agentd acp bridge
  claude`, hidden `agentd acp bridge-mcp`); enabled only by `acp_cmd`, no `acp_native` flag (no config change). Uses
  `--session-id <uuid>` so the ACP session id is known at session/new. Change note [[agentd/features/acp-claude-bridge]].
