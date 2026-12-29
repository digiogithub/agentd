# Watch subscriptions, phase 1

Builds on [[agentd/plans/watch-subscriptions_plan.md]].

**What changed.** New service `agentd-watch`; ops `watch` and `watch_link`; `agentd watch` commands; MCP tools
`agentd_watch_add|list|manage`; message kind `watch` with its own notice; packages ship the binary and a user unit.

**Files.** `internal/watch`, `internal/watchlink`, `cmd/agentd-watch`, `internal/proto/watch.go`, `internal/daemon/watch.go`
(+ `reply` interception in `mailboxops.go`), `internal/mailbox/watch.go`, `internal/delivery/watch.go`,
`internal/client/watch.go`, `cmd/agentd/watch.go`, `internal/mcpserver/watch.go`, `packaging/agentd-watch.service`,
nfpm configs, `release.yml`, `install.sh`, `Makefile`.

**Why.** Agents spent tokens repeating checks that found nothing.

**Verification.** `internal/watch` tests (engine, and one end-to-end on a real in-process daemon: proposal, approval by
answering, typed notice, relaunch of a dead agent) with `-race`, repeated; `internal/daemon`, `mailbox`, `delivery`,
`mcpserver`, `client`, `proto`, `cmd/agentd` with `-race`; real binaries on an isolated socket; `.deb` contents; darwin
cross-build of agentd-watch. The release workflow changes have not run yet.

**Learned.** Event counts alone are a bad backlog signal: a burst of 20 lines asked the user at once. Counts now need the
oldest event to be 5 minutes old.
