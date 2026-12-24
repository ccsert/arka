# 常见安装与排障 FAQ

汇总新手研发与运维工程师在首次安装、Kubernetes 发布、对象存储对接、Scanner 启用和大文件上传时最常遇到的报错与排查方案。

---

## 1. 启动直接报错：`ARKA_CREDENTIAL_KEY is required`

**现象**：运行 `arka serve` 或 `arka migrate` 立即退出，提示：
`ARKA_CREDENTIAL_KEY is required (set ARKA_ENV=development only for a local installation)`

**原因**：Arka 使用 AES-256-GCM 加密保存在 PostgreSQL 中的可恢复密钥（上游代理密码、S3/Azure 存储池密钥、LDAP/OIDC 密钥、迁移源凭据等）。只要未显式设置 `ARKA_ENV=development`，缺少主密钥时服务会按 Fail-Closed 原则拒绝启动。

**解决**：
1. 生成一把严格 32 字节的随机密钥：`openssl rand -hex 32`（64 位十六进制）或 `openssl rand -base64 32`（标准 Base64）。
2. 确保 **`arka migrate` 与全部 `arka serve` 副本拿到完全相同的 `ARKA_CREDENTIAL_KEY`**（以及 `ARKA_CREDENTIAL_KEY_ID`，默认 `primary`）。
3. Kubernetes（Helm/Kustomize）部署时，因当前基线模板未默认声明 `ARKA_CREDENTIAL_KEY`，务必按[生产部署指南](deployment.md#credential-key-injection)通过 post-renderer 或 Kustomize patch 同时注入到 `migrate` 和 `arka` 容器。
4. **独立备份**：请把此密钥存在密钥管理系统中，切勿与数据库 dump 混放在同一处，也切勿丢失。

---

## 2. PostgreSQL 16 连接、权限或连接池报错

**现象**：
- `arka migrate` 执行建表/索引失败；
- 多副本策略刷新延迟，或日志频繁出现 `LISTEN` 断开；
- 启动报 DSN 解析失败。

**排查与修复**：
- **PostgreSQL 版本与权限**：必须使用 **PostgreSQL 16**，并赋予 `arka` 角色目标数据库的所有者或建表/建索引权限，以便运行内嵌迁移 `0001`–`0021`。
- **禁用 PgBouncer transaction pooling**：Arka 依赖会话级 `pg_advisory_lock`（迁移与调度锁）及 `LISTEN/NOTIFY`（`arka_invalidation`、`arka_jobs`），请直连 PostgreSQL 或使用 session 模式代理。
- **密码特殊字符转义**：若密码包含 `@`、`:`、`/`、`?`、`#`、`%`，放入 `ARKA_DATABASE_URL` 前必须做 URL 编码。
- **HPA 连接数预算**：可在 DSN 中附加 `?sslmode=verify-full&pool_max_conns=25`，确保 `maxReplicas * pool_max_conns + 迁移 + 运维余量 < max_connections`。

---

## 3. 二进制部署打开网页报 404 或空白

**现象**：`curl http://127.0.0.1:8080/api/v1/health` 返回 200，但浏览器访问 `/` 或 `/login` 返回 404。

**原因**：直接运行 Release 压缩包内的 `bin/arka` 时，`ARKA_CONSOLE_DIST_DIR` 默认为空（纯 API 模式）。容器镜像已在 `Dockerfile` 中预设 `/app/console/dist`，而二进制部署需要手动指定。

**解决**：设置环境变量指向归档解压出的 `console/dist` 目录：

```bash
export ARKA_CONSOLE_DIST_DIR="/opt/arka/console/dist"
```

---

## 4. S3 / MinIO / RustFS 对接报错（域名解析、`NoSuchBucket`、302 预签名失效）

**现象**：
- 报错 `lookup arka-blobs.s3.internal.example.com: no such host`；
- `/api/v1/ready` 显示存储不健康（`NoSuchBucket` 或 `403 AccessDenied`）；
- 开启 302 预签名后，客户端跳转到内网不可达地址或报 `SignatureDoesNotMatch`。

**排查与修复**：
- **Path Style 寻址**：对接 **RustFS、MinIO、Ceph RGW** 等未配泛域名解析的对象存储时，务必保持 `ARKA_S3_PATH_STYLE=true`（Helm `storage.s3.pathStyle: true`）；对接 AWS S3 虚拟主机域名时设为 `false`。
- **提前建桶**：Helm 生产模板默认 `storage.s3.autoCreateBucket: false`，请提前创建桶并授予列举、读取、写入、删除和分片上传权限。
- **302 预签名内外网分离**：开启 `ARKA_STORAGE_PRESIGN_REDIRECT=true` 时，必须把 `ARKA_S3_PUBLIC_ENDPOINT`（Helm `storage.s3.publicEndpoint`）设为**客户端可达的 HTTPS 对象存储域名**，`ARKA_S3_ENDPOINT` 继续走集群内网，且反向代理必须原样透传带签名的 `Host`、路径与查询参数。
- **AWS IAM 角色（`aws_default`）**：使用 `ARKA_S3_AUTH_MODE=aws_default` 时，**不得**同时传递 `ARKA_S3_ACCESS_KEY` 与 `ARKA_S3_SECRET_KEY`，否则启动直接校验失败。

---

## 5. `arka-scanner` 的 `/readyz` 返回 HTTP 503

**现象**：Scanner Pod 一直处于 `NotReady`，访问 `:8091/readyz` 返回 503，或扫描任务报错 `scanner toolchain or vulnerability database is unavailable`。

**排查**：读取 `GET http://<scanner-pod>:8091/healthz` 的 JSON 返回体和 `:8091/metrics`（**即使 `/readyz` 返回 503，`/metrics` 仍返回 HTTP 200**）：

| `/healthz` 的 `reason` 或 `arka_scanner_db_status` | 常见原因 | 修复方案 |
| :--- | :--- | :--- |
| `vulnerability database missing`（`state="missing"`） | PVC 为空，或开启 `dbUpdater` 后尚未生成 `current` 软链 | 手动触发一次初始轮换 Job：`kubectl -n arka create job --from=cronjob/<updater> scanner-db-initial` |
| `vulnerability database expired`（`state="expired"`） | 漏洞库构建时间超过 `GRYPE_DB_MAX_ALLOWED_BUILT_AGE`（默认 `120h`） | 检查 `dbUpdater` CronJob 日志、出站 NetworkPolicy 与镜像站连通性；查看 `arka_scanner_db_age_seconds` |
| `offline database archive import failed`（`state="error"`） | `ARKA_SCANNER_GRYPE_DB_ARCHIVE_SHA256` 校验不匹配，或 `ARKA_SCANNER_GRYPE_DB_DIR` 不可写 | 核对小写 SHA-256 哈希，确保启动导入目录可写 |
| `scanner filesystem unavailable or full` | `/tmp` tmpfs 写满或低于 `ARKA_SCANNER_MIN_FREE_BYTES` | 调大 `scanner.workspaceSize` 与容器内存上限（tmpfs 计入 Pod 内存配额） |
| Arka 侧报 HTTP `401` | Arka 与 Scanner 的 `ARKA_SCANNER_TOKEN` 不一致或不足 16 字符 | 确保两边引用同一 Secret 令牌（至少 16 位无空白字符） |

> **探针区分提醒**：Arka 主服务探针是 `:8080` 的 `/api/v1/health` 与 `/api/v1/ready`；`/healthz` 与 `/readyz` 属于 `:8091` 的 `arka-scanner`。

---

## 6. 大文件上传报 413、504 或连接中断

**现象**：小文件正常，上传大型 OCI 镜像层、`.whl`、`.jar` 或大模型权重时出现 `413 Request Entity Too Large`、`504 Gateway Timeout` 或流中断。

**排查与修复**：
- **Arka 默认单请求上限**：单次 HTTP 请求体默认上限为 512 MiB（OCI 分片上传与 S3 分片上传均支持流式处理）。
- **Ingress NGINX**：确认保留 Helm Chart 默认注解：
  ```yaml
  nginx.ingress.kubernetes.io/proxy-body-size: "0"
  nginx.ingress.kubernetes.io/proxy-request-buffering: "off"
  nginx.ingress.kubernetes.io/proxy-read-timeout: "600"
  nginx.ingress.kubernetes.io/proxy-send-timeout: "600"
  ```
- **独立 Nginx 反代**：配置 `client_max_body_size 0;`、`proxy_request_buffering off;`、`proxy_buffering off;`（或调大 `proxy_buffers` 以避免大体积 Console JS chunk 和制品流触发 `buffered to a temporary file` 临时文件落盘告警）、`proxy_read_timeout 600s;`、`proxy_send_timeout 600s;`，并确保 `proxy_pass` 末尾不带 `/`。完整模板见[前置独立 Nginx 反向代理配置要点](deployment.md#前置独立-nginx-反向代理配置要点)。
- **Traefik / Gateway API / 云 LB / WAF**：不要挂接 Buffering 中间件，调大 entrypoint 读写超时，并检查外层 CDN/WAF 的请求体上限。
- **核对 `ARKA_BASE_URL`**：若 OCI 上传握手返回的 `Location` 是 `http://` 或 `localhost`，请将 `ARKA_BASE_URL` 改为真实对外 `https://` 域名。

---

## 7. 许可证合规门禁误拦截或显示 `unknown`

**现象**：仓库设为 `enforce` 后出现意外 `HTTP 403`，或资产许可证判定为 `unknown`。

**排查**：
- **务必先开 `audit` 灰度观测**：先通过 `--mode audit` 观察 `arkactl security licenses summary "$REPO_ID" --json`（或管理台「**仓库 → 安全与合规 → 许可证**」），确认零误报后再切 `enforce`。
- **需具备扫描器 SBOM 证据**：许可证判定依赖 `arka-scanner` 生成的摘要绑定 SBOM。确认仓库已开启 `scanOnPublish: true` 且 `scannerExecution: sidecar`（或简写 `scannerDriver: sidecar`），并已完成扫描。
- **双许可 `OR` 不会误杀**：`MIT OR GPL-3.0-only` 在允许 `MIT`（或仅拒绝 `GPL-3.0-only`）时会**放行**，因为使用方可以合法选择 `MIT` 分支；而 `MIT AND GPL-3.0-only` 在拒绝 `GPL-3.0-only` 时会被阻断。
- **未知许可证处理**：`NONE`、`NOASSERTION`、空值或无法解析的表达式由 `blockUnknownLicense`（`--block-unknown`）开关控制，灰度初期建议保持 `false`。
- **超大规模仓库（10 万+ 资产）**：`GET /api/v1/repositories/{id}/security/license-compliance` 会在一致性只读快照中按每批 100 条资产聚合许可证证据；若开启全量外部漏洞扫描且单仓资产规模超过十万级，建议在低峰期通过 `arkactl security licenses summary "$REPO_ID" --json` 或分段巡检执行。

---

## 8. `arkactl` 连错地址或认证失败

**现象**：执行 `arkactl` 时意外连向 `http://localhost:8080` 或报 `401`。

**排查**：核对 `arkactl` 的配置生效优先级（从高到低）：
1. 命令行标志 `--url` / `--token`
2. 环境变量 `ARKA_URL` / `ARKA_TOKEN`
3. `~/.config/arka/config.json` 中选中的 profile（`--profile <名称>` → `defaultProfile` → `default`）
4. 默认回退 `http://localhost:8080`

随时运行以下命令核对当前生效的服务地址与身份：

```bash
arkactl auth whoami --json
```
