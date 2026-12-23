# Operations, Cleanup & `arkactl` CLI Reference

`arkactl` shares Arka's generated Go SDK (`pkg/client`) and covers 100% of non-browser `/api/v1/*` management operations. Use an administrator profile for platform operations and scoped `arkat_*` tokens for CI/CD.

---

## 1. `arkactl` Authentication & Command Cheatsheet

```bash
# Authenticate and save to ~/.config/arka/config.json under profile "prod"
arkactl --url https://registry.example.com --profile prod login \
  --username admin --password "$ARKA_ADMIN_PASSWORD"

arkactl --profile prod auth whoami --json
arkactl --profile prod ready --json
```

Precedence order: `--url` / `--token` flags → `ARKA_URL` / `ARKA_TOKEN` environment variables → selected profile in `~/.config/arka/config.json` → `http://localhost:8080`. Always pass `--json` in CI scripts and check the exit code. Generate shell completions with `arkactl completion bash|zsh|fish|powershell`.

| Area | Commands |
| :--- | :--- |
| **Health, Identity & Version** | `health`, `ready`, `auth whoami`, `auth logout`, `auth change-password`, `version`, `overview`, `observability`, `branding get|update|reset` |
| **Formats & Repositories** | `formats list`, `repo list`, `repo get <id>`, `repo create`, `repo update <id>`, `repo delete <id>`, `repo snippets <id>`, `repo promote <id>` |
| **Assets, Properties & Search** | `asset list|tree|inspect|upload|download`, `properties get|set|delete`, `search --sha256 <hash> --property key=value` |
| **Builds & Promotion** | `builds list|get|create|delete|promote --dry-run` |
| **Users, Teams & Workload OIDC** | `users`, `teams`, `grants`, `tokens create --scope read --expires-in-days 30`, `tokens revoke <id>`, `auth workload-providers`, `auth exchange-oidc`, `ldap`, `oidc` |
| **Supply Chain & Licenses** | `security scanner status`, `security policy get|set <repo-id>`, `security licenses get|set|summary <repo-id>`, `security scans list|get|trigger`, `security allowlists`, `security sboms`, `security signatures`, `security signing-keys` |
| **Governance, Audits & Webhooks** | `outbound-proxy get|set`, `routing-rules list|create|update|delete|test`, `content-selectors list|create|update|delete|preview`, `audits list|export`, `webhook list|get|events|create|update|delete|test|deliveries|replay` ([Webhooks & Event Catalog](guides/webhooks.md)) |
| **Storage Pools & Jobs** | `pools list`, `pools usage <id>`, `pools test <id>`, `pools create|update|delete`, `jobs list`, `jobs get <id>`, `jobs enqueue <kind>`, `jobs retry <id>`, `jobs cancel <id>` |
| **Retention, GC & Migration** | `retention get|set|run <repo-id>`, `repo delete-directory <repo-id> <prefix>`, `gc run --dry-run`, `migration preflight|provision|start|reconciliation|retry-failed|sync|verify|cutover-check`, `nexus3-compat` |

Call any operation from the embedded OpenAPI 3.1 catalog directly:

```bash
arkactl api list --json
arkactl api call getStoragePoolUsage --param "id=$POOL_ID" --json
```

---

## System Branding (`v1.2`)

Administrators can customize the Console site name, login subtitle, and optional Light/Dark logos (≤ 256 KiB each; PNG, WebP, JPEG, ICO, or sanitized SVG) in **Console → Platform → Branding** or via `arkactl`:

```bash
arkactl branding get --json
arkactl branding update --data '{"siteName":"Acme Registry","subtitle":"Internal Artifact Hub"}' --json
arkactl branding reset --json
```

Updates apply immediately to the sidebar, login page, browser `<title>`, and favicon without restarting the server.

---

## Account access, proxy settings and duplicate paths

In **Access & Tokens → Platform Users**, open **Repository access**. Public-only repositories are collapsed by default. Choose **Add access**, select up to 100 online repositories, review the proposed permissions and confirm. Direct permissions can be revoked. Edit ordinary direct grants at the same prefix. Team membership and public access can still grant access after revocation.

In **Platform → Outbound Proxy**, search the repository list and edit its routing and proxy mode. The shared proxy only applies to repositories that inherit it. Configure individual proxy URLs and credentials in repository settings.

In **Asset review → Duplicate content**, select all matches across pages to analyze the filtered set or extend holds per Hosted repository. Individual selection supports up to 100 paths. The server checks the filtered count and revision and rejects stale selections. A repository cleanup preview includes files outside the selection and does not delete data.

In **Storage Maintenance**, scan up to 2,000 objects per job. The current browser tab tracks the latest job for your account across navigation and reloads. A scan never deletes files. Review the estimates before confirming reclamation. The worker rechecks references at execution time.

## Browsing and downloading assets

Global Search shows artifact names and versions separately. Select a name to open its original location. Search by path, filter by repository or format, or use advanced filters for exact SHA-256, coordinates and properties.

**Open standalone index** uses `/directory/{repository ID}` for private repositories and signed-in group views. The new tab uses your Console session, including after a reload. If authentication is required, sign in with a local account or SSO to return to the requested directory or report. Links contain no credentials. These pages need JavaScript and must be served by the Console. Public repositories and anonymous group views retain script-free `/browse/` pages. Direct `/browse/` requests to private repositories still require HTTP Basic or Bearer authentication.

- Console uses `/api/v1/search?view=primary` for main files and variants, including standalone POMs. Select **Include companion files and internal objects** in advanced search for the full inventory. Exact digest searches cover all readable files. Raw and model files remain visible regardless of extension.
- Repository `assets` and `assets/tree` accept `order=version`. Ordering runs before pagination. Version details prefer the archive. Cross-format searches group results by format and apply the driver comparator within each group. An exact tree `focus` returns an off-page match separately without changing the page size or cursor. Path-scoped readers see components and versions only for readable files.
- Private Console downloads request `X-Arka-Download: stream` on the authenticated protocol route. Forward this header and `Range` through reverse proxies. It disables the signed storage redirect for that request and grants no access. Other clients keep the configured offload behavior.
- Migration `0038` adds per-file variant attributes and a content role override. Path-derived details work on existing assets. The migration does not scan historical blobs or rewrite existing coordinates. Check historical OCI attachments, RPM epochs and Terraform kinds on a copy before upgrading. Older binaries do not maintain the new fields. Pause writes during rollback and verify attributes after restoration.

## Artifactory and Harbor imports

Use `arkactl migration sources add --driver artifactory` or `--driver harbor` with a source name and base URL. Use `--username` and `--password` for Basic authentication, including Harbor robot accounts, or `--bearer-token` for a bearer credential. For an Artifactory API key, supply the key as `--password` with no username. Authenticated requests require HTTPS outside loopback. Harbor's OCI token realm must use the source URL's origin.

Run `migration preflight` and `migration discover` to check source access and inventory. Artifactory supports `migration provision --mode preserve_topology` for LOCAL, REMOTE and VIRTUAL repositories. Harbor provisions one Hosted OCI repository per project and keeps the registry's nested image names. Private Harbor projects and Artifactory repositories discovered with credentials require private targets. Provisioning rejects `--anonymous-read` when creating a target for either of these sources. Public Harbor projects can use that flag to enable anonymous access.

Start a full import with `arkactl migration start --source-id ID --source-repo NAME --target-repo-id ID`, then run `migration verify` to check parity. Record a UTC timestamp before starting each successful pass and supply it to the next import with `--since RFC3339_TIMESTAMP`. Artifactory uses file modification time. Harbor uses artifact and tag push time and includes the dependencies of changed manifests. Timestamp ties and inventory entries without a timestamp are included. A partial import with checksum failures is marked failed. Use `migration resume JOB_ID` to retry with the same watermark and skip assets that already match. Imports copy source content and updates. Review removed source files or tags with parity verification.

## 2. Storage Pool Usage & Quotas

Inspect deduplicated physical usage, reclaimable bytes, and per-repository logical usage:

```bash
arkactl pools list --json
arkactl pools usage "$POOL_ID" --json
arkactl repo get "$REPO_ID" --json
```

Repository quotas (`quotaBytes`, `quotaWarnPercent`) count logical bytes per repository; uploading past a hard quota fails atomically with `HTTP 507 quota_exceeded`. Unreferenced physical bytes are freed by generation-isolated Blob GC. Each pool returned by `arkactl pools list --json` also reports its `capabilities` (`uploadStaging`, `generationCleanup`, `presignedDownload`) so operators can verify resumable upload staging, orphan sweep, and redirect support per backend.

---

## 3. Retention Policies, Hosted Directory Deletion & Blob GC

### Shared policies and repository bindings

Open **Operations → Retention policies** as an administrator. Publish named versions and bind each to up to 100 Hosted repositories per change. Each repository may use multiple policies. Set the local rule to **Preview only** before binding. A conflict rolls back the entire batch. Removing the last binding leaves the local policy disabled.

Each policy keeps its own latest N files, snapshot builds per version or image digests per image. Directory prefixes match whole segments. Cleanup candidates are combined and deduplicated. An age condition only limits that policy. A keep floor or an explicit protection policy overrides all cleanup candidates. Publishing a new version leaves repositories pinned until explicitly upgraded. Follow a repository link to review the merged plan. Binding changes invalidate existing plans. Shared policies currently require manual confirmation and support directory scope, age, keep count or protection. Scheduling, idle time, patterns and size filters remain local-policy features.

Set `POLICY_ID` to the published ID. Use `action=detach` to unbind. For an upgrade, target the new ID and pass the pinned ID as `previousId`.

```bash
arkactl retention library publish --data '{"name":"CI","pathPrefix":"ci/","maxAgeDays":7,"keepLatest":10}' --json
arkactl retention library list --json
arkactl retention library bind "${POLICY_ID:?}" --data "{\"repoIds\":[\"${REPO_ID:?}\"],\"action\":\"attach\"}" --json
arkactl retention run "$REPO_ID" --dry-run --json
```

### Local repository policies and confirmation

In **Repositories → Retention**, a template replaces the groups in your draft only. Preview the draft without saving. Age is measured from the last update. All groups share one keep count. A prefix alone cannot select files for removal. Configure retention on individual group members.

- **Preview only** disables deletion. **Manual confirmation** allows only reviewed plans. **Automatic schedule** authorizes independent background deletion. The Console requires a draft preview before saving a scheduled policy. Existing settings remain active until saved.
- Previewing an enabled, saved policy returns `planId` and `expiresAt`. The same administrator must confirm within 15 minutes. Preview again on HTTP 409 if the policy, repository contents or candidate download activity changes. Retrying a completed plan returns its receipt, which can be purged one day after expiry. The Jobs page queues previews only.
- Automatic cleanup uses `ARKA_RETENTION_SCHEDULE_INTERVAL`. Queue entries pin the policy revision. Workers bind a job ID to the first evaluation. Pending jobs older than 15 minutes cannot recalculate candidates and must wait for the next scheduling cycle.

Administrators can select repositories on the current **Repositories** page to enable or disable anonymous reads together. The confirmation lists only repositories that will change. It does not change write permissions or Group members, and unconfirmed updates can be retried on their own.

**Upgrade note**　Pause scheduling and drain old jobs. Upgrade every replica before using these modes. Older servers do not enforce plan confirmation. Update scripts that call `POST /api/v1/repositories/{id}/retention/run`. A bare `{"dryRun":false}` or a manually queued live run now returns HTTP 409. Use `--data` with the full policy and `expectedUpdatedAt` for conditional updates. This revision is required to leave manual mode.

```bash
# Example for a new repository. Manual confirmation keeps background deletion off.
arkactl retention set "$REPO_ID" --enabled --manual-only --keep-last-versions 5 --max-age-days 30 \
  --path-prefix org/example/ --exclude-regex 'keep/' --json
arkactl retention run "$REPO_ID" --dry-run --json

# Review the paths and set PLAN_ID to the returned planId before running this command.
arkactl retention run "$REPO_ID" --dry-run=false --plan-id "${PLAN_ID:?}" --json

# Preview and run Blob GC (note: job kind is a positional argument)
arkactl gc run --dry-run --json
arkactl jobs enqueue blob_gc --dry-run --json
```

- **Maven**: `keepLastVersions` groups timestamped SNAPSHOT builds (`maven_snapshot_build`) and regenerates `maven-metadata.xml` on Hosted repos.
- **OCI**: `keepLastVersions` counts distinct tagged manifest digests (`oci_manifest_digest`) and protects all layers still reachable by retained manifests/indexes.
- **Hosted Directory Deletion** (24 of 26 formats; excludes OCI & Git LFS):
  ```bash
  prefix="old-builds/widgets"
  arkactl repo delete-directory "$REPO_ID" "$prefix" --dry-run --json
  arkactl repo delete-directory "$REPO_ID" "$prefix" --confirm "$prefix" --json
  ```

Default background schedules: `ARKA_RETENTION_SCHEDULE_INTERVAL=1h`, `ARKA_GC_SCHEDULE_INTERVAL=6h`. Blob GC protects active uploads with PostgreSQL write-intent leases, sweeps unreferenced blob generations with per-object retry backoff, and checks credential-free `backend_identity` before reclaiming objects across pools that might share a physical bucket, container, or filesystem mount.

<ThemeDiagram name="storage-reliability" alt="Arka v1.0.0 storage reliability pipeline: upload and out-of-lock staging under write-intent leases, atomic PostgreSQL commit with blob generation key and webhook outbox, and generation-isolated orphan GC with backend identity checks." />

---

## 4. Prometheus Metrics & Health Probes

- **Arka Server**: Liveness `GET /api/v1/health/live` (and `GET /api/v1/health`), Readiness `GET /api/v1/ready`, Prometheus `GET /metrics` (dedicated port `:9090` in Helm/Kustomize prod, or `:8080` with `ARKA_METRICS_AUTH_TOKEN`; set `ARKA_METRICS_REQUIRE_AUTH=true` to fail closed if the token is missing). Grafana dashboard: `deploy/grafana/arka-dashboard.json`.
- **Arka Scanner**: Liveness `GET :8091/healthz`, Readiness `GET :8091/readyz`, Prometheus `GET :8091/metrics` (always HTTP `200`, even when `/readyz` returns `503`).
- **Ephemeral `/tmp` & Webhook Outbox**: Keep at least **2 GiB** of writable `/tmp` ephemeral storage for out-of-lock upload staging. Webhook deliveries are recorded atomically in PostgreSQL's transactional outbox (`event_id` + per-attempt ID) and drained during bounded phased shutdown.

| Signal | Prometheus Metrics |
| :--- | :--- |
| **HTTP Traffic & Latency** | `arka_http_requests_total`, `arka_http_request_duration_seconds` |
| **Proxy Cache & Upstream** | `arka_proxy_cache_requests_total`, `arka_proxy_upstream_duration_seconds` |
| **Offload & Blob Storage** | `arka_presign_redirects_total`, `arka_http_range_requests_total`, `arka_http_not_modified_total`, `arka_blobstore_operations_total`, `arka_blobstore_operation_duration_seconds` |
| **License Compliance Gate** | `arka_license_policy_evaluations_total{mode,outcome}` |
| **Jobs, GC & Storage Size** | `arka_async_job_queue_depth`, `arka_async_job_attempt_duration_seconds`, `arka_gc_deleted_blobs_total`, `arka_gc_reclaimed_bytes_total`, `arka_storage_total_bytes`, `arka_repository_bytes`, `arka_repository_assets` |
| **Scanner DB Freshness** | `arka_scanner_db_ready`, `arka_scanner_db_built_at_timestamp_seconds`, `arka_scanner_db_age_seconds`, `arka_scanner_db_max_age_seconds`, `arka_scanner_db_status{state}` |

---

<a id="backup-and-restore"></a>

## 5. Backup & Disaster Recovery

PostgreSQL is the consistency anchor; blobs are immutable and content-addressed by SHA-256.

1. **Back up secrets separately**: Store `ARKA_CREDENTIAL_KEY`, `ARKA_CREDENTIAL_KEY_ID`, `ARKA_CREDENTIAL_PREVIOUS_KEYS`, and `ARKA_AUTH_SIGNING_KEY` outside the database dump.
2. **Protect blobs before dumping PostgreSQL**: Enable bucket versioning/snapshots or pause Blob GC during cold backup windows so referenced blobs are never deleted ahead of the DB snapshot.
3. **Restore into an isolated PostgreSQL 16 instance**:
   ```bash
   pg_restore --clean --if-exists --no-owner --dbname="$ARKA_DATABASE_URL" arka-backup.dump
   arka migrate
   ```
4. **Verify before reopening traffic**: Check `/api/v1/ready`, spot-check artifact SHA-256 downloads, run `arkactl gc run --dry-run --json`, and rehearse locally with `./scripts/backup-drill.sh`. Full DR and secret rotation runbook: [Production Operations Handbook](OPERATIONS.md).

---

## 6. Reproducible Verification Suites

Run against isolated environments from a repository checkout:

```bash
# 26-format native package manager matrix (four-state JSON report: passed/failed/skipped/missing_tool)
./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"

# Real-world npm/pnpm/Yarn, Go + sumdb, PyPI, and Maven workloads
./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"

# Live Sonatype Nexus OSS 3.76.1 migration & cutover suite
ARKA_NEXUS_LIVE_EVIDENCE="$(mktemp -d)" ./scripts/verify-nexus3-live-migration.sh

# Live PostgreSQL 16 + Azurite / RustFS storage & heavy-load benchmarks
make test-e2e && make test-s3
# Use a local release image with build metadata
python3 scripts/perf/quickstart.py --image "$ARKA_IMAGE" --requests 2000 > load.json
```

The Maven matrix prepares pinned plugins in a fresh local repository. `ARKA_MATRIX_MAVEN_CENTRAL` can point to a trusted mirror. Only transient plugin transfers are retried, up to three attempts. During publishing and fixture resolution Central is replaced by an empty local directory. The client evicts the fixture before each Hosted or Group read. See the [performance guide](PERFORMANCE.md) for separate mixed upload and hot index commands.

For Helm and Conan, `ARKA_MATRIX_IMAGE_HELM` and `ARKA_MATRIX_IMAGE_CONAN` take precedence. Otherwise Wave 2 checks the local core image (`ARKA_MATRIX_CLIENT_IMAGE`, default `arka-cli-matrix:local`) without network access or credentials. It reuses the image by ID only for Helm 3.19.0 or Conan 2.22.2. If unavailable or mismatched, the regular per-format setup still runs.

Check the process exit code and `summary.json` together. The four counts cover client assertions. A wave can fail after its last assertion, for example during cleanup. When present, `failedWaves` names the failed processes. Inspect their logs before accepting the run.

### Remove specific OCI tags without deleting a manifest

In a writable Hosted OCI repository, select one image in the Images view, choose **Select tags**, then preview up to 20 named tags. The list shows each tag and the registry digest reviewed. Verify that CI, deployment manifests and jobs no longer pull the selected tags. Enter the image name and confirm to remove the listed names. Both read and write permissions are required for every selected tag. If any tag moved or disappeared after preview, the whole request is rejected; refresh and review again. Other tags on the same digest, manifest rows and layers are not removed by this action. Arka does not discover external deployment references automatically.

For automation, review the exact subject, tag names and digests first, then use `arkactl asset delete-refs <repo-id> --data @reviewed.json` with a body containing `subject` (e.g. `team/app`) and `items` (objects with `name` and `digest`). Use separate blob GC only where appropriate; the tag action does not promise to reclaim storage.

### Combine cleanup conditions and preview why each candidate matches

Hosted repositories can add up to eight groups to their original rule. A group matches when all configured conditions in that group match. An artifact is a candidate if any group matches, but the exclusion expression and keep-latest setting take precedence across groups. The newest protection is per existing format unit: assets, Maven SNAPSHOT builds or OCI manifest digests. The preview labels matching groups and format-derived entries. Existing rules and format semantics are unchanged when no additional group is configured.

For asset-based repositories, **Days since last download** is available on an additional group. A missing download timestamp does not qualify. Both the recorded download and the last update must be older than the threshold. Download activity that was not recorded by Arka (for example before migration or at an external cache) is not inferred. OCI and Maven do not offer this condition yet. Save the rule disabled and run a dry run before enabling it. Downloads and policy changes are rechecked before deletion commits.

Database migration 0036 preserves legacy policies. If you revert to an older binary, combined policies are skipped rather than incorrectly executed using only their original rule. Restore a compatible binary to edit or execute them.

### Close a job alert without rewriting history

The dashboard counts only unresolved failed or dead-letter jobs as active alerts. In **Jobs → Open failures**, an administrator can **Archive alert** with an explanation, for example after the affected artifacts are verified or the remaining work has been handed off. The original failure, error, and audit history are retained; this does not retry the job or declare it successful. **Archived failures** can be reviewed and reopened. Retrying a job clears the active acknowledgement, so a new failure is visible again. Use `arkactl jobs summary` to read queue-wide counts and `arkactl jobs list --attention open` to list active failures.
