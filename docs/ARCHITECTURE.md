# Arka Technical Stack & Architecture (v1)

<ThemeDiagram name="architecture" alt="Artifact clients enter through ingress and authorization. Stateless Arka replicas connect to PostgreSQL, blob storage, and an external scanner." />

## 1. Current Technology Stack

| Layer | Technology | Rationale |
| --- | --- | --- |
| **Backend Runtime** | Go 1.26 (5 direct deps in `go.mod`) | Single static binary (~20MB), < 30MB idle RAM (vs Nexus 3 JVM 4–8GB), fast startup |
| **Management API (Code-First)** | `Huma v2` (`humago`) over stdlib `net/http` | Go structs are SSOT; auto-validates inputs, emits RFC 9457 errors, exports OpenAPI 3.1 JSON |
| **Database & Migrations** | PostgreSQL 16/17 via `pgx/v5` (`pgxpool`) | Single shared pool, embedded SQL migrations protected by `pg_advisory_lock`, zero `MemoryStore` |
| **Object / Blob Storage** | Pluggable `spi.BlobStore` (`fs` + stdlib SigV4 `s3`) | Content-addressed SHA-256 deduplication; zero external S3 SDK bloat; supports RustFS/MinIO/AWS S3 |
| **Authentication & Security** | Local bcrypt + `arka1.*` HMAC tokens + `arkat_*` API tokens + Basic Auth + stdlib OIDC PKCE (`S256`) + Docker `/v2/token` | Seamless CI/Maven/npm/Docker drop-in auth + enterprise SSO + fail-closed RBAC |
| **CLI (`arkactl`)** | `cobra` + shared `pkg/api` & `pkg/client` | Shares exact Go DTOs with the server — zero CLI/server contract drift |
| **Console Frontend** | React 19 + TypeScript (`strict`, `noUncheckedIndexedAccess`) + Vite 6 + Tailwind CSS v4 | Linear Precision Minimalism, Light/Dark/System themes, `zh-CN`/`en-US` i18n, `⌘K` Command Palette |
| **Frontend Data & UI Kit** | TanStack Query v5 + `@hey-api/openapi-ts` + `zod` + Radix UI (`Dialog`, `Tabs`, `Select`, `Switch`) + `lucide-react` + `simple-icons` | Generated SDK + runtime error validation, zero native form controls, official brand SVG marks |
| **Delivery & Quality Gates** | Multi-stage `Dockerfile` (`alpine:3.21` non-root) + GitHub Actions CI + `internal/archtest` | Automated race testing, AST boundary enforcement, OpenAPI zero-drift check, live PG E2E |

---

## 2. Layered Micro-Kernel Architecture

```mermaid
flowchart TB
    subgraph Clients["Clients & Consumers"]
        CLI["arkactl CLI\n(shares pkg/api & pkg/client)"]
        UI["Console SPA\n(React 19 + Generated TS/Zod)"]
        PKG["Package Managers\n(mvn, npm, pip, docker, go, cargo, helm, conan, curl)"]
    end

    subgraph Edge["HTTP Boundary Layer"]
        API["internal/httpapi\nHuma v2 Code-First /api/v1/*"]
        PROTO["internal/protocol\n/repository/{repo}/* & /v2/*"]
        AUTH["internal/auth\nBearer / Basic / OIDC PKCE / RBAC"]
    end

    subgraph Core["Format-Agnostic Micro-Kernel"]
        KERNEL["internal/core\nRepos, Assets, Group Resolution, Migration Orchestration"]
        BUS["internal/events\nDomain EventBus"]
        RET["internal/retention\nRetention Policies & Race-Safe Blob GC"]
        WH["internal/webhooks\nHMAC-SHA256 Event Dispatcher"]
    end

    subgraph SPI["Plugin Extension Points (internal/spi)"]
        FMT["FormatDriver Registry\nraw · maven · npm · pypi · oci\ngo · cargo · helm · conan"]
        MIG["MigrationSourceDriver\nnexus3 (extensible)"]
        BS["BlobStore Registry\nfs · s3 (RustFS/MinIO/AWS)"]
    end

    subgraph Data["Single Persistence & Physical Storage"]
        PG[("PostgreSQL\ninternal/store/postgres\n(11 core + 4 enterprise tables)")]
        OBJ[("Content-Addressed Blobs\nSHA-256 Deduplicated")]
    end

    CLI --> API
    UI --> API
    PKG --> PROTO
    API --> AUTH --> KERNEL
    PROTO --> AUTH --> KERNEL
    PROTO --> FMT
    KERNEL --> FMT
    KERNEL --> MIG
    KERNEL --> BS
    KERNEL --> BUS
    BUS --> WH
    BUS --> PG
    RET --> PG
    RET --> BS
    KERNEL --> PG
    BS --> OBJ
```

---

## 3. Unified Data Model (Zero Format-Specific Tables)

```mermaid
erDiagram
    STORAGE_POOLS ||--o{ REPOSITORIES : stores
    REPOSITORIES ||--o{ GROUP_MEMBERS : aggregates
    REPOSITORIES ||--o{ ARTIFACTS : contains
    ARTIFACTS ||--o{ ASSETS : owns
    BLOBS ||--o{ ASSETS : backs
    REPOSITORIES ||--o| RETENTION_POLICIES : governs
    REPOSITORIES ||--o{ REPOSITORY_GRANTS : authorizes
    USERS ||--o{ REPOSITORY_GRANTS : holds
    USERS ||--o{ API_TOKENS : owns
    MIGRATION_SOURCES ||--o{ MIGRATION_JOBS : runs
    WEBHOOKS ||--o{ WEBHOOK_DELIVERIES : logs
```

- **Zero `CHECK (format IN (...))`**: Adding a package format never alters PostgreSQL tables.
- **Content-Addressable Blobs**: Single-pass streaming computes SHA-256, SHA-1, and MD5 simultaneously; identical bytes across repositories in the same storage pool are stored once.
- **Race-Safe Blob GC**: Atomically deletes unreferenced rows from `blobs WHERE NOT EXISTS (SELECT 1 FROM assets ...)` *before* deleting physical bytes from `BlobStore`.

---

## 4. Supported Package Formats (9 Built-In Plugins)

| Format | Key | Hosted | Proxy | Group | Nexus `/repository/{repo}/` | Key Protocol Highlights |
| --- | --- | :---: | :---: | :---: | :---: | --- |
| Raw | `raw` | ✅ | ✅ | ✅ | ✅ | Arbitrary files, checksum headers, pull-through caching |
| Maven 2 | `maven` | ✅ | ✅ | ✅ | ✅ | GAV indexing, auto `.sha1`/`.md5`/`.sha256`, auto & merged `maven-metadata.xml` |
| npm | `npm` | ✅ | ✅ | ✅ | ✅ | Scoped `@scope/pkg`, publish + tarball rewrite, `/-/whoami`, `/-/v1/search`, `dist-tags` |
| PyPI | `pypi` | ✅ | ✅ | ✅ | ✅ | PEP 503 normalization & Simple HTML `#sha256=` index, `twine upload` multipart |
| OCI / Docker | `oci` | ✅ | ✅ | ✅ | ✅ | `/v2/` + `/v2/token` Bearer handshake, chunked & monolithic blobs, manifests, `tags/list` |
| Go Modules | `go` | ✅ | ✅ | ✅ | ✅ | GOPROXY `!x` escaping, `@v/list`, `@latest`, `.info`/`.mod`/`.zip` |
| Cargo | `cargo` | ✅ | ✅ | ✅ | ✅ | RFC 2789 Sparse Registry, binary publish frame, sparse index JSONL, `yank`/`unyank` |
| Helm Charts | `helm` | ✅ | ✅ | ✅ | ✅ | `.tgz` `Chart.yaml` extraction, ChartMuseum upload, dynamic & merged `index.yaml` |
| Conan v2 | `conan` | ✅ | ✅ | ✅ | ✅ | `v1/v2/ping` revisions capability, recipe/package revisions, `latest`, `files`, `search` |

---

## 5. Automated Architecture Guardrails (`internal/archtest`)

Every `go test ./...` automatically enforces:
1. `internal/core` cannot import `formats/*`, `storage/*`, `migration/*`, `httpapi`, `store/postgres`, `pgx`, or `database/sql`.
2. `internal/formats/*` cannot cross-import other formats, `httpapi`, `store/postgres`, `pgx`, or `database/sql`.
3. `internal/httpapi` and `internal/protocol` cannot import `pgx` or `database/sql`.
4. Zero `map[string]any` in `internal/core` or `internal/httpapi`.
5. Zero hardcoded format name branches inside `internal/core`, `internal/protocol`, `internal/httpapi`, or `internal/store/postgres`.
6. Zero `CHECK (format IN ...)` in SQL migrations and strictly sequential migration numbering with zero duplicates or gaps.
7. Zero `json:` struct tags on `internal/domain` entity models and zero `MemoryStore` clones under `internal/store/`.
8. File size ceilings preventing god-file regression (`<= 700 LOC` for core/httpapi/store Go files).
9. Frontend checks banning `bg-gradient`, `hover:-translate-y`, `!important`, explicit `any`, and native `<select>`/`type="number"`/`type="checkbox"` in Console pages.
