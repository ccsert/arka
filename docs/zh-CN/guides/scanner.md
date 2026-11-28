# 独立扫描器与双阶段漏洞库轮换指南

Arka 在 PostgreSQL 中管理扫描任务队列、安全策略、SBOM 与漏洞发现。执行扫描时，Arka 异步工作线程将按 SHA-256 寻址的 Blob 通过内部 HTTP 流式提交给独立服务 **`arka-scanner`**（双架构镜像 `ghcr.io/ccsert/arka-scanner:<version>`）。扫描器校验摘要后，使用 **Syft** 导出 CycloneDX 1.5 与 SPDX 2.3 SBOM，再用 **Grype** 基于离线漏洞库完成匹配。**`arka-scanner` 不需要数据库或对象存储凭据，且在 Kubernetes 中默认完全禁止外网出站（`egress: []`）。**

在仓库安全策略中设置 `scannerDriver=grype` 与 `scannerExecution=sidecar`（写入简写 `scannerDriver=sidecar`），开启 `scanOnPublish=true`；按需开启 `quarantineEnabled=true`、`blockUnscanned=true` 或 [SBOM 许可证合规门禁](../security-and-governance.md#license-compliance-gate)。

---

## 1. Kubernetes 双阶段漏洞库自动轮换（推荐）

Grype 默认启用 **120 小时（5 天）最大库龄校验**（`GRYPE_DB_MAX_ALLOWED_BUILT_AGE=120h`），过期会导致 `/readyz` 返回 `503`。在 Kubernetes 生产环境中，强烈推荐启用 Helm 内置的 **`scanner.dbUpdater` CronJob**，在保持 `arka-scanner` 主 Pod 只读且零外网的前提下自动保鲜：

1. **暂存与校验**：CronJob（强制 `concurrencyPolicy: Forbid`，默认每 12 小时 `0 */12 * * *`）从内网镜像源（`updateURL`）、带校验和的归档链接（`archiveURL`）或上游源拉取新库至 `/var/lib/grype/releases/<YYYYMMDDTHHMMSSZ>-XXXXXX`，并执行 `grype db status` 核对 schema、哈希完整性、库龄（`maxDbAgeHours: 96`）及 `vulnerability.db` 非空。
2. **POSIX 原子切换**：全部校验通过后，通过 `mv -Tf` 原子切换 `/var/lib/grype/current` 相对软链。
3. **代际保留与秒级回滚**：保留至少 `keepReleases: 2` 个代际（当前 + 上一代）。`arka-scanner` 主 Pod 始终只读挂载 PVC（`readOnly: true`）、指向 `/var/lib/grype/current`，并由 NetworkPolicy 封死所有出站（`egress: []`）。

### Helm 配置示例

```yaml
networkPolicy:
  enabled: true

scanner:
  enabled: true
  replicaCount: 1
  image:
    repository: ghcr.io/ccsert/arka-scanner
    tag: ""       # 留空自动继承 Chart.AppVersion（如 1.0.0-rc.1）；设置 digest 时优先于 tag
    digest: ""
    pullPolicy: IfNotPresent
  existingSecret: arka-scanner             # 必须包含键 `token`（>= 16 位无空白字符）
  dbExistingClaim: arka-scanner-grype-db   # 当 Updater 与 Scanner 可能调度到不同节点时请使用 RWX
  dbMaxAllowedBuiltAge: "120h"
  workspaceSize: 2Gi
  dbUpdater:
    enabled: true
    schedule: "0 */12 * * *"
    stagingDir: releases
    currentLink: current
    keepReleases: 2
    maxDbAgeHours: 96
    rolloutRestart: false
    dbSource:
      updateURL: "https://grype-mirror.internal.example.com/listing.json"  # updateURL 与 archiveURL 最多二选一
      archiveURL: ""
      proxySecretName: ""                  # 可选 Secret：HTTPS_PROXY / HTTP_PROXY / NO_PROXY
      caConfigMapName: ""                  # 可选 ConfigMap：内网镜像站私有 CA（键名 ca.crt）
    networkPolicy:
      egress:
        # 仅放行 DNS 与内网漏洞库源/代理（开启 rolloutRestart 需额外放行 K8s API）
        - to:
            - ipBlock:
                cidr: 10.20.0.0/16
          ports:
            - protocol: TCP
              port: 443
```

首次安装时如果 PVC 为空，立即手动触发一次初始 Job（无需等待 12 小时计划窗口）：

```bash
kubectl -n arka create job --from=cronjob/arka-scanner-db-updater scanner-db-initial
kubectl -n arka logs -f job/scanner-db-initial
```

**人工回滚**：先暂停 CronJob 并等待活动 Job 结束，再将 `/var/lib/grype/current` 原子指向 `/var/lib/grype/releases/` 中保留的上一代目录即可，后续扫描立即生效。

---

## 2. 漏洞库可观测指标与 96h 提前告警

`arka-scanner` 在 `:8091/metrics` 暴露指标，且**即便 `/readyz` 因库过期、缺失或校验失败返回 HTTP `503`，`/metrics` 仍稳定返回 HTTP `200`**，确保告警链路不断盲。

| Prometheus 指标 | 含义 |
| :--- | :--- |
| `arka_scanner_db_ready` | 漏洞库就绪状态：`1` 可用，`0` 不可用 |
| `arka_scanner_db_built_at_timestamp_seconds` | 漏洞库构建时间戳（Unix 秒；`missing` / `error` 时为 `0`） |
| `arka_scanner_db_age_seconds` | 抓取时刻的漏洞库年龄（秒；`missing` / `error` 时为 `-1`） |
| `arka_scanner_db_max_age_seconds` | 配置的 `GRYPE_DB_MAX_ALLOWED_BUILT_AGE`（秒，默认 `432000` = `120h`） |
| `arka_scanner_db_status{state="..."}` | 四状态独热指标（当前状态为 `1`）：`ready`、`expired`、`missing`、`error` |
| `arka_scanner_active`、`arka_scanner_queue_depth`、`arka_scanner_queue_rejected_total`、`arka_scanner_disk_*` | 单实例并发、队列背压与临时工作空间余量 |

### 推荐 Prometheus 告警规则（96h 预警，远早于 120h 硬过期）

请通过 Pod 发现抓取 `:8091/metrics` 并保留 NotReady Pod（抓取配置见[生产部署指南](../deployment.md#scanner-metrics-scrape)）：

```yaml
groups:
  - name: arka-scanner-db
    rules:
      - alert: ArkaScannerDBAgingWarning
        expr: arka_scanner_db_age_seconds > 345600
        for: 15m
        labels:
          severity: warning
        annotations:
          summary: "Arka Scanner 漏洞库库龄已超过 96 小时（120 小时将过期）"
          description: "Pod {{ $labels.pod }} 当前库龄 {{ $value | humanizeDuration }}，请检查 scanner-db-updater CronJob。"

      - alert: ArkaScannerDBUnavailable
        expr: arka_scanner_db_ready == 0
        for: 5m
        labels:
          severity: critical
        annotations:
          summary: "Arka Scanner 漏洞库不可用（expired / missing / error）"
```

---

## 3. 纯断网手动搬运漏洞库（无 CronJob / Docker Compose）

在联网中转机上使用与内网**完全相同的已发布扫描器镜像**（`ghcr.io/ccsert/arka-scanner:1.0.0-rc.1`）更新漏洞库，确保 Grype schema 版本一致：

```bash
export SCANNER_IMAGE="ghcr.io/ccsert/arka-scanner:1.0.0-rc.1"
export DB_STAGE="$(mktemp -d)"
mkdir "$DB_STAGE/grype"

docker run --rm --entrypoint /usr/local/bin/grype --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$DB_STAGE/grype,dst=/var/lib/grype" \
  "$SCANNER_IMAGE" db update

docker run --rm --entrypoint /usr/local/bin/grype --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$DB_STAGE/grype,dst=/var/lib/grype,readonly" \
  "$SCANNER_IMAGE" db status -o json
```

保留整个 `grype` 目录（含 `import.json`），校验 SHA-256 后传入隔离网，确保 UID/GID `10001` 可读并以只读方式挂载：

```bash
# Docker Compose 叠加启动（离线不拉取、不构建）
export ARKA_SCANNER_IMAGE="ghcr.io/ccsert/arka-scanner:1.0.0-rc.1"
export ARKA_SCANNER_DB_PATH="$PWD/arka-grype-db"
export ARKA_SCANNER_TOKEN="$(openssl rand -hex 24)"

docker compose -f docker-compose.quickstart.yml \
  -f deploy/scanner/docker-compose.scanner.yml up -d --no-build --pull never
```

如果直接分发官方 Grype 归档，也可设置 `ARKA_SCANNER_GRYPE_DB_ARCHIVE`（归档路径）和 `ARKA_SCANNER_GRYPE_DB_ARCHIVE_SHA256`（小写 SHA-256）并挂载可写的 `ARKA_SCANNER_GRYPE_DB_DIR` 在启动时导入。

---

## 4. 探针、背压与容量调优

- **探针端点**：`/healthz` 返回进程诊断 JSON（HTTP 200）；`/readyz` 在工具链、磁盘余量或漏洞库不达标时返回 HTTP `503`。在 Arka 侧使用 `arkactl security scanner status --json` 检查端到端连通性与版本。
- **背压返回码**：队列满返回 `429`、临时盘不足或库未就绪返回 `503`（均带 `Retry-After`，Arka 自动按延迟重试）；单文件超限返回 `413`。

| 环境变量 | 默认值 | 说明 |
| :--- | :---: | :--- |
| `ARKA_SCANNER_TOKEN` | *(必填)* | Arka 与 Scanner 共享 Bearer Token（至少 16 位无空白字符） |
| `ARKA_SCANNER_LISTEN_ADDR` | `:8091` | 扫描器监听地址 |
| `ARKA_SCANNER_MAX_CONCURRENT` | `2` | 单实例并发扫描数 |
| `ARKA_SCANNER_MAX_QUEUE` | `8` | 排队等待槽位数 |
| `ARKA_SCANNER_MAX_ARTIFACT_BYTES` | `128 MiB` | 单制品最大输入体积 |
| `ARKA_SCANNER_MAX_WORKSPACE_BYTES` | `512 MiB` | 单次扫描预留临时空间 |
| `ARKA_SCANNER_DISK_QUOTA_BYTES` | `2 GiB` | 临时工作目录总配额 |
| `ARKA_SCANNER_MIN_FREE_BYTES` | `32 MiB` | 最低可用空间底线 |
| `ARKA_SCANNER_TIMEOUT` | `4m` | 排队 + 扫描总超时 |
| `ARKA_SCANNER_DB_POLL_INTERVAL` | `1m` | 扫描器重检 `/var/lib/grype` 间隔 |
| `GRYPE_DB_MAX_ALLOWED_BUILT_AGE` | `120h` | 触发 `/readyz` 503 的最大库龄 |

> **内存规划提醒**：Kubernetes 模板将 `/tmp`（`ARKA_SCANNER_WORK_DIR`）挂为内存型 `emptyDir`（默认 `2Gi`），tmpfs 使用量计入容器内存上限，请确保 `scanner.resources.limits.memory`（默认 `4Gi`）大于 `workspaceSize` 与运行时开销之和。

---

## 5. 查询 SBOM 与 Group 证据复用

```bash
# 查看单资产的 CycloneDX 或 SPDX SBOM
arkactl security sboms get "$ASSET_ID" --format cyclonedx --json

# 通过开启了 groupScanReuse=true 的 Group 读取复用证据
arkactl security sboms get "$ASSET_ID" --repository-id "$GROUP_ID" --format spdx --json
```

开启 `groupScanReuse=true` 后，Group 可在摘要和输入 profile 相同的成员间复用已验证的 Sidecar 扫描结果与 SBOM，同时独立应用 Group 自身的漏洞阈值、豁免与许可证合规策略。
