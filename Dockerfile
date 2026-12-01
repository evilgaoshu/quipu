# syntax=docker/dockerfile:1
#
# Quipu container image: the Web UI is built with Node, embedded into a
# static Go binary (CGO_ENABLED=0), and shipped on distroless as a non-root
# user. All state (SQLite database, config.toml, secret.key) lives in /data.
#
#   docker build -t quipu .
#   docker run -d -p 127.0.0.1:7737:7737 -v quipu-data:/data \
#     -e QUIPU_ADMIN_PASSWORD='change me now' quipu
#
# See docs/deploy.md.

ARG GO_VERSION=1.26
ARG NODE_VERSION=22

# ---- Web UI -----------------------------------------------------------------
FROM node:${NODE_VERSION}-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# ---- Go binary --------------------------------------------------------------
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist/ internal/webui/dist/
ARG VERSION=dev
ARG COMMIT=
ARG DATE=
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w \
        -X github.com/evilgaoshu/quipu/internal/buildinfo.Version=${VERSION} \
        -X github.com/evilgaoshu/quipu/internal/buildinfo.Commit=${COMMIT} \
        -X github.com/evilgaoshu/quipu/internal/buildinfo.Date=${DATE}" \
      -o /out/quipu ./cmd/quipu \
 && mkdir -p /out/data

# ---- Runtime ----------------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/quipu /usr/local/bin/quipu
COPY --from=build --chown=65532:65532 /out/data /data
# QUIPU_INIT: create the config, database and admin user on first start.
# The admin's Web password is taken from QUIPU_ADMIN_PASSWORD_FILE or
# QUIPU_ADMIN_PASSWORD, only while the admin has none. It is an initial
# password: the Web UI asks for a new one at the first sign-in
# (QUIPU_ADMIN_PASSWORD_TEMPORARY=false to keep it).
ENV QUIPU_HOME=/data \
    QUIPU_LISTEN=0.0.0.0:7737 \
    QUIPU_INIT=1 \
    QUIPU_LOG_FORMAT=json
VOLUME ["/data"]
EXPOSE 7737
USER nonroot:nonroot
# Probes the local listen address (QUIPU_LISTEN), not QUIPU_PUBLIC_URL.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/quipu", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/quipu"]
CMD ["serve"]
