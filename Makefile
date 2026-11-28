.PHONY: help build test test-arch test-e2e test-console-e2e test-s3 test-cli-matrix verify-deploy openapi client-gen console-gen console-build console-test run run-rustfs db-up db-down verify

BIN_DIR := bin
VERSION ?= 0.5.0

help:
	@echo "Targets: build, test, test-arch, test-e2e, test-console-e2e, test-s3, test-cli-matrix, verify-deploy, openapi, client-gen, console-gen, console-build, console-test, run, run-rustfs, db-up, db-down, verify"

build:
	@mkdir -p $(BIN_DIR)
	@go build -o $(BIN_DIR)/arka ./cmd/arka
	@go build -o $(BIN_DIR)/arka-scanner ./cmd/arka-scanner
	@go build -ldflags "-X github.com/ccsert/arka/internal/cli.Version=$(VERSION)" -o $(BIN_DIR)/arkactl ./cmd/arkactl

test:
	@go test -race ./...

test-arch:
	@go test -v ./internal/archtest/...

test-e2e:
	@ARKA_E2E_DATABASE_URL=$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable} go test -race -v ./internal/e2e/...

test-console-e2e:
	@./scripts/verify-console-e2e.sh

test-s3:
	@ARKA_TEST_S3_ENDPOINT=$${ARKA_TEST_S3_ENDPOINT:-http://127.0.0.1:9000} \
	ARKA_TEST_S3_ACCESS_KEY=$${ARKA_TEST_S3_ACCESS_KEY:-arka-rustfs} \
	ARKA_TEST_S3_SECRET_KEY=$${ARKA_TEST_S3_SECRET_KEY:-arka-rustfs-dev-password} \
	go test -race -v ./internal/storage/s3/...

test-cli-matrix:
	@if [ -z "$$ARKA_URL" ] && [ -z "$(filter --mode=docker,$(CLI_MATRIX_ARGS))" ]; then $(MAKE) build; fi
	@./scripts/cli-matrix.sh $(CLI_MATRIX_ARGS)

openapi:
	@go run ./cmd/arka openapi > api/openapi.json

client-gen:
	@go run ./cmd/arkagen -spec api/openapi.json -out pkg/client

console-gen: openapi
	@$(MAKE) client-gen
	@pnpm --dir console run generate:api

console-build:
	@pnpm --dir console run typecheck
	@pnpm --dir console run build

console-test:
	@pnpm --dir console run test

run:
	@go run ./cmd/arka serve

run-rustfs:
	@ARKA_STORAGE_DRIVER=s3 \
	ARKA_S3_ENDPOINT=$${ARKA_S3_ENDPOINT:-http://127.0.0.1:9000} \
	ARKA_S3_BUCKET=$${ARKA_S3_BUCKET:-arka-blobs} \
	ARKA_S3_ACCESS_KEY=$${ARKA_S3_ACCESS_KEY:-arka-rustfs} \
	ARKA_S3_SECRET_KEY=$${ARKA_S3_SECRET_KEY:-arka-rustfs-dev-password} \
	ARKA_S3_PATH_STYLE=true \
	ARKA_CONSOLE_DIST_DIR=console/dist \
	go run ./cmd/arka serve

db-up:
	@docker compose up -d postgres rustfs

db-down:
	@docker compose down

verify-deploy:
	@./scripts/verify-deploy.sh

verify: console-gen
	@$(MAKE) test console-build verify-deploy build
