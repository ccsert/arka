# Arka Engineering Constitution (`AGENTS.md`)

> **Read this file completely before modifying any code in `arka`.**
> Arka is a clean-room, cloud-native universal artifact registry engineered as a **drop-in replacement for Sonatype Nexus Repository 3**. Every rule below exists to prevent architectural decay, contract drift, shotgun surgery, and UI slop. Most rules are enforced automatically by `go test ./internal/archtest/...` and CI.
>
> **Companion docs**: [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) (system design & layer map) · [docs/ROADMAP.md](./docs/ROADMAP.md) (milestones `v0.1` → `v1.0` & acceptance criteria).

---

## 1. Non-Negotiable Invariants (Hard Rules)

1. **Single API Version & Code-First SSOT (`/api/v1`)**
   - All management & auth endpoints live exclusively under `/api/v1/*` and MUST be registered via `huma.Register(...)` with strongly-typed Input/Output structs in `pkg/api/`.
   - **Never hand-edit `api/openapi.json`**, never introduce `/api/v2/*` or `/api/v1/previews/*`, and never register raw `http.HandlerFunc` management routes that bypass Huma.
   - All errors MUST flow through `toAPIError(ctx, err)` (single RFC 9457 `Problem Details` envelope with real `requestId` and canonical `domain.ErrorCode`).
   - All collection responses MUST use `{ "items": [...], "total": N }` (never bare JSON arrays).
   - After any `pkg/api/` or `internal/httpapi/` change, run `make console-gen` so `api/openapi.json` and `console/src/client/*` stay 100% synchronized.

2. **True Micro-Kernel — Zero Format Hardcoding**
   - `internal/core`, `internal/protocol`, `internal/httpapi`, and `internal/store/postgres` MUST remain **100% format-agnostic**.
   - **Never** write `switch repo.Format` or branch on literal format names (`"maven"`, `"npm"`, `"oci"`, etc.) outside `internal/formats/*`, `internal/migration/*`, or `cmd/arka/main.go`.
   - Format drivers in `internal/formats/<name>/` MUST be completely self-contained and MUST NEVER import another format package, `internal/httpapi`, `internal/store/postgres`, `pgx`, or `database/sql`.

3. **Single Persistence Layer (PostgreSQL Only — Zero `MemoryStore`)**
   - `internal/store/postgres` is the single persistence implementation using one shared `*pgxpool.Pool`.
   - **Never** create a parallel production or shared `MemoryStore` clone. Unit tests may use small local fakes scoped to their `*_test.go`; integration tests run against real PostgreSQL (`make test-e2e`).
   - **Never** add `CHECK (format IN (...))` constraints or format-specific tables to core migrations.
   - Migrations in `internal/store/postgres/migrations/` MUST be strictly sequential (`0001_...`, `0002_...`, `0003_...`) with zero duplicates or gaps, idempotent (`IF NOT EXISTS`), and applied via the embedded `pg_advisory_lock` runner.

4. **Strict Type & Layer Boundaries**
   - Use strongly-typed UUID newtypes from `internal/domain/ids.go` (`domain.RepoID`, `domain.UserID`, etc.) — never pass raw `string` IDs across internal layers.
   - **Never** put HTTP `json:` tags on `internal/domain` structs (`models.go`, `enterprise.go`) or serialize domain/DB structs directly to HTTP. Always map through `pkg/api` DTOs so secrets (`PasswordHash`, `TokenHash`, `Upstream.Password`, `Webhook.Secret`, `OIDCProvider.ClientSecret`) can never leak.
   - **Zero `map[string]any`** in `internal/core` or `internal/httpapi` (use typed structs for every request, response, and audit detail).

5. **Fail-Closed Security & Tracked Concurrency**
   - Authorization MUST always fail closed (`auth.RequireAdmin`, `auth.AuthorizeRepository`, `kernel.ResolveGroupMembers`). Never bypass grants when `Principal` is authenticated or when a store field is nil.
   - **Never** spawn untracked `go func()` goroutines in production services. All background work MUST be tracked by `sync.WaitGroup` + `context.CancelFunc` and drained cleanly in `cmd/arka/main.go` before `pgStore.Close()`.

6. **File & Dependency Discipline**
   - Keep `go.mod` direct dependencies minimal (prefer Go stdlib).
   - Non-format Go production files under `internal/` MUST stay compact and cohesive (< 700 LOC; split by domain responsibility before growing into god files). Format drivers exceeding ~1,000 LOC should split into cohesive files (e.g. `driver.go`, `metadata.go`, `index.go`).

7. **Console UI Standards (Linear Precision Minimalism)**
   - **Design system**: Linear-inspired full-bleed 1px hairline layout (`--bg-app`, `--bg-surface`, `--border-subtle`, single accent `--accent`). Both **Light and Dark** themes MUST look first-class — never hardcode dark-only classes like `bg-zinc-900` or `text-zinc-100`.
   - **Zero AI slop**: Never use decorative gradients (`bg-gradient-*`), rainbow sidebar icons, top colored stripes on cards, `hover:-translate-y-*` bounces, or `!important`.
   - **Zero native form controls in pages**: Always use `TextInput`, `AppSelect` (Radix), `NumberInput` (custom stepper), `AppSwitch` (Radix), `FileDropzone`, and `Button` from `console/src/components/ui/`.
   - **Official brand icons only**: Format icons come exclusively from `simple-icons` (or `lucide-react` for generic UI/Raw) in `FormatIcon.tsx` — never hand-draw brand SVGs.
   - **Strict TypeScript + i18n + TanStack Query**: Zero `any`, zero raw `fetch()` for `/api/v1/*` management routes (always use generated `src/client/sdk.gen.ts` + `unwrap`/`unwrapVoid` + `useQuery`/`useMutation`). Every visible string MUST be added to both `zh-CN` and `en-US` in `console/src/lib/i18n.tsx`.

---

## 2. Extension Playbooks (How to Add Features Gracefully)

### Playbook A: Adding a New Package Format (e.g. `apt`, `nuget`, `rubygems`)
1. Create `internal/formats/<name>/driver.go` (and `driver_test.go`) implementing `spi.FormatDriver`:
   - `Descriptor()` declaring capabilities (`Hosted`, `Proxy`, `Group`, `NexusPathCompat`)
   - `ParsePath(relPath)` normalizing paths (rejecting `..` / `\`) and extracting optional `*spi.Coordinate`
   - `Serve(w, r, req, rt)` handling Hosted/Proxy/Group exclusively through `spi.Runtime`
   - `ImportAsset(...)` for checksum-verified migration imports
   - `ClientSnippets(baseURL, repo)` returning ready-to-paste client configs
2. Register **1 line** in `cmd/arka/main.go`: `formatRegistry.MustRegister(<name>.New())`.
3. Map the brand icon in `console/src/components/ui/FormatIcon.tsx` using `simple-icons` (if not already mapped).
4. Add format normalization in `internal/migration/nexus3/driver.go` (`normalizeNexusFormat`) if Nexus 3 uses a different raw name.
5. Add unit tests (`driver_test.go`) and a live Postgres E2E case in `internal/e2e/`.
- **Touch count: ~3–4 files. Zero changes to `internal/core`, `internal/store/postgres`, SQL migrations, `pkg/api`, or Console pages.**

### Playbook B: Adding a New Migration Source (e.g. Artifactory, Harbor, GitLab)
1. Create `internal/migration/<source>/driver.go` implementing `spi.MigrationSourceDriver`.
2. Register **1 line** in `cmd/arka/main.go`: `migrationRegistry.MustRegister(<source>.New())`.
3. Add the driver enum value to `pkg/api/enterprise.go` / `types.go` (`CreateMigrationSourceRequest.Driver`), run `make console-gen`.

### Playbook C: Adding a New Storage Backend (e.g. GCS, Azure Blob)
1. Create `internal/storage/<driver>/store.go` implementing `spi.BlobStore` + `Factory(ctx, json.RawMessage)`.
2. Register **1 line** in `cmd/arka/main.go`: `blobRegistry.MustRegister("<driver>", <driver>.Factory)`.
3. Add env loading in `internal/config/config.go` if usable as default pool.

### Playbook D: Adding a New `/api/v1` Management Endpoint
1. Define typed request/response structs in `pkg/api/` (with Huma tags: `required`, `enum`, `minLength`, `minimum`, `doc`).
2. Register the operation with `huma.Register(...)` in `internal/httpapi/<domain>.go`, enforcing `auth.RequireAdmin` or `auth.AuthorizeRepository` and returning `toAPIError(ctx, err)`.
3. Add matching typed client method in `pkg/client/` and CLI subcommand in `cmd/arkactl/main.go` (supporting `--json`).
4. Run `make console-gen` to update `api/openapi.json` and `console/src/client/*` (TS types, SDK, Zod schemas).
5. Consume via TanStack Query (`useQuery` / `useMutation`) + `unwrap`/`unwrapVoid` in Console.

### Playbook E: Adding Event-Driven Integrations (Scanners, SIEM, Notifications)
1. Do NOT call external systems from `internal/store/postgres` or HTTP handlers directly.
2. Subscribe to `spi.EventBus` (see `internal/webhooks/dispatcher.go` as the reference pattern), track async work with `sync.WaitGroup`, and wire `Shutdown(ctx)` in `cmd/arka/main.go`.

---

## 3. Definition of Done (Before Every Commit)

Run these commands from the repository root:

```bash
# 1. Full unit tests (-race), architecture guardrails, OpenAPI export, Console SDK codegen, TS typecheck, Vite build, and Go binaries
make verify

# 2. Live PostgreSQL & RustFS integration tests (required when changing store, migrations, storage, auth, protocols, or migration engine)
make db-up
make test-e2e
make test-s3
```

Never weaken or bypass `internal/archtest/architecture_test.go` to make a PR pass. Fix the layering violation instead.
