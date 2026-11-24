.PHONY: help build test test-arch test-e2e openapi console-gen console-build console-test run db-up db-down verify

BIN_DIR := bin
VERSION ?= 0.1.0-dev

help:
	@echo "Targets: build, test, test-arch, test-e2e, openapi, console-gen, console-build, console-test, run, db-up, db-down, verify"

build:
	@mkdir -p $(BIN_DIR)
	@go build -o $(BIN_DIR)/arka ./cmd/arka
	@go build -o $(BIN_DIR)/arkactl ./cmd/arkactl

test:
	@go test -race ./...

test-arch:
	@go test -v ./internal/archtest/...

test-e2e:
	@ARKA_E2E_DATABASE_URL=$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable} go test -race -v ./internal/e2e/...

openapi:
	@go run ./cmd/arka openapi > api/openapi.json

console-gen: openapi
	@pnpm --dir console run generate:api

console-build:
	@pnpm --dir console run typecheck
	@pnpm --dir console run build

console-test:
	@pnpm --dir console run test

run:
	@go run ./cmd/arka serve

db-up:
	@docker compose up -d postgres

db-down:
	@docker compose down

verify: test openapi console-gen console-build build
