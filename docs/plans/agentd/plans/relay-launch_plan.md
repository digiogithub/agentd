---
created_at: 2026-12-06T07:29:16.533430009Z
updated_at: 2026-12-06T07:29:16.533430009Z
tags:
    - plan
    - agentd
    - relay
    - desktop
---
# Plan: launch, terminate and shells over the relay + daemon-side harness detection

Date: 2026-12-06. Builds on [[agentd/relay_plan]], [[design/relay-transport]], [[agentd/desktop_plan]], [[agentd/workspace-ux_plan]].

## Problem (owner report)
- Over the relay the apps cannot start an agent, cannot Terminar/kill/rm a session and cannot open a "Solo terminal",
  although the paired device (scope `operate`, the default) can already type anything into an agent: the scope split
  protects nothing and only forces the user through the AI agent.
- Harness detection is done by the apps with a shell script (SSH/local only); relay hosts get no detection and the apps
  may offer "Instalar…" for CLIs that exist for the user (PATH of the detection shell differs from what `run` resolves).

## Decisions
1. relayGate: `run`, `kill`, `rm` for **owner** devices with scope >= `operate` (was `admin`). Guests keep no run/kill/rm.
   `run` still refuses `cmd`/`env`/`env_base`; session-limited devices still need a matching `name`. `info.aliases` is
   given to owner devices >= operate (needed to pick a project). label, docs, config, devices stay `admin`.
2. `info` gains `harness_bins[{name, available, path?}]` for profile harnesses + known CLIs (claude codex pando opencode
   gemini grok), resolved exactly like `run` (`exec.LookPath`, then `config.FindBinary`; with `env_base` its PATH/HOME).
   `path` is dropped for relay devices. Feature `harness_bins`.
3. `run {harness: "shell"}` without `cmd` = the user's login shell (`$SHELL` from env_base/daemon env, else /bin/sh) with
   `-l`, profile default, name `shell@<label>`. Feature `run_shell`. Allowed over the relay (no cmd sent).
4. Desktop: `CapLaunch` = owner device with operate|admin; relay hosts may open Solo terminal when the daemon has
   `run_shell`; agent tiles use `harness_bins` from the host's daemon (any host kind) when present, else the shell
   detection. New backend method `LaunchInfo(ctx, host)` (aliases, harness_bins, features).
5. Mobile (agentd-app): same changes, delegated to its own agent.

## Phases
1. Daemon (info harness_bins, run shell, gate) + tests (`go test -race ./internal/daemon`).
2. Desktop backend/core/fake/newsession + tests.
3. AGENTS.md, README, KB change doc; brief to agentd-app agent.
