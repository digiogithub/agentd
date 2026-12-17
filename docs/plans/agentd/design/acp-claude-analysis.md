---
created_at: 2026-12-17T22:59:22.242305778Z
updated_at: 2026-12-17T22:59:22.242305778Z
tags:
    - design
    - agentd
    - acp
    - analysis
---
# Analysis: Claude Code over ACP in agentd (2026-12-17)

Input for [[acp-sessions_plan]] (epic AGED-EP-0011). Question by José: how Zed's claude-code-acp was built, whether agentd
should ship it as an extension or support Claude natively, and whether Herdr-like systems do something similar.

## claude-agent-acp (formerly @zed-industries/claude-code-acp)

- TypeScript/Node, ~9k LOC in src/ (acp-agent.ts ~7k, tools.ts ~1.2k at v0.59.0; npm latest 0.118.1 on 2026-12-16).
  Deps `@agentclientprotocol/sdk`, `@anthropic-ai/claude-agent-sdk`. Repo Apache-2.0; ACP registry marks it
  proprietary because the Agent SDK is under Anthropic's Commercial Terms. Very fast release cadence (~60 minors in 5
  months).
- Runtime: Agent SDK `query()` with streaming input; launches the native `claude` binary bundled by the SDK as an
  optional per-platform dependency (not the user's PATH `claude`) unless `CLAUDE_CODE_EXECUTABLE` is set. The SDK
  speaks `--input-format stream-json --output-format stream-json --permission-prompt-tool stdio` plus an undocumented
  bidirectional control protocol (`control_request`/`control_response`: can_use_tool, interrupt, set_permission_mode,
  set_model, ...).
- Mapping: SDK messages and partial stream events become agent_message_chunk / agent_thought_chunk / tool_call /
  tool_call_update; TodoWrite becomes `plan`; canUseTool becomes session/request_permission; ACP modes = permissionMode.
  loadSession, resume and fork supported (same session id as Claude Code). Cancel = query.interrupt() with complex
  backstops (fragile part). Auth reuses ~/.claude credentials; when missing, offers terminal login methods.
- Gaps: SDK and bundled CLI versions must match; Node/npm required; first npx run downloads ~200 MB; many unstable_*
  methods; runs its own claude, not the user's (clashes with wrappers/profiles such as cma).

## Options

a) Upstream adapter as is (npx / PATH binary): minimal work, feature parity with Zed/JetBrains; no version control
   (npx -y = latest per start), needs network + Node on remote hosts, PATH issues under systemd.
b) Managed "extension": agentd installs a pinned adapter version (from the ACP registry, npm dist.integrity checked)
   under ~/.local/share/agentd/acp/claude/<ver>/, `agentd acp install|update`, version stored for restore. A few days of
   work; reproducible and offline after install; agentd manages npm packages (Node required).
c) Native Go: drive `claude -p --input-format/--output-format stream-json` directly. Documented today: stream-json in/out,
   partial messages, --resume/--continue, --permission-mode, --permission-prompt-tool with an MCP tool. Undocumented:
   the stdio control protocol (permissions/interrupt over stdio) that makes the adapter work. Reimplementing 7-9k LOC
   of mapping against an internal protocol that changes with each CLI release = high, permanent maintenance. A reduced
   documented-only variant is possible: stream-json + permissions through an agentd MCP tool
   (`--permission-prompt-tool mcp__agentd__approve`) + SIGINT to interrupt + --resume.
- Codex: `codex app-server` has an officially documented JSON-RPC protocol (threads, turns, approvals, generated
  schema): a native Go driver is viable later; codex-acp wraps it today.

## Others

- Herdr (herdr-core/Desktop/Whip) and its mobile clients (Moshi: PTY + per-harness hooks for approvals; Alma:
  transcript JSONL): no ACP, same approach as agentd's terminal mode.
- Zed: installs Claude Agent from the ACP registry, auth left to the agent. JetBrains co-authors the adapter.
  Neovim CodeCompanion supports ACP.
- mesnada (/www/MCP/mesnada/internal/acp) already has a Go ACP client with permissions and a mock agent: reference.
- harukitosa/claude-code-acp: small community bridge doing option c (stream-json to ACP).
- Claude Squad (tmux/PTY), Conductor (bundled or system claude, mechanism undocumented), claudecodeui, Happy
  (unverified), Crystal (unmaintained).

## Recommendation

Generic ACP client in agentd (as planned) + option b for Claude (pinned, managed adapter; PATH claude-agent-acp as
fallback; unversioned npx last, with a warning; adapter version recorded for restore). No option c now; maybe later a
documented-only native variant behind a flag. Codex: codex-acp now, native app-server driver later. ACP mode would be a
differentiator versus Herdr and its clients.
