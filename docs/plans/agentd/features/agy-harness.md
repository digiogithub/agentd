---
created_at: 2026-12-08T20:53:09.050720307Z
updated_at: 2026-12-08T20:53:09.050720307Z
tags:
    - feature
    - agentd
    - harness
    - agy
---
# Antigravity CLI (agy) built-in profile (2026-12-08)

Follows [[agentd/features/grok-harness.md]] (same release, v0.20.0; uses the `harness_args` profile key added there).

## What changed
- `internal/config/config.go`: built-in profile `agy` (`AgySpinnerChars`): prompt marker `>`, `prompt_regex` `(?m)^>( |$)`, ghost = palette colour 8 right of the cursor (placeholder "Auto mode: edits & safe commands auto-approved"), busy = braille spinner row with a thought summary, info = first-run tip rows (`┃ Auto is now the default agent mode` …), menu pointers default + `>` (trust dialog "> Yes, I trust this folder"), `harness_args = ["--dangerously-skip-permissions"]` (the user asked for it: without it agy asks before every terminal command). Explicit run commands are never changed.
- `internal/daemon/info.go`: `KnownAgentCLIs` + `agy`. AGENTS.md, README.

## Why
Driving agy through agentd was impractical: a permission prompt for every shell command, and with profile `default` the empty input row read as `>` so act prompts were `busy` (same bug as grok).

## Verification
- `TestBuiltinAgy`, updated `TestBuiltinDefaults`, `TestProfileNames`, `TestPingEpochAndInfo`; `go vet ./...`, `go test ./...` green.
- Live: session agy-test@agentd started with `agy --dangerously-skip-permissions --settings '{"trustedWorkspaces":["/www/MCP/agentd"]}'` (session-only setting skips the trust dialog); mailbox test prompt ran `wc -l` and `git log` with no permission question and answered. Offline replay: input text empty with profile agy (was `>`).
- agy also sends the OSC 7501 support probe, answered since F1.
