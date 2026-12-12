.PHONY: build test test-integration vet up down run-punkd run-mcp

build:
	go build -o bin/punkd ./cmd/punkd
	go build -o bin/punk-mcp ./cmd/punk-mcp

vet:
	go vet ./...

test:
	go test -race -v ./...

test-integration:
	TEST_DATABASE_URL=$${TEST_DATABASE_URL:-postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable} go test -race -v ./internal/store/postgres/...

up:
	docker compose up -d postgres

down:
	docker compose down

run-punkd:
	go run ./cmd/punkd

run-mcp:
	go run ./cmd/punk-mcp
