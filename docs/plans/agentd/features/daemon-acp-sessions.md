---
created_at: 2026-12-17T23:33:10.362787086Z
updated_at: 2026-12-17T23:33:10.362787086Z
tags:
    - feature
    - agentd
    - acp
---
# Daemon ACP sessions (AGED-US-0083)

Date: 2026-12-18. Builds on [[acp-sessions_plan]] and [[acp-client-fakeacp-profile-keys]] (AGED-US-0082); consumed by the desktop launch mode story (AGED-US-0084).

## What changed
- op `run {mode}` (`""` = profile run_mode, `terminal`, `acp`); CLI `agentd run --acp` / `--mode`, `agentd ls` MODE column.
- ACP process: pipes, own process group, env like PTY runs (no TERM), `initialize` → `session/resume` | `session/load` | `session/new` with agentd's own MCP server; auth error = chat note + exit; JSON-RPC stream + stderr in `logs/<session>.log` with the PTY log cap.
- Registry entry holds `sess` XOR `acp`; helpers in `entrykind.go` (name/state/pid/spec/done/exitCode/startedAt/closeSession/signal). PTY-only ops (attach, type, act keys, dump ansi/cells, hc terminal.attach) refuse with "has no terminal".
- View from ACP state (statuses starting/working/waiting/idle/exited, permission options kind `permission`, dialog = tool title, instance = request id); chat source `acp` (shared `finishChat` for digest/after/output_max/id); act prompt/choose/interrupt/cancel (`busy` reason `working`, `proto.BusyWorking`; force cancels then prompts); images uploaded for the session become image blocks.
- Delivery: `delivery.Prompter` interface; ACP sessions get the notice as `session/prompt` when idle.
- Turns per prompt (origin act/mail/program, cancelled = aborted); plan updates → task list (ids p1.., origin `acp`, `proto.TaskOriginACP`) until the agent sets tasks itself (`entry.agentTasks`).
- Restore: `LastSession.Mode`, resolved ACP cmd, conversation_id = ACP session id; restore via `runWith(…, acpLaunch{cmd, resume})`.
- Upgrade: `handoffSession.ACP` (`handoffACP`: dup'ed pipe fds, `acp.ConnState`, `acp.State` JSON, phase, sid, caps, prompting, promptSeq…); `acpAdopt` rebuilds; pending prompt answer = orphan response ends the turn.
- `info.features` += `acp`.

## Files
internal/daemon/{acpsession,acprun,acpview,acpact,acpupgrade,entrykind}.go (new); act.go, attach.go, chat.go, delivery.go, env.go (`addPathDir`), handlers.go (`runWith`), info.go, mailboxops.go, restore.go, server.go, tasks.go, upgrade.go, view.go; internal/delivery/delivery.go; internal/hcompat/attach.go; internal/proto/{act,note}.go; cmd/agentd/main.go; AGENTS.md ("ACP sessions"), README.md.

## Verification
Tests with fakeacp: internal/daemon/acp_test.go (run/chat/view/refusals/kill/rm, permission choose, busy/force/interrupt, mailbox delivery + plan tasks + token identity, auth required, restore resume/load, run_mode default), acp_internal_test.go (ancestry identity, upgrade handoff with a turn in flight), relay gate cases for run mode acp. gofmt, go vet, go test -race on daemon/delivery/session/acp, go test ./....
