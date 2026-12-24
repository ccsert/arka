# 生产 Kubernetes 与存储部署指南

本指南面向生产运维工程师，说明如何通过官方 **OCI Helm Chart**（`oci://ghcr.io/ccsert/charts/arka`）或 Kustomize 在 Kubernetes 1.23+ 上部署多副本高可用 Arka，接入外置 PostgreSQL 16 与 S3/RustFS/Azure/文件系统存储，并按需开启独立 `arka-scanner` 与双阶段漏洞库自动轮换。

## 1. 准备生产依赖与运行时 Secret

执行 `helm upgrade --install` 前，先完成以下三项准备：

1. **PostgreSQL 16**：准备外置高可用 PostgreSQL 16 并开启 TLS（`sslmode=verify-full`），为 `arka` 角色授予执行 schema 迁移和常规读写的权限。Arka 使用会话级 `LISTEN/NOTIFY` 与 `pg_advisory_lock`，**请勿在 Arka 前使用 PgBouncer transaction pooling 模式**。
2. **对象存储（S3 / RustFS / MinIO）**：预先创建私有存储桶（如 `arka-blobs`），签发仅限该桶的列举、读写、删除凭据。生产环境务必保持 `storage.s3.autoCreateBucket: false`。（Azure Blob 与单副本文件系统见第 6 节。）
3. **命名空间与 `arka-runtime` Secret**：先生成两把彼此独立的 32 字节密钥并存入你的密钥管理系统，再创建 Kubernetes Secret：

```bash
# 生成两把彼此独立的 32 字节高熵密钥（务必与数据库备份分开安全保存）
CRED_KEY="$(openssl rand -hex 32)"
SIGN_KEY="$(openssl rand -hex 32)"

kubectl create namespace arka
kubectl -n arka create secret generic arka-runtime \
  --from-literal=ARKA_DATABASE_URL='postgres://arka:<URL编码密码>@postgres.example.com:5432/arka?sslmode=verify-full' \
  --from-literal=ARKA_CREDENTIAL_KEY="$CRED_KEY" \
  --from-literal=ARKA_AUTH_SIGNING_KEY="$SIGN_KEY" \
  --from-literal=ARKA_BOOTSTRAP_ADMIN_PASSWORD='<强初始管理员密码>' \
  --from-literal=ARKA_S3_ACCESS_KEY='<s3-access-key>' \
  --from-literal=ARKA_S3_SECRET_KEY='<s3-secret-key>'
```

> **可选指标令牌**：仅当你关闭独立指标端口（`metrics.dedicatedPort: false`）并在主 HTTP 端口暴露 `/metrics` 时，才需要追加 `--from-literal=ARKA_METRICS_AUTH_TOKEN='<token>'`。

---

## 2. 使用 OCI Helm Chart 部署（推荐）

### 镜像版本与 Digest 继承规则

Helm Chart（`deploy/helm/arka/Chart.yaml`，`version: 1.5.0`，`appVersion: "1.5.0"`）对服务端与扫描器均采用结构化配置：

- 服务端：`image.{repository, tag, digest, pullPolicy}`（默认仓库 `ghcr.io/ccsert/arka`）
- 扫描器：`scanner.image.{repository, tag, digest, pullPolicy}`（默认仓库 `ghcr.io/ccsert/arka-scanner`）
- **`tag: ""` 时自动继承 `Chart.AppVersion`**（与你安装的 Chart 版本严格同步，迁移容器同样复用此镜像）。
- **设置了非空 `digest: "sha256:..."` 时优先级高于 `tag`**，适合不可变摘要发布。

### 最小可运行生产配置 `values-prod.yaml`

将以下内容保存为 `values-prod.yaml` 并替换占位域名与存储端点：

```yaml
replicaCount: 2

image:
  repository: ghcr.io/ccsert/arka
  tag: ""          # 留空自动继承 Chart.AppVersion（例如 1.5.0）
  digest: ""       # 可选：填写 sha256:...，优先级高于 tag
  pullPolicy: IfNotPresent

existingSecret: arka-runtime

# 使用 initContainer 迁移模式，便于下方一份补丁同时向 migrate 与 arka 注入凭据主密钥
migration:
  mode: initContainer

storage:
  driver: s3
  s3:
    endpoint: https://s3.internal.example.com
    publicEndpoint: ""   # 开启 presign.enabled 时填写客户端可达的 HTTPS S3 地址
    region: us-east-1
    bucket: arka-blobs
    pathStyle: true      # RustFS / MinIO 设为 true；AWS S3 虚拟主机域名模式设为 false
    autoCreateBucket: false

presign:
  enabled: false
  ttl: 5m
  minBytes: 1048576

ingress:
  enabled: true
  className: nginx
  host: registry.example.com
  tlsSecretName: arka-tls
  annotations:
    nginx.ingress.kubernetes.io/proxy-body-size: "0"
    nginx.ingress.kubernetes.io/proxy-request-buffering: "off"
    nginx.ingress.kubernetes.io/proxy-read-timeout: "600"
    nginx.ingress.kubernetes.io/proxy-send-timeout: "600"

metrics:
  enabled: true
  dedicatedPort: true
  serviceMonitor:
    enabled: false
```

<a id="credential-key-injection"></a>

### 为 `arka` 与 `migrate` 容器注入 `ARKA_CREDENTIAL_KEY`

> **必读**：生产模式下（未设 `ARKA_ENV=development`），`arka migrate` 和 `arka serve` 缺少 `ARKA_CREDENTIAL_KEY` 会默认拒绝启动。由于当前 Helm 模板逐键映射 Secret，安装时请使用下方精简补丁 + post-renderer 将 `ARKA_CREDENTIAL_KEY` 同时注入两个容器（自定义 `ARKA_CREDENTIAL_KEY_ID` 时一并追加）。

保存 `credential-env.patch.yaml`：

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: arka
spec:
  template:
    spec:
      initContainers:
        - name: migrate
          env:
            - name: ARKA_CREDENTIAL_KEY
              valueFrom:
                secretKeyRef:
                  name: arka-runtime
                  key: ARKA_CREDENTIAL_KEY
      containers:
        - name: arka
          env:
            - name: ARKA_CREDENTIAL_KEY
              valueFrom:
                secretKeyRef:
                  name: arka-runtime
                  key: ARKA_CREDENTIAL_KEY
```

在同目录保存 `arka-post-renderer` 并赋予执行权限（`chmod +x arka-post-renderer`）：

```sh
#!/bin/sh
set -eu
patch_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cat >"$stage/rendered.yaml"
cp "$patch_dir/credential-env.patch.yaml" "$stage/credential-env.patch.yaml"
cat >"$stage/kustomization.yaml" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - rendered.yaml
patches:
  - path: credential-env.patch.yaml
YAML
kubectl kustomize "$stage"
```

### 安装与就绪验证

```bash
# 直接从官方 OCI Helm Chart 安装（显式固定版本号）
helm upgrade --install arka oci://ghcr.io/ccsert/charts/arka \
  --version 1.5.0 \
  -n arka \
  -f values-prod.yaml \
  --post-renderer ./arka-post-renderer \
  --wait --timeout 10m

# 确认滚动发布完成并验证 PostgreSQL + S3 实时就绪
kubectl -n arka rollout status deployment/arka
curl -fsS https://registry.example.com/api/v1/ready
```

> **本地源码或离线 Chart 归档安装**：把 `oci://ghcr.io/ccsert/charts/arka --version 1.5.0` 替换为 `./deploy/helm/arka` 或已验签的 `./arka-1.5.0.tgz` 即可。

### 迁移模式、水平扩缩与密钥更新

- **迁移模式（`hook` vs `initContainer`）**：默认 `migration.mode: hook` 在安装/升级前执行独立 Job（排查用 `kubectl -n arka logs job/arka-migrate`）；`migration.mode: initContainer` 在每个 Pod 启动前执行迁移（排查用 `kubectl -n arka logs <pod> -c migrate`），配合上方 Deployment 补丁最省心。PostgreSQL advisory lock 自动保证多副本串行安全。
- **高可用与连接预算**：默认 2 副本并开启 `PodDisruptionBudget`（`maxUnavailable: 1`）与节点打散。开启 `autoscaling.enabled: true` 后，请按最大副本数估算 PostgreSQL `max_connections`，可在 `ARKA_DATABASE_URL` 追加 `pool_max_conns=25` 限制单副本连接上限。
- **外部 Secret 更新**：原地修改 `arka-runtime` 不会触发 Pod 重建，请手动执行 `kubectl -n arka rollout restart deployment/arka`。在线无感轮换 `ARKA_CREDENTIAL_KEY` 见[凭据加密与轮换](security-and-governance.md#credential-rotation)。

---

## 3. 可选：启用 `arka-scanner` 与双阶段漏洞库轮换 CronJob

Helm Chart 内置独立 `arka-scanner`（Syft SBOM + Grype 漏洞扫描）以及可选的 **`scanner.dbUpdater` 双阶段轮换 CronJob**，在不破坏扫描器零外网出口的前提下自动保持离线漏洞库新鲜。

### 双阶段轮换原理

1. `scanner.dbUpdater` CronJob（默认每 12 小时执行 `0 */12 * * *`，强制 `concurrencyPolicy: Forbid`）先将新漏洞库拉取到同 PVC 下的独立暂存目录 `/var/lib/grype/releases/<timestamp>-XXXXXX`，校验 schema、哈希完整性、库龄（`maxDbAgeHours: 96`）以及 `vulnerability.db` 非空。
2. 全部校验通过后，才通过 POSIX 原子重命名（`mv -Tf`）切换 `/var/lib/grype/current` 相对软链。
3. 默认保留 `keepReleases: 2` 个代际（当前 + 上一代），出问题时可秒级回指软链回滚。
4. 与此同时，**`arka-scanner` 主 Pod 始终只读挂载 PVC（`readOnly: true`）**、仅读取 `/var/lib/grype/current`，并附带 **零出站 NetworkPolicy（`egress: []`）**。

### 开启步骤

1. 创建 Arka 与 Scanner 共享的 Bearer Token Secret（键名必须为 `token`，至少 16 位无空白字符）：
   ```bash
   kubectl -n arka create secret generic arka-scanner \
     --from-literal=token="$(openssl rand -hex 24)"
   ```
2. 创建存放漏洞库的 PVC（如 `arka-scanner-grype-db`；当 CronJob 与 Scanner 可能调度到不同节点时请使用 `ReadWriteMany`，且确保 UID/GID `10001` 可写）。
3. 在 `values-prod.yaml` 追加以下配置：

```yaml
networkPolicy:
  enabled: true   # 可选：为 dbUpdater 启用出站策略；Scanner 主 Pod 始终拒绝全部出站

scanner:
  enabled: true
  replicaCount: 1
  image:
    repository: ghcr.io/ccsert/arka-scanner
    tag: ""       # 自动继承 Chart.AppVersion（如 1.5.0）
    digest: ""
    pullPolicy: IfNotPresent
  existingSecret: arka-scanner
  dbExistingClaim: arka-scanner-grype-db
  dbMaxAllowedBuiltAge: "120h"
  workspaceSize: 2Gi
  dbUpdater:
    enabled: true
    schedule: "0 */12 * * *"
    keepReleases: 2
    maxDbAgeHours: 96
    rolloutRestart: false
    dbSource:
      # 最多二选一：内网 Grype listing URL 或带校验和的归档直链（留空则走上游默认源）
      updateURL: ""
      archiveURL: ""
      proxySecretName: ""    # 可选 Secret，包含 HTTPS_PROXY / HTTP_PROXY / NO_PROXY
      caConfigMapName: ""    # 可选 ConfigMap，包含内网镜像站私有 CA（键名 ca.crt）
    networkPolicy:
      # 开启 networkPolicy.enabled 时，仅放行 DNS 与镜像站/代理（开启 rolloutRestart 需额外放行 K8s API）
      egress: []
```

4. 升级 Helm Release 后，立即手动触发一次初始同步 Job，无需干等 12 小时定时窗口：

```bash
kubectl -n arka create job --from=cronjob/arka-scanner-db-updater scanner-db-initial
kubectl -n arka logs -f job/scanner-db-initial
```

<a id="scanner-metrics-scrape"></a>

### 采集 Scanner 漏洞库指标（`/readyz` 503 时仍可抓取）

`arka-scanner` 在 `:8091/metrics` 暴露 Prometheus 指标，且**即使 `/readyz` 因库过期/缺失返回 HTTP 503，`/metrics` 仍稳定返回 HTTP 200**。请通过 Pod 发现抓取（保留 NotReady Pod），并针对 `arka_scanner_db_age_seconds > 345600`（96 小时，早于 Grype 120 小时硬过期阈值）配置提前告警：

```yaml
scrape_configs:
  - job_name: arka-scanner
    kubernetes_sd_configs:
      - role: pod
        namespaces:
          names: [arka]
    relabel_configs:
      - source_labels:
          - __meta_kubernetes_pod_annotation_prometheus_io_scrape
          - __meta_kubernetes_pod_container_name
          - __meta_kubernetes_pod_container_port_number
        regex: 'true;scanner;8091'
        action: keep
      - source_labels: [__meta_kubernetes_pod_annotation_prometheus_io_path]
        target_label: __metrics_path__
```

离线手动搬运漏洞库、5 个 `arka_scanner_db_*` 指标详解及 SBOM 许可证门禁，见[独立扫描器指南](guides/scanner.md)与[安全扫描与许可证合规门禁](security-and-governance.md)。

---

## 4. 使用 Kustomize 部署

Kustomize 基线（`deploy/kustomize/base/`）当前默认镜像为 `ghcr.io/ccsert/arka:1.5.0`，使用 `initContainer` 执行迁移。

1. 预建命名空间 `arka`、包含 `ARKA_CREDENTIAL_KEY` 的 Secret `arka-runtime` 与 TLS Secret `arka-tls`。
2. 编辑 `deploy/kustomize/overlays/prod/configmap.yaml`（设置真实 `ARKA_BASE_URL`、`ARKA_S3_ENDPOINT`、`ARKA_S3_PUBLIC_ENDPOINT`）与 `ingress.yaml`（域名与 TLS），并在 `kustomization.yaml` 的 `patches` 中引入 `credential-env.patch.yaml`。
3. 渲染并应用：

```bash
kubectl kustomize deploy/kustomize/overlays/prod
kubectl apply -k deploy/kustomize/overlays/prod
kubectl -n arka rollout status deployment/arka
kubectl -n arka get hpa arka
```

生产 overlay 默认配置 3–6 副本 HPA 并对 >= 1 MiB 资产开启 302 预签名下载卸载。如需叠加独立扫描器，可引入 `deploy/scanner/kustomize`。

---

## 5. 本地 Kind / k3s 一键开发拓扑（仅限测试）

```bash
helm upgrade --install arka deploy/helm/arka -n arka-dev --create-namespace \
  -f deploy/helm/arka/values-dev.yaml \
  --post-renderer ./arka-post-renderer \
  --wait --timeout 10m
kubectl -n arka-dev port-forward svc/arka 18080:80
```

> `values-dev.yaml` 会拉起使用临时 `emptyDir` 的 PostgreSQL 16 和 RustFS，依赖 Pod 重建即丢失数据，仅用于本地集群联调。

---

## 6. 存储池与零拷贝下载卸载

### S3 / RustFS 与 AWS 工作负载身份（`aws_default`）

- 设置 `ARKA_STORAGE_DRIVER=s3`、`ARKA_S3_ENDPOINT`、`ARKA_S3_BUCKET`、`ARKA_S3_REGION` 和 `ARKA_S3_PATH_STYLE`（RustFS / MinIO 设为 `true`，AWS S3 虚拟主机域名设为 `false`）。
- 使用 EKS IRSA / Pod Identity 免静态密钥时，设置 `ARKA_S3_AUTH_MODE=aws_default`，且**不要**传入 `ARKA_S3_ACCESS_KEY` / `ARKA_S3_SECRET_KEY`。
- **302 预签名卸载**：开启 `presign.enabled: true`（`ARKA_STORAGE_PRESIGN_REDIRECT=true`），将 `storage.s3.publicEndpoint`（`ARKA_S3_PUBLIC_ENDPOINT`）设为客户端可达的 HTTPS 对象存储地址，保留 `storage.s3.endpoint` 走集群内网，并保持存储桶私有。

### Azure Blob 存储池

预先创建私有 Block Blob 容器，可通过 `ARKA_STORAGE_DRIVER=azure_blob` 设为默认池，或运行时通过 CLI 动态新增存储池：

```bash
arkactl pools create azure-prod --driver azure_blob --auth-mode shared_key \
  --account-name mystorageaccount --container arka-blobs --prefix production
arkactl pools test "$POOL_ID"
```

支持 `shared_key`、`sas` 与 `default_credential`（托管身份 / Workload Identity）。详见 [Azure Blob 存储池参考](../guides/azure-blob.md)。

### 本地文件系统与 `X-Accel-Redirect` / `X-Sendfile`

文件系统模式（`storage.driver: fs`）要求 `replicaCount: 1`、关闭 HPA 与预签名，并绑定已有可写 PVC（`storage.fs.existingClaim`）。前置 Nginx / Apache 时，配置 `ARKA_TRUSTED_PROXIES` 并在存储池开启 `X-Accel-Redirect` / `X-Sendfile` 即可实现零拷贝送出，详见[文件系统下载卸载参考](../guides/filesystem-offload.md)。

---

## 7. Ingress、独立 Nginx 反向代理、监控与 OTLP 追踪

- **大文件上传**：Ingress 必须保留 `Prefix /` 使 `/repository/*`、`/v2/*`、`/directory/*`、`/browse/*` 与 `/api/v1/*` 原样透传。ingress-nginx 默认注解已关闭请求体上限（`proxy-body-size: "0"`）与缓冲（`proxy-request-buffering: "off"`）并设为 600s 超时；Traefik 请勿挂载 Buffering 中间件并调大 entrypoint 超时；Gateway API 请核对控制器及外层 CDN/WAF 的单请求体积和超时限制。
- **Prometheus 监控**：安装 Prometheus Operator 后开启 `metrics.serviceMonitor.enabled: true` 并配置匹配标签。默认在独立内网端口 `9090` 暴露 `/metrics`；若需在主端口 `:8080` 以 Bearer Token 保护，设 `metrics.dedicatedPort: false`、`metrics.serviceMonitor.useAuthToken: true` 并在 Secret 中提供 `ARKA_METRICS_AUTH_TOKEN`。可直接导入 `deploy/grafana/arka-dashboard.json`。
- **OTLP 追踪**：设置 `observability.otlpEndpoint`（`OTEL_EXPORTER_OTLP_ENDPOINT`）指向 OTLP/HTTP Collector，Arka 自动追加 `/v1/traces` 并以 `OTEL_SERVICE_NAME`（默认 `arka`）上报。
- **私有上游 CA**：将 PEM 证书包只读挂载并设置 `ARKA_TLS_CA_CERTIFICATES` 指向该路径，使出站代理上游请求信任私有 CA。

### 前置独立 Nginx 反向代理配置要点

如果使用独立 Nginx 在 Arka 前终止 TLS 或做域名反代，建议按以下生产模板配置，避免大文件上传被截断、URI 被二次解码或大静态 JS 文件落盘告警：

```nginx
server {
    listen 443 ssl http2;
    server_name registry.example.com;

    # 关闭 Nginx 请求体体积限制，允许大型 OCI 镜像层、模型权重与制品归档流式上传
    client_max_body_size 0;

    location / {
        # 关键：proxy_pass 末尾不要加斜杠 /，避免 Nginx 规范化重写 URI 破坏 npm @scope%2fpkg 等编码路径
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;

        # 关闭请求与响应落盘缓冲：大文件直通流式传输，同时避免 Console 大体积静态 JS
        # （如 elk-worker / DependencyCanvas / i18n）触发 "buffered to a temporary file" 磁盘告警
        proxy_request_buffering off;
        proxy_buffering off;
        # 如因外层需要保留 proxy_buffering on，请调大内存缓冲区而非使用默认 64k：
        # proxy_buffer_size 128k;
        # proxy_buffers 16 256k;
        # proxy_busy_buffers_size 512k;

        proxy_connect_timeout 30s;
        proxy_read_timeout 600s;
        proxy_send_timeout 600s;

        # 透传外部域名与协议头（确保 ARKA_BASE_URL 与 https://registry.example.com 一致）
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-Host $http_host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Connection "";
    }
}
```

接入独立 Nginx 时的 4 项必查清单：
1. **`proxy_pass` 禁止带尾随斜杠**：写成 `proxy_pass http://127.0.0.1:8080/;` 会导致 Nginx 解码并重拼路径，破坏 npm 作用域包（`@org%2fpkg`）及含特殊字符路径的解析。
2. **关闭缓冲或调大 `proxy_buffers`**：务必配置 `client_max_body_size 0;` 与 `proxy_request_buffering off;`；推荐同时设置 `proxy_buffering off;`（若必须开启缓冲，则将 `proxy_buffers` 调至 ≥ 2–4 MiB），避免大制品下载与 Console 静态 chunk 频繁写入临时目录并产生 `an upstream response is buffered to a temporary file` 日志告警。
3. **完整透传协议头与路由**：不要剥离 `Range`、`If-None-Match`、`X-Arka-Download`（控制台私有同源下载依赖此头）与 `package-type`（OHPM 协议头），且确保 `/api/v1/*`、`/v2/*`、`/repository/*`、`/directory/*`、`/browse/*` 全部透传至 Arka。
4. **对齐 `ARKA_BASE_URL` 与信任代理**：将 `ARKA_BASE_URL` 设为外部 HTTPS 入口地址，确保 OCI 上传握手 `Location`、OIDC 回调和索引元数据中的链接正确；若本地 `fs` 存储池需启用 `X-Accel-Redirect` 零拷贝下载，还需按[文件系统下载卸载参考](../guides/filesystem-offload.md)配置 `ARKA_TRUSTED_PROXIES`。

在仓库根目录可一键校验全部 11 套 Helm 与 Kustomize 渲染输出：

```bash
ARKA_VERIFY_DEPLOY_STRICT=1 ./scripts/verify-deploy.sh
```
