# Container image of agentd-relay (self-hosted relay server).
#
# The image only copies the release binary (static, CGO_ENABLED=0) built for
# the target platform: build context = a directory holding
# bin/linux-<arch>/agentd-relay (`make images` or the release `images` job
# prepare it), so the image carries exactly the released binary.
#
#   docker buildx build --platform linux/amd64,linux/arm64 \
#     -f packaging/docker/agentd-relay.Dockerfile build/docker
#
# Default command: plain HTTP on :8080 behind a TLS-terminating proxy or
# ingress (the Helm chart's mode). Join tokens: $AGENTD_RELAY_JOIN_TOKEN
# (comma-separated) or --join-token-file. Any agentd-relay flag can replace
# the command (e.g. --acme-domain with ports 80/443 published).
FROM gcr.io/distroless/static-debian12:nonroot

ARG TARGETARCH
ARG VERSION=0.0.0-dev
LABEL org.opencontainers.image.title="agentd-relay" \
      org.opencontainers.image.description="Self-hosted relay server for agentd (end-to-end encrypted rendezvous)" \
      org.opencontainers.image.source="https://github.com/digiogithub/agentd" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"

COPY bin/linux-${TARGETARCH}/agentd-relay /usr/bin/agentd-relay

# distroless "nonroot" user; no shell, CA certificates and tzdata included.
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/bin/agentd-relay"]
CMD ["--listen", ":8080", "--insecure-http", "--trust-forwarded"]
