---
created_at: 2026-12-08T20:39:02.484596633Z
updated_at: 2026-12-08T20:44:17.63959514Z
tags:
    - feature
    - agentd
    - harness
    - grok
importance: 0.5
---
# Grok Build support: OSC 7501 probe answer, built-in grok profile, harness_args (2026-12-08)

Phases F1 and F2 of [[agentd/plans/grok-harness_plan.md]], plus profile key `harness_args`. Commits ae8c003 (F1), 3660657 (F2), the harness_args commit; released as v0.20.0.

## What changed
- **F1** `internal/session/snapshot.go`: the OSC 7501 handler answers the Program Status Protocol support probe `OSC 7501 ; ? ST` with `ESC ] 7501 ; ? ESC \` via new `Session.queueReply` (same queue, bound and `SetReplyForwarding` rule as emulator replies). `internal/screen/progstatus.go`: `IsOSC7501Query`. Grok Build (`program_status = "auto"`) only reports working/blocked/done after that answer; before, it never reported.
- **F2** `internal/config/config.go`: built-in profile `grok` (constants `GrokPromptRegex`, `GrokHeaderRegex`, `GrokBusyRegex`, `GrokInfoRegex`, `GrokSpinnerChars`): prompt marker `❯`, prompt regex `(?m)^( *│ *)?❯( |$)`, header = context counter row, busy = spinner rows, info = `minimal · /help`, `▸ Watchers N`, consent banner. `info.harnesses` now lists grok.
- **harness_args**: new profile key (`ProfileConfig.HarnessArgs`, `Profile.HarnessArgs`), appended by `daemon.Server.resolveRun` to the harness binary only when `run` gives no command (explicit commands untouched; shell harness excluded). Built-in `grok` = `["--minimal"]`, so `agentd run X --harness grok`, the desktop/app launcher and relay devices start `grok --minimal`.
- AGENTS.md and README updated.

## Why
On grok@rsphp (profile default) every act prompt from agentd-app was `busy` (reason input): the empty input row read as `❯`. The view's history re-recorded the whole viewport after a gap on every frame (header counter, spinner, banner as transcript). `--minimal` renders into normal scrollback and reads far better.

## Verification
- Tests: `TestOSC7501SupportProbe` (session, -race), `TestIsOSC7501Query`, `TestBuiltinGrok` (incl. harness args), `TestResolveRunHarnessArgs`, updated `TestBuiltinDefaults`, `TestProfileNames`, `TestPingEpochAndInfo`. `go vet`, gofmt, `go test -race ./...`.
- Offline replay of the real logs: input text empty in both modes; chrome rows classified header/info; full-screen gaps from one per frame to 8 in 6 MB.
- Live: `grok --minimal --trust` session grok-min@agentd, test prompt delivered by the mailbox (paste verified, submitted, answered). Takes effect on a host after installing the release + `agentd daemon upgrade` and restarting grok sessions.

## Findings for later phases
Pending: sticky prompt + `▲` in full screen (F3, mostly moot with --minimal), tool marks `◆`/`◈`, thinking `┃` blocks and `Worked for` in chat (F4), fixtures (F5). `grok --trust` (hidden flag) skips the folder trust dialog.
