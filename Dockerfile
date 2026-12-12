FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/punkd ./cmd/punkd

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=builder /out/punkd /usr/local/bin/punkd
EXPOSE 8080
ENTRYPOINT ["punkd"]
