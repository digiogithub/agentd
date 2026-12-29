# Watch extensions: Google Chat, Gmail, IMAP, Telegram (phase 3)

Continues [[agentd/features/watch-sources.md]]; plan [[agentd/plans/watch-subscriptions_plan.md]].

**What changed.** Source type `ext`; public package `watchext`; official extensions `google-chat`, `gmail`, `imap`, `telegram`;
`agentd watch exts`, `--ext` / `--set`; `extension` / `options` in `agentd_watch_add`; `agentd-watch exts` and
`agentd-watch build --with`.

**Files.** `watchext/**`, `internal/watch/ext.go`, `cmd/agentd-watch`, `internal/proto/watch.go`, `cmd/agentd/watch.go`,
`internal/mcpserver/watch.go`.

**Why.** Chat and mail were the user's main polling cost; other people need sources agentd does not ship.

**Decisions.** go-imap v1 (v2 is beta). Google through `gwork`, read-only commands only. The program moved to
`watchext/watchmain` so a custom binary is a five-line main.

**Verification.** Extensions with `-race` against a fake gwork, a fake Bot API and go-imap's memory server; a custom binary
compiled with a local extension; `internal/watch`, `mcpserver`, `cmd/agentd` with `-race`; real binaries on an isolated socket
with a fake gwork; one look at a real account for Google Chat and the shape of the real Gmail answer (counts only). Telegram and IMAP were not tried against real servers.

**Learned.** `gwork chat unread` over a whole account asks the read position of every space (65 s for 634 spaces), so the
extension lists the spaces (0.5 s) and checks only those active since the last look. go-imap v1 waits for the greeting with no limit: the connection is closed when the look's time ends.
