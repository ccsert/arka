**English** · [简体中文](./README.zh-CN.md)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/arka-readme-banner-dark.svg">
  <img src="docs/assets/brand/arka-readme-banner-light.svg" alt="Arka · Universal Artifact Registry. One Go binary, 26 artifact formats, and PostgreSQL-native speed." width="1280">
</picture>

[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](./go.mod)
[![PostgreSQL 16](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)](./internal/store/postgres/)
[![26 Formats · 26/26 CLIs](https://img.shields.io/badge/Formats-26%20%C2%B7%2026%2F26%20Official%20CLIs%20Verified-10B981)](#26-format-matrix-and-native-cli-verification)
[![Container Image](https://img.shields.io/badge/Alpine%20Image-~36--45%20MB-2563EB)](./Dockerfile)
[![Idle Memory](https://img.shields.io/badge/Idle%20RSS-35%20MiB-2563EB)](#why-arka--measured-benchmarks)
[![OpenAPI 3.1](https://img.shields.io/badge/OpenAPI-3.1%20Code--First-6BA539)](./api/openapi.json)
[![License Apache-2.0](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

[Install & Quickstart](#install--quickstart) · [Console](#console-showcase-precision-vault-cobalt) · [Architecture](#system-architecture) · [Nexus 3 cutover](#nexus-3-cutover) · [Format guides](#26-format-matrix-and-native-cli-verification) · [Docs](https://ccsert.github.io/arka/)

**Arka** is a clean-room, cloud-native universal artifact registry built as a **drop-in replacement for Sonatype Nexus Repository 3**. It ships as a single Go binary with PostgreSQL 16, S3/Azure/GCS/filesystem storage, and an embedded React 19 Console.

---

## Why Arka & Measured Benchmarks

Arka replaces multi-gigabyte JVM registries with a format-agnostic Go micro-kernel, zero-drift OpenAPI 3.1 contracts, zero-copy storage offloading, and a fail-closed Nexus 3 cutover engine.

All metrics below come from isolated local benchmarks and black-box verification scripts in this repository (PostgreSQL 16.14, RustFS 1.0.4, Apple Silicon / Linux containers — every number is reproducible via the linked script):

| Dimension | Measured Result | Scope & Reproducible Script |
| :--- | :--- | :--- |
| **Memory Footprint** | **35 MiB** idle RSS · **50.95 MiB** peak during live 3,356-asset migration | Linux Arka binary + 5 async workers (`scripts/verify-nexus3-live-migration.sh`) |
| **Image & Console Size** | **~36–45 MB** Alpine image · **69.35 kB gzip** Console entry (**221.90 kB gzip** initial shell+vendors, 0 Vite warnings) | Multi-stage `Dockerfile`; route-level code-split React 19 Console (`make console-build`) |
| **Exact SHA-256 Lookup** | **p50 1.25 ms · p95 1.58 ms** (773.6 ops/s) | 1,000,000 assets / 1,000 repositories on PostgreSQL 16.14 (`scripts/perf/run_ab_bench.sh`) |
| **Rare-Term Global Search** | **p95 3.96 ms** (**261×** speedup vs pre-index baseline) | Trigram + RBAC-filtered `/api/v1/search` across 1M assets (`scripts/perf/run_ab_bench.sh`) |
| **1,000-Repo Listing & Hot Stats** | **p95 12.08 ms** (**184×**) · 250K-asset repo stats **p95 0.18 ms** (**225×**) | Materialized delta stats + indexed listing (`scripts/perf/run_ab_bench.sh`) |
| **Warm `304` Index Revalidation** | **3.41–4.17 µs** across APT, RPM, Helm, PyPI, npm (**0** object-store opens) | Revision-keyed singleflight metadata cache (`internal/spi/metadata_cache.go`) |
| **S3 Multipart & Large Publish** | **304.28 MB/s** parallel S3 PUT (32 MiB) · npm 128 MiB publish heap **132 KB** (down from 892 MB) | Streaming hash + concurrent `SectionReader` upload (`internal/storage/s3/multipart.go`) |
| **Native Ecosystem Coverage** | **26 / 26 official CLIs PASS** (0 FAIL / 0 SKIPPED) | Isolated Quickstart per wave (`scripts/cli-matrix-all.sh`) |
| **Heavy Real-World Installs** | 754-node `npm ci`: **6.55 s** 2× concurrent warm / **3.79 s** air-gapped offline (**0** upstream calls) | Real npm/pnpm/Yarn/Go+sumdb/PyPI/Maven suites (`scripts/verify-real-projects.sh`) |
| **Live Nexus OSS 3.76.1 Cutover** | **3,376 / 3,376 assets 100% SHA-256 verified** · **4.64 s** incremental sync · **0** duplicate pulls on retry | Real `sonatype/nexus3:3.76.1` container + legacy CI swap (`scripts/verify-nexus3-live-migration.sh`) |

---

## Console Showcase (Precision Vault Cobalt)

Arka ships an embedded React 19 + Tailwind v4 + Radix UI Console with first-class **Light and Dark** themes, route-level code splitting, strict TypeScript + Zod SDK generation, and full `en-US` / `zh-CN` i18n.

<table>
  <tr>
    <td width="50%">
      <img src="docs/assets/screenshots/01-console-overview-and-sbom-light.png" alt="Arka Repository Browser and CycloneDX/SPDX SBOM Inspector (Light)" />
      <p align="center"><sub><b>Repository Browser &amp; SBOM Inspector (Light)</b> — Tree/package browsing, artifact provenance, signature status, and CycloneDX 1.5 / SPDX 2.3 inspection.</sub></p>
    </td>
    <td width="50%">
      <img src="docs/assets/screenshots/02-proxy-governance-and-csel-dark.png" alt="Arka Supply Chain Security Policy, Quarantine and Group Evidence Reuse (Dark)" />
      <p align="center"><sub><b>Supply-Chain Policy &amp; Group Reuse (Dark)</b> — Fail-closed download quarantine, CVE/GHSA allowlists, and cross-member SHA-256 scan evidence reuse.</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/assets/screenshots/03-nexus-cutover-dashboard-light.png" alt="Arka Nexus 3 Cutover Readiness Dashboard and arkactl CI Gate (Light)" />
      <p align="center"><sub><b>Nexus 3 Cutover Workbench (Light)</b> — Per-repo <code>verified / manual_required / blocked</code> readiness, JEXL/502 remediation guidance, and <code>arkactl</code> CI gate.</sub></p>
    </td>
    <td width="50%">
      <img src="docs/assets/screenshots/04-platform-scanner-and-pools-dark.png" alt="Arka Platform Telemetry, External Scanner Sidecar and Nexus 3 Compat Adapter (Dark)" />
      <p align="center"><sub><b>Platform Telemetry &amp; Scanner Sidecar (Dark)</b> — Cluster readiness, 302 presign &amp; cache hit metrics, isolated <code>arka-scanner</code> watermarks, and Nexus 3 compat status.</sub></p>
    </td>
  </tr>
</table>

---

## System Architecture

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diagrams/arka-architecture-dark.svg">
  <img src="docs/assets/diagrams/arka-architecture-light.svg" alt="Arka's four layers, from native clients and CI through ingress and authorization to stateless replicas backed by PostgreSQL, blob storage, and a scanner sidecar." width="1280">
</picture>

<details>
<summary>Mermaid architecture source</summary>

```mermaid
flowchart LR
    CLI["26 Native Clients\n(Maven / npm / pip / Docker / Go / Cargo / APT / RPM / ...)"]
    LegacyCI["Legacy Nexus 3 CI Scripts\n(/service/rest/v1/*)"]
    UI["Browser / arkactl CLI"]

    subgraph Arka["Arka Single Binary (Go 1.26 Micro-Kernel)"]
        Proto["Protocol Plane\n/repository/{repo}/... + /v2/*"]
        Compat["Nexus 3 Compat Adapter\n(internal/compat/nexus3 · 12 routes · opt-in OFF by default)"]
        API["Management API (/api/v1)\nHuma v2 Code-First OpenAPI 3.1 + Embedded React 19 Console"]
        Kernel["Format-Agnostic Core\nRBAC · Portable CSEL · Routing Rules · Proxy Governance · Migration"]
        Proto --> Kernel
        Compat --> Kernel
        API --> Kernel
    end

    subgraph State["Authoritative State & HA"]
        PG["PostgreSQL 16\nMetadata · Advisory Migrations · LISTEN/NOTIFY · SKIP LOCKED Jobs"]
    end

    subgraph Storage["Zero-Copy Storage Pools"]
        S3["S3 / RustFS\n302 Presigned Download Offload"]
        Azure["Azure Blob Storage\nStatic / SAS / Managed Identity"]
        FS["Local Filesystem\nX-Accel-Redirect / X-Sendfile"]
    end

    subgraph Security["Isolated Supply-Chain Sidecar"]
        Scanner["arka-scanner Sidecar\nSyft SBOM + Grype Offline Vuln DB · Concurrency/Disk Guard"]
    end

    CLI --> Proto
    LegacyCI -. "ARKA_NEXUS3_COMPAT_ENABLED=true" .-> Compat
    UI --> API

    Kernel <--> PG
    Kernel <--> S3
    Kernel <--> Azure
    Kernel <--> FS
    Kernel <--> Scanner
```

</details>

### Nexus 3 Cutover

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diagrams/arka-nexus3-cutover-dark.svg">
  <img src="docs/assets/diagrams/arka-nexus3-cutover-light.svg" alt="Five-stage Nexus 3 cutover from live source through preflight, full import, per-item retry and incremental sync, and the CI readiness gate. The live run verified 3,376 of 3,376 assets by SHA-256 at 51 MiB peak RSS." width="1280">
</picture>

Follow the [cutover and rollback playbook](docs/OPERATIONS.md) or run the [live Nexus verification script](scripts/verify-nexus3-live-migration.sh).

---

## Install & Quickstart

Pick the path that fits your environment—every path is self-contained with copy-paste commands and exact environment variables:

| Path | Best For | Key Command / Entry | Full Guide |
| :--- | :--- | :--- | :--- |
| **Path A · 3-Min Local Tryout (Docker Compose)** | Try Arka locally with PostgreSQL 16 + RustFS + Console on `127.0.0.1:18080` (`admin` / `arka-admin-dev`) | `ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0 ./scripts/quickstart.sh --verify` (or `--build --verify` from source) | [Quickstart · Path A](docs/quickstart.md#path-a) |
| **Path B · Single Host / VM (Binary + PG 16)** | Linux / macOS host without Kubernetes (`arka-v1.0.0-*.tar.gz` + PostgreSQL 16 + `ARKA_CREDENTIAL_KEY`) | Download release tarball → verify `SHA256SUMS.txt` → `arka migrate` → `arka serve` → `GET /api/v1/ready` | [Quickstart · Path B](docs/quickstart.md#path-b) |
| **Path C · Production Kubernetes (OCI Helm)** | Multi-replica HA with external PostgreSQL 16, S3/RustFS/Azure, Ingress TLS & optional `arka-scanner` + DB rotation | `helm upgrade --install arka oci://ghcr.io/ccsert/charts/arka --version 1.0.0 -n arka -f values-prod.yaml --post-renderer ./arka-post-renderer` | [Production Deployment](deploy/README.md) |
| **Path D · Client Only (`arkactl`)** | Manage an existing Arka server from Linux, macOS, or **Windows (`amd64.zip`)** | Download `arkactl-v1.0.0-*` → verify checksum/Cosign → `arkactl --url https://... login` | [Quickstart · Path D](docs/quickstart.md#path-d) |

> **Pre-release & offline verification**: Dual-arch images (`linux/amd64`, `linux/arm64`) publish to `ghcr.io/ccsert/arka:<version>` and `ghcr.io/ccsert/arka-scanner:<version>`. Pre-releases (`-rc.*`) **never** move `:latest`—always pin an explicit version or `@sha256:...` digest. For online Cosign verification or 100% air-gapped verification (`scripts/verify-release-offline.sh`), see [Release Verification & Offline Deployment](docs/release-verification.md).

### Quick Local Smoke Test (After Path A Starts)

```bash
BASE="http://127.0.0.1:18080"
curl -fsS -u admin:arka-admin-dev -H 'Content-Type: application/json' \
  -d '{"name":"my-raw","format":"raw","type":"hosted"}' "$BASE/api/v1/repositories"
printf 'hello from Arka\n' | curl -fsS -u admin:arka-admin-dev -T - "$BASE/repository/my-raw/hello.txt"
curl -fsS -u admin:arka-admin-dev "$BASE/repository/my-raw/hello.txt"
```

### Contributors & Demo

- **Development loop**: `make db-up` → `make run-rustfs` (or `make run`) → `make verify`.
- **Self-hosted read-only demo & static docs**: See [docs/DEMO_AND_DOCS.md](docs/DEMO_AND_DOCS.md).

---

## Architecture Principles

1. **Single Version, Code-First SSOT (`/api/v1`)**: Powered by Huma v2 over standard `net/http`. Go structs and validation tags are the single source of truth; OpenAPI 3.1 (`api/openapi.json`) is generated directly from code and drives the TypeScript Console SDK + Zod schemas. `arkactl` shares `pkg/api` & `pkg/client` directly with zero drift.
2. **True Micro-Kernel + Plugin SPI (`internal/spi`)**: The core manages `Repository` (hosted/proxy/group), `Artifact`, `Asset`, `Blob`, `Grant`, `Event`, and `MigrationJob` with **zero format-specific `switch` statements** and **zero hardcoded format `CHECK` constraints** in PostgreSQL.
3. **Drop-In Nexus 3 Compatibility**: Data-plane routes natively mount under `/repository/{repo}/...` with Basic/Bearer auth and unified Hosted/Proxy/Group resolution — CI/CD pipelines switch by changing the hostname alone. An optional inbound `/service/rest/v1/*` adapter (`internal/compat/nexus3`, 12 allowlisted routes) can be enabled via `ARKA_NEXUS3_COMPAT_ENABLED=true`.
4. **Migration-First Engine**: Pluggable `MigrationSource` SPI with **Nexus 3** as the first-class driver (preflight health & topology probe, `preserve_topology` provisioning, resumable SHA-256 sync, fail-closed CSEL/RBAC reconciliation, item-level `retry-failed`, incremental watermark sync, and `arkactl migration cutover-check` CI gate).
   Ordinary imports refill bounded worker slots for independent digest-addressed blobs. Compound records and mutable references retain ordered processing. Same-service S3 copies of verified OCI blobs can be enabled with an operator-owned inventory. See [migration throughput and verification](docs/migration-nexus3.md#migration-throughput).
5. **Single Persistence Layer**: Pure PostgreSQL (`pgx/v5`) with advisory-locked embedded SQL migrations — no hand-rolled in-memory SQL clones.

---

## Capabilities (`v1.0.0`–`v1.2+`)

- **26 Self-Contained Format Plugins** (Hosted / Proxy / Group, zero core switches, zero format SQL enums): `raw`, `maven`, `npm`, `pypi`, `oci` (Docker/OCI v2), `go` (+ offline `sumdb` proxy), `cargo`, `helm`, `conan`, `nuget` (v3), `apt` (Debian/Ubuntu + OpenPGP auto-refresh), `rpm` (YUM/DNF + split indices + OpenPGP), `composer` (Packagist v2), `rubygems`, `huggingface` (AI Models + Git LFS), `alpine` (APK), `conda`, `terraform` (Provider & Module), `ohpm` (OpenHarmony), `gitlfs`, `pub` (Dart/Flutter v2), `swift` (SE-0292), `cocoapods` (CDN Trunk), `cran` (R), `ansible` (Galaxy v3), and `hex` (Elixir/Erlang).
- **Unified Multi-Arch Delivery & Air-Gapped Verification**: Dual-arch (`linux/amd64`, `linux/arm64`) `ghcr.io/ccsert/arka` & `arka-scanner` images, OCI Helm Chart (`oci://ghcr.io/ccsert/charts/arka`), Unix + Windows `arkactl` standalone archives, Cosign Keyless OIDC signatures, and zero-network verification via `scripts/verify-release-offline.sh`.
- **Cloud-Native Data Plane, Storage & HA**: RustFS/S3 302 presigned download offloading, Azure Blob Storage pools (Static / SAS / Managed Identity), Filesystem `X-Accel-Redirect` / `X-Sendfile` proxy offload, HTTP `Range` (206) / `ETag` (304), smart split-TTL & minimum-release-age proxy caching, opted-in streaming proxy downloads, per-repository & global outbound HTTP/HTTPS/SOCKS5 proxies, Routing Rules, multi-storage-pool hot-reload & capacity quotas (`HTTP 507`), PostgreSQL `LISTEN/NOTIFY` HA invalidation & `FOR UPDATE SKIP LOCKED` async workers, semantic Maven/OCI + RE2 retention & Blob GC, Prometheus `/metrics`, Grafana dashboard (`deploy/grafana/`), and OTLP tracing.
- **Supply-Chain Security, Automated Scanner DB Rotation & SBOM License Gate**: Teams with live role inheritance, Portable CSEL & prefix/coordinate-scoped RBAC grants, OIDC PKCE + pure-Go RFC 4511 LDAP/AD, isolated `arka-scanner` Sidecar (Syft + Grype, read-only DB + zero-egress `egress: []`, two-stage `scanner.dbUpdater` CronJob rotation with `keepReleases: 2`, and always-200 DB freshness `/metrics` with 96h warning ahead of 120h expiry), Group SHA-256 scan evidence reuse, fail-closed download quarantine, **SBOM License Compliance Gate** (`off`/`audit`/`enforce`, pure-Go SPDX 2.3 parser with `AND`/`OR`/`WITH`/`LicenseRef` + expiring exemptions), Cosign/DSSE verification, and staged pure-Go OpenPGP signing key rotation.
- **Drop-In Nexus 3 Zero-Downtime Cutover**: Preflight health & topology probe, `preserve_topology` provisioning, resumable SHA-256 multi-format sync, Cutover Readiness Workbench (`verified` / `manual_required` / `blocked`), item-level `retry-failed`, incremental watermark sync, `arkactl migration cutover-check --source-wide`, and opt-in `/service/rest/v1/*` compatibility adapter.
- **White-Label Branding, Two-Layer Auditing & Unified Console (`v1.2`)**: Customizable site name, subtitle, and dual-theme Light/Dark logos (`GET`/`PUT`/`DELETE /api/v1/system/branding`, `arkactl branding`, live preview in **Platform → Branding**), comprehensive two-layer audit interception (secret-free domain events + Huma safety-net middleware + throttled `401/403` denial capture), semantic Audit Log Console (`/audits` with 90+ bilingual action labels, change summaries, and collapsible raw JSON), unified full-bleed `PageHeader`/`SectionToolbar`/`SegmentedControl` layout primitives across all pages, and a minimalist 50/50 dual-theme split `/login` experience.

---

## 26-Format Matrix and Native CLI Verification

All 26 format drivers are verified end-to-end against isolated Quickstart instances (PostgreSQL 16 + RustFS) using official native package managers — **26 / 26 PASS (0 FAIL / 0 SKIPPED)** after native protocol completions in `6eb3006` & `a2060ba` and black-box hardening in `57d38b8`. Every entry links to its production client setup guide.

| Format Guide | Native Client | Status | Flow Exercised |
| :--- | :--- | :---: | :--- |
| [Maven](docs/guides/maven.md) | Maven 3.9 | **PASS** | Release & timestamped SNAPSHOT deploy, Hosted/Group resolution, offline `go-offline` + Spring Boot / JUnit 5 test suite. |
| [npm](docs/guides/npm.md) | npm / pnpm / Yarn | **PASS** | Scoped publish, abbreviated install-v1 negotiation, lockfile SRI integrity, 754-node concurrent & air-gapped offline installs. |
| [PyPI](docs/guides/pypi.md) | Twine / pip | **PASS** | Wheel & sdist upload, streaming multipart ingest, isolated cold/warm/offline `pip install` and `pip check`. |
| [OCI / Docker](docs/guides/oci.md) | crane / Docker | **PASS** | Push, digest-pinned pulls, rootfs byte comparison, semantic manifest-graph retention. |
| [Go](docs/guides/go.md) | Go 1.26 | **PASS** | Upload info/mod/zip, `GOPROXY` + `GOSUMDB` (`sumdb` tile & offline prefix serving), full `go mod download all` + build. |
| [Cargo](docs/guides/cargo.md) | Cargo 1.85 | **PASS** | Sparse registry publish, fresh consumer fetch, offline execution, yank & index verification. |
| [Helm](docs/guides/helm.md) | Helm 3.17 | **PASS** | Package chart, multipart upload, `helm repo add/update`, versioned pull & byte comparison. |
| [NuGet](docs/guides/nuget.md) | .NET SDK 8.0 | **PASS** | Native `dotnet nuget push` and cold restore with byte comparison. |
| [RubyGems](docs/guides/rubygems.md) | RubyGems 3.6 | **PASS** | Build, authenticated `gem push`, fetch from configured source & byte comparison. |
| [APT](docs/guides/apt.md) | APT 2.6 | **PASS** | Build/upload `.deb`, signed/unsigned index generation & refresh, exact version `apt-get` download. |
| [RPM](docs/guides/rpm.md) | DNF 5.2 / rpm | **PASS** | Upload RPM, split metadata indices, `dnf makecache`, download & package identity check. |
| [Conan](docs/guides/conan.md) | Conan 2.22 | **PASS** | Native login, upload, cold download by reference & binary comparison. |
| [Alpine](docs/guides/alpine.md) | apk-tools 2.14 | **PASS** | Upload APK, generated `APKINDEX.tar.gz`, fetch & byte comparison. |
| [Composer](docs/guides/composer.md) | Composer 2.11 | **PASS** | Upload dist ZIP, Packagist v2 `/p2/` resolution with Packagist disabled, lockfile & content check. |
| [Dart / Pub](docs/guides/pub.md) | Dart 3.14 | **PASS** | Upload tarball, fresh `PUB_CACHE` resolution & code execution importing the package. |
| [OHPM](docs/guides/ohpm.md) | Huawei OHPM 5.0 | **PASS** | Authenticated HAR upload, packument inspection & official `ohpm install` byte verification. |
| [Raw](docs/guides/raw.md) | curl 8.x | **PASS** | Authenticated `PUT`, cold Group download, Range/304 & SHA-256 verification. |
| [Ansible Galaxy](docs/guides/ansible.md) | Ansible Core 2.19 | **PASS** | Authenticated Galaxy v3 collection multipart publish, cold Proxy/Group install & content verification. |
| [CocoaPods](docs/guides/cocoapods.md) | CocoaPods 1.16 | **PASS** | Upload archive & podspec, CDN Trunk shard resolution, install & source comparison. |
| [Conda / Mamba](docs/guides/conda.md) | micromamba 2.3 | **PASS** | Upload noarch package, `repodata.json` resolution, cold-cache archive & installed byte check. |
| [R / CRAN](docs/guides/cran.md) | R 4.5 | **PASS** | Build, upload & install source package, archive & installed byte comparison. |
| [Git LFS](docs/guides/gitlfs.md) | Git LFS 3.7 | **PASS** | Native batch upload/verify, fresh clone & LFS pull, OID verification. |
| [Hex](docs/guides/hex.md) | Hex 2.7 | **PASS** | Signed registry tarball publish, native `/packages/<name>` resolution & cold install verification. |
| [Hugging Face](docs/guides/huggingface.md) | hf 0.34 | **PASS** | Upload pinned model file, cold native download & byte comparison. |
| [Swift](docs/guides/swift.md) | SwiftPM 6.2 | **PASS** | SE-0292 native login, multipart release publish & cold package resolution verification. |
| [Terraform](docs/guides/terraform.md) | Terraform 1.13 | **PASS** | HTTPS service discovery, cold Group module fetch via `terraform init` & source validation. |

Run the entire 26-format client matrix (or any single wave) against isolated ephemeral Quickstart stacks:

```bash
./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"
./scripts/cli-matrix-wave3.sh --report-dir "$(mktemp -d)"
./scripts/cli-matrix-wave3.sh --formats ansible,hex,swift --report-dir "$(mktemp -d)"
```

Use `--wave core`, `--wave wave2`, or `--wave wave3` to run a single wave. Set `ARKA_MATRIX_OHPM_HOME` (extracted OHPM directory with `bin/pm-cli.js`), `ARKA_MATRIX_MAVEN_CENTRAL` (reachable Maven mirror), or `ARKA_MATRIX_IMAGE_HELM` as needed. Exit code `0` means all selected formats passed, `1` indicates a test/environment failure, and `2` indicates invalid arguments.

---

## Reproducible Verification & Benchmark Suite

| Verification Suite | Command | What It Proves |
| :--- | :--- | :--- |
| **Full Engineering Gate** | `make verify && pnpm --dir console test` | Go `-race` tests, `archtest` boundary guards, OpenAPI 3.1 and Go/TS SDK generation, Console Vitest and code-split Vite build, 11 deployment renders, and all 3 binaries. |
| **Live PG & RustFS E2E** | `make db-up && make test-e2e && make test-s3` | Real PostgreSQL 16 + RustFS integration tests covering auth, protocol formats, S3 multipart/presign, migrations, and scanner workflows. |
| **26-Format Native CLI Matrix** | `./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"` | End-to-end native package manager publish + cold Proxy/Group install across all 26 formats. |
| **Heavy Multi-Ecosystem Projects** | `./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"` | Cold, concurrent warm, and air-gapped offline installs on real pnpm/npm/Yarn (754 nodes), Go + sumdb, PyPI, and Maven Spring Boot projects. |
| **Live Nexus 3.76.1 Cutover** | `./scripts/verify-nexus3-live-migration.sh` | Real `sonatype/nexus3:3.76.1` 3,376-asset migration, HTTP 502 fault injection + `retry-failed`, incremental sync, CSEL fail-closed check, and legacy CI Base-URL swap. |
| **1M-Asset / 1,000-Repo Perf** | `./scripts/perf/run_ab_bench.sh` | Isolated PostgreSQL 16 + HTTP latency/throughput benchmarks (SHA-256 lookup, search, listing, stats, quotas). |
| **Disaster Recovery Drill** | `./scripts/backup-drill.sh` | Full PostgreSQL + RustFS + credential-key backup & bare-metal restore verification. |

---

## Documentation

- **Online Docs Site**: [https://ccsert.github.io/arka/](https://ccsert.github.io/arka/) ([简体中文](https://ccsert.github.io/arka/zh-CN/))
- [Installation & Quickstart (`docs/quickstart.md`)](docs/quickstart.md) — 4-path install matrix (Compose, Binary/VM + PG 16, Kubernetes OCI Helm, standalone `arkactl`).
- [Production Kubernetes & Storage Deployment (`deploy/README.md`)](deploy/README.md) — OCI Helm Chart (`oci://ghcr.io/ccsert/charts/arka`), `ARKA_CREDENTIAL_KEY` wiring, `scanner.dbUpdater`, Kustomize, S3/Azure/FS offload.
- [Release Verification & Offline Deployment (`docs/release-verification.md`)](docs/release-verification.md) — Cosign keyless verification, `scripts/verify-release-offline.sh`, and air-gapped image relocation.
- [Security, Scanner & SBOM License Gate (`docs/security-and-governance.md`)](docs/security-and-governance.md) & [External Scanner Guide (`docs/guides/scanner.md`)](docs/guides/scanner.md) — two-stage DB rotation, 96h DB alerts, and `off`/`audit`/`enforce` SPDX 2.3 license policies.
- [Installation & Operations Troubleshooting FAQ (`docs/troubleshooting.md`)](docs/troubleshooting.md) — PG 16, required keys, S3 path-style, Scanner 503, and large-upload reverse proxies.
- [Operations & `arkactl` Reference (`docs/operations-and-cli.md`)](docs/operations-and-cli.md) & [Production Operations Handbook (`docs/OPERATIONS.md`)](docs/OPERATIONS.md) — CLI cheatsheet, retention/GC, backup/restore drills, and secret rotation SOP.
- [System Architecture (`docs/ARCHITECTURE.md`)](./docs/ARCHITECTURE.md) · [Performance & Tuning (`docs/PERFORMANCE.md`)](./docs/PERFORMANCE.md) · [`/api/v1` Stability Contract (`docs/API_STABILITY.md`)](./docs/API_STABILITY.md) · [Roadmap (`docs/ROADMAP.md`)](./docs/ROADMAP.md) · [Engineering Constitution (`AGENTS.md`)](./AGENTS.md).

---

## Project Layout

```text
cmd/
  arka/                 # Server entrypoint (serve, migrate, openapi)
  arka-scanner/         # Isolated Syft + Grype supply-chain scanner sidecar
  arkactl/              # Operator & CI CLI sharing pkg/client
  arkagen/              # Zero-drift Go SDK generator from api/openapi.json
pkg/
  api/                  # Shared strong-typed API DTOs & error codes
  client/               # Generated typed Go HTTP client for /api/v1
internal/
  domain/               # Strongly-typed domain models & ID newtypes
  spi/                  # Plugin interfaces (FormatDriver, BlobStore, MigrationSource, EventBus)
  core/                 # Format-agnostic domain services (repos, artifacts, security, migration, audit)
  store/postgres/       # Single PostgreSQL persistence + embedded advisory-locked migrations
  storage/              # BlobStore drivers (fs + X-Accel offload, s3/RustFS, azure_blob)
  formats/              # 26 self-contained format plugins (raw, maven, npm, oci, go, ...)
  migration/            # MigrationSource drivers (nexus3, arka) & cutover reconciliation
  compat/nexus3/        # Opt-in inbound /service/rest/v1/* adapter (12 routes, OFF by default)
  scanner/              # External sidecar client, local fallback & offline DB guard
  protocol/             # Unified /repository/{repo}/... & /v2/* data-plane router
  httpapi/              # Huma v2 Code-First /api/v1 handlers + SPA static file server
  auth/                 # Local, Token, OIDC PKCE, LDAP/AD & fail-closed RBAC + Portable CSEL
  events/               # In-process domain event bus + PostgreSQL LISTEN/NOTIFY fan-out
  archtest/             # Automated dependency & contract boundary guard tests
api/
  openapi.json          # Generated OpenAPI 3.1 contract (never hand-edited)
console/                # Code-split React 19 + Tailwind v4 + Radix + generated SDK + Zod UI
deploy/                 # Helm chart, Kustomize overlays, Grafana dashboard, Demo & Scanner manifests
docs/                   # VitePress content, 26 format guides, architecture, operations & Retina screenshots
scripts/                # Quickstart, 26-format CLI matrix, real-project stress, Nexus 3 cutover & perf scripts
```

## Community, Security & Release

- [Contributing](CONTRIBUTING.md) and the [Contributor Covenant](CODE_OF_CONDUCT.md) describe how to work with the project.
- Use the [security policy](SECURITY.md) for supported versions and private vulnerability reporting.
- Read the [changelog](CHANGELOG.md) and download the [GitHub social preview](docs/assets/brand/arka-social-preview.png).
- Arka is licensed under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) for attribution.
