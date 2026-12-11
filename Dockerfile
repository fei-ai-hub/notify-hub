# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25 AS build

WORKDIR /src
ENV CGO_ENABLED=0

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=0.1.0
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/notify-hub ./cmd/notify-hub

FROM alpine:3.25.0

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 notify \
    && adduser -S -u 10001 -G notify -H -s /sbin/nologin notify \
    && mkdir -p /data \
    && chown notify:notify /data

WORKDIR /app
COPY --from=build /out/notify-hub /app/notify-hub

USER 10001:10001
ENV GIN_MODE=release \
    NOTIFY_HTTP_ADDR=:8080 \
    NOTIFY_DB_PATH=/data/notify-hub.db

EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/app/notify-hub"]
