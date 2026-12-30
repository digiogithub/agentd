# Release pipeline

Releases are built, signed and published by GitHub Actions
([`.github/workflows/release.yml`](../.github/workflows/release.yml)) when a `v*` tag is pushed.
Continuous integration ([`.github/workflows/ci.yml`](../.github/workflows/ci.yml)) runs on pushes
and pull requests to `main`: `gofmt -l`, `go vet`, `go test -race ./...` on Linux and a build on
macOS.

## Cutting a release

```sh
git tag -a v0.1.0 -m "agentd v0.1.0"      # or v0.1.0-rc.1 for a pre-release
git push origin v0.1.0
```

- The version is the tag without the leading `v`. It is injected with
  `-ldflags "-X github.com/digiogithub/agentd/internal/version.Version=<version>"`, so
  `agentd version` prints it (source builds print `0.0.0-dev`).
- A tag with a `-` suffix (`v0.1.0-rc.1`) is published as a pre-release.
- A tag-triggered run uses the workflow file **as committed in the tagged commit**: commit workflow
  changes before tagging.
- To rebuild and re-publish an existing tag (for example after a signing failure), run the workflow
  manually: Actions → Release → Run workflow, `tag` = `v0.1.0` (optionally `draft`), or
  `gh workflow run release.yml -f tag=v0.1.0`. Existing assets of that release are replaced.

## Upgrading installed hosts

Installing a package never restarts the daemon. After installing, `agentd daemon upgrade` (or
`systemctl --user reload agentd`) execs the new binary in place and keeps every session; see README
"Running as a service". The handoff format is `daemon.HandoffVersion`: a release that changes it must
still read the previous one (or the upgrade is refused before anything stops), and the upgrade is checked
end to end by `cmd/agentd` `TestDaemonUpgradeKeepsSessions`.

## Install script

`install.sh` (repo root) is attached to every release from the tagged commit, so
`https://github.com/digiogithub/agentd/releases/latest/download/install.sh` always serves the latest one
(`curl -fsSL … | sh`). It picks `agentd_<v>_linux_<arch>.tar.gz` or `agentd_<v>_darwin_universal.zip`,
resolves "latest" from the `/releases/latest` redirect (no API rate limit), verifies the asset against
`SHA256SUMS`, installs into `~/.local/bin` (root: `/usr/local/bin`; `AGENTD_INSTALL_DIR`), and on Linux
writes the systemd user unit unless one exists. Check it locally against a published release:
`AGENTD_VERSION=0.1.0 AGENTD_INSTALL_DIR=/tmp/x sh install.sh`.

## Jobs and artifacts

| Job | Runner | Output artifact | Contents |
|---|---|---|---|
| `linux` (matrix `amd64`, `arm64`) | ubuntu-latest | `dist-linux-<arch>` | `agentd_<v>_linux_<arch>.tar.gz` (binary, README, LICENSE, systemd user unit), `agentd_<v>_<arch>.deb`, and the self-hosted servers (see "Self-hosted servers") |
| `images` (needs `linux`) | ubuntu-latest | ghcr.io images | `ghcr.io/digiogithub/agentd-relay:<v>`, `ghcr.io/digiogithub/agentd-hub:<v>` (+ `latest` for non-prerelease tags), amd64 + arm64 |
| `chart` (needs `images`) | ubuntu-latest | `dist-helm` + ghcr.io OCI | `agentd-servers-<v>.tgz`, pushed to `oci://ghcr.io/digiogithub/charts/agentd-servers:<v>` |
| `macos` | macos-latest | `dist-macos` | `agentd_<v>_darwin_universal.zip` (signed binary), `agentd_<v>_darwin_universal.pkg` (signed, notarized, stapled) |
| `windows` | windows-latest | `dist-windows` | disabled (`if: false`) until Windows is supported |
| `release` (needs all of the above) | ubuntu-latest | GitHub release | every `dist-*` file + `install.sh` + `SHA256SUMS`, generated notes since the previous tag |

Only artifacts named `dist-*` are downloaded by the release job, so an unsigned intermediate can
never be published by mistake.

- **Linux**: `CGO_ENABLED=0` (the SQLite driver `modernc.org/sqlite` is pure Go), so both
  architectures are cross-compiled on one runner. The `.deb` is built with
  [nfpm](https://nfpm.goreleaser.com/) from [`packaging/nfpm.yaml`](../packaging/nfpm.yaml): it
  installs `/usr/bin/agentd`, `/usr/lib/systemd/user/agentd.service`
  ([`packaging/agentd.service`](../packaging/agentd.service), `ExecStart=/usr/bin/agentd daemon`)
  and `/usr/share/doc/agentd/`.
- **macOS**: the `amd64` and `arm64` builds are merged into one universal binary with `lipo`, then
  signed and notarized with the composite actions from
  [`digiogithub/ci-actions`](https://github.com/digiogithub/ci-actions) (pinned to `@v1`):
  1. `macos-signing-keychain` creates an ephemeral keychain from the signing bundle
     (`env-file: kvagerc`, `keychain-name: agentd-build`, `notary-profile: agentd-notary`);
  2. `macos-codesign` signs the binary with the Developer ID Application identity, hardened
     runtime and secure timestamp (no entitlements needed);
  3. `pkgbuild --sign "$PKG_SIGN_IDENTITY"` builds the installer (`/usr/local/bin/agentd`) with the
     Developer ID Installer identity; `ditto` builds the zip;
  4. `macos-notarize` submits both: the `.pkg` is stapled, the `.zip` is submit-only (a bare Mach-O
     cannot carry a ticket; Gatekeeper checks it online);
  5. `xcrun stapler validate` + `spctl --assess` verify the pkg;
  6. `macos-keychain-cleanup` runs with `if: always()`.

  The job has `timeout-minutes: 120` because notarization waits for Apple.

## Desktop client (agentd-desktop)

Built by `release.yml` next to the CLI (same tag, same run):

| Artifact | Built by | Contents |
|---|---|---|
| `agentd-full_<v>_amd64.deb`, `..._arm64.deb` | `linux` job (matrix) | package `agentd` from `packaging/nfpm-full.yaml`: CLI + daemon (systemd user unit) + `agentd-desktop`, its `.desktop` entry and icon; same package name as the CLI-only `.deb`, so installing it replaces that one |
| `agentd-desktop_<v>_linux_amd64.tar.gz`, `..._linux_arm64.tar.gz` | `linux` job (matrix) | `agentd-desktop/` with the binary (libghostty-vt embedded for that arch), `.desktop` entry, icon, README, LICENSE |
| `agentd-desktop_<v>_darwin_universal.zip` | `macos` job | universal `agentd-desktop` (lipo of amd64 + arm64, each embedding its own libghostty-vt dylib signed with the Developer ID before `go build`, `NATIVES_SIGN=required`), signed (hardened runtime, timestamp) and notarized submit-only; a bare binary, no `.app` bundle yet |

Both build with `CGO_ENABLED=0` (MyGo uses purego, so linux/arm64 cross-compiles on the amd64 runner).
libghostty-vt is fetched by `scripts/fetch-ghostty-vt` from the URL and SHA-256 pinned in MyGo's
`plugins/terminal/mygo-plugin.json` (`make desktop-natives-<goos>-<goarch>`). The workflow sets
`GOTOOLCHAIN=local`: setup-go installs the Go version of `go.mod`. `install.sh` and the CLI archives are
unchanged; the desktop assets are listed in `SHA256SUMS` like every other file.

Local equivalent of the Linux `.deb`: `make deb VERSION=x.y.z` (host arch; writes
`dist/agentd_<v>_<arch>.deb` from `packaging/nfpm-full.yaml`).

Windows: not built (Windows is out of scope).

## Self-hosted servers (agentd-relay, agentd-hub)

| Artifact | Built by | Contents |
|---|---|---|
| `agentd-relay_<v>_amd64.deb`, `..._arm64.deb` | `linux` job (matrix) | `packaging/nfpm-relay.yaml`: `/usr/bin/agentd-relay`, system unit `/usr/lib/systemd/system/agentd-relay.service` (`packaging/agentd-relay.service`, user `agentd-relay`, `StateDirectory=agentd-relay`, `LoadCredential=` join tokens, only `CAP_NET_BIND_SERVICE`), conffile `/etc/default/agentd-relay` (`packaging/agentd-relay.default`); postinst (`packaging/servers/relay-*.sh`) creates the system user and a random token in `/etc/agentd-relay/join-tokens` (0600) |
| `agentd-hub_<v>_amd64.deb`, `..._arm64.deb` | `linux` job (matrix) | `packaging/nfpm-hub.yaml`: `/usr/bin/agentd-hub`, system unit `agentd-hub.service` (user `agentd-hub`, state `/var/lib/agentd-hub`, `ConditionPathExists=` on `host_key.json` + `hub.db`, no capabilities), conffiles `/etc/default/agentd-hub` and `/etc/agentd-hub/secrets` (0600, `AGENTD_HUB_JOIN_TOKEN`); postinst (`packaging/servers/hub-*.sh`) creates the user and prints the init steps |
| `agentd-relay_<v>_linux_<arch>.tar.gz`, `agentd-hub_<v>_linux_<arch>.tar.gz` | `linux` job (matrix) | binary, the same unit, the `/etc/default` file (hub: also `agentd-hub.secrets`), README, LICENSE; manual install steps at the top of each unit |
| `ghcr.io/digiogithub/agentd-relay:<v>`, `ghcr.io/digiogithub/agentd-hub:<v>` | `images` job | `packaging/docker/*.Dockerfile` on `gcr.io/distroless/static-debian12:nonroot` (UID 65532, CA certs), copying the static binaries extracted from the `linux` job's server tarballs (no compilation in the image build, so the images carry exactly the released binaries); buildx, `linux/amd64,linux/arm64`; `latest` only for tags without `-` |
| `agentd-servers-<v>.tgz` | `chart` job | Helm chart `deploy/helm/agentd-servers` (`helm package --version <v> --app-version <v>`; image tags default to the app version); also `helm push` to `oci://ghcr.io/digiogithub/charts` |

Package decisions: the services are never enabled or started on install (the relay needs a TLS mode, the hub a
one-time `agentd-hub init`); an upgrade runs `deb-systemd-invoke try-restart` (only a running service restarts);
remove stops the service; purge removes the relay's generated join tokens and ACME cache but **keeps**
`/var/lib/agentd-hub` (every team's hub key, roster chain and audit log) and both system users. Versions with a
pre-release suffix get Debian's `~` form inside the package (`0.1.0~rc.1`), file names keep the tag's form.

The `images` and `chart` jobs push with the workflow's `GITHUB_TOKEN` (`packages: write`). New ghcr packages are
private by default: make `agentd-relay`, `agentd-hub` and `charts/agentd-servers` public once in the package
settings (Settings > Packages) so clusters can pull without credentials.

Local equivalents (never push): `make deb-servers VERSION=x.y.z [DEB_ARCH=arm64]` (both .debs into `dist/`),
`make images VERSION=x.y.z` (host-arch images `agentd-relay:<v>` / `agentd-hub:<v>` with docker or podman,
`CONTAINER=`), `make chart VERSION=x.y.z` (`helm lint` + `dist/agentd-servers-<v>.tgz`).

## Signing configuration

Set on the GitHub repository before the first tag. No value is stored in this repository.

| Kind | Name | Used by | Content |
|---|---|---|---|
| Secret | `MACOS_SIGNING_BUNDLE` | `macos` | base64 of a `.tar.gz` of a directory holding the Developer ID Application and Installer `.p12` files (names matching `*developer*id*application*.p12` / `*developer*id*installer*.p12`) and a `kvagerc` shell file defining `KEYSTORE_PASS`, `MACOS_APP_CERT_PASSWORD`, `MACOS_INSTALLER_CERT_PASSWORD`, `NOTARY_APPLE_ID`, `NOTARY_TEAM_ID`, `NOTARY_APP_PASSWORD` |
| Environment | `release` | `windows` (disabled) | OIDC federation target for Azure |
| Variables | `AGENTD_MICROSOFT_CLIENT_ID` | `linux`, `macos` | Id of the Entra app registration "agentd" (public client, no secret), set into `agentd-watch` as `msgraph.DefaultClientID`; the build fails without it. Locally: `make watch MICROSOFT_CLIENT_ID=<id>` |
| Variables | `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID` | `windows` (disabled) | Entra app with a federated credential for `repo:<owner>/<repo>:environment:release` |
| Variables | `AZURE_SIGNING_ENDPOINT`, `AZURE_SIGNING_ACCOUNT`, `AZURE_SIGNING_CERT_PROFILE` | `windows` (disabled) | Azure Artifact Signing endpoint, account and certificate profile |

```sh
tar czf - -C <parent-dir> <signing-dir> | base64 | gh secret set MACOS_SIGNING_BUNDLE --repo digiogithub/agentd
```

The Windows job needs no secret: `azure/login` exchanges the job's OIDC token (it only validates
inside the `release` environment) and `azure/trusted-signing-action` signs with SHA-256 digests and
an RFC 3161 timestamp; the job then fails unless `Get-AuthenticodeSignature` reports `Valid`.

## Windows

Not supported yet: agentd relies on Unix PTYs, `setsid` and peer credentials
(`SO_PEERCRED` / `LOCAL_PEERPID`, `/proc`). The signing job is kept in `release.yml` behind
`if: false` (and an actionlint ignore in `.github/actionlint.yaml`); enable it after the port
described in [ROADMAP.md](../ROADMAP.md).

## Local checks

```sh
make                                   # build/agentd (as the release build, without -s -w)
make desktop                           # build/agentd-desktop with libghostty-vt for the host
GOTOOLCHAIN=go1.27.3 go list -deps ./cmd/agentd | grep -c mygo   # must print 0
```

```sh
python3 -c "import yaml; yaml.safe_load(open('.github/workflows/release.yml'))"
actionlint .github/workflows/*.yml

# .deb dry run (does not install anything)
go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.48.0
CGO_ENABLED=0 GOARCH=amd64 go build -ldflags "-X github.com/digiogithub/agentd/internal/version.Version=0.0.0" -o build/agentd ./cmd/agentd
mkdir -p dist && VERSION=0.0.0 GOARCH=amd64 nfpm package -p deb -f packaging/nfpm.yaml -t dist/agentd_0.0.0_amd64.deb
dpkg-deb -c dist/agentd_0.0.0_amd64.deb

# server packages, images and chart
make deb-servers VERSION=0.0.0 && dpkg-deb -I dist/agentd-relay_0.0.0_amd64.deb && dpkg-deb -c dist/agentd-hub_0.0.0_amd64.deb
make images VERSION=0.0.0
helm lint deploy/helm/agentd-servers --set hub.team=acme --set hub.relayURL=https://relay.example.com
helm template x deploy/helm/agentd-servers --set hub.enabled=false --set relay.ingress.enabled=true
```
