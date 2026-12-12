# agentd-servers Helm chart

Deploys the self-hosted agentd servers on Kubernetes:

- **agentd-relay** (`relay.enabled`, default on): the rendezvous agentd daemons register on and
  agentd-desktop / agentd-app connect through (WebSocket, end-to-end encrypted with Noise; the relay
  only forwards opaque frames). TLS is terminated by the Ingress; the relay serves plain HTTP behind it
  (`--insecure-http --trust-forwarded`).
- **agentd-hub** (`hub.enabled`, default on): the team channels hub (`docs/design/team-channels.md`).
  It opens no port: it dials the relay's public URL like any agentd host.

Images: `ghcr.io/digiogithub/agentd-relay:<version>` and `ghcr.io/digiogithub/agentd-hub:<version>`
(distroless static, non-root UID 65532, amd64 + arm64), tag = the chart's `appVersion` by default.
Every agentd release publishes the chart as `agentd-servers-<version>.tgz` on the GitHub release and as
an OCI artifact at `oci://ghcr.io/digiogithub/charts/agentd-servers`.

## Install

```sh
helm install agentd oci://ghcr.io/digiogithub/charts/agentd-servers --version <version> \
  --namespace agentd --create-namespace \
  --set relay.ingress.enabled=true \
  --set relay.ingress.className=nginx \
  --set relay.ingress.host=relay.example.com \
  --set-string relay.ingress.annotations.cert-manager\\.io/cluster-issuer=letsencrypt \
  --set-string relay.ingress.annotations.nginx\\.ingress\\.kubernetes\\.io/proxy-read-timeout=3600 \
  --set-string relay.ingress.annotations.nginx\\.ingress\\.kubernetes\\.io/proxy-send-timeout=3600 \
  --set hub.team=acme
```

(or from the release asset: `helm install agentd ./agentd-servers-<version>.tgz ...`). A values file is
easier to keep; see [`values.yaml`](values.yaml) for every option.

Required: `hub.team` when the hub is enabled, and a relay URL for the hub: `hub.relayURL`, or the relay
Ingress (`https://<relay.ingress.host>` is used). The URL must be **public and https/wss**: it is
recorded by `agentd-hub init` and put into every team invite, and agentd refuses plain `http://` relay
URLs except on loopback, so the in-cluster Service URL cannot be used.

### Relay

- One replica, `Recreate` strategy: agentd-relay keeps registered hosts and pending tunnels in process
  memory (`internal/relayserver`), so it cannot be scaled horizontally.
- Join tokens: `relay.joinToken.existingSecret` (+ `existingSecretKey`, one or several comma-separated
  tokens of >= 16 characters), or `relay.joinToken.value`, or a random token created by the chart and
  kept across upgrades and uninstall. Read it:

  ```sh
  kubectl -n agentd get secret agentd-agentd-servers-relay-join -o jsonpath='{.data.join-token}' | base64 -d
  ```

  Hosts use it in `config.toml`: `[relay] enabled = true`, `url = "https://relay.example.com"`,
  `join_token_env = "AGENTD_RELAY_JOIN_TOKEN"` (or `join_token`).
- Probes: `GET /healthz`.
- Without an Ingress, expose the Service (`relay.service.type`) behind your own TLS-terminating proxy.
  The chart always runs the relay in plain HTTP mode (`--insecure-http`); for the relay's own TLS (ACME
  or certificate files) use the .deb or the container image directly.

### Hub and the bootstrap invite

The hub runs as a single-replica StatefulSet with a PVC (`hub.persistence`) holding its state in
`/data/hub` (SQLite `hub.db`, `host_key.json`, `audit.log`). On first start the `hub-init` init
container runs `agentd-hub init` **only when that state is empty** and prints the one-use bootstrap
invite (link and QR) to its log; it is never stored in a ConfigMap or Secret:

```sh
kubectl -n agentd logs agentd-agentd-servers-hub-0 -c hub-init
```

On the first admin's host: `agentd team join '<link>'`, then sign the genesis roster from that admin's
app. The invite lasts `hub.init.inviteTTL` (1h, max 24h). If it expired before the genesis roster was
accepted, issue a fresh one; the running hub accepts it at once:

```sh
kubectl -n agentd exec agentd-agentd-servers-hub-0 -c hub -- agentd-hub init --state /data/hub \
  --team acme --relay https://relay.example.com --join-token-env AGENTD_HUB_JOIN_TOKEN
```

After the genesis, admins invite members from their own daemon (`agentd team invite`). Other commands:

```sh
kubectl -n agentd exec agentd-agentd-servers-hub-0 -c hub -- agentd-hub status --state /data/hub
kubectl -n agentd exec agentd-agentd-servers-hub-0 -c hub -- agentd-hub audit verify --state /data/hub
```

The hub's relay join token comes from `hub.joinToken.existingSecret`, else from the relay's Secret of
the same release (it must then hold a single token). The team name and relay URL are recorded at init:
changing `hub.team` later has no effect on an initialised state (`hub.relayURL` is also passed to
`serve --relay`, which overrides the recorded URL). The hub has no health endpoint and opens no port,
so it has no probes. The image has no shell: the init container copies a static busybox
(`hub.init.shellImage`) into an emptyDir only to test for existing state.

**Several teams.** One hub serves any number of private teams: list the others in `hub.extraTeams`
(`--set 'hub.extraTeams={team-b,team-c}'`). Each has its own key, relay route, database and audit log in
`/data/hub/teams/<name>` and its own bootstrap invite in the `hub-init` log; members of one team see nothing of
another. Without a rollout, `kubectl exec ... -- agentd-hub init --state /data/hub --team team-b ...` adds a team
to the running hub (served within seconds). `agentd-hub ls --state /data/hub` lists them; `status` and
`audit verify` cover every team or one with `--team`. Removing a name from the list keeps its state.

Back up the PVC: losing it loses the teams (hub key, roster chain, audit trail).

## Upgrade

```sh
helm upgrade agentd oci://ghcr.io/digiogithub/charts/agentd-servers --version <new> -n agentd --reuse-values
```

The relay restarts (connected hosts reconnect with backoff); the hub pod is replaced (one replica, its
state stays on the PVC; init is skipped). Upgrading never rotates the generated join token.

## Uninstall

`helm uninstall agentd -n agentd` keeps the join token Secret (`helm.sh/resource-policy: keep`) and the
hub PVC (StatefulSet claims are never deleted by Helm). Delete them by hand when the team is gone.
