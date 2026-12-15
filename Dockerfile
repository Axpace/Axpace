# syntax=docker/dockerfile:1
FROM golang:1.26-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

ARG DIRECTORY_DEFAULT_URL=https://directory.axpace.dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X github.com/axpace/axpace/internal/directory.DefaultURL=${DIRECTORY_DEFAULT_URL}" \
    -o /out/axpace ./cmd/axpace

FROM alpine:3.21
RUN apk add --no-cache ca-certificates su-exec tzdata \
    && adduser -D -u 10001 axpace \
    && mkdir -p /data \
    && chown axpace:axpace /data

COPY --from=builder /out/axpace /usr/local/bin/axpace
RUN printf '#!/bin/sh\nset -e\nif [ "$(id -u)" = "0" ]; then\n    chown -R axpace:axpace /data\n    exec su-exec axpace /usr/local/bin/axpace "$@"\nfi\nexec /usr/local/bin/axpace "$@"\n' > /usr/local/bin/entrypoint.sh \
    && chmod 0755 /usr/local/bin/entrypoint.sh

WORKDIR /data
VOLUME ["/data"]

ENV PORT=7790
ENV AXPACE_DIRECTORY_DB=/data/directory.db
EXPOSE 7790

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null "http://127.0.0.1:${PORT:-7790}/healthz" || exit 1

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["directory", "serve"]
