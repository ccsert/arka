# Arka

**Arka** is a clean-room, cloud-native universal artifact registry engineered from day one as a **drop-in replacement for Sonatype Nexus Repository 3** — with a Go micro-kernel, strict Code-First OpenAPI 3.1 contracts, zero-switch format extensibility, and single-binary operational simplicity.

## Architecture Principles

1. **Single Version, Code-First SSOT (`/api/v1`)**: Powered by Huma v2 over standard `net/http`. Go structs and validation tags are the single source of truth; OpenAPI 3.1 (`api/openapi.json`) is generated directly from code and drives the TypeScript Console SDK + Zod schemas. `arkactl` shares `pkg/api` & `pkg/client` directly with zero drift.
2. **True Micro-Kernel + Plugin SPI (`internal/spi`)**: The core manages `Repository` (hosted/proxy/group), `Artifact`, `Asset`, `Blob`, `Grant`, `Event`, and `MigrationJob` with **zero format-specific `switch` statements** and **zero hardcoded format `CHECK` constraints** in PostgreSQL.
3. **Drop-In Nexus 3 Compatibility**: Data-plane routes natively mount under `/repository/{repo}/...` with Basic/Bearer auth and unified Hosted/Proxy/Group resolution — CI/CD pipelines switch by changing the hostname alone.
4. **Migration-First Engine**: Pluggable `MigrationSource` SPI with **Nexus 3** as the first-class driver (repository discovery, checksum-verified sync, resumable jobs, plus pull-through proxy caching for zero-downtime cutovers).
5. **Single Persistence Layer**: Pure PostgreSQL (`pgx/v5`) with advisory-locked embedded SQL migrations — no hand-rolled in-memory SQL clones.

## Quick Start

```bash
# 1. Start PostgreSQL (local dev)
docker compose up -d postgres

# 2. Run Arka server (auto-migrates schema & seeds bootstrap admin)
make run

# 3. Export Code-First OpenAPI 3.1 spec
make openapi

# 4. Build & use arkactl CLI
make build
./bin/arkactl formats list
```

## Project Layout

```text
cmd/
  arka/                 # Server entrypoint (serve, migrate, openapi)
  arkactl/              # Operator & CI CLI sharing pkg/client
pkg/
  api/                  # Shared strong-typed API DTOs & error codes
  client/               # Typed Go HTTP client for /api/v1
internal/
  domain/               # Strongly-typed domain models & ID newtypes
  spi/                  # Plugin interfaces (FormatDriver, BlobStore, MigrationSource, EventBus)
  core/                 # Format-agnostic domain services (repos, artifacts, migration, audit)
  store/postgres/       # Single PostgreSQL persistence + embedded advisory-locked migrations
  storage/              # BlobStore drivers (fs, s3)
  formats/              # Self-contained format plugins (raw, maven, ...)
  migration/            # MigrationSource drivers (nexus3, ...)
  protocol/             # Unified /repository/{repo}/... Nexus-compatible router
  httpapi/              # Huma v2 Code-First /api/v1 handlers
  auth/                 # Local + Token auth & RBAC authorizer
  events/               # In-process domain event bus
  archtest/             # Automated dependency boundary guard tests
api/
  openapi.json          # Generated OpenAPI 3.1 contract (never hand-edited)
console/                # Modern React 19 + Tailwind v4 + Radix + generated SDK + Zod UI
```
