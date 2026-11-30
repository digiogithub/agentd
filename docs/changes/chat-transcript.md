# Chat entries from the harness transcript (2026-11-30)

Plan: [[agentd/plans/chat-transcript_plan.md]]. Reference studied: Orca (stablyai/orca, MIT), which builds
its chat from harness transcript files, never from the screen.

## What changed

- `internal/chat` (new): `FromLines` (the desktop's line grouping moved out of `internal/desktopui`),
  with fixes: an unmarked line under a tool call is its output when the lines hold marked prose or the
  session works (the newest tool is `Running`); blank lines inside output kept; Codex `└` output mark;
  empty prompt lines dropped. `Merge` (transcript + screen live tail), `PromptKey`, `SamePrompt`, `UserKeys`.
- `internal/transcript` (new): `Tail` (complete lines, replace/truncate detection) and `Doc` decoders for
  Claude Code JSONL and Codex rollout JSONL.
- `internal/proto/chat.go`: op `chat`, `ChatItem`, `FeatureChat`; `View.Chat` (client-only, `json:"-"`).
- `internal/daemon/chat.go`: lazy per-session tap, binding by prompt matching, op handler; wired in
  `handlers.go`, `relaygate.go` (any scope), `info.go`, `server.go`.
- CLI `agentd chat`; `client.Chat`.
- agentd-desktop: `core` fetches op chat with each view (old daemons remembered per host), the Chat tab
  shows transcript entries, reasoning as a folded card, card state keyed by entry id, spinner on running tools.

## Why

Live chat grouped tools badly and mixed command output with prose: rules over sampled screen text cannot
be exact. The transcript gives typed entries (tool results joined by id).

## Verification

`go test -race ./internal/daemon ./internal/chat ./internal/transcript ./internal/client`, desktop and
`cmd/agentd` packages: ok. Daemon tests with a fake claude session and a synthetic JSONL (bind + live tail).
Manual: a scratch daemon bound a `claude`-profile session to a real Claude Code transcript and printed
grouped tool calls with outputs. Decoders checked against real local Claude and Codex files.
