# Watch sources: HTTP, Prometheus, webhook, Lua (phase 2)

Continues [[agentd/features/watch-subscriptions.md]]; plan [[agentd/plans/watch-subscriptions_plan.md]].

**What changed.** Four source types next to `exec`: `http`, `prometheus`, `webhook`, `lua`; emit modes `json` and `status`;
config `[watch] webhook`; flags of `agentd watch source add` and fields of `agentd_watch_add`.

**Files.** `internal/watch/{def,http,webhook,lua,jsonitems}.go` + `sources_test.go`, `exec.go`, `engine.go`, `ops.go`,
`store.go` (`cursor`), `internal/proto/watch.go`, `internal/config/watch.go`, `cmd/agentd-watch`, `cmd/agentd/watch.go`,
`internal/mcpserver/watch.go`.

**Why.** Metrics, APIs and events pushed by other services needed a hand-written command; a Lua script can be approved with a
short list of what it reaches instead of the user's whole permissions.

**Decisions.** The webhook listener is loopback only. Its secret is never given to an agent. Definitions approved with v0.30.0
keep their hash. The Prometheus source reports what already fires at its first look; the others take it as the baseline.

**Verification.** `internal/watch` with `-race` (new source tests three times), `config`, `mcpserver`, `proto`, `cmd/agentd` with
`-race`; real binaries on an isolated socket with a Lua, a webhook and an HTTP status source; darwin cross-build of agentd-watch.
