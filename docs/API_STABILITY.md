# Management API and upgrade policy

**Applies to releases after v1.4.0.** During rapid development Arka maintains one release line. A minor release can change a management operation in a way that requires callers to update. This replaces the previous v1.x compatibility promise and its fixed dual-support window. Earlier release notes still describe those binaries.

## What can change

Management requests, responses and behavior under `/api/v1/*` can change. Prefer additive changes when practical. For every breaking change, identify the affected API and CLI calls, previous behavior, replacement workflow, verification and rollback limits in the changelog and release notes. Update the OpenAPI contract, clients and tests together. An old request that would bypass a safety check must fail without performing the action.

Pin automation to a tested server and client release. Check `GET /api/v1/ready` for the running version. The fixed `info.version` in [OpenAPI](../api/openapi.json) identifies the contract family. Use the schema from the target release and check the release notes for changes in behavior that leave the schema unchanged.

## What upgrades must preserve

- **Artifacts and configuration.** Preserve stored bytes, repository settings and policy intent through migrations. If a prior binary cannot interpret a cleanup policy, keep cleanup disabled during rollback. Take matching PostgreSQL and storage backups. A binary rollback leaves the database schema in place.
- **Access control.** Preserve grants and path restrictions. Verify permitted reads, denied reads outside the grant and denied writes with a read-only member. Keep stored credentials and private keys out of response DTOs.
- **Native clients.** Keep supported publishing, resolution and download behavior on `/repository/{name}/…` and OCI `/v2/…`. The optional [Nexus adapter](adr/0001-nexus3-compat-adapter.md) has a separate allowlist.
- **API conventions.** Use one Huma API under `/api/v1`, typed [Go DTOs](../pkg/api/), `items` and `total` for collections, and RFC 9457 errors with a domain code and `requestId`.

## First affected workflow

Manual retention now requires a reviewed plan. Both a direct execution without `planId` and a manually queued destructive cleanup return HTTP 409. Before switching, use the target CLI to run `arkactl retention preflight --json` against the old server. Pause cleanup, check scripts and active jobs, and back up the instance. After switching all replicas, preview the saved policy, review the candidates and have the same administrator confirm the plan within 15 minutes. See the [upgrade and rollback steps](releases/v1.5.0.md#upgrade-and-rollback).

## Verification

`make verify` regenerates the contract and clients and runs [architecture checks](../internal/archtest/openapi_compat_test.go) for the API namespace, required core operations, collection schemas and sensitive fields. The [upgrade rehearsal](../scripts/verify-upgrade-v130.sh) checks the packaged server against previous releases using PostgreSQL and RustFS. Native client workflows have a separate release matrix.
