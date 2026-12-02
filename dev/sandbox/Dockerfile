# A "computer" for the kith sandbox: tailscaled (TUN mode), kith, and the
# shop demo app in /srv/shop (always built from this checkout).
#   target release: kith installed with install.sh from a GitHub release
#   target local:   kith built from this checkout
ARG TAILSCALE_VERSION=v1.104.7

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=local" -o /out/kith ./cmd/kith

FROM golang:1.27-alpine AS shop
WORKDIR /src
COPY dev/sandbox/shop/go.mod dev/sandbox/shop/go.sum ./
RUN go mod download
COPY dev/sandbox/shop/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/shop .

FROM tailscale/tailscale:${TAILSCALE_VERSION} AS base
# install.sh puts kith in /usr/local/bin; self-update must look there too.
ENV KITH_INSTALL_DIR=/usr/local/bin \
    TS_USERSPACE=false \
    TS_STATE_DIR=/var/lib/tailscale \
    TS_SOCKET=/var/run/tailscale/tailscaled.sock \
    TS_ACCEPT_DNS=false
WORKDIR /root
COPY --from=shop /out/shop /srv/shop/shop
COPY dev/sandbox/shop/kith.yaml /srv/shop/kith.yaml
COPY dev/sandbox/node.sh /usr/local/bin/sandbox-node
CMD ["/usr/local/bin/sandbox-node"]

FROM base AS release
ARG KITH_VERSION=latest
RUN if [ "$KITH_VERSION" = latest ]; then \
      wget -qO- https://github.com/nd2204/kith/releases/latest/download/install.sh | sh; \
    else \
      wget -qO- "https://github.com/nd2204/kith/releases/download/${KITH_VERSION}/install.sh" \
        | sh -s -- --version "${KITH_VERSION}"; \
    fi

FROM base AS local
COPY --from=build /out/kith /usr/local/bin/kith
