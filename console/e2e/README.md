# Console browser smoke tests

From the repository root, install the locked Console dependencies and Chromium, then run the smoke suite.

```sh
pnpm --dir console install --frozen-lockfile
pnpm --dir console exec playwright install --only-shell chromium
scripts/verify-console-e2e.sh
```

The runner uses Docker for PostgreSQL 16. It builds Arka and the Console into a temporary directory, binds its services to loopback on ephemeral ports, and removes the database container and runtime files on exit. GitHub Actions supplies the ephemeral port of its own PostgreSQL service via `ARKA_CONSOLE_E2E_PG_PORT`.

Set `ARKA_CONSOLE_E2E_ARTIFACTS` to a local directory to keep failure traces, screenshots and service logs there. `scripts/verify-console-e2e.sh` also accepts Playwright CLI arguments such as `--grep 'Nexus 3'`.

Set `ARKA_CONSOLE_E2E_SCREENSHOTS` to save the four 2× license-policy screenshots. The license test submits digest-checked CycloneDX and SPDX evidence through the scanner fixture and verifies the resulting repository and asset decisions against the running Arka server.

## Running against Nexus Repository 3.76.1

Start a disposable `sonatype/nexus3:3.76.1` container with a port published to loopback. Disable anonymous access and create a dedicated Raw Hosted repository named `legacy-raw` with the `ALLOW` write policy. Seed the two paths in [nexus-assets.json](./nexus-assets.json) with exactly the listed UTF-8 bytes, including the trailing newlines. Use `ARKA_CONSOLE_E2E_NEXUS_REPOSITORY` if the source repository has a different name.

```sh
ARKA_CONSOLE_E2E_NEXUS_URL="$nexus_url" \
ARKA_CONSOLE_E2E_NEXUS_USER=admin \
ARKA_CONSOLE_E2E_NEXUS_PASSWORD="$nexus_password" \
  scripts/verify-console-e2e.sh --grep 'Nexus 3'
```

The runner reads the source and writes to its own Arka target. Clean up the externally managed Nexus container after the run. The default fixture implements the repository settings, security export and inventory pagination used by Arka. [Sonatype repositories API](https://help.sonatype.com/en/repositories-api.html) · [Sonatype pagination](https://help.sonatype.com/en/pagination.html)
