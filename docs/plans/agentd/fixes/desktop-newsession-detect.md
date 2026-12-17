---
created_at: 2026-12-17T10:17:27.001798723Z
updated_at: 2026-12-17T10:17:48.290981848Z
tags:
    - fix
    - desktop
    - agentd
importance: 0.5
---
# Fix: New session shows every agent as "Instalar…" after a start

Continues [[desktop_plan]] and [[relay-launch_plan]] (New session uses `LaunchInfo` / `harness_bins`).

## What changed

agentd-desktop 0.22.0 only ran the host detection (`Backend.Detect`) from the provisioning screen, and `core` keeps
its result in memory. After a start `HostStatus.Capabilities` was nil for every host, so New session:

- enabled only the SSH target, even with the host's agentd daemon connected;
- ignored the daemon's `harness_bins` for non-agentd targets and, with no capabilities, marked every agent missing
  ("Instalar…").

Now (`internal/desktopui/app/newsession/newsession.go`):

- `daemonUp(h)`: target agentd is available when the host monitor knows the daemon's version (`AgentdVer`) or the
  detection found agentd; `host()` prefers such hosts.
- `View.detect(h)`: opening the form on an online SSH/local host without capabilities runs `Detect` once per view in the
  background (never on relay hosts); `core.Detect` publishes the hosts, which refreshes the form.
- `harnessState`: with no detection yet, the daemon's `harness_bins` stands in for every target (same machine); with
  neither, the state is unknown ("en el host"), never missing. With a detection, zellij/tmux/SSH keep using it.

Fake backend (`backend/fake/fake.go`): `ForgetCapabilities(host)` (core's state right after a start; the next `Detect`
restores them) and `DetectCalls(host)`.

## Verification

- New tests: `TestDetectsOnOpenWithoutCapabilities` (headless form), `TestAvailableWithoutDetection`,
  `TestHarnessStateWithoutDetection`.
- `go vet` clean, `go test ./internal/desktopui/...` green.

Mobile app: same check delegated to the agentd-app agent (mailbox #4453).
