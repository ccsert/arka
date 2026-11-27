# Arka

**Arka** is a clean-room, cloud-native universal artifact registry engineered from day one as a **drop-in replacement for Sonatype Nexus Repository 3** — with a Go micro-kernel, strict Code-First OpenAPI 3.1 contracts, zero-switch format extensibility, and single-binary operational simplicity.

## Architecture Principles

1. **Single Version, Code-First SSOT (`/api/v1`)**: Powered by Huma v2 over standard `net/http`. Go structs and validation tags are the single source of truth; OpenAPI 3.1 (`api/openapi.json`) is generated directly from code and drives the TypeScript Console SDK + Zod schemas. `arkactl` shares `pkg/api` & `pkg/client` directly with zero drift.
2. **True Micro-Kernel + Plugin SPI (`internal/spi`)**: The core manages `Repository` (hosted/proxy/group), `Artifact`, `Asset`, `Blob`, `Grant`, `Event`, and `MigrationJob` with **zero format-specific `switch` statements** and **zero hardcoded format `CHECK` constraints** in PostgreSQL.
3. **Drop-In Nexus 3 Compatibility**: Data-plane routes natively mount under `/repository/{repo}/...` with Basic/Bearer auth and unified Hosted/Proxy/Group resolution — CI/CD pipelines switch by changing the hostname alone.
4. **Migration-First Engine**: Pluggable `MigrationSource` SPI with **Nexus 3** as the first-class driver (repository discovery, checksum-verified sync, resumable jobs, plus pull-through proxy caching for zero-downtime cutovers).
5. **Single Persistence Layer**: Pure PostgreSQL (`pgx/v5`) with advisory-locked embedded SQL migrations — no hand-rolled in-memory SQL clones.

## Quick Start

From a source checkout, start PostgreSQL, RustFS and the Arka Console on an isolated loopback port and verify a Raw upload:

```bash
./scripts/quickstart.sh --build --verify
```

Open the [Console](http://127.0.0.1:18080/login) or [public portal](http://127.0.0.1:18080/public). The initial local login is `admin` / `arka-admin-dev`. Use `./scripts/quickstart.sh --stop` to keep the data for your next run. See the [Quickstart](docs/quickstart.md) for release images, upgrades and the four-client acceptance matrix.

Client guides: [Maven](docs/guides/maven.md) · [npm](docs/guides/npm.md) · [PyPI](docs/guides/pypi.md) · [OCI/Docker](docs/guides/oci.md).

### Development setup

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

## Capabilities (`v0.9` Pre-GA)

- **26 Self-Contained Format Plugins** (Hosted / Proxy / Group, zero core switches, zero format SQL enums): `raw`, `maven`, `npm`, `pypi`, `oci` (Docker/OCI v2), `go`, `cargo`, `helm`, `conan`, `nuget` (v3), `apt` (Debian/Ubuntu + OpenPGP), `rpm` (YUM/DNF + OpenPGP), `composer` (Packagist v2), `rubygems`, `huggingface` (AI Models + Git LFS), `alpine` (APK), `conda`, `terraform` (Provider & Module), `ohpm` (OpenHarmony), `gitlfs`, `pub` (Dart/Flutter v2), `swift` (SE-0292), `cocoapods` (CDN Trunk), `cran` (R), `ansible` (Galaxy v3), and `hex` (Elixir/Erlang).
- **Zero-Drift Contract-Generated SDK & Full Cobra CLI**: `api/openapi.json` auto-generates both the Console TypeScript SDK and the Go `pkg/client` SDK (100% operation coverage, zero handwritten `/api/v1` routes), backed by `arkactl` covering 100% of non-browser management APIs with multi-profile config, shell completions, `arkactl api call`, and CI contract gates.
- **Cloud-Native Data Plane & HA**: RustFS/S3 302 presigned download offloading, HTTP `Range` (206) / `ETag` (304), smart split-TTL proxy caching, per-repository outbound HTTP/HTTPS/SOCKS5 proxy, multi-storage-pool hot-reload & capacity quotas (`HTTP 507`), PostgreSQL `FOR UPDATE SKIP LOCKED` async job workers, RE2 pattern-based retention & Blob GC, Prometheus `/metrics`, Grafana dashboard (`deploy/grafana/`), OTLP tracing, and Helm + Kustomize Kubernetes delivery (`deploy/`).
- **Enterprise Identity, Search & Supply Chain Security**: Teams with live role inheritance, prefix/coordinate-scoped RBAC grants across all 26 formats, RBAC-filtered global cross-repository search (`GET /api/v1/search`, `/search` UI, `arkactl search`), OIDC PKCE + pure-Go RFC 4511 LDAP/AD with external group sync, event-driven vulnerability scanning (`builtin`/`trivy`/`grype`), fail-closed download quarantine with break-glass allowlists, SPDX/CycloneDX SBOMs, Cosign/DSSE verification, and pure-Go RFC 4880 OpenPGP signing.
- **Drop-In Nexus 3 Zero-Downtime Cutover**: Preflight health & topology probe, `preserve_topology` provisioning (Hosted/Proxy/Group), resumable SHA-256 multi-format sync, and `arkactl migrate verify --shadow-read` cutover parity auditing verified end-to-end across all formats.

## Documentation

- [Engineering Constitution (`AGENTS.md`)](./AGENTS.md) — non-negotiable architectural invariants, extension playbooks, and Definition of Done.
- [System Architecture (`docs/ARCHITECTURE.md`)](./docs/ARCHITECTURE.md) — tech stack, layered diagrams, SPI contracts, and format plugin model.
- [Roadmap (`docs/ROADMAP.md`)](./docs/ROADMAP.md) — `v0.1` → `v1.0` GA completed milestones.
- [Scale & Performance Tuning (`docs/PERFORMANCE.md`)](./docs/PERFORMANCE.md) — 1,000-repository benchmarks (`scripts/bench.sh`) and PostgreSQL/RustFS tuning guide.
- [Operations Handbook (`docs/OPERATIONS.md`)](./docs/OPERATIONS.md) — PostgreSQL + RustFS backup/restore drills (`scripts/backup-drill.sh`), secret rotation SOP, and Nexus 3 cutover/rollback playbook.
- [`/api/v1` Stability Contract (`docs/API_STABILITY.md`)](./docs/API_STABILITY.md) — GA backward-compatibility guarantees enforced in CI.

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
