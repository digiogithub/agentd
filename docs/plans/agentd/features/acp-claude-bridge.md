---
created_at: 2026-12-17T23:33:27.704919529Z
updated_at: 2026-12-17T23:33:27.704919529Z
tags:
    - agentd
    - acp
    - feature
    - claude
---
# ACP Claude bridge (prototype, AGED-US-0087), 2026-12-18

Builds on [[acp-sessions_plan]] ("Decision 2026-12-18" item C) and [[acp-claude-analysis]]. Not committed yet.

## What changed
- New package `internal/acpbridge`: an ACP agent (server side) that drives the user's `claude` CLI only through documented print-mode interfaces.
  - `bridge.go`: `Run(ctx, r, w, Options)`, initialize (agentInfo `agentd-claude-bridge`, loadSession true, sessionCapabilities.resume, promptCapabilities image + embeddedContext, mcpCapabilities http/sse), session/new (bridge UUID -> `--session-id`, = ACP sessionId), session/load (replay) and session/resume (`--resume`), auth check `claude auth status` (exit 1 -> -32000), MCP config merge, unix permission socket.
  - `session.go`: claude process per session (own process group), stream-json parsing (stream_event text/thinking deltas, assistant text/thinking/tool_use, user tool_result, result), TodoWrite -> plan, cancel = SIGINT (turn ends cancelled on result or exit, kill after grace, next prompt waits up to 1 s then resumes), permission -> session/request_permission (allow_once, allow_always per tool name, reject_once) -> `{"behavior":"allow","updatedInput":...}` / `{"behavior":"deny","message":...}`.
  - `mcp.go`: `NewMCPServer`/`RunMCP` (go-sdk, low-level AddTool, single text block, no structuredContent), tool `approve`.
  - `mapping.go`: tool kinds/titles/locations, plan entries, prompt content (images as base64 image blocks), stop reasons, auth text detection.
  - `replay.go`: handlePrompt, transcript replay via `internal/transcript`.
- `cmd/agentd/acpbridge.go`: `agentd acp bridge claude [--claude-bin] [--no-auth-check] [--log-level] [-- args]` and hidden `agentd acp bridge-mcp --sock --session`, dispatched from `init()` before cobra (no edit of main.go; another agent was editing cmd files). Register under the `acp` parent when it exists.
- AGENTS.md: package row + "ACP Claude bridge (prototype)" paragraph. Plan: status line under item C.

## Why
José's decision: B (managed adapter) default, C as documented-only prototype behind a profile flag (`acp_cmd = ["agentd","acp","bridge","claude"]`).

## Gaps vs the official adapter
No modes / set_mode (permission mode only via `-- --permission-mode`), no model switch, no fork, no in-turn interrupt receipt (SIGINT may end the process; bridge resumes), permission prompt tool input schema not formally documented (tool_name/input/tool_use_id assumed), no suggestions/updatedPermissions (allow_always is bridge-memory only), load replay depends on undocumented transcript format, no slash command list (available_commands), subagent messages not nested, no diff content for edits.

## Verification
gofmt clean; `go vet ./...` clean; `go test -race -count=3 ./internal/acpbridge` pass (14 tests: initialize, args, MCP merge, streaming dedupe, tool calls, TodoWrite plan, stop reasons, permission deny/allow/always through the real MCP helper, cancel+resume, load replay + resume, auth errors, image prompt, unknown session, mapping); `go test ./cmd/...` pass; `go list -deps ./cmd/agentd | grep -c mygo` = 0; manual `agentd acp bridge claude` initialize smoke test. The fake claude is the test binary (TestMain roles), never the real claude.
