# 运维、清理与 arkactl

`arkactl` 复用 Arka 的 Go SDK，管理操作通过 `/api/v1`。用管理员身份运维，用独立最小权限 Token 运行 CI。示例中的 `REPO_ID`、`POOL_ID`、`ASSET_ID`、`JOB_ID` 均来自目标环境的 UUID，数据面命令按仓库名和仓内相对路径定位制品。

## arkactl 速查

```bash
arkactl --url https://registry.example.com --profile prod login --username admin \
  --password "$ARKA_ADMIN_PASSWORD"
arkactl --profile prod auth whoami --json
arkactl --profile prod ready --json
```

示例中的 `ARKA_ADMIN_PASSWORD` 由 Secret 注入，登录应在受控的运维终端执行。profile 保存在 `~/.config/arka/config.json`。`--url`、`--token` 分别优先于 `ARKA_URL`、`ARKA_TOKEN`，之后才读取所选 profile。CI 通过 Secret 注入 URL 和 Token，使用 `--json` 留存机器可读结果，通过退出码判断命令是否成功。用 `arkactl <命令> --help` 核对参数，`arkactl completion bash` 可生成补全。

| 场景 | 命令 |
| --- | --- |
| 服务、当前身份和配置 | `health`、`ready`、`auth whoami`、`auth logout`、`version`、`overview`、`observability`。 |
| 仓库和格式 | `formats list`、`repo list`、`repo get <id>`、`repo create`、`repo update`、`repo snippets <id>`。 |
| 资产与搜索 | `asset list <repo-id>`、`asset tree`、`asset inspect`、`asset upload <repo-name> <remote-path> <local-file>`、`asset download <repo-name> <remote-path> <local-file>`、`search --sha256 <hash>`。 |
| 身份与访问 | `users`、`teams`、`grants`、`tokens create --name ci --expires-in-days 30`、`tokens revoke`、`ldap`、`oidc`。 |
| 治理与审计 | `outbound-proxy get`、`routing-rules test`、`content-selectors preview`、`audits`、`webhook`、`security scanner status`。 |
| 存储与任务 | `pools list`、`pools usage <id>`、`pools test <id>`、`jobs list`、`jobs get <id>`、`jobs retry <id>`、`jobs cancel <id>`。 |
| 清理和迁移 | `retention get <repo-id>`、`retention run <repo-id> --dry-run`、`gc run --dry-run`、`migration preflight <id>`、`migration cutover-check <id> --source-wide`、`nexus3-compat`。 |

可以列出当前安装版本的 OpenAPI 操作，或按操作 ID 调用。

```bash
arkactl api list --json
arkactl api call getStoragePoolUsage --param "id=$POOL_ID" --json
```

`api call` 支持可重复的 `--param key=value` 与 `--query key=value`，JSON 请求体可以用 `--data @file`。仓库、资产与二进制客户端的权限边界仍由服务端控制。[API 兼容契约](../API_STABILITY.md)

## 从存储池钻取到仓库

在管理台进入存储池详情，查看该池的物理使用量、可回收用量及逐仓逻辑用量。用下列命令读取同一计量。仓库配额按逻辑字节计算，多个资产引用同一 Blob 时各自计入自己的仓库。池按已登记的 Blob 去重计量。

```bash
arkactl pools list --json
arkactl pools usage "$POOL_ID" --json
arkactl repo get "$REPO_ID" --json
```

`GET /api/v1/storage-pools/{id}/usage` 返回 `measuredAt`、`physicalBytes`、`blobCount`、`reclaimableBytes`、`reclaimableBlobCount` 和逐仓 `items`。仓库项含 `assetCount`、`usedBytes`、`quotaBytes`、`quotaUsagePercent`，无限配额时省略百分比。排查 HTTP 507 时检查仓库逻辑配额、池空间和外部存储健康。已无引用的空间在 Blob GC 后释放。池指标依据已登记的 Blob，不含供应商侧复制、对象历史版本或快照占用。[部署与存储](deployment.md)

## 保留规则与 Blob GC

先预演、保存结果，再执行清理。保留策略支持天数、保留最近 N 个版本、路径前缀、Go RE2 include/exclude 和最小字节数。正式变更前导出当前规则。启用后的策略也可能由后台调度运行，可先在隔离仓测试。

```bash
arkactl retention get "$REPO_ID" --json
arkactl retention set "$REPO_ID" --enabled --keep-last-versions 5 --max-age-days 30 \
  --path-prefix org/example/ --exclude-regex 'keep/' --json
arkactl retention run "$REPO_ID" --dry-run --json
# 核对候选及预计影响后再执行
arkactl retention run "$REPO_ID" --dry-run=false --json
arkactl gc run --dry-run --json
```

| 格式 | `keepLastVersions` 的计数与清理 |
| --- | --- |
| Maven | `maven_snapshot_build` 按 SNAPSHOT 版本目录的时间戳与构建号分组。POM、JAR、classifier、签名及校验文件属于同一逻辑构建。组内有成员不满足清理条件时整组保留。Hosted 删除旧组后重建版本目录的 `maven-metadata.xml` 和已有元数据校验文件。Proxy 继续以上游元数据为准。 |
| OCI | `oci_manifest_digest` 对每个镜像按不同的 tagged manifest digest 计数。同一 digest 的多个标签算一个版本。沿 manifest/index 的引用保护仍可达的清单、配置和 layer，跨保留清单共享的层继续可拉取。引用图不完整时保守保留依赖，独立按 digest 发布的清单也受保护。 |
| 其他 | 一般按 `asset` 计数，结合路径、年龄、大小和正则限制作用范围。 |

核对任务返回的删除或保留分组统计以及 OCI 的受保护共享层，使用清理后的客户端重新拉取应该保留的版本。删除目录或保留策略先移除目录引用。Blob GC 在无引用后回收物理对象，可用 `arkactl jobs enqueue blob_gc --dry-run` 排队预演，随后用 `jobs get` 确认实际执行结果。调度参数 `ARKA_RETENTION_SCHEDULE_INTERVAL`、`ARKA_GC_SCHEDULE_INTERVAL` 的默认值为 `1h` 和 `6h`。[Maven 实现](../../internal/formats/maven/retention.go) · [OCI 实现](../../internal/formats/oci/retention.go)

### Hosted 目录级删除

26 个驱动中 24 个支持 `hostedDirectoryDelete`。OCI 和 Git LFS 需走各自支持的操作。使用非根目录前缀，在预览里确认 `allowed`、`matchedCount`、`totalBytes`、`deniedCount` 和样本路径。提交时按原样重复前缀，以便服务器再次检查权限和候选。

```bash
prefix=old-builds/widgets
arkactl repo delete-directory "$REPO_ID" "$prefix" --dry-run --json
# 核对返回值并归档预览后才确认删除
arkactl repo delete-directory "$REPO_ID" "$prefix" --confirm "$prefix" --json
```

以具有 Hosted 写权限的身份执行。若同一前缀下有任何资产超出调用者权限，整批会被拒绝。确认后核对 `deletedCount`、`deletedBytes`、审计 `repository.directory.delete`，再读相邻目录和应保留的样本。两次请求之间候选可能发生变化，批量清理时先控制该范围的并发写入。

## Prometheus 指标与排障

在内部网络抓取 `/metrics`。生产 Kustomize 和 Helm 默认的独立指标监听为 9090，按部署环境限制收集器访问。主 HTTP listener 的指标可设置 `ARKA_METRICS_AUTH_TOKEN`。`/api/v1/ready` 用于路由就绪判断，`/api/v1/health` 用于进程健康检查。状态异常时检查返回的副本身份和检测项。[Prometheus 配置](deployment.md) · [Grafana 仪表板](../../deploy/grafana/arka-dashboard.json)

| 需要观察 | 指标 |
| --- | --- |
| 请求量、错误率与时延 | `arka_http_requests_total`（按 `plane`、`format`、`repo_type`、`method`、`status_class`）。`arka_http_request_duration_seconds` 直方图。 |
| 代理与上游 | `arka_proxy_cache_requests_total`（`hit`、`miss`、`revalidated`、`negative_hit`、`stale`、`error`）。`arka_proxy_upstream_duration_seconds`。 |
| 下载卸载与对象存储 | `arka_presign_redirects_total`、`arka_http_range_requests_total`、`arka_http_not_modified_total`、`arka_blobstore_operations_total`、`arka_blobstore_operation_duration_seconds`。 |
| 作业与 GC | `arka_async_job_queue_depth`（`queued`/`running`）、`arka_async_job_attempt_duration_seconds`、`arka_gc_deleted_blobs_total`、`arka_gc_reclaimed_bytes_total`。 |
| 存储规模 | `arka_storage_total_bytes`、`arka_storage_unique_blobs`、`arka_repository_bytes`、`arka_repository_assets`。 |

同时查看副本维度和业务流。302 计数是已发出的预签名跳转，跟随下载的结果应从客户端或对象存储侧核对。扫描器独立抓取 `/metrics`，逐实例检查并发、排队与临时空间。[扫描容量与告警](security-and-governance.md)

<a id="backup-and-restore"></a>

## 备份与恢复

PostgreSQL 保存仓库、资产与 Blob 引用、权限、扫描、SBOM、签名和审计等元数据。S3/RustFS 或文件系统保存内容寻址的制品字节。以数据库恢复点为一致性锚点，保证恢复集覆盖其所有 Blob 引用。

### 备份

保存凭据加密 keyring、登录签名密钥及部署配置，另行限制访问。先为对象存储启用版本保留、快照或复制，再获取一致的数据库备份。对在线备份，确保对象版本保留和增量复制覆盖目标数据库恢复点，验证时间窗口内新写入的 Blob 可恢复。需要使用固定对象快照时，协调写入暂停或补齐快照之后、数据库恢复点之前的增量。冷备窗口暂停 Blob GC 或设置足够长的对象保留。

### 恢复到隔离环境

将数据库恢复到隔离的 PostgreSQL 16，配置配套对象存储或卷、正确的密钥和部署版本。示例命令面向新建的隔离数据库。使用逻辑归档时执行 `pg_restore`。WAL/base backup 按目标时间点恢复。

```bash
pg_restore --no-owner --dbname="$ARKA_DATABASE_URL" arka-backup.dump
arka migrate
```

### 恢复服务前验收

使用与业务流量隔离的入口启动服务，检查 `/api/v1/ready`、仓库和资产计数、代表性下载的 SHA-256、授权、签名或扫描证据、存储池配置与用量。恢复初期控制作业执行。就绪后执行 `arkactl gc run --dry-run --json`，核对可回收对象符合预期，再恢复调度和外部流量。

本地自动演练运行 `./scripts/backup-drill.sh`，它依赖当前 Compose 项目已运行的开发 PostgreSQL 和 S3/RustFS。使用专用环境，并通过 `ARKA_TEST_S3_ENDPOINT` 和相应测试存储凭据指定隔离对象存储。脚本建立 `arka_backup_drill_source` 和 `arka_backup_drill` 两个临时数据库，执行 `pg_dump`、`pg_restore`、元数据清单和 Blob 校验，退出时清理演练资源。数据库名称冲突时应换隔离环境。密钥和完整对象存储的独立备份与恢复仍需按上述步骤演练。[演练脚本](../../scripts/backup-drill.sh) · [运维参考](../OPERATIONS.md)

## 三套黑盒验真脚本

从仓库根目录运行，使用单独环境和证据目录。三套脚本分别验证原生协议、真实项目的缓存行为及旧系统切换。

```bash
./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"
./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"
ARKA_NEXUS_LIVE_EVIDENCE="$(mktemp -d)" ./scripts/verify-nexus3-live-migration.sh
```

| 套件 | 参数与读回 |
| --- | --- |
| 26 种原生客户端 | 使用 `--wave core`、`--wave wave2`、`--wave wave3` 单独跑一批，Wave 3 可以用 `--formats ansible,hex,swift` 定向跑。按需设置 `ARKA_MATRIX_OHPM_HOME`、`ARKA_MATRIX_MAVEN_CENTRAL`、`ARKA_MATRIX_IMAGE_HELM`。查证据目录的 `summary.md`、逐批日志、TSV 和 JSON。退出码 0 为所选格式全通过，1 为测试或环境失败，2 为参数错误。[客户端矩阵](../../scripts/cli-matrix-all.sh) |
| 真实项目冷、热、离线 | `--ecosystems` 可选择 npm、Go、PyPI 或 Maven，`--output` 必须是新目录或空目录，可选 `--arka-bin` 验证指定二进制。查 `result.json` 和各阶段客户端日志、上游计数及锁文件证据。覆盖 npm/pnpm/Yarn（754 节点）、Go + sumdb、PyPI、Maven Spring Boot。[真实项目脚本](../../scripts/verify-real-projects.sh) |
| Nexus OSS 3.76.1 实机迁移 | 启动独立 Nexus、PostgreSQL、RustFS 和 Arka，验证 3,376 项资产、HTTP 502 定向重试、增量水位、CSEL 默认拒绝、CI 门禁与旧基址切换。`ARKA_NEXUS_LIVE_EVIDENCE` 固定证据根目录，`ARKA_NEXUS_LIVE_GO_TESTS=1` 在同一隔离环境追加 Go E2E 与 S3 测试。查每轮运行目录的 `verification.log`、迁移与门禁 JSON，以及 `cleanup.log`、`residual-resources.txt`。[实机迁移脚本](../../scripts/verify-nexus3-live-migration.sh) |

百万资产与千仓性能压测另见 `./scripts/perf/run_ab_bench.sh`，覆盖精确 SHA-256 检索、搜索、仓库列表、统计和配额。[性能手册](../PERFORMANCE.md) · [基准脚本](../../scripts/perf/run_ab_bench.sh)
