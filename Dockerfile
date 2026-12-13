FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/punkd ./cmd/punkd && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/punk-mcp ./cmd/punk-mcp

FROM alpine:3.21
RUN apk add --no-cache ca-certificates && \
    addgroup -S punk && \
    adduser -S -G punk punk
COPY --from=builder /out/punkd /usr/local/bin/punkd
COPY --from=builder /out/punk-mcp /usr/local/bin/punk-mcp
USER punk:punk
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["punkd"]
