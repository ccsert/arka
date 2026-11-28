# 外部扫描器与离线漏洞数据库

Arka 将扫描队列和仓库策略存储在 PostgreSQL 中。扫描任务的工作进程通过 HTTP 将以 SHA-256 寻址的 Blob 流式传输到独立的 `arka-scanner` 服务。扫描器验证摘要后，使用 Syft 识别其中的软件组件，导出 CycloneDX 和 SPDX 格式的 JSON，再用 Grype 扫描 Syft 原生格式的软件物料清单（SBOM）。扫描器服务无需数据库或对象存储凭据。

将仓库安全策略设为 `scannerDriver=grype` 和 `scannerExecution=sidecar`。写入策略时也可使用简写 `scannerDriver=sidecar`，效果相同。策略响应分别返回 Grype 引擎及其执行方式。实际由 Sidecar 执行的扫描在扫描记录中标为 `scanner=sidecar`。在需要对新增制品入队的每个 Hosted 或 Proxy 仓库上启用 `scanOnPublish`。启用 `quarantineEnabled` 和 `blockUnscanned`，可在取得符合要求的扫描结果前阻止制品被读取。扫描器未配置或不可用时，任务仍受 Arka 的重试次数限制。

## 在联网环境准备数据库

准备数据库和执行扫描时应使用同一版本的 Grype。以下示例使用扫描器镜像中固定的版本。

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

保留整个 `grype` 目录，包括 Grype 在数据库架构目录下生成的 `import.json`。部署后的服务使用该文件记录的校验和核验 SQLite 数据库。需要通过 OCI 镜像将已安装的数据库传入隔离环境时，可从暂存目录构建只包含数据的镜像。

```sh
docker build -t registry.example/arka-grype-db:2026-11-27 -f - "$DB_STAGE" <<'DOCKERFILE'
FROM scratch
COPY grype /grype
DOCKERFILE
docker image save -o arka-scanner-offline.tar \
  "$SCANNER_IMAGE" registry.example/arka-grype-db:2026-11-27
sha256sum arka-scanner-offline.tar
```

记录归档的校验和，并在隔离环境中复核。将两个镜像加载到目标环境，或同步到目标镜像仓库。若要用数据镜像初始化本地目录或持久卷，通过 `docker create` 和占位命令创建容器，再从尚未启动的容器中复制 `/grype/.`。

```sh
docker image load -i arka-scanner-offline.tar
seed=$(docker create registry.example/arka-grype-db:2026-11-27 /unused)
mkdir -p ./arka-grype-db
docker cp "$seed:/grype/." ./arka-grype-db/
docker rm "$seed"
```

确保 UID/GID `10001` 可遍历数据库目录并读取其中的文件，再以只读方式挂载。部署到 Kubernetes 时，将同一目录结构恢复到 PVC 中。如果直接分发 Grype 官方归档，将 `ARKA_SCANNER_GRYPE_DB_ARCHIVE` 设为归档的本地路径，将 `ARKA_SCANNER_GRYPE_DB_ARCHIVE_SHA256` 设为预期的小写 SHA-256 校验值。启动时导入归档需要可写的 `ARKA_SCANNER_GRYPE_DB_DIR`。校验失败时，服务会保持未就绪状态。

使用 `GRYPE_DB_AUTO_UPDATE=false` 时，将经过验证的新版数据库载入新卷，再滚动更新扫描器副本。Grype 仍会根据构建时间检查数据库是否过旧。对于隔离环境的维护窗口，可通过 `GRYPE_DB_MAX_ALLOWED_BUILT_AGE` 设置部署可接受的数据库最大库龄。状态端点返回 Grype 数据库的模式版本和构建时间，并将这两项信息与数据库的校验和一起用作数据库版本标识。数据库版本变化后，下一次提交扫描将刷新原始漏洞发现结果。

## 启用扫描器部署

在 Arka 和扫描器进程上设置同一个随机生成的 `ARKA_SCANNER_TOKEN`。工作进程调用扫描器的内部接口时，使用此 Bearer 令牌认证。将扫描器置于内部网络。流量跨越主机或网络信任边界时，使用 HTTPS 服务地址。

**Compose** 中，将 `ARKA_SCANNER_DB_PATH` 设为已安装数据库的绝对路径，将 `ARKA_SCANNER_IMAGE` 设为已加载的扫描器镜像标签。预先加载 Arka 快速入门环境所需的配套镜像，包括由当前代码版本构建的 Arka 镜像。启动隔离环境时，跳过构建和镜像拉取。

```sh
docker compose -f docker-compose.quickstart.yml \
  -f deploy/scanner/docker-compose.scanner.yml up -d --no-build --pull never
```

在联网主机上，可使用 `--build` 从当前检出版本构建 Arka 和扫描器镜像。

**Helm** 部署需要创建一个包含 `token` 键的 Secret，以及一个存放已安装数据库的 PVC。设置 `scanner.enabled=true`、`scanner.existingSecret`、`scanner.dbExistingClaim` 和 `scanner.image`。如需增大 `scanner.replicaCount`，所使用的卷须支持副本所需的只读挂载。Helm Chart 默认禁用扫描器。

**Kustomize** 可选用 `deploy/scanner/kustomize` 作为基础配置。该配置需要名为 `arka-scanner` 的 Secret（包含 `token` 键），以及名为 `arka-scanner-grype-db` 的 PVC。在部署专用的 overlay 中修改扫描器镜像和副本数。Arka 的默认基础配置渲染时不包含扫描器。

## 监控与调整容量

- `/healthz` 返回进程健康状态和诊断字段。扫描工具或已通过校验的数据库不可用时，`/readyz` 返回 HTTP 503。
- `/metrics` 提供正在处理的扫描请求数、队列深度、临时磁盘使用量和预留空间，以及因队列或磁盘限制被拒绝的累计请求数。各扫描器实例分别统计这些指标。
- 仓库管理员可通过 `GET /api/v1/security/scanner/status` 或 `arkactl security scanner status --json` 检查认证连通性，并查看版本和容量。当服务地址对多个副本进行负载均衡时，返回的是当次响应实例的状态。要汇总所有副本的数据，须分别采集每个实例的指标。
- 队列已满时，扫描器返回 HTTP `429`。临时磁盘容量不足或数据库未就绪时，返回 HTTP `503`。这两种响应均附带 `Retry-After`，Arka 据此安排重试。制品超过单次输入大小限制时返回 HTTP `413`。

| 扫描器配置 | 默认值 | 用途 |
|---|---:|---|
| `ARKA_SCANNER_MAX_CONCURRENT` | 2 | 每个进程可同时处理的扫描请求数 |
| `ARKA_SCANNER_MAX_QUEUE` | 8 | 可排队等待处理的额外请求数 |
| `ARKA_SCANNER_MAX_ARTIFACT_BYTES` | 128 MiB | 单个输入制品的大小上限 |
| `ARKA_SCANNER_MAX_WORKSPACE_BYTES` | 512 MiB | 每次扫描为输入、解包和临时文件预留的空间 |
| `ARKA_SCANNER_DISK_QUOTA_BYTES` | 2 GiB | 临时工作空间的总容量上限 |
| `ARKA_SCANNER_MIN_FREE_BYTES` | 32 MiB | 文件系统必须保留的最少可用空间 |
| `ARKA_SCANNER_TIMEOUT` | 4 分钟 | 排队和处理合计的时限 |
| `ARKA_SCANNER_DB_POLL_INTERVAL` | 1 分钟 | 重新校验数据库的间隔 |

为 `ARKA_SCANNER_WORK_DIR` 使用专用且有容量上限的卷。部署模板提供有上限的 tmpfs，其占用计入扫描器的内存预算。根据并发扫描数同时设置卷容量和内存上限。数据库应放在单独的卷中。扫描器解包 Tar 和 ZIP 时限制条目数量和解包后的字节数，并单独限制工具输出大小。

## 使用 SBOM 和 Group 策略

使用 `GET /api/v1/assets/{id}/sbom` 或 `arkactl security sboms get <asset-id> --json` 查询 SBOM。可通过 `--format cyclonedx` 或 `--format spdx` 指定格式。制品没有 SBOM 时返回空列表。对于当前制品摘要，扫描生成的 SBOM 优先于同格式的手动上传文档。文档哈希基于 PostgreSQL 中的 JSON 表示，重新格式化导出的 JSON 会改变按字节计算的哈希。

在 Group 安全策略中设置 `groupScanReuse=true`，可在各成员之间复用经过验证的 Sidecar 扫描证据。复用要求制品的 SHA-256 摘要和扫描器输入配置均相同。通过 Group 获取 SBOM 时，传入 `repositoryId=<group-id>` 或 `--repository-id <group-id>`。读取所选成员路径时，各级仓库和路径权限仍然适用。Group 和成员分别按各自当前的漏洞阈值及例外规则判断。验签必须以源制品为准。即使成员仓库允许读取该制品，Group 仍可执行自己的阈值。

修改阈值或忽略的漏洞 ID，或新增、移除豁免时，`policyRevision` 会递增。处理请求时，Arka 立即对原始漏洞发现结果应用当前策略。扫描记录中的修订号标识扫描完成时的策略版本。复用已完成的扫描结果时，记录标记为 `reused=true`，且当前数据库版本和扫描器输入配置必须与已保存的证据匹配。有期限的豁免按当前时间判定是否有效。按新策略重新判定时，可直接使用原始漏洞发现结果，省去重新提取软件组件清单的步骤。

漏洞数据库格式和上游运维选项见 [Anchore Grype CLI 参考](https://oss.anchore.com/docs/reference/grype/cli/) 和 [支持的 SBOM 扫描目标](https://oss.anchore.com/docs/guides/vulnerability/scan-targets/)。
