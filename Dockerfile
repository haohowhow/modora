# syntax=docker/dockerfile:1

FROM node:24-slim AS web-builder
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.27 AS go-builder
WORKDIR /src
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY migrations/ ./migrations/
COPY --from=web-builder /src/web/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=linux go build \
    -tags embed_webui \
    -trimpath \
    -ldflags "-s -w -X modora.local/server/internal/config.Version=${VERSION} -X modora.local/server/internal/config.Commit=${COMMIT} -X modora.local/server/internal/config.BuildTime=${BUILD_TIME}" \
    -o /out/modora ./cmd/modora

FROM debian:bookworm-slim AS runtime
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 modora \
    && useradd --uid 10001 --gid 10001 --home-dir /data --shell /usr/sbin/nologin modora \
    && mkdir -p /data \
    && chown 10001:10001 /data

COPY --from=go-builder /out/modora /usr/local/bin/modora
USER 10001:10001
WORKDIR /data
EXPOSE 8765
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["modora", "health", "--url", "http://127.0.0.1:8765"]
ENTRYPOINT ["modora"]
CMD ["serve"]
