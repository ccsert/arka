# External scanner and offline vulnerability database

Arka keeps the scan queue and repository policies in PostgreSQL. The job worker streams a SHA-256-addressed blob to a separate `arka-scanner` service over HTTP. The service verifies the digest, catalogs the contents with Syft, exports CycloneDX and SPDX JSON, and runs Grype on the native Syft SBOM. The scanner service requires no database or object-store credentials.

Set the repository security policy to `scannerDriver=grype` and `scannerExecution=sidecar`. The write shorthand `scannerDriver=sidecar` selects the same setting. Policy responses report the Grype engine and its execution mode separately. Scan records identify actual sidecar runs as `scanner=sidecar`. Enable `scanOnPublish` on each hosted or proxy repository that should enqueue new assets. Set `quarantineEnabled` and `blockUnscanned` to withhold assets until a qualifying scan exists. A missing or unavailable scanner leaves the job subject to the registry's retry limits.

## Prepare the database in a connected environment

Use the same Grype release for database preparation and scanning. The example uses the versions pinned in the scanner image.

```sh
docker build -t registry.example/arka-scanner:0.5.0 \
  -f deploy/scanner/Dockerfile.scanner .
export SCANNER_IMAGE=registry.example/arka-scanner:0.5.0
export DB_STAGE="$(mktemp -d)"
mkdir "$DB_STAGE/grype"

docker run --rm --entrypoint /usr/local/bin/grype --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$DB_STAGE/grype,dst=/var/lib/grype" \
  "$SCANNER_IMAGE" db update
docker run --rm --entrypoint /usr/local/bin/grype --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$DB_STAGE/grype,dst=/var/lib/grype,readonly" \
  "$SCANNER_IMAGE" db status -o json
```

Keep the entire `grype` directory, including the Grype-generated `import.json` under its schema directory. The deployed service uses its recorded checksum to validate the SQLite database. To package the installed data as an OCI image for air-gap transfer, build a data-only image from the staging directory.

```sh
docker build -t registry.example/arka-grype-db:2026-11-27 -f - "$DB_STAGE" <<'DOCKERFILE'
FROM scratch
COPY grype /grype
DOCKERFILE
docker image save -o arka-scanner-offline.tar \
  "$SCANNER_IMAGE" registry.example/arka-grype-db:2026-11-27
sha256sum arka-scanner-offline.tar
```

Record the archive checksum and verify it on the isolated side. Load or mirror both images. To seed a local directory or persistent volume from the data image, use `docker create` with a placeholder command and copy out `/grype/.` without starting the container.

```sh
docker image load -i arka-scanner-offline.tar
seed=$(docker create registry.example/arka-grype-db:2026-11-27 /unused)
mkdir -p ./arka-grype-db
docker cp "$seed:/grype/." ./arka-grype-db/
docker rm "$seed"
```

Make the database tree searchable and readable by UID/GID `10001`, then mount it read-only. Restore the same tree into a Kubernetes PVC when deploying on Kubernetes. If distributing an official Grype archive directly, set `ARKA_SCANNER_GRYPE_DB_ARCHIVE` to its local path and `ARKA_SCANNER_GRYPE_DB_ARCHIVE_SHA256` to its expected lowercase SHA-256. Use a writable `ARKA_SCANNER_GRYPE_DB_DIR` for that startup import. A checksum failure leaves the service unready.

With `GRYPE_DB_AUTO_UPDATE=false`, load a newer verified database on a new volume and roll the scanner replicas. Grype's database age check remains enabled. For isolated maintenance windows, set `GRYPE_DB_MAX_ALLOWED_BUILT_AGE` to the maximum age your deployment accepts. The status endpoint reports the Grype schema, database build time, and installed checksum as the DB version. A new version causes the next submitted scan to refresh the raw findings.

## Enable deployment

Set a shared random `ARKA_SCANNER_TOKEN` on both processes. The private worker call authenticates using this bearer token. Keep the scanner on an internal network or use an HTTPS origin when traffic crosses a host or network trust boundary.

**Compose.** Set `ARKA_SCANNER_DB_PATH` to the absolute path of the installed DB and `ARKA_SCANNER_IMAGE` to the loaded scanner image tag. Preload the matching Arka quickstart runtime images, including the Arka image built from this revision. Start the isolated environment without building or pulling images.

```sh
docker compose -f docker-compose.quickstart.yml \
  -f deploy/scanner/docker-compose.scanner.yml up -d --no-build --pull never
```

On a connected host, use `--build` to build both Arka and the scanner from this checkout.

**Helm.** Create a Secret with key `token` and a PVC containing the installed DB. Set `scanner.enabled=true`, `scanner.existingSecret`, `scanner.dbExistingClaim` and `scanner.image`. Increase `scanner.replicaCount` with a volume that supports the required read-only mounts. The normal chart leaves the scanner disabled.

**Kustomize.** Use `deploy/scanner/kustomize` as the optional base. It expects Secret `arka-scanner` with key `token` and PVC `arka-scanner-grype-db`. Patch its scanner image and replica count in the deployment-specific overlay. The unmodified Arka base renders without the scanner.

## Observe and adjust capacity

- `/healthz` returns process health and diagnostic fields. `/readyz` returns 503 when the tools or validated database are unavailable.
- `/metrics` exposes active workers, queue depth, temporary disk usage and reservation, and the cumulative number of queue and disk rejects. These counts are per scanner instance.
- `GET /api/v1/security/scanner/status` and `arkactl security scanner status --json` show authenticated connectivity, versions, and capacity to registry administrators. When the service address load-balances across replicas, this reports one responding instance. Scrape each scanner separately for fleet totals.
- The scanner returns `429` for a full queue and `503` if temporary disk capacity or database readiness prevents scanning. Both send `Retry-After`, which the registry honors when scheduling a retry. An artifact larger than the per-input limit returns `413`.

| Scanner setting | Default | Purpose |
|---|---:|---|
| `ARKA_SCANNER_MAX_CONCURRENT` | 2 | Active scan requests per process |
| `ARKA_SCANNER_MAX_QUEUE` | 8 | Additional requests awaiting a worker |
| `ARKA_SCANNER_MAX_ARTIFACT_BYTES` | 128 MiB | Incoming artifact limit |
| `ARKA_SCANNER_MAX_WORKSPACE_BYTES` | 512 MiB | Reserved capacity per scan for input, extraction, and temporary files |
| `ARKA_SCANNER_DISK_QUOTA_BYTES` | 2 GiB | Total temporary workspace limit |
| `ARKA_SCANNER_MIN_FREE_BYTES` | 32 MiB | Minimum filesystem headroom |
| `ARKA_SCANNER_TIMEOUT` | 4 min | Queue wait and processing deadline |
| `ARKA_SCANNER_DB_POLL_INTERVAL` | 1 min | Database revalidation interval |

Use a dedicated size-limited volume for `ARKA_SCANNER_WORK_DIR`. The deployment templates supply a bounded tmpfs. Its usage counts against the scanner's memory budget, so size both the volume and memory limits for concurrent jobs. Keep the database on a separate volume. Tar and ZIP payloads are expanded with bounded entry counts and bytes. Tool output is bounded independently.

## Use SBOMs and Group policy

Query `GET /api/v1/assets/{id}/sbom` or `arkactl security sboms get <asset-id> --json`. Optionally select `--format cyclonedx` or `--format spdx`. An asset without an SBOM returns an empty list. A generated document takes precedence over an uploaded document of the same format for the current asset digest. The document hash corresponds to PostgreSQL's JSON representation, so reformatting the exported JSON changes its byte hash.

Set `groupScanReuse=true` in a Group's security policy to reuse verified sidecar evidence for identical SHA-256 digests and scanner input profiles across its members. Pass `repositoryId=<group-id>` or `--repository-id <group-id>` to retrieve the SBOM through that Group. Repository and path read permissions still apply throughout the selected member path. Group and member policies independently check the current vulnerability thresholds and exceptions. Signatures must be verified against the source asset. The Group can enforce its own threshold even while the selected member allows the artifact.

Changing thresholds or ignored vulnerability IDs, or adding or removing a waiver, advances `policyRevision`. Requests apply the current policy to raw findings immediately. A scan record's revision identifies the policy observed at completion. When reusing a completed result, the scan records `reused=true`, and the current database version and scanner input profile must match the persisted evidence. Expiring waivers are evaluated against the current time. A fresh policy decision needs no catalog extraction.

For vulnerability database formats and upstream operational options, see the [Anchore Grype CLI reference](https://oss.anchore.com/docs/reference/grype/cli/) and [supported SBOM scan targets](https://oss.anchore.com/docs/guides/vulnerability/scan-targets/).
