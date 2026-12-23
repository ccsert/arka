# Contributing to Arka

Read the [engineering constitution](AGENTS.md) and the [architecture guide](docs/ARCHITECTURE.md) before changing code. Use the GitHub issue forms for bugs, improvements, and package-format requests. Send vulnerability reports through the private channel in the [security policy](SECURITY.md).

## Development environment

- Go 1.26, using the patch level in [go.mod](go.mod).
- Node.js 24 and pnpm 10 for the Console.
- Docker with Compose v2 for PostgreSQL 16, RustFS, and isolated black-box suites.
- Python 3 with PyYAML, Helm, and `kubectl` or Kustomize for the full deployment verification. Use Node.js 24 and pnpm 10 for the docs site.

```bash
pnpm --dir console install --frozen-lockfile
make verify
pnpm --dir console test
pnpm --dir docs-site install --frozen-lockfile
ARKA_DOCS_BASE=/ ./deploy/demo/build-docs.sh "$(mktemp -d)"
```

When changing persistence, storage, authentication, protocol handlers, or migration, run `make db-up`, `make test-e2e`, and `make test-s3` against a disposable local environment. See the [Quickstart](docs/quickstart.md) for setup and teardown.

Use the black-box suite that covers your change. The scripts start isolated environments and write their evidence to a report directory.

| Suite | Command |
| --- | --- |
| Bounded Quickstart writes and post-recreation readback | `python3 scripts/perf/quickstart.py --image "$ARKA_IMAGE" --requests 2000` with a [local release image](docs/PERFORMANCE.md#bounded-quickstart-deployment-and-readback) |
| Native CLI coverage for all 26 formats | `./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"` |
| Real-project cold, warm, and offline installs | `./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"` |
| Live Nexus 3 cutover, retry, and incremental sync | `./scripts/verify-nexus3-live-migration.sh` |

## Architecture conventions

- Register management operations under `/api/v1` through Huma using typed DTOs from `pkg/api`. The Go definitions generate the OpenAPI 3.1 contract.
- Run `make console-gen` after an API change. Commit the generated `api/openapi.json`, Go client, and Console TypeScript SDK and Zod changes together. Use the generated clients for management routes.
- Use the format SPI for protocol behavior and keep the core, HTTP API, and PostgreSQL store format-agnostic. For a new format, include the native-client flow, an isolated integration test, and a guide.
- Give each PostgreSQL migration the next sequential four-digit number. Use idempotent SQL where applicable and keep existing migration contents intact.

## Pull request checklist

- [ ] Link the relevant issue and describe the behavior change and user impact.
- [ ] Run `make verify` and the focused tests that cover the affected behavior. Include the commands and results in the PR.
- [ ] Regenerate the contract and both SDKs when the API changes. Include migration or upgrade notes when applicable.
- [ ] Update the relevant guide and changelog. For Console changes, include both locales and check the light and dark themes.

For maintainers, the [Docs workflow](.github/workflows/docs.yml) publishes the strict build from `main` once **Settings → Pages → Source** is set to **GitHub Actions**. See [GitHub Pages setup](https://docs.github.com/en/pages/getting-started-with-github-pages/configuring-a-publishing-source-for-your-github-pages-site).
