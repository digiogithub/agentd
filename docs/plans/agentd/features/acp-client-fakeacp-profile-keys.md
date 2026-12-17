---
created_at: 2026-12-17T23:10:24.726946064Z
updated_at: 2026-12-17T23:10:24.726946064Z
tags:
    - feature
    - agentd
    - acp
---
# AGED-US-0082: internal/acp, fakeacp, ACP profile keys, harness_bins acp (2026-12-18)

Phase 1 of [[acp-sessions_plan]] (epic AGED-EP-0011). Daemon ACP sessions are [[AGED-US-0083]].

## What changed
- New package `internal/acp` (stdlib + proto): `types.go` (typed ACP v1 client subset: initialize, session/new|load|resume|prompt|cancel|set_mode, `ParseUpdate`, `ParseRequestPermission`, `Selected`/`Cancelled`), `conn.go` (`Conn`: JSON-RPC 2.0 NDJSON, Call/Notify/Respond, handlers on the read goroutine, -32601 for unhandled requests, 8 MiB line cap with skip, `Export`/`NewConnFromState` for the upgrade handoff, `OnOrphanResponse`, read deadline = detached), `client.go` (typed helpers), `state.go` (`State` fold into proto.ChatItem, plan, modes, commands, open permission; JSON export/import; ids `u-N a-N r-N s-N t-<toolCallId>`).
- `internal/testutil/fakeacp`: scripted fake ACP agent (env FAKEACP_* + script file). `testutil.BuildFakeACP`.
- `internal/config/acp.go`: profile keys `acp_cmd`, `acp_fallback`, `run_mode` (`ACPConfig` embedded in `ProfileConfig`, `Profile.ACP`), `BuiltinACP` table, `Config.ACP(harness)`, `ResolveACP(keys, lookPath)`, `ErrNoACP`. Fallback (npx) represented as `acp_fallback`.
- `internal/daemon/info.go`: `harnessBins(cfg, ...)` fills `acp_available`/`acp_path`; `relaygate.go` drops `acp_path` for relay devices. No `FeatureACP` yet.
- AGENTS.md: contract rows + "ACP launch keys" paragraph + harness_bins text.

## Why
Building blocks for launching agents over ACP (chat-only sessions) chosen from desktop/mobile.

## Verified
gofmt, go vet ./..., go test -race internal/acp (conn framing/routing/-32601/oversize/export-import with orphan; fold golden vectors claude_turn + plan; fake agent turn, cancel, load/resume/auth/exit), internal/config, internal/daemon -race.
