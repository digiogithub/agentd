---
created_at: 2026-12-12T13:46:27.894506997Z
updated_at: 2026-12-12T13:46:27.894506997Z
tags:
    - fix
    - relay
---
# Data race in relay device revoke (2026-12-12)

**What**: `relayRevoke` (`internal/daemon/relay.go`) built the answer's `relayDevice.info` after releasing `relay.mu`, while the closing tunnel of the same device wrote `LastSeen` in `touchLocked`. The info is now taken before unlocking.

**Why**: CI (`go test -race`) failed in `TestRelayPairConnectAndScopes` while preparing v0.21.0 ([[agentd/features/multi-team-multi-hub.md]]). Older than that work; timing dependent.

**Verified**: the test 40 times and the Relay tests 3 times with `-race`.
