# Arka v1.0 Scale, Benchmarks & Tuning Guide

> Reproducible scale tests and tuning recommendations for operating **Arka v1.0 GA** with **1,000+ repositories**, high-concurrency CI/CD pipelines, and multi-TB **RustFS / S3** object storage.

---

## 1. Published Benchmark Baseline

Measured locally via [`scripts/bench.sh`](../scripts/bench.sh) against **Arka v1.0.0** on Apple M3 Max, **PostgreSQL 16.14**, and **RustFS 1.0.4** (full test suite in [`internal/e2e/v10_ga_scale_cutover_e2e_test.go`](../internal/e2e/v10_ga_scale_cutover_e2e_test.go)):

### 1,000-Repository Control-Plane & Routing Scale
| Operation (1,000 Repositories in PostgreSQL 16) | Measured Latency |
| --- | ---: |
| `GetRepositoryByName` (indexed lookup) | **0.214 ms** |
| `OverviewStats` (cluster-wide aggregation) | **1.602 ms** |
| `ListRepositories` (platform admin, 1,000 rows) | **60.570 ms** |
| `ListRepositories` (member with scoped RBAC evaluation, 1,000 rows) | **232.759 ms** |

### Concurrent Data-Plane & RBAC Throughput (16 Concurrent Workers)
| Workload | Total Operations | Throughput (ops/s) | p50 | p95 | p99 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 128-Repository Concurrent `PUT` + `GET` (1 KiB objects) | 128 | **607.05** | 23.58 ms | 45.47 ms | 47.44 ms |
| Sustained Protocol Throughput (`PUT` + `GET` per op) | 1,335 | **652.3** | 23.61 ms | 29.23 ms | 51.51 ms |
| Prefix / Coordinate-Scoped RBAC Authorization | 77,685 | **33,042** | 0.439 ms | 0.689 ms | 1.732 ms |

### Running the Benchmark Suite Yourself
```bash
make db-up
./scripts/bench.sh
```

---

## 2. Production Tuning Guide

### A. RustFS / S3 302 Presigned Download Offloading (Multi-TB Scale)
For large binary artifacts (OCI image layers, `.safetensors` AI weights, Maven JARs, RPM/DEB packages), enable direct RustFS/S3 offloading so Arka pods only handle authentication, fail-closed RBAC, audit logging, and `302 Found` redirection:

```bash
ARKA_STORAGE_DRIVER=s3
ARKA_STORAGE_PRESIGN_REDIRECT=true
ARKA_STORAGE_PRESIGN_TTL=5m
ARKA_STORAGE_PRESIGN_MIN_BYTES=1048576   # Offload objects >= 1 MiB; serve tiny metadata inline
ARKA_S3_PUBLIC_ENDPOINT=https://blobs.registry.example.com
```

> **Note**: Repositories with **Download Quarantine** (`quarantineEnabled: true`) automatically disable 302 presigned redirects and stream through Arka's `DownloadGuard` so policy changes take effect immediately.

### B. Smart Proxy Cache Split TTLs
For high-traffic proxy repositories (Maven Central, npmjs, PyPI, HuggingFace Hub, Docker Hub):
- **`cacheTtlSeconds`**: Set high (`86400`–`604800`, 1–7 days) for immutable versioned releases and commit-pinned HuggingFace weights.
- **`metadataCacheTtlSeconds`**: Set short (`60`–`300`) so mutable indexes (`maven-metadata.xml`, npm packuments, PyPI simple HTML, Helm `index.yaml`, branch refs) revalidate via conditional `If-None-Match` (`304 Not Modified`) with minimal upstream bandwidth.
- **`negativeCacheTtlSeconds`**: Set `30`–`120` to shield upstream registries from repeated `404` probes in large Group repositories.

### C. PostgreSQL 16 Tuning (1,000+ Repositories)
- **Connection Pool**: Arka uses a single shared `*pgxpool.Pool` per replica (`MaxConns` tuned via `pool_max_conns` query param in `ARKA_DATABASE_URL`, e.g. `pool_max_conns=25`). Size total across HPA `maxReplicas` below PostgreSQL `max_connections` (Arka requires session-level `LISTEN/NOTIFY` and `pg_advisory_lock`, so do not use PgBouncer transaction pooling mode).
- **Autovacuum**: For high-churn `async_jobs` and `audit_events` tables, set `autovacuum_vacuum_scale_factor = 0.05` and partition or archive `audit_events` older than your retention window.
- **Indexes**: Embedded migrations (`0001`–`0021`) pre-create B-tree, trigram, and `text_pattern_ops` indexes for repository prefix scans, scoped grants, `FOR UPDATE SKIP LOCKED` job claiming, vulnerability scans, and SBOM license compliance queries.

### D. Kubernetes HPA, Ingress & Multi-Replica Workers
- **Stateless Replicas**: Run `>= 2` replicas in production (`deploy/helm/arka` and `deploy/kustomize/overlays/prod` configure `PodDisruptionBudget` + `HPA` scaling `3–6` replicas).
- **Large Uploads**: Ensure Ingress disables request body limits and buffering (`nginx.ingress.kubernetes.io/proxy-body-size: "0"`, `proxy-request-buffering: "off"` — pre-configured in Helm & Kustomize).
- **Async Job Concurrency**: Tune `ARKA_JOB_CONCURRENCY` (default `2` per replica) and `ARKA_JOB_LEASE_TTL` (default `2m`) based on vulnerability scanner CPU budget (increase `leaseTTL` to `5m–10m` when scanning multi-GB artifacts with Trivy/Grype).
