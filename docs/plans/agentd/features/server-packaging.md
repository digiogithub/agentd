---
created_at: 2026-12-03T20:29:52.43004355Z
updated_at: 2026-12-03T20:29:52.43004355Z
tags:
    - agentd
    - feature
    - packaging
    - release
    - relay
    - hub
    - helm
    - docker
---
# Server packaging: agentd-relay and agentd-hub as .deb, images and Helm chart

Date 2026-12-03. Not committed yet. Builds on [[agentd/relay_plan]] (relay transport, `cmd/agentd-relay`) and
[[agentd/plans/team-channels_plan]] / [[agentd/features/team-hub-server]] (`cmd/agentd-hub`). Release pipeline:
[[docs/release]].

## What changed
No Go behaviour change. Every `v*` release now also produces:
- **.deb** `agentd-relay_<v>_<arch>.deb`, `agentd-hub_<v>_<arch>.deb` (amd64, arm64; nfpm `packaging/nfpm-relay.yaml`,
  `packaging/nfpm-hub.yaml`). `/usr/bin/<server>`, system unit `/usr/lib/systemd/system/<server>.service`, static
  system users `agentd-relay` / `agentd-hub` (adduser in postinst), hardened units (NoNewPrivileges, ProtectSystem=strict,
  PrivateTmp/Devices, Protect*, RestrictAddressFamilies, SystemCallFilter=@system-service, UMask 0077; relay only
  CAP_NET_BIND_SERVICE for :443 + ACME :80; hub no capabilities). `systemd-analyze security`: hub 1.4, relay 1.6.
  - Relay: conffile `/etc/default/agentd-relay` (AGENTD_RELAY_LISTEN, AGENTD_RELAY_TLS = exactly one of ACME / cert files /
    `--insecure-http --trust-forwarded`, AGENTD_RELAY_OPTS); postinst generates a random hex join token in
    `/etc/agentd-relay/join-tokens` (0600) handed to the service with `LoadCredential=` (`--join-token-file %d/join-tokens`).
  - Hub: state fixed at `/var/lib/agentd-hub`; `ConditionPathExists=` on `host_key.json` + `hub.db` so the unit never
    crash-loops before `sudo -u agentd-hub agentd-hub init ...`; conffiles `/etc/default/agentd-hub` (AGENTD_HUB_OPTS) and
    `/etc/agentd-hub/secrets` (0600, AGENTD_HUB_JOIN_TOKEN); `serve` always gets `--join-token-env AGENTD_HUB_JOIN_TOKEN`.
  - Decision: never enable/start on install (relay needs TLS mode, hub needs init); upgrade = `deb-systemd-invoke
    try-restart`; remove = stop; purge removes relay tokens + ACME cache, KEEPS /var/lib/agentd-hub (team keys/roster) and
    users. tar.gz kept; they now also carry the `/etc/default` file (hub: secrets template), units updated (/usr/bin, static
    users instead of DynamicUser, manual steps in the unit header).
- **Images** `ghcr.io/digiogithub/agentd-{relay,hub}:<v>` (+ latest for tags without `-`): `packaging/docker/*.Dockerfile`
  on distroless static-debian12:nonroot (UID 65532), COPY only of the release binaries extracted from the linux job's
  tarballs (no RUN, buildx linux/amd64+arm64 without QEMU). Relay CMD `--listen :8080 --insecure-http --trust-forwarded`;
  hub CMD `serve --state /data/hub --join-token-env AGENTD_HUB_JOIN_TOKEN`, `/data` owned by 65532 (COPY --chown of an empty dir).
- **Helm chart** `deploy/helm/agentd-servers` (relay.enabled/hub.enabled): relay Deployment (1 replica, Recreate: routes
  are in memory in `internal/relayserver`), Service, optional Ingress (TLS at ingress, nginx WebSocket timeout examples),
  join token Secret (existing / value / generated with lookup + resource-policy keep), /healthz probes. Hub StatefulSet
  (1 replica, PVC via volumeClaimTemplate or existingClaim), init containers: busybox:1.37-musl copies a static busybox
  into an emptyDir, then the hub image runs `agentd-hub init` only if /data/hub is empty; invite read with
  `kubectl logs <rel>-agentd-servers-hub-0 -c hub-init`; fresh invite via `kubectl exec ... agentd-hub init` (the hub reads
  invites from its store at handshake). Hub relay URL must be the public https URL (`relaywire.CheckRelayURL` refuses
  non-loopback http) — default `https://<relay.ingress.host>`. No hub probes (no port, no health endpoint).
  Non-root, readOnlyRootFilesystem, drop ALL, seccomp RuntimeDefault.
- **release.yml**: linux job builds the server debs; new `images` job (needs linux, packages: write) and `chart` job
  (needs images; azure/setup-helm v4, Helm v4.2.4; `helm package`, `helm push oci://ghcr.io/digiogithub/charts`, artifact
  dist-helm); release needs both, attaches `*.tgz`, SHA256SUMS includes it, notes updated.
- Makefile: `deb-servers`, `images`, `chart`. Docs: README "Self-hosted servers", docs/release.md section, AGENTS.md
  Toolchain bullet, chart README.

## Files
packaging/{agentd-relay,agentd-hub}.service, packaging/{agentd-relay,agentd-hub}.default, packaging/agentd-hub.secrets,
packaging/nfpm-{relay,hub}.yaml, packaging/servers/{relay,hub}-{postinst,prerm,postrm}.sh,
packaging/docker/agentd-{relay,hub}.Dockerfile, deploy/helm/agentd-servers/**, .github/workflows/release.yml, Makefile,
README.md, docs/release.md, AGENTS.md.

## Verification
go build of both binaries; `make deb-servers VERSION=0.0.0-test` + `dpkg-deb -I/-c` (conffiles, 0600 secrets, 0700
/etc/agentd-hub); `systemd-analyze verify` (rc 0) + `security --offline`; actionlint OK; helm lint (--strict) and helm
template (defaults fail with a clear required-value message; with team+relayURL; hub disabled + ingress; existingClaim;
relay disabled); `make chart`; `make images` with docker, relay /healthz ok under --read-only, hub init on a fresh volume
and the busybox-gated init script (skip on existing state) run as 65532 read-only, hub serve starts. Not verified: deb
install/upgrade/purge on a real system, multi-arch buildx push, OCI push, a real cluster.

## Open points for the human
ghcr package visibility (new packages are private), ingress class / cert-manager issuer / domain names, ACME e-mail (the
relay has no flag for it), whether to pin the distroless base by digest.
