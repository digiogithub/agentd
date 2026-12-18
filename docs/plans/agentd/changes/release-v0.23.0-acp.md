---
created_at: 2026-12-18T06:19:00.672217619Z
updated_at: 2026-12-18T06:19:00.672217619Z
tags:
    - change
    - release
    - acp
---
# agentd v0.23.0 release: ACP sessions (2026-12-18)

## What changed
- Release v0.23.0 cut from main (commits e4c1bd6, 3e86427, 79147bf, 2893c26, 8d0feea + backlog commit) after José's OK (ask #4541, answer "Sí a todo").
- Contents: epic AGED-EP-0011, see [[agentd/plans/acp-sessions_plan.md]]: ACP client and daemon sessions, desktop launch mode, managed pinned adapters (`agentd acp install`), Claude bridge prototype behind a flag.
- Release workflow 50237908081: Linux amd64/arm64, macOS signed + notarized, images and Helm chart all succeeded.

## Real smoke test (manual, approved by José)
- Isolated 0.23.0 daemon from the release tarball (temp `AGENTD_SOCKET` / `AGENTD_STATE_DIR`), system daemon untouched.
- `agentd acp install claude` installed `@agentclientprotocol/claude-agent-acp` 0.118.1 into `~/.local/share/agentd/acp` (integrity verified, node 24, npm 8.19).
- `agentd run . --harness claude --acp`: session started, prompt read a file (tool call shown), a second prompt wrote a file; both turns ended idle with `turn_done`; `agentd chat` source acp correct. No permission request was raised (the user's Claude settings allow Write), so the permission path is covered only by fakeacp tests.
- `agentd run . --harness pando --acp`: same read prompt worked. Cosmetic: pando's status chunks arrive without line breaks and are joined into one prose line (pando side).

## Pending
- System daemon is the `.deb` in /usr/bin (0.22.0): upgrading needs sudo (`apt install ./agentd_0.23.0_amd64.deb`, then `agentd daemon upgrade`).
- Mobile 1.30.0 (AGED-US-0085) push/release/Play internal by claude@agentd-app after its live check with fakeacp.
