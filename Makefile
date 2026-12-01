.PHONY: help build version-ldflags test test-arch test-e2e test-console-e2e test-s3 test-cli-matrix verify-deploy openapi client-gen console-gen console-build console-test run run-rustfs db-up db-down verify

BIN_DIR := bin
VERSION ?= 1.0.0-rc.1
COMMIT ?= $(shell git rev-parse --verify HEAD 2>/dev/null)
BUILD_DATE ?= $(shell TZ=UTC git show -s --format=%cd --date=iso-strict-local HEAD 2>/dev/null)
VERSION_PACKAGE ?= github.com/ccsert/arka/internal/buildinfo
CLI_VERSION_SYMBOL := github.com/ccsert/arka/internal/cli.Version
VERSION_LDFLAGS = -X $(CLI_VERSION_SYMBOL)=$(VERSION) -X $(VERSION_PACKAGE).Version=$(VERSION) \
	$(if $(COMMIT),-X $(VERSION_PACKAGE).Commit=$(COMMIT)) \
	$(if $(BUILD_DATE),-X $(VERSION_PACKAGE).BuildDate=$(BUILD_DATE))

help:
	@echo "Targets: build, version-ldflags, test, test-arch, test-e2e, test-console-e2e, test-s3, test-cli-matrix, verify-deploy, openapi, client-gen, console-gen, console-build, console-test, run, run-rustfs, db-up, db-down, verify"

build:
	@mkdir -p $(BIN_DIR)
	@go build -ldflags "$(VERSION_LDFLAGS)" -o $(BIN_DIR)/arka ./cmd/arka
	@go build -ldflags "$(VERSION_LDFLAGS)" -o $(BIN_DIR)/arka-scanner ./cmd/arka-scanner
	@go build -ldflags "$(VERSION_LDFLAGS)" -o $(BIN_DIR)/arkactl ./cmd/arkactl

version-ldflags:
	@printf '%s\n' "$(strip $(VERSION_LDFLAGS))"

test:
	@go test -race ./...

test-arch:
	@go test -v ./internal/archtest/...

test-e2e:
	@ARKA_E2E_DATABASE_URL=$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable} go test -race -v ./internal/e2e/...
	@ARKA_E2E_DATABASE_URL=$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable} \
	ARKA_TEST_DATABASE_URL=$${ARKA_TEST_DATABASE_URL:-$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable}} \
	go test -race -v ./internal/store/postgres -run '^(TestLive|TestTouchProxyAssetCache|TestScopedSearchNarrowsCandidatesBeforeAuthorization)'
	@ARKA_E2E_DATABASE_URL=$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable} \
	go test -race -v ./internal/httpapi -run '^(TestLiveAssetEvidence|TestLiveRepositoryDirectoryAndScopedSearch)'
	@ARKA_E2E_DATABASE_URL=$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable} \
	ARKA_TEST_AZURE_DATABASE_URL=$${ARKA_TEST_AZURE_DATABASE_URL:-$${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable}} \
	go test -race -v ./internal/storage/azure -run '^TestAzureLateStagedWriteIsReaped'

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
