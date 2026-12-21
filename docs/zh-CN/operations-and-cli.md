# 运维、清理与 `arkactl` 命令手册

`arkactl` 复用 Arka 自动生成的 Go SDK（`pkg/client`），覆盖 100% 非浏览器 `/api/v1/*` 管理操作。日常运维使用管理员 profile，CI/CD 请使用最小权限的 `arkat_*` Token。

---

## 1. `arkactl` 登录与命令速查

```bash
# 登录并保存到 ~/.config/arka/config.json 的 prod profile
arkactl --url https://registry.example.com --profile prod login \
  --username admin --password "$ARKA_ADMIN_PASSWORD"

arkactl --profile prod auth whoami --json
arkactl --profile prod ready --json
```

配置生效优先级：`--url` / `--token` 参数 → `ARKA_URL` / `ARKA_TOKEN` 环境变量 → `~/.config/arka/config.json` 中所选 profile → `http://localhost:8080`。CI 脚本请始终附加 `--json` 并检查退出码。通过 `arkactl completion bash|zsh|fish|powershell` 可生成命令补全。

| 场景 | 常用命令 |
| :--- | :--- |
| **健康、身份与版本** | `health`、`ready`、`auth whoami`、`auth logout`、`auth change-password`、`version`、`overview`、`observability`、`branding get|update|reset` |
| **格式与仓库** | `formats list`、`repo list`、`repo get <id>`、`repo create`、`repo update <id>`、`repo delete <id>`、`repo snippets <id>`、`repo promote <id>` |
| **资产、属性与全局搜索** | `asset list|tree|inspect|upload|download`、`properties get|set|delete`、`search --sha256 <hash> --property key=value` |
| **构建与不可变晋级** | `builds list|get|create|delete|promote --dry-run` |
| **用户、团队与 Workload OIDC** | `users`、`teams`、`grants`、`tokens create --scope read --expires-in-days 30`、`tokens revoke <id>`、`auth workload-providers`、`auth exchange-oidc`、`ldap`、`oidc` |
| **供应链与许可证门禁** | `security scanner status`、`security policy get|set <repo-id>`、`security licenses get|set|summary <repo-id>`、`security scans list|get|trigger`、`security allowlists`、`security sboms`、`security signatures`、`security signing-keys` |
| **代理治理、审计与 Webhook** | `outbound-proxy get|set`、`routing-rules list|create|update|delete|test`、`content-selectors list|create|update|delete|preview`、`audits list|export`、`webhook list|get|events|create|update|delete|test|deliveries|replay`（[Webhooks 集成与事件目录](guides/webhooks.md)） |
| **存储池与异步任务** | `pools list`、`pools usage <id>`、`pools test <id>`、`pools create|update|delete`、`jobs list`、`jobs get <id>`、`jobs enqueue <kind>`、`jobs retry <id>`、`jobs cancel <id>` |
| **保留清理与迁移** | `retention get|set|run <repo-id>`、`repo delete-directory <repo-id> <prefix>`、`gc run --dry-run`、`migration preflight|provision|start|reconciliation|retry-failed|sync|verify|cutover-check`、`nexus3-compat` |

也可按 OpenAPI 操作 ID 直接调用任意管理接口：

```bash
arkactl api list --json
arkactl api call getStoragePoolUsage --param "id=$POOL_ID" --json
```

---

## 系统品牌配置（`v1.2`）

管理员可在 **Console → 平台与运维 → 品牌与外观** 或通过 `arkactl` 自定义站点名称、登录副标题及亮/暗双主题 Logo（单张 ≤ 256 KiB，支持 PNG、WebP、JPEG、ICO 及安全校验后的 SVG）：

```bash
arkactl branding get --json
arkactl branding update --data '{"siteName":"Acme Registry","subtitle":"内部制品中心"}' --json
arkactl branding reset --json
```

保存后无需重启服务，立即同步生效于侧边栏、登录页、浏览器标题与 favicon。

---

## Artifactory 与 Harbor v2.0 迁移导入

使用 `arkactl migration sources add --driver artifactory` 或 `--driver harbor` 注册迁移源：Basic 认证（含 Harbor Robot 账号）使用 `--username` / `--password`，Bearer 令牌使用 `--bearer-token`，Artifactory API Key 可只传 `--password` 并留空用户名。非回环地址上的认证请求强制使用 HTTPS，Harbor 的 `/v2/token` realm 必须与源地址同源。

先运行 `migration preflight` 与 `migration discover` 核对权限与拓扑：Artifactory 支持 `--mode preserve_topology` 还原 `LOCAL` / `REMOTE` / `VIRTUAL` 仓库；Harbor 为每个项目创建 Hosted OCI 仓库并保留嵌套镜像名。私有 Harbor 项目与带凭据发现的 Artifactory 仓库均强制要求私有目标（拒绝 `--anonymous-read`）。全量导入后用 `migration verify` 校验一致性，增量同步可通过 `arkactl migration start --since RFC3339_TIMESTAMP` 推进，部分失败的任务可用 `migration resume JOB_ID` 沿原水位续跑。

## 2. 存储池用量钻取与配额

```bash
arkactl pools list --json
arkactl pools usage "$POOL_ID" --json
arkactl repo get "$REPO_ID" --json
```

仓库配额（`quotaBytes`、`quotaWarnPercent`）按逻辑字节计算，超额上传会原子返回 `HTTP 507 quota_exceeded`；存储池按已登记 Blob 去重统计物理占用，无引用对象由世代隔离的 Blob GC 回收。`arkactl pools list --json` 还会返回每个存储池的 `capabilities`（`uploadStaging`、`generationCleanup`、`presignedDownload`），便于核对分块暂存、孤儿清扫与预签名直下能力。

---

## 3. 保留策略、Hosted 目录删除与 Blob GC

清理前务必先 `--dry-run` 预演并留存输出：

```bash
# 配置并预演保留策略
arkactl retention set "$REPO_ID" --enabled --keep-last-versions 5 --max-age-days 30 \
  --path-prefix org/example/ --exclude-regex 'keep/' --json
arkactl retention run "$REPO_ID" --dry-run --json

# 核对无误后再正式执行
arkactl retention run "$REPO_ID" --dry-run=false --json

# 预演 Blob GC（注意：job kind 为位置参数）
arkactl gc run --dry-run --json
arkactl jobs enqueue blob_gc --dry-run --json
```

- **Maven**：`keepLastVersions` 按 SNAPSHOT 构建组（`maven_snapshot_build`）成组保留或清理，并在 Hosted 仓自动重建 `maven-metadata.xml`。
- **OCI**：`keepLastVersions` 按不同的带标签 manifest digest（`oci_manifest_digest`）计数，自动保护所有保留清单引用的共享 layer。
- **Hosted 目录删除**（支持 26 种格式中的 24 种，OCI 与 Git LFS 走各自原生删除）：
  ```bash
  prefix="old-builds/widgets"
  arkactl repo delete-directory "$REPO_ID" "$prefix" --dry-run --json
  arkactl repo delete-directory "$REPO_ID" "$prefix" --confirm "$prefix" --json
  ```

后台调度默认周期：`ARKA_RETENTION_SCHEDULE_INTERVAL=1h`、`ARKA_GC_SCHEDULE_INTERVAL=6h`。Blob GC 通过 PostgreSQL 写意向租约保护在途上传，按世代键与单对象退避清扫孤立对象，并在回收前基于无凭据的 `backend_identity` 防止共享同一物理桶/容器/挂载点的跨池误删。

<ThemeDiagram name="storage-reliability" alt="Arka v1.0.0 存储可靠性与世代隔离 Blob GC 架构：写意向租约与写锁外暂存、PostgreSQL 单事务原子提交资产与 Webhook Outbox、以及带物理后端身份隔离的分页孤儿清扫。" />

---

## 4. Prometheus 指标与健康探针

- **Arka 主服务**：存活 `GET /api/v1/health/live`（兼容 `GET /api/v1/health`），就绪 `GET /api/v1/ready`，指标 `GET /metrics`（Helm/Kustomize 生产默认独立监听 `:9090`，或在 `:8080` 配合 `ARKA_METRICS_AUTH_TOKEN`；设置 `ARKA_METRICS_REQUIRE_AUTH=true` 后若未配置 Token 将在启动阶段 Fail-Closed 拒绝启动）。Grafana 仪表板见 `deploy/grafana/arka-dashboard.json`。
- **Arka Scanner**：存活 `GET :8091/healthz`，就绪 `GET :8091/readyz`，指标 `GET :8091/metrics`（`/readyz` 503 时仍返回 HTTP `200`）。
- **`/tmp` 临时盘预算与事务型 Webhook Outbox**：大包与分片上传会在数据库写锁外暂存，生产部署（Compose / Kustomize / Helm）请为 `/tmp` 预留至少 **2 GiB** 临时存储空间。Webhook 事件随发布事务原子落库（稳定 `event_id` 与独立重试 `attempt_id`），优雅停机时按阶段有界排空。

| 观测维度 | 关键 Prometheus 指标 |
| :--- | :--- |
| **HTTP 流量与时延** | `arka_http_requests_total`、`arka_http_request_duration_seconds` |
| **代理缓存与上游** | `arka_proxy_cache_requests_total`、`arka_proxy_upstream_duration_seconds` |
| **零拷贝卸载与对象存储** | `arka_presign_redirects_total`、`arka_http_range_requests_total`、`arka_http_not_modified_total`、`arka_blobstore_operations_total`、`arka_blobstore_operation_duration_seconds` |
| **许可证合规门禁** | `arka_license_policy_evaluations_total{mode,outcome}` |
| **任务队列、GC 与容量** | `arka_async_job_queue_depth`、`arka_async_job_attempt_duration_seconds`、`arka_gc_deleted_blobs_total`、`arka_gc_reclaimed_bytes_total`、`arka_storage_total_bytes`、`arka_repository_bytes`、`arka_repository_assets` |
| **Scanner 漏洞库库龄** | `arka_scanner_db_ready`、`arka_scanner_db_built_at_timestamp_seconds`、`arka_scanner_db_age_seconds`、`arka_scanner_db_max_age_seconds`、`arka_scanner_db_status{state}` |

---

<a id="backup-and-restore"></a>

## 5. 备份与灾难恢复

PostgreSQL 是全库一致性锚点，Blob 在对象存储/文件系统中按 SHA-256 不可变存储。

1. **密钥与备份分离保管**：将 `ARKA_CREDENTIAL_KEY`、`ARKA_CREDENTIAL_KEY_ID`、`ARKA_CREDENTIAL_PREVIOUS_KEYS` 与 `ARKA_AUTH_SIGNING_KEY` 单独存于密钥管理系统。
2. **先保 Blob 再备数据库**：先启用对象存储版本保留/快照或在冷备窗口暂停 Blob GC，确保数据库恢复点引用的全部 Blob 均存在。
3. **恢复到隔离的 PostgreSQL 16 实例**：
   ```bash
   pg_restore --clean --if-exists --no-owner --dbname="$ARKA_DATABASE_URL" arka-backup.dump
   arka migrate
   ```
4. **切流前验收**：检查 `/api/v1/ready`、抽查下载 SHA-256 与权限、运行 `arkactl gc run --dry-run --json` 确认无意外孤立对象。本地可运行 `./scripts/backup-drill.sh` 做自动化恢复演练。

---

## 6. 三套黑盒验真脚本

在仓库根目录于隔离环境执行：

```bash
# 26 种原生包管理器全链路矩阵（输出四态 JSON 报告：passed/failed/skipped/missing_tool）
./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"

# 真实大型项目（npm/pnpm/Yarn 754 节点、Go + sumdb、PyPI、Maven）冷/热/离线安装
./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"

# Sonatype Nexus OSS 3.76.1 实机迁移、502 重试与 CI 门禁验收
ARKA_NEXUS_LIVE_EVIDENCE="$(mktemp -d)" ./scripts/verify-nexus3-live-migration.sh

# 实时 PostgreSQL 16 + Azurite / RustFS 存储与重载基准验收
make test-e2e && make test-s3
./scripts/bench.sh --scenario mixed-upload
./scripts/bench.sh --scenario hot-index
```

更多排查指南见[常见安装与排障 FAQ](troubleshooting.md)与[发行版验签与离线部署指南](release-verification.md)。
