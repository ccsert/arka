# 生产部署与存储架构

生产部署由 Arka 服务、PostgreSQL 16、制品存储和 HTTPS 入口组成。水平扩展时，所有副本使用同一个可写 PostgreSQL 主库和共享 Blob 存储池。可独立部署 `arka-scanner`，扫描节点无需访问数据库或对象存储。[系统架构](../ARCHITECTURE.md) · [安全与治理](security-and-governance.md)

## 二进制与容器

Arka 服务以单个静态 Go 二进制运行。Linux 容器构建使用 `CGO_ENABLED=0`，以非 root 用户运行，并携带 `arkactl` 和管理台静态资源。直接使用 Release 归档时，将 `ARKA_CONSOLE_DIST_DIR` 指向归档中的 `console/dist`。单独运行 `arka migrate` 可提前执行带 PostgreSQL advisory lock 的迁移，`arka serve` 启动时也会迁移。[容器构建](../../Dockerfile) · [发布归档校验](quickstart.md#images-and-upgrades)

在 Secret 管理系统为每个 `serve` 副本和 `migrate` 进程配置同一把稳定的 `ARKA_CREDENTIAL_KEY`，并在部署和备份中保留对应 `ARKA_CREDENTIAL_KEY_ID`（默认 `primary`）。密钥是 32 字节随机值的标准 Base64 或 64 个十六进制字符。服务另需独立的 `ARKA_AUTH_SIGNING_KEY` 和首次初始化使用的强 `ARKA_BOOTSTRAP_ADMIN_PASSWORD`。各副本使用相同的签名密钥。为所有部署显式设置 PostgreSQL DSN、存储参数及对外 HTTPS 根地址。[凭据轮换](security-and-governance.md#credential-rotation)

| 环境变量 | 生产设置 |
| --- | --- |
| `ARKA_DATABASE_URL` | `postgres://arka:<encoded-password>@postgres.example.com:5432/arka?sslmode=verify-full`。将密码中的 URI 特殊字符编码，并通过 `sslrootcert` 或 PostgreSQL 客户端信任链提供私有 CA。 |
| `ARKA_BASE_URL` | 真实客户端可达的根地址，例如 `https://registry.example.com`。OCI Bearer challenge、上传 Location 及包索引链接依赖此地址。 |
| `ARKA_LISTEN_ADDR` | 服务监听地址，默认 `:8080`。将监听端口限制在入口和受信集群网络可达的范围。 |
| `ARKA_STORAGE_DRIVER` | `s3`、`azure_blob` 或 `fs`。根据驱动补齐下文参数。 |
| `ARKA_REPLICA_ID` | 可观测的副本身份，默认取主机名。Kubernetes 模板使用 Pod 名，作为工作节点和调度身份。 |

以容器运行时，先装载存有上述设置和存储配置的私有环境文件，选择已发布且验证过的 tag 或 digest，按部署网络配置端口。示例的 `ARKA_IMAGE` 已由操作者设为目标镜像。

```bash
docker run --rm --env-file /secure/path/arka-runtime.env "$ARKA_IMAGE" migrate
docker run -d --name arka --env-file /secure/path/arka-runtime.env \
  -p 127.0.0.1:18080:8080 "$ARKA_IMAGE"
curl -fsS http://127.0.0.1:18080/api/v1/ready
```

使用 `fs` 时为 `/data/blobs` 挂载可写持久卷，并确认容器用户有写权限。Compose 的 Quickstart 与 Demo 拓扑适合体验、验收和只读演示，生产应配置外部依赖、持久化、独立密钥和入口 TLS。[Quickstart](quickstart.md)

## Kubernetes 部署

准备 PostgreSQL 实例和私有 S3/RustFS 桶。给 Arka 数据库角色授予迁移和运行所需权限，S3 身份可列出指定桶并读写删除其中对象。从目标 namespace 验证 DNS、TLS 和连通性。生产预建存储桶，将 `ARKA_S3_AUTO_CREATE_BUCKET` 设为 `false`。滚动升级前备份 PostgreSQL 和 Blob 数据，确认新旧副本共存期间的 schema 兼容性。Helm 回滚恢复 Kubernetes 对象，数据库恢复使用单独的备份流程。

```bash
kubectl create namespace arka
kubectl -n arka create secret generic arka-runtime --from-env-file=/secure/path/arka-runtime.env
```

基线模板默认镜像为 `ghcr.io/ccsert/arka:0.5.0`。Helm 可设置 `image.repository`、`image.tag` 或优先使用的 `image.digest`，私有仓库配置 `imagePullSecrets`。Kustomize 在 overlay 中通过 `images` 固定镜像，需要时为 Pod 加 `imagePullSecrets`。迁移容器与服务使用同一发布物。

### 为服务和迁移注入凭据主密钥

当前 Helm 和 Kustomize 模板逐个引用已声明的 Secret 键。生产安装前需给 `arka` 与 `migrate` 容器各补一个 `ARKA_CREDENTIAL_KEY` 引用，即使 `arka-runtime` 已含该键。自定义密钥 ID 时，两处还需注入 `ARKA_CREDENTIAL_KEY_ID`。下面是使用外部 Secret 和 Deployment initContainer 时的 Kustomize strategic merge patch 内容。Helm 使用 `migration.mode: initContainer` 后，可用同一补丁作为 post-renderer 的输入。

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

Helm 默认的 `migration.mode: hook` 在安装与升级前运行 Job。选择此模式时，同样要在集群实际接收的 hook Job 容器中注入该 Secret 引用。成功的 hook Job 会被 Helm 清理。失败时查 `kubectl -n arka logs job/arka-migrate`。使用 initContainer 时查 `kubectl -n arka logs POD -c migrate`。迁移由 PostgreSQL advisory lock 串行化。[Helm 模板](../../deploy/helm/arka/templates/) · [Kustomize 基线](../../deploy/kustomize/base/deployment.yaml)

### Helm

按环境创建 `production-values.yaml`。示例使用外部静态 S3 凭据和 Traefik。Ingress TLS Secret 须位于发布命名空间。将上一节补丁保存为 `credential-env.patch.yaml`。把以下内容保存为同目录下的 `arka-post-renderer`，执行 `chmod +x arka-post-renderer`。通过 `helm template` 配合同一 post-renderer 检查 server 和 initContainer 的 Secret 引用。

```yaml
existingSecret: arka-runtime
migration:
  mode: initContainer
storage:
  s3:
    endpoint: https://s3.internal.example.com
    bucket: arka-blobs
    pathStyle: true
ingress:
  enabled: true
  className: traefik
  host: registry.example.com
  tlsSecretName: arka-tls
  annotations:
    nginx.ingress.kubernetes.io/proxy-body-size: null
    nginx.ingress.kubernetes.io/proxy-request-buffering: null
    nginx.ingress.kubernetes.io/proxy-read-timeout: null
    nginx.ingress.kubernetes.io/proxy-send-timeout: null
```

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

```bash
helm upgrade --install arka deploy/helm/arka -n arka -f production-values.yaml \
  --post-renderer ./arka-post-renderer --wait --timeout 10m
kubectl -n arka rollout status deployment/arka
curl -fsS https://registry.example.com/api/v1/ready
```

Helm 默认两个副本。使用 Resource Metrics API 时可启用 `autoscaling.enabled`。文件系统模式设置 `storage.driver: fs`、`replicaCount: 1`、`storage.fs.existingClaim`，并关闭 HPA 和预签名。若使用 chart 管理 Secret，把 `existingSecret` 置空，在私有 values 中提供 `secret.databaseURL`、`secret.authSigningKey`、`secret.bootstrapAdminPassword`、`secret.s3AccessKey`、`secret.s3SecretKey`。仍需独立管理主密钥和对应引用。Helm 发布记录含传入的 values，应限制访问。外部同名 Secret 更新后，执行 `kubectl -n arka rollout restart deployment/arka` 加载环境变量。已落库的存储池配置需通过存储池管理单独更新。

### Kustomize

以 `deploy/kustomize/overlays/prod/` 为基础维护生产 overlay，在 `configmap.yaml` 配置公开服务地址和内外 S3 端点，在 `ingress.yaml` 同时配置入口主机和 TLS 主机。把主密钥补丁加入该环境的 `patches`，并预建 `arka-runtime` 和 `arka-tls`。用下列命令渲染、应用和读取就绪状态。使用另一个环境路径时，两处都替换为该路径。

```bash
kubectl kustomize deploy/kustomize/overlays/prod
kubectl apply -k deploy/kustomize/overlays/prod
kubectl -n arka rollout status deployment/arka
kubectl -n arka get hpa arka
```

生产 HPA 管理 3 至 6 个副本。initContainer 在每个新 Pod 提供服务前运行迁移。原位编辑 ConfigMap 或 Secret 后，滚动重启以加载环境变量。开发 overlay 使用 `arka-dev` 命名空间和单独的 PostgreSQL、RustFS。Helm 的 `values-dev.yaml` 可部署临时 PostgreSQL 16 与 RustFS，依赖 Pod 重建会丢掉数据。开发模式也需准备主密钥并将补丁中的 Secret 名改为实际管理的 Secret。[开发拓扑与示例](../../deploy/README.md) · [开发 Secret 示例](../../deploy/kustomize/overlays/dev/secret.example.yaml)

本地运行 `./scripts/verify-deploy.sh`，依赖 Python 3、PyYAML、Helm 和 kubectl 或 Kustomize。完整验证共 **11 套渲染**，包括 3 套 Kustomize（base、dev、prod）及 8 套 Helm（默认、开发、initContainer、Ingress 与指标、托管 Secret hook、托管 Secret 轮换、主端口指标和文件系统）。对自定义 overlay 或 post-renderer 的输出再核对镜像、Secret 引用、只读卷、探针与入口。[渲染验证脚本](../../scripts/verify-deploy.sh)

## PostgreSQL 高可用与一致性

PostgreSQL 保存权威元数据和任务。`policy_generations` 记录按作用域递增的版本，用于 RBAC、路由和切换证据等路径的校验或缓存失效。每个存储实例共用一条 PostgreSQL 通知监听连接，接收 `arka_invalidation` 和 `arka_jobs` 的 `LISTEN/NOTIFY` 唤醒信号，重连会重新订阅并触发刷新。作业与版本保存在数据库中，队列轮询和版本回读处理遗漏通知。共享作业可通过 `FOR UPDATE SKIP LOCKED` 被不同副本领取。

将 DSN 指向支持故障切换的写入端点。若在数据库前加连接代理，Arka 连接须支持会话级 `LISTEN` 与 advisory lock。按 HPA 最大副本数计算连接预算，再算上滚动升级 surge、迁移进程、每副本通知连接和运维余量。可以用 DSN 的 `pool_max_conns` 参数为每副本限额，例如 `pool_max_conns=25`。数据库 HA 仍需按 PostgreSQL 部署方案验证主库切换、连接恢复和任务重新领取。[规模与性能](../PERFORMANCE.md) · [通知实现](../../internal/store/postgres/invalidation.go)

## S3、RustFS 与 AWS 工作负载身份

- 设置 `ARKA_STORAGE_DRIVER=s3`、`ARKA_S3_ENDPOINT`、`ARKA_S3_BUCKET`、`ARKA_S3_REGION`。用 `ARKA_S3_PATH_STYLE` 匹配供应商寻址方式。RustFS 通常使用 path style。
- `ARKA_S3_AUTH_MODE=static` 使用 `ARKA_S3_ACCESS_KEY` 和 `ARKA_S3_SECRET_KEY`。`ARKA_S3_AUTH_MODE=aws_default` 使用 AWS SDK 默认凭据链，禁止同时提供 Arka 静态键。基于 IRSA 的 Pod 使用关联 IAM 角色与 Web Identity，基于 EKS Pod Identity 的 Pod 使用关联 ServiceAccount 和容器凭据提供方。给身份只授予目标桶所需权限，并从实际 Pod 运行存储池连接测试。已有存储池用 `authMode` 管理。使用基线 Kubernetes S3 模板时，须通过 overlay 或 post-renderer 设置 `ARKA_S3_AUTH_MODE=aws_default`，移除 server 容器中两项静态键的环境引用，并按所选平台配置 ServiceAccount。
- 开启 `ARKA_STORAGE_PRESIGN_REDIRECT=true`（Helm `presign.enabled`），配置 `ARKA_STORAGE_PRESIGN_TTL` 和 `ARKA_STORAGE_PRESIGN_MIN_BYTES`（Helm `presign.ttl`、`presign.minBytes`）。以 `ARKA_S3_PUBLIC_ENDPOINT`（Helm `storage.s3.publicEndpoint`）提供客户端可达的 HTTPS 对象存储端点，保留原有集群内 `ARKA_S3_ENDPOINT`。带签名的 host、路径和查询参数应原样通过反向代理，桶继续保持私有。
- 通过一次受权下载验证符合条件的响应返回 302，跟随重定向后比对原始字节或 SHA-256。Kustomize prod 的起始阈值为 1 MiB，Helm 默认关闭。临时 AWS 凭据的预签名时长受剩余有效期约束，签名会包含会话 Token。测量 302、跟随下载和普通 Arka 数据路径的成功率。[S3 签名实现](../../internal/storage/s3/store.go)

## Azure Blob 存储池

预建私有 Block Blob 容器。制品保存到 `<prefix>/blobs/<shard>/<shard>/<sha256>`。连接测试会在 `.arka-health/` 下写入、读取并删除小对象。初始默认池用 `ARKA_STORAGE_DRIVER=azure_blob`，设置 `ARKA_AZURE_ACCOUNT_NAME`、`ARKA_AZURE_CONTAINER`，按需设置 `ARKA_AZURE_AUTH_MODE`、`ARKA_AZURE_ENDPOINT` 与 `ARKA_AZURE_PREFIX`。基线 Helm 的默认存储选项为 `fs` 和 `s3`，使用 Azure 默认池时需要适配部署清单，也可添加 Azure 作为独立存储池。

| `authMode` | 配置 |
| --- | --- |
| `shared_key`（默认） | 使用 `ARKA_AZURE_ACCOUNT_KEY`。通过 `arkactl pools update "$POOL_ID" --replace-azure-key` 读取替换值。 |
| `sas` | 使用 `ARKA_AZURE_SAS_TOKEN`，为容器授予 read、write、create、delete。用 `--replace-azure-sas` 轮换，切换认证模式时同时设置 `--auth-mode sas`。 |
| `default_credential` | 使用 Azure 默认凭据链，给工作负载身份分配该容器的 Blob Data 权限。 |

```bash
arkactl pools create artifacts --driver azure_blob --auth-mode shared_key \
  --account-name mystorageaccount --container arka-blobs --prefix production
arkactl pools test "$POOL_ID"
```

`--endpoint` 为 Azure 账户服务 URL，Azurite 可包含账户路径。明文 HTTP 仅用于回环 Azurite 与 shared key 或 SAS。满足预签名策略的 shared-key 池可在客户端可达的 HTTPS 地址签发短期只读单对象 SAS。Range 请求以及 SAS、默认身份池的下载继续由 Arka 提供。[Azure Blob 技术参考](../guides/azure-blob.md)

## 文件系统与反向代理零拷贝下载

单副本可用 `ARKA_STORAGE_DRIVER=fs` 和 `ARKA_STORAGE_FS_ROOT` 指定本地持久卷。把同一个池目录以只读方式挂载到代理，限制代理网络来源，并在各 Arka 副本配置实际直连代理地址到 `ARKA_TRUSTED_PROXIES`。卸载根据直连对端地址判断，转发头无法开启卸载。启用池设置后，认证通过且符合下载策略的完整 GET 可由代理用 sendfile 服务。显式 inline、HEAD、Range、匿名和直连请求走普通 Arka 响应，卸载响应使用 `Cache-Control: private, no-store`。

```bash
arkactl pools update "$POOL_ID" --fs-accel-enabled \
  --fs-accel-header X-Accel-Redirect --fs-accel-prefix /internal-blobs
```

```nginx
server {
    listen 443 ssl;
    # 配置 registry 域名的 TLS 证书。

    location / {
        proxy_pass http://arka:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_cache off;
    }

    location ^~ /internal-blobs/ {
        internal;
        alias /mnt/arka-blobs/;
        disable_symlinks on from=/mnt/arka-blobs/;
        sendfile on;
        etag off;
        add_header ETag $upstream_http_etag;
        add_header X-Content-Type-Options nosniff always;
        add_header X-Frame-Options DENY always;
        add_header Content-Security-Policy "default-src 'none'; sandbox; frame-ancestors 'none'" always;
    }
}
```

各池前缀唯一，`alias` 对准相应池根目录。内部路径使用摘要分片目录，Nginx 内部跳转保留内容类型与附件语义，并恢复 Arka 的 ETag。Arka 默认仅文件所有者可访问 Blob，需让 Nginx worker 使用该身份或通过 ACL 获得读取权限。Apache 可使用 `mod_xsendfile`，选 `X-Sendfile` 并清空 `fsAccelPrefix`，把 `XSendFilePath` 指向规范化池根目录。Apache 和 Arka 挂载同一绝对路径，文件目录放在公开文档根目录之外。[文件系统卸载技术参考](../guides/filesystem-offload.md)

## 入口 TLS、私有 CA 与资源规格

- 对外入口使用 HTTPS，Ingress 保留 `Prefix /`，让 `/repository/`、`/v2/` 与管理路径原样到达 Arka。ingress-nginx 可用 `proxy-body-size: "0"` 和 `proxy-request-buffering: "off"` 放开入口体积限制并流式转发，示例读写超时 600 秒。Traefik 不挂接 Buffering 中间件，并按最大文件和最慢链路调整超时。Gateway API 的 `HTTPRoute` 指向 Service 80 端口，在控制器、外层 CDN/WAF 和代理统一校验限额及超时。[入口配置](../../deploy/README.md)
- `ARKA_TRUSTED_PROXIES` 接收逗号分隔的 IP 或 CIDR，只包含受控代理的直连地址。保证代理对转发头进行可信处理。需要自定义登录限流或 HSTS 时配置 `ARKA_LOGIN_RATE_LIMIT_PER_MINUTE`（默认 20）与 `ARKA_HSTS_ENABLED`（默认 `false`）。
- 出站代理所访问的 HTTPS 包上游若使用私有 CA，将 PEM 只读挂载，并设置 `ARKA_TLS_CA_CERTIFICATES` 为该文件路径。Arka 在服务启动时校验 PEM，将其追加到该出站传输的系统根集合。文件缺失、空白或证书无效时启动失败。此变量用于包上游出站传输，各自验证 PostgreSQL、存储端点、身份提供方及原生客户端的信任链。
- Arka 的 Helm 缺省请求为 `250m / 256Mi`、上限 `2 CPU / 1Gi`。Kustomize prod 为 `500m / 512Mi`、上限 `2 CPU / 2Gi`。可作为起点，按并发上传、索引生成、队列深度和运行峰值调整。Helm Scanner 默认请求 `500m / 512Mi`、上限 `2 CPU / 4Gi`，工作目录默认 2 GiB，tmpfs 使用量计入内存预算。[资源默认值](../../deploy/helm/arka/values.yaml)
- Prometheus Operator 可设置 `metrics.serviceMonitor.enabled` 和选择标签，默认抓取内部的 `metrics` 端口 9090。要在主 HTTP listener 使用 Bearer Token，将 `metrics.dedicatedPort=false`，注入 `ARKA_METRICS_AUTH_TOKEN` 并打开 `metrics.serviceMonitor.useAuthToken`。OTLP/HTTP 设置 `observability.otlpEndpoint` 或 `OTEL_EXPORTER_OTLP_ENDPOINT`，路径为 `/v1/traces`，服务名用 `OTEL_SERVICE_NAME`。[运维指标](operations-and-cli.md)
