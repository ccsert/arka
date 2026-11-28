# Run Arka locally

From the repository root, use Docker Engine, Docker Compose 2.17 or later with `dockerfile_inline` support, and curl 7.71 or later. The first run downloads base images. By default, only port 18080 on loopback is published. PostgreSQL and RustFS stay on the project network.

```bash
# Build the checked-out source with the Console and verify end to end.
./scripts/quickstart.sh --build --verify

# Omit the build to use a published image.
./scripts/quickstart.sh --verify
```

Open the [Console](http://127.0.0.1:18080/login) or [public portal](http://127.0.0.1:18080/public). The first local login uses `admin` / `arka-admin-dev`. To choose initial credentials, set `ARKA_BOOTSTRAP_ADMIN_USER` and `ARKA_BOOTSTRAP_ADMIN_PASSWORD` before the first start. Existing account passwords are stored in PostgreSQL. The test repository `quickstart-raw` requires sign-in by default, so the public portal may be empty.

## Credential encryption key

Quickstart sets `ARKA_ENV=development`. On first start it generates a random 32-byte credential encryption key at `/data/config/arka/credential.key` in the `identity` volume. The volume also contains the separate login signing key. Recreating the containers reuses both keys. Include this volume when backing up the local setup.

In production, use a secrets manager to supply the same stable `ARKA_CREDENTIAL_KEY` to every `arka serve` replica and the `arka migrate` process. Encode 32 random bytes in standard Base64 or 64 hexadecimal characters. Keep the same `ARKA_CREDENTIAL_KEY_ID` for the same key. The default ID is `primary`. Store the decryption key separately from the database backup.

## Verify upload and persistence

The `--verify` option creates or reuses `quickstart-raw`, uploads a known `hello.txt`, and downloads and compares it byte for byte. To check persistence across a restart, save a sample and fetch it again after starting the project.

```bash
BASE=http://127.0.0.1:18080
curl -fu admin "$BASE/repository/quickstart-raw/hello.txt" -o before.txt
./scripts/quickstart.sh --stop
./scripts/quickstart.sh --build
curl -fu admin "$BASE/repository/quickstart-raw/hello.txt" -o after.txt
cmp before.txt after.txt
```

Upload your own file with `curl -fu admin -T ./example.zip "$BASE/repository/quickstart-raw/example.zip"`. curl prompts for a password. For CI, sign in with a service account and create an API token from the access page at `/access`. Use the token as the Basic password. Grant the publisher `write` on Hosted and the downloader `read` on its repository. Group also checks member visibility.

## Verify the four core clients

```bash
./scripts/cli-matrix-core.sh --base-url http://127.0.0.1:18080
# Use isolated client containers when Maven, pip tooling, or crane is missing.
./scripts/cli-matrix-core.sh --docker-clients --base-url http://127.0.0.1:18080 > results.tsv
```

Use a test instance and an account that can create repositories. Override the example credentials with `ARKA_MATRIX_USER` and `ARKA_MATRIX_PASSWORD`. Each run creates randomly named repositories and short-lived tokens, then deletes the repositories and revokes the tokens on exit. Container mode reuses `arka-cli-matrix:local` or builds it from `scripts/cli-matrix.Dockerfile`. Set `ARKA_MATRIX_CLIENT_IMAGE` to use another image with the same clients. The containers must reach the address configured as `ARKA_BASE_URL`. A loopback target requires host networking on Linux or Docker Desktop. For remote instances set `ARKA_MATRIX_DOCKER_NETWORK=bridge` if appropriate.

| Client | What the test verifies |
| --- | --- |
| Maven | Deploys release and timestamped SNAPSHOT artifacts. Clears the sample locally, then resolves, extracts, and compares bytes from Hosted and Group. Plugin downloads need Maven Central or the `ARKA_MATRIX_MAVEN_CENTRAL` mirror. |
| npm | Publishes a scoped package, checks the lockfile tarball URL and integrity, then runs `npm ci` in two clean caches and imports the module. |
| PyPI | Builds a wheel with setuptools and wheel, uploads with Twine or curl multipart, and performs two no-cache pip installs and imports in separate directories. |
| OCI | Creates an image with crane, compares local and remote manifest digests, then pulls twice by digest and checks rootfs files. |

Standard output is a three-column TSV with FORMAT, STATUS, and REASON. Client logs go to standard error. Exit codes are 0 for all four passes, 1 for a test or cleanup failure, and 2 for an argument or dependency error. Missing dependencies are reported as `SKIPPED`.

## Versions, upgrades, and cleanup

| Option | Purpose |
| --- | --- |
| `ARKA_PORT` | Defaults to 18080. Use the same custom port for startup, access, and verification. |
| `ARKA_QUICKSTART_PROJECT` | Defaults to `arka-quickstart`. Give isolated instances separate project names and ports. Reuse the same name for subsequent starts and stops. |
| `ARKA_IMAGE` | Defaults to `ghcr.io/ccsert/arka:latest`. For upgrades pin a release image tag such as `:X.Y.Z` for tag `vX.Y.Z`, or use `@sha256:…`. |
| `--stop` | Removes the project’s containers and network while keeping PostgreSQL, RustFS, and the identity volume. |
| `--clean` | Permanently removes this project’s containers, network, and volumes. |

Back up the database, object store, and `identity` volume before upgrading. Set the target `ARKA_IMAGE` and run `./scripts/quickstart.sh --verify`. Arka runs database migrations on startup. Verify existing samples and protocol clients. If rolling back, restore the matching pre-upgrade backup. See the [backup and restore handbook](OPERATIONS.md).

For release archives, put the four packages and `SHA256SUMS.txt` in one directory and run `sha256sum -c SHA256SUMS.txt` or `shasum -a 256 -c SHA256SUMS.txt` on macOS. Each archive contains `bin/arka`, `bin/arkactl`, `console/dist/`, and `BUILDINFO`. When running the server directly, set `ARKA_CONSOLE_DIST_DIR="$PWD/console/dist"` and configure the database and storage. Use the archive checksum, BUILDINFO, and image digest to confirm the release. The health endpoint reports the version built into the source.

## Troubleshoot

| Symptom | What to check |
| --- | --- |
| Image pull denied or tag missing | Check the image owner, release tag, and GHCR authentication. Use `--build` for a local checkout. |
| Host port in use | Choose a different `ARKA_PORT`, for example `ARKA_PORT=28080 ./scripts/quickstart.sh --build --verify`. |
| Console unreachable | Check `curl -fsS "$BASE/api/v1/health"`, then `/api/v1/ready`. Use the port shown in the output and open `/login`. |
| bucket-init or Arka startup fails | Run `docker compose -p arka-quickstart -f docker-compose.quickstart.yml ps -a`, then `logs bucket-init rustfs postgres arka` with the same options. Use the actual project name and keep S3 credentials consistent. |
| Local authentication fails | Check the account originally used with the project volume. Supply the current password if it was rotated. |

See the [Maven](guides/maven.md), [npm](guides/npm.md), [PyPI](guides/pypi.md), and [OCI](guides/oci.md) guides for client configuration.
