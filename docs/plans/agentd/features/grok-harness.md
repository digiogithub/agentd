---
created_at: 2026-12-08T20:39:01.695606522Z
updated_at: 2026-12-08T20:39:01.695606522Z
tags:
    - feature
    - agentd
    - harness
    - grok
---
# Grok Build support: OSC 7501 probe answer + built-in grok profile (2026-12-08)

Phases F1 and F2 of [[agentd/plans/grok-harness_plan.md]]. Commits ae8c003 (F1) and 3660657 (F2), not pushed yet.

## What changed
- **F1** `internal/session/snapshot.go`: the OSC 7501 handler answers the Program Status Protocol support probe `OSC 7501 ; ? ST` with `ESC ] 7501 ; ? ESC \` via new `Session.queueReply` (same queue, bound and `SetReplyForwarding` rule as emulator replies). `internal/screen/progstatus.go`: `IsOSC7501Query`. Grok Build (`program_status = "auto"`) only reports working/blocked/done after that answer; before, it never reported.
- **F2** `internal/config/config.go`: built-in profile `grok` (constants `GrokPromptRegex`, `GrokHeaderRegex`, `GrokBusyRegex`, `GrokInfoRegex`, `GrokSpinnerChars`): prompt marker `❯`, prompt regex `(?m)^( *│ *)?❯( |$)`, header = context counter row, busy = spinner rows, info = `minimal · /help`, `▸ Watchers N`, consent banner. `info.harnesses` now lists grok. AGENTS.md and README updated.

## Why
On grok@rsphp (profile default) every act prompt from agentd-app was `busy` (reason input): the empty input row read as `❯`. The view's history re-recorded the whole viewport after a gap on every frame (header counter, spinner, banner as transcript).

## Verification
- Tests: `TestOSC7501SupportProbe` (session, -race; answer arrives before the DA reply; none with forwarding off), `TestIsOSC7501Query`, `TestBuiltinGrok`, updated `TestBuiltinDefaults`, `TestProfileNames`, `TestPingEpochAndInfo`. `go vet`, gofmt, `go test ./...` green; `-race` on session and daemon.
- Offline replay of the real logs (probe test, not committed): input text now empty in both modes; chrome rows classified header/info; full-screen gaps from one per frame to 8 in 6 MB.
- Live: `grok --minimal --trust` session grok-min@agentd, test prompt delivered by the mailbox (paste verified, submitted, answered). The running daemon still has the old binary: F1/F2 take effect after `agentd daemon upgrade` and a grok restart with `--profile grok` (or `--harness grok`).

## Findings for later phases
`--minimal` (scrollback-native) reads far better than the full screen TUI. Pending: sticky prompt + `▲` in full screen (F3), tool marks `◆`/`◈`, thinking `┃` blocks and `Worked for` in chat (F4), fixtures (F5). `grok --trust` (hidden flag) skips the folder trust dialog.
