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
# 1. Start PostgreSQL + RustFS (S3-compatible object storage)
make db-up

# 2. Run Arka server backed by RustFS (auto-migrates schema, creates bucket & seeds bootstrap admin)
make run-rustfs
# (Or `make run` for local filesystem storage)

# 3. Run full verification (Go -race tests, archtest guardrails, OpenAPI export, Console SDK & build)
make verify

# 4. Use arkactl CLI
./bin/arkactl formats list
```

## Documentation

- [Engineering Constitution (`AGENTS.md`)](./AGENTS.md) — non-negotiable architectural invariants, extension playbooks, and Definition of Done.
- [System Architecture (`docs/ARCHITECTURE.md`)](./docs/ARCHITECTURE.md) — tech stack, layered diagrams, SPI contracts, and 9-format matrix.
- [Roadmap (`docs/ROADMAP.md`)](./docs/ROADMAP.md) — `v0.1` → `v1.0` milestones and production readiness plan.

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
