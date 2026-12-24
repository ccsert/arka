# Changelog

All notable changes to Arka are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) with numeric release tags. During rapid development, minor releases may include [management API changes that require migration](docs/API_STABILITY.md).

## [Unreleased]

## [1.5.0] - 2026-12-24

### Breaking changes

- Arka maintains one release line. The previous v1.x management API compatibility guarantee and fixed dual-support window end after v1.4.0. Stored artifacts, configuration, grants and supported native client protocols remain protected.
- **Manual retention requires confirmation.** `POST /api/v1/repositories/{id}/retention/run` with `dryRun=false` and no `planId`, and `POST /api/v1/jobs` for a destructive `retention_run`, return HTTP 409. Replace direct execution with preview, review and confirmation. Manual jobs can only preview. See the [v1.5.0 upgrade steps](docs/releases/v1.5.0.md#upgrade-and-rollback) and [中文迁移说明](docs/zh-CN/operations-and-cli.md#留存清理升级预检).

### Added & Changed

- Add read-only `arkactl retention preflight` checks for legacy cleanup calls and active jobs. Record unconfirmed requests in the audit log and validate manual cleanup inputs across CLI entry points.
- Reuse versioned retention policies across repositories, review combined candidates and recover protected batches for hosted Raw, Maven, npm and OCI repositories.
- Browse permission-scoped HTML directories and Raw reports, inspect OCI dependencies with React Flow and ELK, and review shared storage usage and duplicate content across pages.
- Centralize user repository access, outbound proxy settings, and async Blob GC tracking in Console; complete a full-site UI craft, contrast, motion, and responsive layout polish across all views and Light/Dark themes.
- Resolve group repository members in priority order for `GET /api/v1/repositories/{id}/assets/detail` and read-only `GetAssetProperties` while preserving group download/snippet URLs and fail-closed per-member authorization.
- Recheck repository availability before committing shared scheduled cleanup. Invalidate Console previews on file changes and align recovery history with elapsed protection time.
- Document standalone Nginx reverse-proxy configuration (`client_max_body_size 0`, `proxy_request_buffering off`, `proxy_buffering off` / enlarged `proxy_buffers`, preserving raw percent-encoded paths and protocol headers).
- Exercise upgrades and binary rollback from v1.3.0 and v1.4.0 against the complete migration list.

### Fixed

- Skip upstream proxy fan-out for OCI `view=images` tag listings, bound and isolate failing proxy members in OCI group `tags/list` and `referrers` so unreachable upstreams never block healthy members, and hide dead Tree/List toggles on OCI group repositories.
- Eliminate O(N) per-row `GetArtifactByID` queries and redundant `Authorize` checks in OCI `_catalog` via batched `TreeCoordinates` lookups and effective RBAC grant snapshotting.
- Stop TanStack Query from retrying deterministic HTTP 4xx errors 3× (eliminating 7-second skeleton stalls), skip unnecessary full version-ordered `/assets` scans when opening OCI Images or group repositories, defer empty SBOM fetches until expanded, and escape LIKE wildcards in `ScanAssetsAfter`.

## [1.4.0] - 2026-12-22

- Browse OCI images and tags with server search, version ordering before pagination, pull commands, manifests, platforms and layers.
- Group package versions/files, improve global search links and private downloads, and reduce false empty job/migration states.
- Safely batch-delete exact OCI tags, preview directory cleanup, and change anonymous read for selected repositories.
- Combine retention groups with explicit protection and preview explanations; gate idle cleanup on known download activity.
- Archive and reopen failed job alerts without altering failure history.
- Gate publication on upgrades and binary rollback using the packaged Linux amd64 artifact.

See [full English and Chinese release notes](docs/releases/v1.4.0.md) for backup, rollback, and migration acceptance limits.

## [1.3.0] - 2026-12-22

Improved the migration console and added bounded transfer scheduling and opt-in verified S3-side copying for OCI blobs.

### Changed

- **Bounded rolling dispatch for ordinary migration imports.** Independent digest-addressed blobs refill available transfer slots without waiting for the slowest object of a fixed batch. Concurrency remains capped at eight per job; quota-limited runs use the existing serial path, while compound and mutable entries and page checkpoints retain their ordering. Cutover-mode scheduling and checksum enforcement are unchanged. See the [migration guide](docs/migration-nexus3.md#migration-throughput) for what to measure before raising concurrency.

### Added

- **Opt-in verified OCI blob copy on one S3-compatible service.** Operators can bind a trusted object inventory to one source, one target hosted repository and its storage backend. Arka copies eligible blobs into a leased unpublished generation and checks size and full SHA-256 before catalog registration. A failed selected copy stops before subsequent references and may be retried through the original migration job. Off by default; ordinary streaming remains unchanged unless explicitly selected. See the [setup and limitations](docs/migration-nexus3.md#opt-in-verified-copy-on-one-s3-compatible-service).

## [1.2.0] - 2026-12-21

White-label system branding, two-layer comprehensive audit interception, semantic Audit Log Console, full-site UI consistency upgrade, and minimalist dual-theme login experience.

### Added

- **White-label system branding (`0035`).** Added `GET`/`PUT`/`DELETE /api/v1/system/branding` and `arkactl branding get|update|reset` backed by `system_settings` (with split `outbound_proxy_policy_upsert` / `outbound_proxy_policy_delete` triggers so branding updates never invalidate outbound proxy policies). Administrators can customize the site name, subtitle, and dual-theme Light/Dark logos (≤ 256 KiB each, raster magic-byte verification, strict SVG XSS rejection) with live side-by-side preview in **Console → Platform → Branding**, dynamic browser `<title>` and favicon updates, and `localStorage` cache hydration to avoid flashes on reload.
- **Two-layer comprehensive audit interception.** Added rich, secret-free domain audits (login success/failure, OIDC SSO login, password changes, user/role/disable updates, team/member changes, API token issuance/revocation, OIDC/LDAP/Workload OIDC providers, OpenPGP signing keys, storage pools, webhooks, and branding changes) storing resource name snapshots, client IP, and auth method. Paired with Huma `auditSafetyNetMiddleware` (running before `enforceAPITokenScope`) capturing every mutating `/api/v1/*` endpoint, `exportAuditEvents`, and rate-limited `401/403` access denials (30/min per IP+path), plus `auth.WithAuditTracker` request deduplication and `slog.Warn` persistence failure logging.
- **Semantic Audit Log Console (`/audits`).** Added `auditCatalog.ts` mapping 90+ audit actions across 8 categories and 29 resource types to bilingual labels and risk indicators, normalizing extended outcomes (`rejected`/`queued`/`completed`), and generating concise one-line target & change summaries. Upgraded `/audits` with a searchable action selector (`AppSelect`), `SegmentedControl` outcome filter, metadata summary tiles (`Action Code`, `Resource ID`, `Client IP`, `Request ID`), structured key-value detail view, and collapsible raw JSON inspection.
- **Shared Console layout primitives & dual-theme login artwork.** Introduced `PageHeader`, `SectionToolbar`, `SegmentedControl`, and `BrandLogo` components plus `accept` support in `FileDropzone`. Added bespoke Light and Dark architectural vault visuals for `/login`.

### Changed

- **Full-site Console visual consistency & polish.** Unified `Access` (all 6 tabs) and `Platform` (all tabs including new `Branding`) to 100% full-bleed `SectionToolbar` + `text-[13px]` table/list layouts, aligned `Overview`, `Repositories`, `Storage Pools`, `Builds` (added missing `text-[13px]` table class), `Jobs`, and `Public Portal` onto `PageHeader` / `SegmentedControl`, standardized repository settings tabs to `max-w-4xl`, removed duplicate primary CTAs on empty states, replaced `<Link><Button>` nesting with navigation handlers, and refined keyboard-only `[role="tab"]:focus-visible` styling in Light & Dark themes (added `--bg-sticky` and `--shadow-card-highlight` tokens).
- **Minimalist 50/50 split Login page.** Redesigned `/login` into a balanced 50/50 split with an unobstructed full-height rounded gallery frame on the left (bare logo + site name top-left, subtle subtitle + public portal link along the bottom, automatic Light/Dark artwork swap) and a centered 360px sign-in form on the right.

## [1.1.0] - 2026-12-03

Enterprise supply-chain, keyless CI federation, multi-cloud storage, build promotion, and Webhook 2.0 release (zero new Go dependencies).

### Added

- **CI Workload OIDC federated token exchange (`0032`).** Added `/api/v1/auth/workload-providers` trust policy CRUD, public rate-limited `POST /api/v1/auth/oidc/exchange`, and `arkactl auth workload-providers` / `arkactl auth exchange-oidc` so GitHub Actions, GitLab CI, and Kubernetes ServiceAccounts exchange short-lived OIDC JWTs for short-lived `read`/`write` tokens (TTL ≤ 3600s, zero static CI secrets). Enforces concrete non-envelope identity constraints, dial-time SSRF IP pinning, singleflight discovery, same-`kid` rotation refresh, instant provider-bound revocation, personal `/api/v1/tokens` isolation, and zero global `rbac` cache churn on exchange.
- **OCI Distribution 1.1 Referrers API & ORAS artifacts.** Added `GET /v2/<name>/referrers/<digest>?artifactType=...` across legacy, Nexus-compat, host-mapped, and anonymous-pull routes with `OCI-Subject`, `OCI-Filters-Applied`, automatic subject indexing on manifest PUT and `ImportAsset` migration, Hosted/Proxy (`sha256-<hex>` tag fallback + CSEL cache re-check)/Group aggregation (unified 4,096 descriptor & 16 MiB `413` cap), graph-aware Retention protection for attached referrers, and strict RFC 6838 raw `subject.mediaType` validation (verified live with ORAS 1.3.3).
- **Google Cloud Storage (GCS) storage pool driver.** Added pure-Go `gcs` storage pools supporting `adc` (official GCS endpoints only), AES-256-GCM encrypted `service_account_json` (zeroed mutable key decoding + V4 signed download redirects with `publicEndpoint`), and loopback emulator `anonymous` mode, complete with cross-replica chunked staging, paginated generation sweep, structured GCS JSON `notFound` handling, `ARKA_STORAGE_DRIVER=gcs` bootstrap, and unified GCS/S3-interop `backend_identity`.
- **JFrog Artifactory & Harbor v2.0 migration source drivers.** Added `artifactory` (`LOCAL`/`REMOTE`/`VIRTUAL` topology, deep File List SHA-256 streaming import, Ivy layout detection) and `harbor` (projects, nested repositories, robot accounts, OCI `/v2/token` & accessory imports) with `arkactl migration start --since` incremental watermarks, full-batch private-source visibility protection (`409` vs `anonymousRead`), HTTPS-only credentials outside loopback, bounded 16/32 MiB JSON decoding, cross-origin redirect SSRF checks, and stream stall timeouts.
- **Custom artifact properties, Build Info & immutable build promotion (`0033`).** Added format-agnostic `/api/v1/repositories/{id}/assets/{assetId}/properties` CRUD, repeatable `GET /api/v1/search?property=key=value` filtering, `/api/v1/builds` lineage recording & RBAC-checked deletion, immutable `POST /api/v1/builds/{id}/promote` (same-pool zero-copy + cross-pool leased atomic commit, Dry-Run preview, `507 quota_exceeded` enforcement, default-on quarantine/SPDX license policy gate, and `npm` `ReindexRepository` packument synthesis even under tight quota), plus `arkactl properties` and `arkactl builds`.
- **Webhook 2.0 ecosystem platform & Event Catalog (`0034`).** Added repository- and format-scoped subscriptions (fail-closed SQL outbox + Go parity), AES-256-GCM encrypted custom HTTP headers (`headerNames`-only API projection), `GET /api/v1/webhooks/events` (34-event canonical catalog), `GET`/`PATCH /api/v1/webhooks/{id}` (partial updates, secret/header rotation & clearing), `POST /api/v1/webhooks/{id}/test` (`webhook.ping`), `arkactl webhook` (all 9 subcommands), atomic transactional audit + outbox delivery for `build.published`, `build.promoted`, `asset.deleted`, `asset.properties.updated`/`deleted`, and `repository.directory.delete`, target-version URL-change replay protection, sanitized fixed delivery diagnostics, default public-egress SSRF + redirect blocking (`ARKA_WEBHOOK_ALLOW_PRIVATE_NETWORKS` still blocking cloud metadata endpoints `169.254.0.0/16`, `fe80::/10`, `fd00:ec2::/32`, `100.100.100.200/32`), and bilingual **Webhooks & Event Catalog** documentation.
- **v1.1 Linear Console UI & Vault Cobalt documentation.** Added `/builds` master-detail Builds & Immutable Promotion workbench (`BuildsPage` + `BuildPromoteModal`), **Access → Workload OIDC** trust policy panel with CI presets & copyable snippets, upgraded **Platform → Webhooks** management UI (live event catalog picker, repo/format scope filters, inline enable toggle, custom headers editor, Test Ping, expandable JSON delivery payload inspector), GCS driver & four-backend capabilities badges in **Storage Pools**, four-driver **Migration** dialog, inline **Custom Properties** editor in Asset Detail, `?property=key=value` filter chips in **Search**, and Vault Cobalt SVG architecture diagrams.

### Changed

- Upgraded Console build tooling (`vite` 8.4.0 / Rolldown, `lucide-react` 1.83.0, `simple-icons` 16.39.0) and Go build images (`golang:1.27-alpine`).
- Hardened browser OIDC discovery so non-loopback HTTPS issuers reject loopback HTTP discovery endpoints while preserving intranet HTTPS and `HTTPS_PROXY` support.

### Fixed

- Updated `console/src/lib/buildVersion.test.ts` to assert against `console/package.json` version dynamically instead of hardcoding `v1.0.0`.

## [1.0.0] - 2026-12-02

First general availability (GA) release of Arka.

### Added

- **Blob GC generation isolation & cross-pool physical backend identity (`0022`–`0025`, `0027`).** Added immutable blob generation keys, PostgreSQL write-intent leases with background renewal, per-object deletion backoff, FS/S3 orphan generation sweep, and same-digest missing-object self-healing. Added credential-free `storage_pools.backend_identity` resolution across encrypted S3 (path-style, virtual-hosted, dualstack, and global endpoints; conservative handling for Access Point aliases), Azure SAS container URLs, and FS device/inode handles, coordinated via PostgreSQL locks.
- **Hot index catalog revision cache & batch policy evaluation (`0029`–`0031`).** Added cross-replica readable catalog revision fingerprints and batch download-policy evaluation for APT, RPM, and PyPI, reducing hot `200`/`304` SQL round trips from `O(assets)` (641–642 queries at 128 assets) to `O(1)` (3–4 queries single-repo; 8 queries across 8-leaf × 32-component nested groups, including `Packages.gz`-only upstreams). Unified shared evidence revision lock ordering (`0031`) and pre-response catalog/token re-checks.
- **Azure Blob full staging, generation enumeration & explicit storage capabilities.** Implemented cross-replica OCI chunked upload staging, checksum-verified commit, late-write quiet-period re-sweep (`ContainerNotFound`/`BlobNotFound` handling and starvation-free retry ordering), paginated generation enumeration with cycle detection and HNS directory filtering, capability-accurate observability wrappers, and typed `StoragePool.Capabilities` fields in `/api/v1`.
- **Transactional Webhook Outbox (`0028`).** Persisted webhook delivery events atomically inside publication transactions with stable event IDs, idempotent `(event_id, webhook_id)` enqueueing, distinct attempt IDs, and graceful shutdown draining before closing PostgreSQL.
- **OCI distribution & APT format upgrades.** Added anonymous OCI cold pulls and host-mapped registry routes, dedicated per-image derived alias keys with per-image tombstones for unattributed legacy global digests, unified 16 MiB `413 MANIFEST_INVALID` enforcement, discovery-authorized `tags/list` and `_catalog` pagination, and native APT `control.tar.xz` / `control.tar.zst` decoding.
- **Server-side directory pagination, API Token scope ceilings & dynamic architecture guardrails.** Added server-side repository directory pagination, B-tree `(repo_id, path)` range pushdown for scoped search with encrypted cursors, unified API Token `read`/`write`/`admin` scope intersection ceilings, and dynamic 26-format Go AST + Console TypeScript AST guardrails.
- **CI 26-format release gate, Azurite live E2E & traceable benchmarks.** Split native client verification into PR Fast 9 + path-sharded suites and a full 26-format release gate with structured four-state reporting (`passed`/`failed`/`skipped`/`missing_tool`), added live Azurite 3.38.0 enforcement in CI, and added runner/server-traceable heavy-load benchmark scenarios (`mixed-upload`, `hot-index`) plus `LISTEN`-aware PostgreSQL connection budgets.

### Changed

- **Runtime, deployment & Console upgrades.** Upgraded server, scanner, and quickstart base images to **Alpine 3.24**; added explicit `/tmp` 2 GiB ephemeral-storage budgets across Compose, Kustomize, and Helm (with backward-compatible upgrade defaults). Upgraded Console to **Vite 7.3.8**, `@vitejs/plugin-react` 5.2.0, and Vitest 5.1.2 (16/16 test suites, 102/102 tests passing); added SHA-256-bound batch asset evidence, lazy-loaded tabs with dual in-place retry / reload recovery, cross-repository delete safety, >200-file artifact expansion pagination, and bilingual ARIA controls.
- **Bounded phased shutdown & operational probes.** Separated `/api/v1/health/live` and `/api/v1/ready`, enforced `ARKA_METRICS_REQUIRE_AUTH` fail-closed on dedicated metrics ports, and shortened repository write locks by moving OCI upload assembly, semantic retention planning, and shared package archive blob staging outside write transactions.

### Fixed

- Hardened Proxy `304` CAS with final upstream URL SHA-256 fingerprinting (`0026`), singleflight waiter decoupling, and per-hop stall timeouts.
- Closed publish atomicity, validation, and truncation gaps across npm (`dist-tags` union check, cooldown cache search, routing query isolation, `null` version safety), Cargo (atomic crate + strict index validation), NuGet (transactional publish/delete), Helm (128 MiB bounded disk spooling), Maven (scoped artifact and version-level SNAPSHOT metadata synthesis and group merge), Go, and Conan.
- Eliminated nested advisory-lock permit deadlocks under `pool_max_conns=2` and preserved outer advisory sessions across SQL/transaction-boundary child cancellations.
- Tightened migration cutover parity gates (rejecting `206` partial responses, surfacing `parityBlockers`, and topologically sorting nested `preserve_topology` groups).

## [1.0.0-rc.1]

Release candidate pending publication. The date will be recorded when the version is tagged.

### Added

- **M1 · Production security baseline.** Added versioned AES-256-GCM encryption and online rotation for recoverable credentials, strict OIDC token and nonce verification, trusted proxy CIDRs and rate limits, hosted write policies, shared resumable-upload staging, and AWS IAM credentials for S3 pools and presigned downloads.
- **M2 · Proxy governance and replica consistency.** Added per-repository routing rules, HTTP/HTTPS/SOCKS5 egress options, release-age cooldown for Maven, npm, PyPI, and Go, and cache-only operation. Added bounded nested groups, delegated capabilities, Portable CSEL, and PostgreSQL policy generations and `LISTEN/NOTIFY` invalidation across replicas.
- **M3 · Nexus 3 cutover and native clients.** Added preflight and topology preservation, resumable checksum-verified import, governance reconciliation, per-item retry, incremental watermarks, and the `arkactl migration cutover-check` CI gate. The disabled-by-default Nexus REST adapter exposes 12 allowlisted CI routes when enabled. The native matrix passed all 26 formats, with a [guide for each format](README.md#26-format-matrix-and-native-cli-verification) and a read-only demo.
- **M4 · Scanner, retention, and storage.** Shipped a standalone Syft/Grype scanner with CycloneDX and SPDX SBOMs, offline vulnerability data, digest evidence reuse, and queue/disk backpressure. Added Maven build and OCI graph-aware retention, opted-in Raw and OCI streaming with scan-gated buffering, Azure Blob pools, and trusted reverse-proxy offload for local filesystem downloads.
- Added Scanner Prometheus gauges for database readiness, build timestamp, age, configured age limit, and validation state. Scrapes stay available when an expired or unavailable database makes Scanner unready.
- Added contribution, private vulnerability reporting, and community conduct policies, plus GitHub issue forms and a PR template. Dependabot tracks Go modules, Console dependencies, and GitHub Actions.
- Added light and dark README banners, architecture and Nexus 3 cutover diagrams, and a GitHub social preview.

### Changed

- Split the React 19 Console into route-level chunks and updated the Precision Vault Cobalt light and dark presentation. Added real Console screenshots, reproducible benchmark tables, and direct links to black-box suites in the README.
- Expanded operational Console views for migration readiness, proxy governance, storage pools, scanner state, and download policies.
- Unified build version reporting across `arka`, `arkactl`, and `arka-scanner`. OpenAPI `info.version` identifies the stable `/api/v1` contract as `1.0.0` across builds.
- Moved the English and Simplified Chinese documentation site to VitePress 1.6.4, with a strict dead-link check in the GitHub Pages build. The site covers all 26 native formats and generates its API reference from OpenAPI.

### Fixed

The [real package manager workloads](scripts/verify-real-projects.sh) and [Nexus OSS 3.76.1-01 suite](scripts/verify-nexus3-live-migration.sh) verified seven fixes.

1. Route Go checksum database requests through the authorized repository proxy so the Go client can verify signed checksum data.
2. Honor npm's abbreviated packument media type with a separate ETag, preserving rewritten URLs, dependency fields, and integrity metadata.
3. Serve the requested prefix of a cached longer Go checksum tile during offline installs while preserving client signature verification.
4. Read authoritative Nexus repository settings from format-specific REST responses, including the Maven REST slug.
5. Normalize uppercase Nexus privilege actions while continuing to reject unknown or incomplete grants.
6. Restore the stored form of Nexus npm metadata only when it matches the source inventory checksum.
7. Reconcile the source bootstrap administrator against an existing active local administrator without creating users or granting permissions.

The live Nexus cutover verified **3,376 / 3,376** final assets by SHA-256 with **50.95 MiB** peak Arka RSS. Per-item retry transferred zero duplicate assets. The legacy CI script ran against both registries by changing the base URL.
