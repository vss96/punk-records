# The builder runs on the build machine's platform and cross-compiles for the
# target, so a multi-platform build never emulates the Go compiler.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/punkd ./cmd/punkd && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/punk-mcp ./cmd/punk-mcp

FROM alpine:3.21
RUN apk add --no-cache ca-certificates && \
    addgroup -S punk && \
    adduser -S -G punk punk
COPY --from=builder /out/punkd /usr/local/bin/punkd
COPY --from=builder /out/punk-mcp /usr/local/bin/punk-mcp
USER punk:punk
EXPOSE 8080
# Probe the address punkd listens on (PUNK_ADDR, default :8080); a wildcard host is probed on loopback.
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
    CMD addr="${PUNK_ADDR:-:8080}"; port="${addr##*:}"; host="${addr%:*}"; \
        case "$host" in ""|0.0.0.0|"[::]") host=127.0.0.1 ;; esac; \
        wget -qO- "http://$host:$port/healthz" >/dev/null || exit 1
ENTRYPOINT ["punkd"]
