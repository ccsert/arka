# ADR 0002: Verified same-backend migration copy

Status: Implemented as a narrow opt-in candidate. Do not enable in production until the target backend and release gates are verified.

## Context

The ordinary import path reads source HTTP, stages and hashes the payload, and uploads it to the destination backend. Co-locating the applications does not eliminate these steps. Some migrations have independent source and target buckets on one S3-compatible service. In that case the storage API may copy the bytes without sending the payload through both repository services.

## Proposed contract

- Make this an explicit, off-by-default capability; keep normal streaming as the fallback. The source driver may provide a provider-issued, immutable data reference for an inventory entry from trusted configuration. Never accept a raw bucket, endpoint, credential, or object key via package requests. Authorize source reads and destination writes separately.
- Use a version-pinned source key when available. Otherwise require the backend to enforce the source object response validator at copy time, and treat it solely as a concurrency token, never as a full content digest. If the precondition fails, re-read the source inventory before resuming; do not silently copy the newer payload.
- Require an expected full object SHA-256 and length from the migration inventory. Prepare an Arka write intent with a new destination generation. Copy only into that generation; stream-verify the staged object when independently trustworthy full-object verification is unavailable. Only then register the blob and publish catalog entries using the existing lease/publication contracts. Preserve verification and access checks when reusing a live digest. Failed or ambiguously acknowledged copies must remain invisible and recoverable through intent cleanup.
- First deliver the small-object path. Do not use an untested multipart copy or an unverified backend; fall back to streaming for out-of-scope objects. In particular, S3 single-call copy has a 5 GB limit.

## Evidence and release gates

A local RustFS 1.0.4 synthetic probe copied a 64 MiB object across buckets and verified its full digest after readback. Three streaming-relay-plus-readback samples were 1.05–1.12 s; copy-plus-readback took 0.64–0.72 s. A separate mutation probe rejected copying with the old response validator after source replacement (412) and confirmed that the destination was absent. These measurements exclude Arka publication and are not migration throughput claims.

Release only after an end-to-end implementation passes on the supported backend: source replacement and invalid checksum rejected, restart between copy and catalog commit, missing object and permission loss fail closed, stale intent cleanup, shared digests transfer only once in scope, and clients can cold-pull the resulting tagged images without source fallback. Measure elapsed time including read verification, publication, retries, and cleanup. If the backend cannot prove the conditions or the cost of verification erases the gain, retain the normal importer.
