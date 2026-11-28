# Changelog

All notable changes to Arka are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Contribution, private vulnerability reporting, and community conduct policies, plus GitHub issue forms and a PR template.
- Dependabot version updates for Go modules, Console dependencies, and GitHub Actions. A strict MkDocs build and GitHub Pages workflow cover the 26-format docs site.
- Light and dark README banners and architecture and Nexus 3 cutover diagrams, plus a GitHub social preview.

## [1.0.0-rc.1]

Release candidate notes. The date will be recorded when the version is tagged.

### Added

- **M1 · Production security baseline.** Added versioned AES-256-GCM encryption and online rotation for recoverable credentials, strict OIDC token and nonce verification, trusted proxy CIDRs and rate limits, hosted write policies, shared resumable-upload staging, and AWS IAM credentials for S3 pools and presigned downloads.
- **M2 · Proxy governance and replica consistency.** Added per-repository routing rules, HTTP/HTTPS/SOCKS5 egress options, release-age cooldown for Maven, npm, PyPI, and Go, and cache-only operation. Added bounded nested groups, delegated capabilities, Portable CSEL, and PostgreSQL policy generations and `LISTEN/NOTIFY` invalidation across replicas.
- **M3 · Nexus 3 cutover and native clients.** Added preflight and topology preservation, resumable checksum-verified import, governance reconciliation, per-item retry, incremental watermarks, and the `arkactl migration cutover-check` CI gate. The disabled-by-default Nexus REST adapter exposes 12 allowlisted CI routes when enabled. The native matrix passed all 26 formats, with a [guide for each format](README.md#26-format-matrix-and-native-cli-verification) and a read-only demo.
- **M4 · Scanner, retention, and storage.** Shipped a standalone Syft/Grype scanner with CycloneDX and SPDX SBOMs, offline vulnerability data, digest evidence reuse, and queue/disk backpressure. Added Maven build and OCI graph-aware retention, opted-in Raw and OCI streaming with scan-gated buffering, Azure Blob pools, and trusted reverse-proxy offload for local filesystem downloads.

### Changed

- Split the React 19 Console into route-level chunks and updated the Precision Vault Cobalt light and dark presentation. Added real Console screenshots, reproducible benchmark tables, and direct links to black-box suites in the README.
- Expanded operational Console views for migration readiness, proxy governance, storage pools, scanner state, and download policies.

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
