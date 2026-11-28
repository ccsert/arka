# Installation & Quickstart

Pick the installation path that matches what you are doing right now. Do not mix Docker Compose quickstart, bare-metal binary setup, Kubernetes Helm, and client-only installation—each path below is self-contained.

## Choose Your Installation Path

| Path | Best For | Prerequisites | Time | Jump To |
| :--- | :--- | :--- | :--- | :--- |
| **Path A · Local Tryout (Docker Compose)** | Evaluating Arka locally, testing the Console and pushing/pulling your first package | Docker Engine + Compose v2.17+, `curl` | ~3 min | [Path A](#path-a) |
| **Path B · Single Host / VM (Binary + PG 16)** | Dedicated Linux/macOS host or VM without Kubernetes | PostgreSQL 16, release tarball, `openssl` | ~10 min | [Path B](#path-b) |
| **Path C · Production Kubernetes (OCI Helm)** | Multi-replica HA cluster with external PostgreSQL 16, S3/Azure, Ingress TLS, optional Scanner | Kubernetes 1.23+, Helm 3.8+, external PG 16 & S3 | ~15 min | [Production Deployment Guide](deployment.md) |
| **Path D · Client Only (`arkactl`)** | Operators and CI runners managing an existing Arka server (Linux / macOS / Windows) | Released `arkactl` archive | ~2 min | [Path D](#path-d) |

> **Pre-release vs. stable image tags**: Arka publishes dual-architecture (`linux/amd64`, `linux/arm64`) images to `ghcr.io/ccsert/arka:<version>` and `ghcr.io/ccsert/arka-scanner:<version>`, plus an OCI Helm Chart at `oci://ghcr.io/ccsert/charts/arka`. Pre-release tags such as `v1.0.0-rc.1` **never** move the `:latest` tag—always pin an explicit version (for example `1.0.0-rc.1`) or an immutable `@sha256:...` digest. See [Release Verification & Offline Deployment](release-verification.md).

---

<a id="path-a"></a>

## Path A · Local Tryout (Docker Compose)

Starts PostgreSQL 16, RustFS (S3-compatible object storage), a bucket-init job, and Arka with the embedded React 19 Console bound strictly to loopback (`127.0.0.1:18080`).

### 1. Start Arka

From a repository checkout:

```bash
# Option 1: Use a published release image (pin the version; -rc.* tags do not move :latest)
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.1 ./scripts/quickstart.sh --verify

# Option 2: Build locally from the checked-out source (requires no GHCR pull)
./scripts/quickstart.sh --build --verify
```

`--verify` waits for `GET /api/v1/health`, creates the `quickstart-raw` Hosted repository, uploads `hello.txt`, downloads it back, and verifies byte-for-byte equality.

### 2. Sign In to the Console

- **Console**: `http://127.0.0.1:18080/login`
- **Anonymous Public Portal**: `http://127.0.0.1:18080/public` (empty until a repository enables `anonymousRead`)
- **Initial Admin**: `admin` / `arka-admin-dev` (override before first boot with `ARKA_BOOTSTRAP_ADMIN_USER` and `ARKA_BOOTSTRAP_ADMIN_PASSWORD`)

### 3. Create Your First Repository and Push / Pull a Package

You can create a repository in **Console → Repositories → New Repository**, or directly via the API:

```bash
BASE="http://127.0.0.1:18080"
AUTH="admin:arka-admin-dev"

# 1. Create a Raw Hosted repository
curl -fsS -u "$AUTH" -H 'Content-Type: application/json' \
  -d '{"name":"my-raw","format":"raw","type":"hosted"}' \
  "$BASE/api/v1/repositories"

# 2. Upload a file to the data plane (/repository/<name>/<path>)
printf 'hello from Arka\n' > hello.txt
curl -fsS -u "$AUTH" -T ./hello.txt "$BASE/repository/my-raw/demo/hello.txt"

# 3. Download it back and verify identical bytes
curl -fsS -u "$AUTH" "$BASE/repository/my-raw/demo/hello.txt" -o fetched.txt
cmp hello.txt fetched.txt && echo "Upload & download verified!"
```

> **Next step for CI/CD**: Never embed your admin password in CI pipelines. Create a least-privilege service account and scoped API token under **Console → Access (`/access`)**, grant `write` on Hosted repositories for publishers and `read` for consumers, and use the `arkat_*` token as the HTTP Basic password.

### 4. Stop, Restart, or Clean Up

```bash
# Stop containers while keeping PostgreSQL, RustFS, and local encryption keys
./scripts/quickstart.sh --stop

# Start again later (persisted data and credentials are preserved)
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.1 ./scripts/quickstart.sh

# Permanently delete all quickstart containers, network, and volumes
./scripts/quickstart.sh --clean
```

Quickstart customization variables:
- `ARKA_PORT`: loopback port (default `18080`).
- `ARKA_QUICKSTART_PROJECT`: Docker Compose project name (default `arka-quickstart`). Use distinct names and ports for parallel instances.
- `ARKA_IMAGE`: target server image tag or `@sha256:...` digest.

> **Why Quickstart doesn't ask for `ARKA_CREDENTIAL_KEY`**: `docker-compose.quickstart.yml` sets `ARKA_ENV=development`, which auto-generates a 32-byte key at `/data/config/arka/credential.key` and a signing key at `/data/signing-key` inside the `identity` Docker volume. Production runs **require** an explicit `ARKA_CREDENTIAL_KEY`—see Path B below.

---

<a id="path-b"></a>

## Path B · Single Host / VM (Binary + PostgreSQL 16)

Use this path to run Arka directly as a systemd service or standalone binary on Linux or macOS without Docker.

### 1. Download and Verify the Release Archive

Server archives (`arka-<tag>-<os>-<arch>.tar.gz`) are published for `linux/amd64`, `linux/arm64`, `darwin/amd64`, and `darwin/arm64`. Each archive contains `bin/arka`, `bin/arkactl`, `console/dist/`, and `BUILDINFO`.

```bash
VERSION="v1.0.0-rc.1"
OS="linux"      # linux or darwin
ARCH="amd64"    # amd64 or arm64
REPO="https://github.com/ccsert/arka/releases/download/${VERSION}"

mkdir -p arka-install && cd arka-install
curl -fsSLO "${REPO}/arka-${VERSION}-${OS}-${ARCH}.tar.gz"
curl -fsSLO "${REPO}/SHA256SUMS.txt"

# Verify SHA-256 checksum (use `shasum -a 256 -c --ignore-missing SHA256SUMS.txt` on macOS)
sha256sum -c --ignore-missing SHA256SUMS.txt

tar xzf "arka-${VERSION}-${OS}-${ARCH}.tar.gz"
./bin/arka --version
```

For full Cosign keyless signature verification (online or completely air-gapped), see [Release Verification & Offline Deployment](release-verification.md).

### 2. Prepare PostgreSQL 16

Arka requires **PostgreSQL 16** (single shared database; schema migrations `0001`–`0021` are embedded in the `arka` binary and serialized with `pg_advisory_lock`).

```sql
CREATE ROLE arka WITH LOGIN PASSWORD 'REPLACE_WITH_STRONG_DB_PASSWORD';
CREATE DATABASE arka OWNER arka;
```

> **Connection pooler warning**: Arka uses session-level `LISTEN/NOTIFY` and `pg_advisory_lock`. Point `ARKA_DATABASE_URL` directly at PostgreSQL (or a session-mode pooler). Do **not** put PgBouncer in transaction pooling mode in front of `arka`.

### 3. Configure Environment Variables (Required vs. Optional)

Create a private environment file (for example `/etc/arka/arka.env` with `chmod 600`):

```bash
# Generate the two independent secrets once and store them in your secrets manager
openssl rand -hex 32   # -> ARKA_CREDENTIAL_KEY (32 bytes = 64 hex chars or standard Base64)
openssl rand -hex 32   # -> ARKA_AUTH_SIGNING_KEY (32+ bytes high-entropy HMAC secret)
```

| Variable | Required? | Default | How to Set & Common Pitfalls |
| :--- | :---: | :--- | :--- |
| `ARKA_DATABASE_URL` | **Yes** | `postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable` | Production PostgreSQL 16 DSN, e.g. `postgres://arka:<url-encoded-pass>@pg.example.com:5432/arka?sslmode=verify-full`. URL-encode special characters in the password! |
| `ARKA_CREDENTIAL_KEY` | **Yes** (prod) | *(none — fails closed)* | **Must** be set for both `arka migrate` and `arka serve` unless `ARKA_ENV=development`. Exactly 32 bytes as 64 hex chars (`openssl rand -hex 32`) or standard Base64. Back up separately from the database! |
| `ARKA_AUTH_SIGNING_KEY` | **Yes** (prod) | `arka-dev-signing-key-...` | HMAC key for browser sessions (`arka1.*`) and OCI bearer tokens. Generate with `openssl rand -hex 32`. Must be identical across all replicas. |
| `ARKA_BOOTSTRAP_ADMIN_PASSWORD` | **Yes** (1st boot) | `arka-admin-dev` | Password for initial `ARKA_BOOTSTRAP_ADMIN_USER` (default `admin`). Used only when bootstrapping the first admin; rotate later inside Arka. |
| `ARKA_BASE_URL` | **Yes** (prod) | `http://localhost:8080` | External URL clients use, e.g. `https://registry.example.com` (no trailing slash). Drives OCI Bearer `realm`, upload `Location`, and package index URLs. |
| `ARKA_CONSOLE_DIST_DIR` | Recommended | *(empty — API only)* | Set to `/opt/arka/console/dist` (from the tarball) so the web Console is served at `/`. The Docker image sets `/app/console/dist` automatically. |
| `ARKA_LISTEN_ADDR` | Optional | `:8080` | HTTP bind address (e.g. `127.0.0.1:8080` behind Nginx/Caddy/Traefik). |
| `ARKA_STORAGE_DRIVER` | Optional | `fs` | `fs` (single-host local disk), `s3` (AWS S3, RustFS, MinIO), or `azure_blob`. |
| `ARKA_STORAGE_FS_ROOT` | If `fs` | `.arka-data/blobs` | Writable directory owned by the `arka` OS user (e.g. `/var/lib/arka/blobs`). |
| `ARKA_S3_ENDPOINT` | If `s3` | *(empty)* | S3 API endpoint, e.g. `https://s3.internal.example.com`. |
| `ARKA_S3_BUCKET` | If `s3` | `arka-blobs` | Target bucket name. Pre-create in production and set `ARKA_S3_AUTO_CREATE_BUCKET=false`. |
| `ARKA_S3_REGION` | If `s3` | `us-east-1` | S3 region name. |
| `ARKA_S3_PATH_STYLE` | If `s3` | `true` | Keep `true` for RustFS / MinIO / Ceph; set `false` for AWS S3 virtual-hosted URLs. |
| `ARKA_S3_AUTH_MODE` | If `s3` | `static` | `static` (uses `ARKA_S3_ACCESS_KEY` + `ARKA_S3_SECRET_KEY`) or `aws_default` (IAM role/IRSA — do not pass static keys). |
| `ARKA_TRUSTED_PROXIES` | Behind proxy | *(empty)* | Comma-separated direct reverse-proxy IPs/CIDRs (e.g. `127.0.0.1,10.0.0.0/8`) so real client IPs and `X-Accel-Redirect` work safely. |
| `ARKA_METRICS_LISTEN_ADDR` | Optional | *(empty = main port)* | Set e.g. `127.0.0.1:9090` to expose Prometheus `/metrics` on a dedicated internal port. |
| `ARKA_TLS_CA_CERTIFICATES` | Private CA | *(empty)* | Path to PEM CA bundle appended to system roots for outbound HTTPS proxy upstreams. |

### 4. Migrate, Start, and Verify Health

```bash
set -a
source /etc/arka/arka.env
set +a

# 1. Apply PostgreSQL schema migrations explicitly (idempotent & advisory-locked)
./bin/arka migrate

# 2. Start the server
./bin/arka serve
```

In a second terminal, verify liveness and live dependency readiness:

```bash
# Process health (returns version, status)
curl -fsS http://127.0.0.1:8080/api/v1/health

# Live readiness (verifies PostgreSQL + default BlobStore connectivity)
curl -fsS http://127.0.0.1:8080/api/v1/ready
```

> **Note on probe paths**: The Arka server exposes **`/api/v1/health`** and **`/api/v1/ready`**. The `/healthz` and `/readyz` paths belong to the optional **`arka-scanner`** sidecar on port `:8091`.

---

## Path C · Production Kubernetes (OCI Helm Chart)

For multi-replica HA clusters, install directly from the signed OCI Helm Chart (`oci://ghcr.io/ccsert/charts/arka`) backed by external PostgreSQL 16 and S3/RustFS/Azure Blob storage, with optional `arka-scanner` + automated two-stage vulnerability database rotation.

Follow the complete step-by-step [Production Kubernetes & Storage Deployment Guide](deployment.md) (includes a minimal copy-paste `values-prod.yaml`, required Secret & `ARKA_CREDENTIAL_KEY` wiring, Ingress large-upload tuning, and `scanner.dbUpdater` setup).

---

<a id="path-d"></a>

## Path D · Client-Only Install (`arkactl`)

Install the lightweight standalone `arkactl` binary on developer laptops or CI runners—no server files or Console bundle needed.

### Linux / macOS

```bash
VERSION="v1.0.0-rc.1"
OS="darwin"     # linux or darwin
ARCH="arm64"    # amd64 or arm64
REPO="https://github.com/ccsert/arka/releases/download/${VERSION}"

curl -fsSLO "${REPO}/arkactl-${VERSION}-${OS}-${ARCH}.tar.gz"
curl -fsSLO "${REPO}/SHA256SUMS.txt"
shasum -a 256 -c --ignore-missing SHA256SUMS.txt   # Linux: sha256sum -c --ignore-missing SHA256SUMS.txt

tar xzf "arkactl-${VERSION}-${OS}-${ARCH}.tar.gz"
sudo install -m 0755 bin/arkactl /usr/local/bin/arkactl
arkactl version --json
```

### Windows (PowerShell, `amd64`)

```powershell
$Version = "v1.0.0-rc.1"
$Repo = "https://github.com/ccsert/arka/releases/download/$Version"

Invoke-WebRequest "$Repo/arkactl-$Version-windows-amd64.zip" -OutFile "arkactl-$Version-windows-amd64.zip"
Invoke-WebRequest "$Repo/SHA256SUMS.txt" -OutFile "SHA256SUMS.txt"

# Verify SHA-256 against SHA256SUMS.txt
$expected = (Select-String -Path SHA256SUMS.txt -Pattern "arkactl-$Version-windows-amd64\.zip$").Line.Split()[0]
$actual = (Get-FileHash "arkactl-$Version-windows-amd64.zip" -Algorithm SHA256).Hash.ToLower()
if ($actual -ne $expected) { throw "SHA-256 mismatch!" }

Expand-Archive "arkactl-$Version-windows-amd64.zip" -DestinationPath "$HOME\bin\arka" -Force
& "$HOME\bin\arka\arkactl.exe" version --json
```

### Login & Daily Command Cheatsheet

```bash
# Authenticate and save credentials to ~/.config/arka/config.json under profile "prod"
arkactl --url https://registry.example.com --profile prod login \
  --username admin --password "$ARKA_ADMIN_PASSWORD"

# Verify session and cluster readiness
arkactl --profile prod auth whoami --json
arkactl --profile prod ready --json

# Create a repository, upload & download an artifact
arkactl --profile prod repo create --name my-raw --format raw --type hosted --json
arkactl --profile prod asset upload my-raw releases/app.bin ./app.bin
arkactl --profile prod asset download my-raw releases/app.bin ./downloaded.bin

# Inspect supported formats or license compliance
arkactl --profile prod formats list
arkactl --profile prod security licenses summary "$REPO_ID" --json
```

For CI pipelines, pass `ARKA_URL` and `ARKA_TOKEN` (using an `arkat_*` service token) instead of saving a profile, and append `--json`. Full CLI reference: [Operations & `arkactl` Reference](operations-and-cli.md).

---

## Verify Core Package Managers

Once Arka is running, run the four-client smoke matrix (Maven, npm, PyPI, OCI) against a test instance:

```bash
./scripts/cli-matrix-core.sh --base-url http://127.0.0.1:18080
# Or run clients inside Docker when local Maven/pip/crane are not installed:
./scripts/cli-matrix-core.sh --docker-clients --base-url http://127.0.0.1:18080 > results.tsv
```

For production configuration of all 26 package formats (Maven, npm, PyPI, Docker/OCI, Go, Cargo, Helm, APT, RPM, NuGet, Hugging Face, and more), see the [26 Format Guides](guides/index.md).

## Next Steps

- [Production Kubernetes & Storage Deployment](deployment.md)
- [Release Verification & Air-Gapped Offline Deployment](release-verification.md)
- [Supply-Chain Security, Scanner & License Compliance Gate](security-and-governance.md)
- [Installation & Operations Troubleshooting FAQ](troubleshooting.md)
- [Self-Hosted Read-Only Demo & Static Docs](DEMO_AND_DOCS.md)
