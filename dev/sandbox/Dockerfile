# A "computer" for the kith sandbox: tailscaled (TUN mode) plus kith.
#   target release: kith installed with install.sh from a GitHub release
#   target local:   kith built from this checkout
ARG TAILSCALE_VERSION=v1.104.7

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=local" -o /out/kith ./cmd/kith

FROM tailscale/tailscale:${TAILSCALE_VERSION} AS base
ENV TS_USERSPACE=false \
    TS_STATE_DIR=/var/lib/tailscale \
    TS_SOCKET=/var/run/tailscale/tailscaled.sock \
    TS_ACCEPT_DNS=false
WORKDIR /root

FROM base AS release
ARG KITH_VERSION=v0.1.0-rc.1
RUN wget -qO- "https://github.com/nd2204/kith/releases/download/${KITH_VERSION}/install.sh" \
      | KITH_INSTALL_DIR=/usr/local/bin sh -s -- --version "${KITH_VERSION}"

FROM base AS local
COPY --from=build /out/kith /usr/local/bin/kith
