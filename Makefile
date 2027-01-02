# agentd build helpers. CI and releases call `go build` directly
# (.github/workflows, docs/release.md); this file is for local work.
#
#   make                 build/agentd (the CLI + daemon; never links MyGo)
#   make watch           build/agentd-watch (subscriptions service, shipped with agentd)
#   make relay           build/agentd-relay (self-hosted relay server)
#   make hub             build/agentd-hub (self-hosted team hub)
#   make test            go test -race ./...
#   make desktop         build/agentd-desktop (MyGo, embeds libghostty-vt)
#   make desktop-run-fake  run agentd-desktop on the fake backend (no host contacted)
#   make deb VERSION=x.y.z dist/agentd_<v>_<arch>.deb: CLI + daemon + desktop app
#   make deb-servers VERSION=x.y.z  dist/agentd-relay_<v>_<arch>.deb + dist/agentd-hub_<v>_<arch>.deb
#   make images VERSION=x.y.z       local agentd-relay / agentd-hub container images (host arch)
#   make chart VERSION=x.y.z        dist/agentd-servers-<v>.tgz (Helm chart, deploy/helm)
#   make help            list the targets

GO          ?= go
# MyGo v0.11.1 needs Go >= 1.27.3 (go.mod); the toolchain is pinned here so a
# newer local default does not change the build.
GOTOOLCHAIN ?= go1.27.3
export GOTOOLCHAIN

BUILD_DIR   := build
VERSION     ?= 0.0.0-dev
LDFLAGS     := -X github.com/digiogithub/agentd/internal/version.Version=$(VERSION)
# App registration of 'agentd-watch login microsoft' (empty: --client is needed).
MICROSOFT_CLIENT_ID ?=
WATCH_LDFLAGS := $(LDFLAGS) -X github.com/digiogithub/agentd/watchext/internal/msgraph.DefaultClientID=$(MICROSOFT_CLIENT_ID)

# ------------------------------------------------------------
# Native libraries embedded into agentd-desktop (internal/desktopui/natives)
# ------------------------------------------------------------
# libghostty-vt (the desktop terminal, MyGo plugins/terminal) is fetched per
# target into internal/desktopui/natives/<goos>-<goarch>/ and embedded with
# go:embed, so every distribution is one self-contained binary. On darwin the
# dylib is signed there with the same Developer ID as agentd-desktop
# (MACOS_CODESIGN_WRAPPER, hardened runtime, timestamp) BEFORE go build:
# hardened-runtime library validation then accepts it without
# disable-library-validation.
# NATIVES_SIGN: auto (sign when SIGNING_IDENTITY/MACOS_SIGN_IDENTITY is set),
# required (fail without it; use it for release builds) or off.
NATIVES_DIR            := internal/desktopui/natives
NATIVES_TARGETS        := linux-amd64 linux-arm64 windows-amd64 windows-arm64 darwin-amd64 darwin-arm64
NATIVES_SIGN           ?= auto
MACOS_CODESIGN_WRAPPER ?= $(CURDIR)/scripts/codesign-macos
HOST_NATIVES           := $(shell $(GO) env GOOS 2>/dev/null)-$(shell $(GO) env GOARCH 2>/dev/null)

.DEFAULT_GOAL := build

.PHONY: build watch relay hub test vet fmt desktop desktop-run-fake desktop-natives desktop-natives-host desktop-natives-clean deb deb-servers images chart $(addprefix desktop-natives-,$(NATIVES_TARGETS)) clean help

## Build the agentd CLI + daemon into build/agentd (default target)
build:
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BUILD_DIR)/agentd ./cmd/agentd

## Build the subscriptions service into build/agentd-watch
watch:
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(WATCH_LDFLAGS)' -o $(BUILD_DIR)/agentd-watch ./cmd/agentd-watch

## Build the self-hosted relay server into build/agentd-relay
relay:
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BUILD_DIR)/agentd-relay ./cmd/agentd-relay

## Build the self-hosted team hub into build/agentd-hub
hub:
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BUILD_DIR)/agentd-hub ./cmd/agentd-hub

## Run the tests (race detector on, as CI)
test:
	$(GO) test -race -count=1 ./...

## gofmt check + go vet
vet:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...

## Build the native desktop client into build/agentd-desktop (fetches libghostty-vt for the host first)
desktop: desktop-natives-host
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BUILD_DIR)/agentd-desktop ./cmd/agentd-desktop

## Run agentd-desktop on the in-memory fake backend (mockup data, no host contacted)
desktop-run-fake: desktop
	AGENTD_DESKTOP_FAKE=1 $(BUILD_DIR)/agentd-desktop

## Fetch libghostty-vt for one target into the go:embed dir (darwin: signed, see NATIVES_SIGN)
$(addprefix desktop-natives-,$(NATIVES_TARGETS)): desktop-natives-%:
	@set -e; out="$$(GO='$(GO)' scripts/fetch-ghostty-vt $* $(NATIVES_DIR)/$*)"; echo "Embedding $$out"; \
	case "$*" in darwin-*) \
		if [ "$(NATIVES_SIGN)" = off ]; then echo "NATIVES_SIGN=off: $$out left with its upstream signature"; \
		elif [ -n "$${SIGNING_IDENTITY:-$${MACOS_SIGN_IDENTITY:-}}" ] && command -v codesign >/dev/null 2>&1; then \
			echo "Signing $$out with $(MACOS_CODESIGN_WRAPPER)..."; "$(MACOS_CODESIGN_WRAPPER)" "$$out"; \
			codesign --verify --strict --verbose=2 "$$out"; \
		elif [ "$(NATIVES_SIGN)" = required ]; then \
			rm -f "$$out"; echo "Error: $$out must be signed (set SIGNING_IDENTITY and MACOS_SIGN_KEYCHAIN_PATH, on macOS)." >&2; exit 1; \
		else echo "Warning: $$out not signed with a Developer ID (no SIGNING_IDENTITY or codesign); a hardened-runtime agentd-desktop will refuse to load it."; fi ;; \
	esac

## Fetch libghostty-vt for the host platform; offline it warns and builds with what is there
desktop-natives-host:
	@$(MAKE) --no-print-directory desktop-natives-$(HOST_NATIVES) || echo "Warning: could not fetch libghostty-vt for $(HOST_NATIVES); building without an embedded terminal library (MyGo looks it up or downloads it at run time)."

## Fetch libghostty-vt for every target
desktop-natives: $(addprefix desktop-natives-,$(NATIVES_TARGETS))

## Remove fetched native libraries (keeps the .keep placeholders)
desktop-natives-clean:
	find $(NATIVES_DIR) -mindepth 2 -type f ! -name .keep -delete

## Remove build/
clean:
	rm -rf $(BUILD_DIR)

## Build dist/agentd_<VERSION>_<arch>.deb with the CLI, the daemon, agentd-watch (systemd user units) and the
## desktop app (agentd-desktop + .desktop entry + icon); packaging/nfpm-full.yaml, host arch only
DEB_ARCH     := $(shell $(GO) env GOARCH 2>/dev/null)
NFPM_VERSION ?= v2.48.0
NFPM         ?= $(shell $(GO) env GOPATH 2>/dev/null)/bin/nfpm
deb: build watch desktop
	@test -x "$(NFPM)" || $(GO) install github.com/goreleaser/nfpm/v2/cmd/nfpm@$(NFPM_VERSION)
	@mkdir -p dist
	VERSION=$(VERSION) GOARCH=$(DEB_ARCH) "$(NFPM)" package --packager deb --config packaging/nfpm-full.yaml --target dist/agentd_$(VERSION)_$(DEB_ARCH).deb

# packaging/nfpm-relay.yaml + nfpm-hub.yaml (systemd system units); DEB_ARCH=amd64|arm64 (default: host arch).
## Build dist/agentd-relay_<VERSION>_<arch>.deb and dist/agentd-hub_<VERSION>_<arch>.deb (DEB_ARCH=arm64 to cross-build)
deb-servers:
	@test -x "$(NFPM)" || $(GO) install github.com/goreleaser/nfpm/v2/cmd/nfpm@$(NFPM_VERSION)
	@mkdir -p $(BUILD_DIR) dist
	CGO_ENABLED=0 GOOS=linux GOARCH=$(DEB_ARCH) $(GO) build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $(BUILD_DIR)/agentd-relay ./cmd/agentd-relay
	CGO_ENABLED=0 GOOS=linux GOARCH=$(DEB_ARCH) $(GO) build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $(BUILD_DIR)/agentd-hub ./cmd/agentd-hub
	VERSION=$(VERSION) GOARCH=$(DEB_ARCH) "$(NFPM)" package --packager deb --config packaging/nfpm-relay.yaml --target dist/agentd-relay_$(VERSION)_$(DEB_ARCH).deb
	VERSION=$(VERSION) GOARCH=$(DEB_ARCH) "$(NFPM)" package --packager deb --config packaging/nfpm-hub.yaml --target dist/agentd-hub_$(VERSION)_$(DEB_ARCH).deb

# packaging/docker/*.Dockerfile; CONTAINER=docker|podman. Never pushes.
CONTAINER    ?= $(shell command -v docker >/dev/null 2>&1 && echo docker || echo podman)
DOCKER_CTX   := $(BUILD_DIR)/docker
## Build local container images agentd-relay:<VERSION> and agentd-hub:<VERSION> (host arch, docker or podman)
images:
	@rm -rf $(DOCKER_CTX) && mkdir -p $(DOCKER_CTX)/bin/linux-$(DEB_ARCH) $(DOCKER_CTX)/data
	CGO_ENABLED=0 GOOS=linux GOARCH=$(DEB_ARCH) $(GO) build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $(DOCKER_CTX)/bin/linux-$(DEB_ARCH)/agentd-relay ./cmd/agentd-relay
	CGO_ENABLED=0 GOOS=linux GOARCH=$(DEB_ARCH) $(GO) build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $(DOCKER_CTX)/bin/linux-$(DEB_ARCH)/agentd-hub ./cmd/agentd-hub
	$(CONTAINER) build --build-arg TARGETARCH=$(DEB_ARCH) --build-arg VERSION=$(VERSION) -f packaging/docker/agentd-relay.Dockerfile -t agentd-relay:$(VERSION) $(DOCKER_CTX)
	$(CONTAINER) build --build-arg TARGETARCH=$(DEB_ARCH) --build-arg VERSION=$(VERSION) -f packaging/docker/agentd-hub.Dockerfile -t agentd-hub:$(VERSION) $(DOCKER_CTX)

HELM         ?= helm
## Package the Helm chart deploy/helm/agentd-servers into dist/agentd-servers-<VERSION>.tgz (helm lint first)
chart:
	@mkdir -p dist
	$(HELM) lint deploy/helm/agentd-servers --set hub.team=example --set hub.relayURL=https://relay.example.com
	$(HELM) package deploy/helm/agentd-servers --version $(VERSION) --app-version $(VERSION) --destination dist

## Show available targets
help:
	@awk '/^## /{d=substr($$0,4); next} d && /^[^\t#].*:/{t=$$1; sub(/:.*/,"",t); if (t ~ /^\$$/) t="desktop-natives-<goos>-<goarch>"; printf "  %-34s %s\n", t, d; d=""}' Makefile
