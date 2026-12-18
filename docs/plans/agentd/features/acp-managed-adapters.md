---
created_at: 2026-12-17T23:57:54.998027008Z
updated_at: 2026-12-17T23:58:05.553185024Z
tags:
    - agentd
    - feature
    - acp
importance: 0.5
---
Mirror of docs/plans/agentd/features/acp-managed-adapters.md (AGED-US-0086, 2026-12-18). Plan [[plans/acp-sessions_plan]] decision B; [[acp-claude-analysis]]; builds on [[agentd/features/daemon-acp-sessions]], [[agentd/features/acp-client-fakeacp-profile-keys]]; bridge [[agentd/features/acp-claude-bridge]] moved under `agentd acp`.

What: new package internal/acpinstall (pinned table: claude -> @agentclientprotocol/claude-agent-acp 0.118.1, codex -> @agentclientprotocol/codex-acp 2.16.1, with npm dist.integrity sha512; source ACP registry github.com/agentclientprotocol/registry read 2026-12-18). Manager.Install: registry metadata -> pinned integrity check -> tarball download (https only except loopback) verified against sha512 SRI before anything -> Installer step (NPM: npm install --omit=dev --no-audit --no-fund --prefix <stage> <tarball>) -> bin from package.json -> manifest agentd-acp.json -> staged dir renamed to <dir>/<harness>/<version>/ -> `current` symlink atomic. List/Current/Get/Use/Remove/ForProgram/Owner/Installed.Command ([node, bin]).
Dir: config.ACPAdaptersDir() = $AGENTD_ACP_DIR > $XDG_DATA_HOME/agentd/acp > ~/.local/share/agentd/acp.
Resolution: config.ResolveACPFrom -> ACPResolved{Argv, Source, Version}: managed (acp_cmd program = adapter bin and current install) > acp_cmd on host (path) > acp_fallback (npx/fallback). Custom acp_cmd (bridge) never replaced. Daemon: Server.ACPDir (set in daemon.Main; "" = off, tests), resolveACP in acpCommand and harnessBins.
Wire: proto.HarnessBin acp_source, acp_version, acp_warning (npx hint); proto.ACPInfo.adapter_version; LastSession.acp_adapter_version; restore uses the saved command while its files exist, else current ACP command + warning.
CLI cmd/agentd/acp.go: agentd acp install|update|ls|rm|use, bridge, hidden bridge-mcp (init() hook removed). AGENTD_NPM_REGISTRY overrides the registry.
Why: José chose B: pinned, integrity-checked official adapters instead of PATH/npx latest.
Verified: go test -race internal/acpinstall (httptest registry + fake installer), internal/config, internal/daemon (TestACPManagedAdapter, TestACPHarnessBinsNPXWarning), cmd/agentd (TestACPCommandTree). Not verified: real npm install against the registry (blocked in agent env).
Gaps: dependencies of the adapter not pinned (npm's own checks); install scripts run; desktop/mobile don't show acp_source/acp_warning yet.