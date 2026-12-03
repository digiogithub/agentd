---
created_at: 2026-12-03T20:33:40.623520049Z
updated_at: 2026-12-03T20:33:40.623520049Z
tags:
    - agentd
    - website
    - change
    - team-channels
---
# Website: Team mode section and team servers downloads

Date 2026-12-03. Not committed. Builds on [[agentd/plans/team-channels_plan]] / [[design/team-channels]] (the product the section presents) and the server packaging work ([[agentd/changes/server-packages]]: `.deb`, container images, Helm chart `agentd-servers`).

## What changed
- New section `#team` ("Team mode" / "Modo equipo") in both pages, between "What the recipient sees" and `#mcp`; nav link `Team` / `Equipo`; one hero tick linking to it; one sentence in the `#download` lede.
- Diagram `figure.team-map`: two inline SVGs of the same drawing, `.tm-wide` (viewBox 1160x600) and `.tm-tall` (stacked, shown under 820 px). Ana, Beto and Carla (computer with agentd + agents, phone), one tunnel each through the airmail-striped `agentd-relay` band to `agentd-hub` (chips `#backend`, team board, cross asks, `staging-db`). Numbered badges 1-4 = the cross ask steps. Shapes in `<g filter="url(#wobble)">`, text outside. Envelopes (`.tm-env`) travel the tunnels with CSS `offset-path`, only under `prefers-reduced-motion: no-preference`. Both SVGs carry `<title>`/`<desc>`.
- `ol.ask-flow`: the four steps of the double validation (reuses `.step`), six feature cards (`.cards`), a command snippet (`agentd team join`, `team add --channel --cap`, `ask --team --to area:`, `lease exec`, `team board`), and a note pointing to the servers block.
- `#download-servers` (inside `#download`, before the checksums): parcel "Debian / Ubuntu" (`agentd-relay` / `agentd-hub` `.deb`, amd64 + arm64, `apt install`, `agentd-hub init`, `systemctl enable --now`) and parcel "Containers and Kubernetes" (`ghcr.io/digiogithub/agentd-relay`, `agentd-hub`, `helm install agentd oci://ghcr.io/digiogithub/charts/agentd-servers --version <version>`, `kubectl logs <hub-pod>`). Versions are plain `<version>` placeholders (not auto-filled).
- Nav: links no longer wrap (`white-space: nowrap`), tighter between 1081 and 1240 px, hidden under 1080 px (was 900) because of the ninth link.

## Files
- `pages/index.html`, `pages/es/index.html` (same markup, 738 lines each)
- `pages/assets/site.css` (block "team mode" at the end + nav rules)
- `pages/assets/site.js` (`PATTERNS`: `relay-deb-amd64|arm64`, `hub-deb-amd64|arm64`; missing assets keep the releases link)
- `pages/README.md`

The section and the servers block were generated for both languages by a throwaway Python script (not in the repo), so EN and ES SVG geometry is identical; later edits are by hand in both files. The `offset-path` strings in `site.css` must stay equal to the tunnel paths in the SVGs.

## Why
Present team channels (epic AGED-EP-0008) and the new self-hosted server packages on the marketing site.

## Verification
- `html.parser` tag balance: no unclosed or mismatched tags, no duplicate ids, every `#anchor` and `data-copy` target exists, in both pages; EN/ES tag sequences equal except the language switcher. `node --check site.js`.
- Chrome headless full-page renders at 1440 and 390 px, EN and ES (reveals forced visible in a scratch copy); nav checked at 1090 / 1160 / 1250 px. Fixed after looking: wrapped nav, ES side note over an arrow, wrapped `docker pull` lines.
- The site has no dark theme, so there is nothing dark to check.

## Open
- MCP section still says "ten tools" (team and lease MCP tools not listed).
- No screenshots of the Equipo views in the apps.
- `kubectl logs <hub-pod>` is generic on purpose; align with the chart README when packages are final.
