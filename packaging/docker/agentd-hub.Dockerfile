# Container image of agentd-hub (self-hosted team hub).
#
# The image only copies the release binary (static, CGO_ENABLED=0) built for
# the target platform: build context = a directory holding
# bin/linux-<arch>/agentd-hub and an empty data/ (`make images` or the
# release `images` job).
#
#   docker buildx build --platform linux/amd64,linux/arm64 \
#     -f packaging/docker/agentd-hub.Dockerfile build/docker
#
# State lives under the /data volume, in /data/hub (a subdirectory: agentd-hub
# chmods its state dir to 0700, which it may not do on a volume mount point it
# does not own). The hub opens no port: it dials its agentd-relay.
#
# One-time init (prints the bootstrap invite; the relay URL must be https or wss):
#   docker run --rm -v agentd-hub:/data ghcr.io/digiogithub/agentd-hub:<v> \
#     init --state /data/hub --team acme --relay https://relay.example.com \
#     --join-token-env AGENTD_HUB_JOIN_TOKEN
# Then:
#   docker run -d -v agentd-hub:/data -e AGENTD_HUB_JOIN_TOKEN=... ghcr.io/digiogithub/agentd-hub:<v>
FROM gcr.io/distroless/static-debian12:nonroot

ARG TARGETARCH
ARG VERSION=0.0.0-dev
LABEL org.opencontainers.image.title="agentd-hub" \
      org.opencontainers.image.description="Self-hosted team hub for agentd team channels" \
      org.opencontainers.image.source="https://github.com/digiogithub/agentd" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"

COPY bin/linux-${TARGETARCH}/agentd-hub /usr/bin/agentd-hub
# Empty directory from the context, owned by the runtime user, so a fresh
# named volume mounted at /data is writable (the image has no shell to mkdir).
COPY --chown=65532:65532 data /data

USER 65532:65532
VOLUME ["/data"]
ENTRYPOINT ["/usr/bin/agentd-hub"]
CMD ["serve", "--state", "/data/hub", "--join-token-env", "AGENTD_HUB_JOIN_TOKEN"]
