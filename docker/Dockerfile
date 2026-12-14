# syntax=docker/dockerfile:1

# Caddy's version is the tag of its official image; a bump is a tag edit.
ARG CADDY_VERSION=2.9.1

FROM golang:1.26-alpine AS go-build

# VERSION is the version string baked into the binary via -ldflags -X.
# Passed by build.py (git describe) or docker-publish.yml (git tag);
# defaults to "undefined" for bare `docker build`.
ARG VERSION=undefined

WORKDIR /app

COPY backend/go.mod backend/go.sum ./
RUN go mod download

# The committed generated output (Swagger docs, embedded CSS) is what the
# build compiles; the backend-generate-check gate is what keeps it fresh.
COPY backend/ .

RUN CGO_ENABLED=0 go build -ldflags="-w -s -X main.version=${VERSION}" -o markpost ./cmd/server


FROM node:24-alpine3.21 AS node-build

WORKDIR /app

ENV CI=true
ENV NEXT_TELEMETRY_DISABLED=1

COPY frontend/package.json frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml ./
# pnpm at the exact version package.json pins, read from that file so the two
# cannot drift. Installed with npm rather than copied from pnpm's official
# image, which ships no Alpine variant for this version.
RUN npm install -g "pnpm@$(node -p "require('./package.json').packageManager.split('@')[1].split('+')[0]")" \
    && pnpm install --frozen-lockfile

COPY frontend/ .

RUN pnpm build


FROM caddy:${CADDY_VERSION}-alpine AS caddy


FROM alpine:3.21

ARG TARGETARCH
ARG S6_OVERLAY_VERSION=3.2.0.2

RUN apk add --no-cache \
    ca-certificates \
    curl

# Each s6-overlay tarball is checked against the sha256 literal below it. The
# literals are the sums upstream publishes for the release, so a version bump
# that skips them fails the build.
ADD --checksum=sha256:6dbcde158a3e78b9bb141d7bcb5ccb421e563523babbe2c64470e76f4fd02dae \
    "https://github.com/just-containers/s6-overlay/releases/download/v${S6_OVERLAY_VERSION}/s6-overlay-noarch.tar.xz" \
    /tmp/s6-overlay-noarch.tar.xz
RUN set -eu; \
    case "${TARGETARCH}" in \
        amd64) S6_ARCH=x86_64; S6_SHA256=59289456ab1761e277bd456a95e737c06b03ede99158beb24f12b165a904f478 ;; \
        arm64) S6_ARCH=aarch64; S6_SHA256=8b22a2eaca4bf0b27a43d36e65c89d2701738f628d1abd0cea5569619f66f785 ;; \
        *) echo "unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL "https://github.com/just-containers/s6-overlay/releases/download/v${S6_OVERLAY_VERSION}/s6-overlay-${S6_ARCH}.tar.xz" -o /tmp/s6-overlay-arch.tar.xz; \
    echo "${S6_SHA256}  /tmp/s6-overlay-arch.tar.xz" | sha256sum -c -; \
    tar -C / -Jxpf /tmp/s6-overlay-noarch.tar.xz; \
    tar -C / -Jxpf /tmp/s6-overlay-arch.tar.xz; \
    rm -f /tmp/s6-overlay-*.tar.xz

# Caddy comes from its official image: registry-digest integrity and
# per-platform resolution.
COPY --from=caddy /usr/bin/caddy /usr/bin/caddy

COPY docker/s6/s6-rc.d /etc/s6-overlay/s6-rc.d

# The Caddyfile is a wrapper that `import core`s; the core it resolves must be
# baked beside it, in the same directory the deploy mounts the wrapper into.
COPY docker/Caddyfile /etc/caddy/Caddyfile
COPY docker/caddy/core /etc/caddy/core

COPY --from=go-build /app/markpost /usr/local/bin/markpost
COPY --from=go-build /app/templates /app/templates
COPY --from=go-build /app/locales /app/locales

COPY --from=node-build /app/out /app/frontend

RUN mkdir -p /app/data

ENV GIN_MODE=release
ENV S6_KEEP_ENV=1

WORKDIR /app

ENTRYPOINT ["/init"]
