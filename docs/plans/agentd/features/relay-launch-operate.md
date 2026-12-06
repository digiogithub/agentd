---
created_at: 2026-12-06T07:34:30.149140897Z
updated_at: 2026-12-06T07:34:30.149140897Z
tags:
    - feature
    - agentd
    - relay
    - desktop
---
# Feature: launch, Solo terminal and Terminar over the relay for operate devices; daemon-side harness detection

Date: 2026-12-06. Plan: [[agentd/plans/relay-launch_plan]]. Builds on [[agentd/relay_plan]], [[design/relay-transport]], [[agentd/workspace-ux_plan]].

## What changed
- **relayGate** (`internal/daemon/relaygate.go`): `run`, `kill`, `rm` allowed to OWNER devices with scope >= operate (was admin);
  guests never. `run` still refuses cmd/env/env_base; session-limited devices still need a matching name. `label` and docs stay admin.
  `relayFilterResult(info)`: aliases for owner devices >= operate (were admin only); `harness_bins[].path` always dropped.
- **info** (`internal/daemon/info.go`, `internal/proto/proto.go`): `harness_bins [{name, available, path?}]` for every profile
  harness + `KnownAgentCLIs` (claude codex pando opencode gemini grok), resolved like run (`findHarness`: LookPath, then
  `config.FindBinary` with env_base PATH/HOME). Features `harness_bins`, `run_shell`.
- **run shell**: `run {harness: "shell"}` with no cmd -> `loginShell(env_base)` = `$SHELL -l` (absolute executable) else `/bin/sh -l`,
  done in `resolveRun`. `proto.HarnessShell`.
- **Desktop**: `backend.Host.Allows(CapLaunch)` = owner && operate|admin; new `Backend.LaunchInfo` (+ `backend.LaunchInfo`
  with `HasFeature`, `Harness`), implemented in `core/agentd.go` and `backend/fake` (`SetHarnesses`); `core.launchRelay` sends
  `harness: "shell"` without cmd for TerminalOnly (checks `run_shell` first); `app/newsession`: loads LaunchInfo, relay Solo
  terminal when `run_shell`, `harnessState` (daemon harness_bins win for agentd target / relay; relay missing = "no encontrado
  en el host", no provisioning link, Lanzar disabled; unknown on old relay daemons = "en el host").
- Docs: AGENTS.md (relay gate, desktop transport, info features, shell sessions), README.md scopes, internal/desktopui/README.md,
  docs/design/relay-transport.md table.
- Mobile (agentd-app): delegated to its agent (mailbox #2947), same contract.

## Why
Owner report: over the relay the apps could not launch agents, open a terminal or terminate sessions, although an operate
device can already make an agent do all of that; and the app offered "Instalar…" for CLIs the user has (shell detection PATH
differs from what run resolves).

## Verification
- `go test -race ./internal/daemon` (new: TestRelayGateLaunchOps, TestRelayFilterInfo, TestHarnessBinsAndLoginShell,
  TestResolveRunShell, TestRelayOperateLaunchShellKillRm end to end over a relay).
- `go test ./internal/desktopui/...` (updated TestHostAllows, core TestRelayHostPairListActAndRevoke now launches a shell,
  terminates it and kills over the relay with operate; newsession relay tests: view cannot launch, operate launches,
  Solo terminal, harness_bins override on SSH).
- gofmt/vet clean.

## Compatibility
Older daemons refuse run/kill/rm below admin (desktop shows the daemon error) and do not report harness_bins/run_shell
(desktop falls back to the previous behaviour; Solo terminal hidden over the relay).
