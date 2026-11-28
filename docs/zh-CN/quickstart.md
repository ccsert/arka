# 安装与快速开始

先根据你的实际场景选对安装路径，再按对应步骤执行。不要把 Docker Compose 体验、单机二进制部署、Kubernetes Helm 生产部署和仅装客户端混在一起——下面四条路径彼此独立、均可照步骤直接跑通。

## 安装方式决策矩阵

| 路径 | 适用场景 | 前置依赖 | 预计耗时 | 直达章节 |
| :--- | :--- | :--- | :--- | :--- |
| **路径 A · 本机 3 分钟快速体验（Docker Compose）** | 本机试用管理台、建第一个仓库并验证推拉包 | Docker Engine + Compose v2.17+、`curl` | ~3 分钟 | [路径 A](#path-a) |
| **路径 B · 单机 / 虚拟机部署（二进制 + PG 16）** | 无 Kubernetes 的 Linux / macOS 独立主机或 VM | PostgreSQL 16、Release 压缩包、`openssl` | ~10 分钟 | [路径 B](#path-b) |
| **路径 C · 生产 Kubernetes 部署（OCI Helm Chart）** | 多副本高可用、外置 PostgreSQL 16 + S3/Azure + Ingress TLS + 可选扫描器 | Kubernetes 1.23+、Helm 3.8+、外置 PG 16 与 S3 | ~15 分钟 | [生产 Kubernetes 部署指南](deployment.md) |
| **路径 D · 仅安装客户端 `arkactl`** | 研发本机或 CI 节点连接已有 Arka 服务（Linux / macOS / Windows） | `arkactl` 独立归档 | ~2 分钟 | [路径 D](#path-d) |

> **关于 Pre-release 与 `latest` 标签**：Arka 发布双架构（`linux/amd64` + `linux/arm64`）容器镜像 `ghcr.io/ccsert/arka:<version>` 和 `ghcr.io/ccsert/arka-scanner:<version>`，以及 OCI Helm Chart `oci://ghcr.io/ccsert/charts/arka`。**`-rc.*` 预发布版本（例如 `v1.0.0-rc.1`）绝不会移动 `:latest` 标签**，请务必显式固定版本号（如 `1.0.0-rc.1`）或不可变 `@sha256:...` 摘要。详见[发行版验签与离线部署指南](release-verification.md)。

---

<a id="path-a"></a>

## 路径 A · 本机 3 分钟快速体验（Docker Compose）

本路径通过 `docker-compose.quickstart.yml` 一键拉起 PostgreSQL 16、RustFS（兼容 S3 的对象存储）、自动建桶任务以及内嵌 React 19 管理台的 Arka，仅绑定本机回环地址 `127.0.0.1:18080`。

### 1. 一条命令启动并自动验收

在仓库根目录执行：

```bash
# 方式 1：直接使用已发布的双架构镜像（-rc.* 不会更新 :latest，请显式指定版本）
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.1 ./scripts/quickstart.sh --verify

# 方式 2：直接从本地源码构建并启动（无需拉取 GHCR）
./scripts/quickstart.sh --build --verify
```

`--verify` 会等待 `GET /api/v1/health` 就绪，自动创建 `quickstart-raw` Hosted 仓库、上传 `hello.txt`、再下载并逐字节比对校验。

### 2. 登录管理台

- **管理台地址**：`http://127.0.0.1:18080/login`
- **匿名公开门户**：`http://127.0.0.1:18080/public`（默认新建仓库未开启匿名读，因此门户可能为空）
- **初始管理员**：`admin` / `arka-admin-dev`（如需自定义，在**首次启动前**设置 `ARKA_BOOTSTRAP_ADMIN_USER` 与 `ARKA_BOOTSTRAP_ADMIN_PASSWORD`）

### 3. 建第一个仓库并完成推拉验证

你可以在管理台「**仓库 → 新建仓库**」创建，也可以直接用 `curl` 操作：

```bash
BASE="http://127.0.0.1:18080"
AUTH="admin:arka-admin-dev"

# 1. 创建一个 Raw Hosted 仓库
curl -fsS -u "$AUTH" -H 'Content-Type: application/json' \
  -d '{"name":"my-raw","format":"raw","type":"hosted"}' \
  "$BASE/api/v1/repositories"

# 2. 向数据面路径（/repository/<仓库名>/<文件相对路径>）上传文件
printf 'hello from Arka\n' > hello.txt
curl -fsS -u "$AUTH" -T ./hello.txt "$BASE/repository/my-raw/demo/hello.txt"

# 3. 下载回本地并校验字节完全一致
curl -fsS -u "$AUTH" "$BASE/repository/my-raw/demo/hello.txt" -o fetched.txt
cmp hello.txt fetched.txt && echo "推拉验证通过！"
```

> **CI 接入建议**：不要把管理员密码写进 CI 脚本。请在管理台「**访问管理（`/access`）**」为服务账号签发带过期时间的 `arkat_*` API Token 作为 HTTP Basic 密码，发布端授 Hosted `write` 权限，消费端授 `read` 权限。

### 4. 停止、重启与清理

```bash
# 停止容器但保留 PostgreSQL、RustFS 与本地密钥卷
./scripts/quickstart.sh --stop

# 下次直接恢复启动（数据与凭据保留）
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.1 ./scripts/quickstart.sh

# 彻底删除 Quickstart 容器、网络与全部数据卷
./scripts/quickstart.sh --clean
```

常用覆盖变量：
- `ARKA_PORT`：本机监听端口（默认 `18080`）。
- `ARKA_QUICKSTART_PROJECT`：Compose 项目名（默认 `arka-quickstart`），多实例并行时请分别指定不同的项目名和端口。
- `ARKA_IMAGE`：指定 Arka 服务端镜像标签或 `@sha256:...` 摘要。

> **为什么 Quickstart 没让你填 `ARKA_CREDENTIAL_KEY`？** 因为 `docker-compose.quickstart.yml` 设置了 `ARKA_ENV=development`，首次启动会自动在 `identity` 卷中生成 32 字节凭据加密主密钥（`/data/config/arka/credential.key`）和签名密钥（`/data/signing-key`）。**生产环境严禁开启 `ARKA_ENV=development`**，必须显式提供 `ARKA_CREDENTIAL_KEY`，见下文路径 B。

---

<a id="path-b"></a>

## 路径 B · 单机 / 虚拟机部署（二进制 + PostgreSQL 16）

适用于没有 Kubernetes 的 Linux / macOS 物理机或虚拟机（例如用 `systemd` 托管）。

### 1. 下载并校验服务端 Release 归档

服务端归档 `arka-<tag>-<os>-<arch>.tar.gz` 提供 `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64` 四个目标，解压后包含 `bin/arka`、`bin/arkactl`、`console/dist/` 与 `BUILDINFO`。

```bash
VERSION="v1.0.0-rc.1"
OS="linux"      # linux 或 darwin
ARCH="amd64"    # amd64 或 arm64
REPO="https://github.com/ccsert/arka/releases/download/${VERSION}"

mkdir -p arka-install && cd arka-install
curl -fsSLO "${REPO}/arka-${VERSION}-${OS}-${ARCH}.tar.gz"
curl -fsSLO "${REPO}/SHA256SUMS.txt"

# 校验 SHA-256（macOS 请使用 shasum -a 256 -c --ignore-missing SHA256SUMS.txt）
sha256sum -c --ignore-missing SHA256SUMS.txt

tar xzf "arka-${VERSION}-${OS}-${ARCH}.tar.gz"
./bin/arka --version
```

如需验证 Cosign Keyless 签名或在断网内网完成离线验签，见[发行版验签与离线部署指南](release-verification.md)。

### 2. 准备 PostgreSQL 16

Arka 要求 **PostgreSQL 16**（内置 `0001`–`0021` 顺序 SQL 迁移，由 `pg_advisory_lock` 自动串行保护）。

```sql
CREATE ROLE arka WITH LOGIN PASSWORD 'REPLACE_WITH_STRONG_DB_PASSWORD';
CREATE DATABASE arka OWNER arka;
```

> **连接池避坑提醒**：Arka 依赖会话级 `LISTEN/NOTIFY` 与 `pg_advisory_lock`。请将 `ARKA_DATABASE_URL` 直接指向 PostgreSQL（或 session 模式代理），**不要在 Arka 前面使用 PgBouncer transaction pooling 模式**。

### 3. 配置环境变量（必填项、生成命令与避坑点）

创建受保护的环境文件（例如 `/etc/arka/arka.env`，权限 `chmod 600`）：

```bash
# 生成两把彼此独立的高熵密钥并存入密钥管理系统
openssl rand -hex 32   # -> ARKA_CREDENTIAL_KEY（必须严格 32 字节：64 位 hex 或标准 Base64）
openssl rand -hex 32   # -> ARKA_AUTH_SIGNING_KEY（会话与 OCI Bearer Token HMAC 密钥）
```

| 环境变量 | 是否必填 | 默认值 | 含义与避坑说明 |
| :--- | :---: | :--- | :--- |
| `ARKA_DATABASE_URL` | **必填** | `postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable` | PostgreSQL 16 连接串，如 `postgres://arka:<URL编码密码>@pg.example.com:5432/arka?sslmode=verify-full`。密码含 `@`/`/`/`:`/`%` 时必须 URL 编码。 |
| `ARKA_CREDENTIAL_KEY` | **生产必填** | *(空 — 启动直接报错退出)* | 保护数据库内上游密码、存储池密钥、OIDC/LDAP 密钥的 AES-256-GCM 主密钥。只要未设 `ARKA_ENV=development`，**`arka migrate` 和 `arka serve` 都必须传入同一把 32 字节密钥**，且需与数据库备份分离保管。 |
| `ARKA_AUTH_SIGNING_KEY` | **生产必填** | `arka-dev-signing-key-...` | 签发浏览器会话（`arka1.*`）与短期 OCI Bearer Token 的 HMAC 密钥。默认值为不安全开发串，生产务必用 `openssl rand -hex 32` 替换，多副本保持一致。 |
| `ARKA_BOOTSTRAP_ADMIN_PASSWORD` | **首次必填** | `arka-admin-dev` | 初始管理员（默认 `ARKA_BOOTSTRAP_ADMIN_USER=admin`）的首次初始化密码。数据库已存在该账号后不会覆盖，后续请在 Arka 内改密。 |
| `ARKA_BASE_URL` | **生产必填** | `http://localhost:8080` | 客户端访问的完整 HTTPS 根地址，如 `https://registry.example.com`（不带末尾 `/`）。OCI `WWW-Authenticate`、上传 `Location` 与包索引链接全部依赖此值。 |
| `ARKA_CONSOLE_DIST_DIR` | 强烈建议 | *(空 — 仅提供 API)* | 解压归档直接运行时必须指向 `/opt/arka/console/dist`，否则打开网页不会展示管理台。容器镜像默认已设为 `/app/console/dist`。 |
| `ARKA_LISTEN_ADDR` | 可选 | `:8080` | 服务端监听地址，前置 Nginx/Caddy/Traefik 时建议设为 `127.0.0.1:8080`。 |
| `ARKA_STORAGE_DRIVER` | 可选 | `fs` | `fs`（单机本地盘）、`s3`（AWS S3 / RustFS / MinIO）或 `azure_blob`。 |
| `ARKA_STORAGE_FS_ROOT` | `fs` 时使用 | `.arka-data/blobs` | 本地 Blob 根目录（如 `/var/lib/arka/blobs`），确保运行用户可读写。 |
| `ARKA_S3_ENDPOINT` | `s3` 时必填 | *(空)* | S3 API 端点，如 `https://s3.internal.example.com`。 |
| `ARKA_S3_BUCKET` | `s3` 时使用 | `arka-blobs` | 对象存储桶名。生产建议预先建桶并设 `ARKA_S3_AUTO_CREATE_BUCKET=false`。 |
| `ARKA_S3_REGION` | `s3` 时使用 | `us-east-1` | S3 区域名。 |
| `ARKA_S3_PATH_STYLE` | `s3` 时使用 | `true` | RustFS / MinIO / Ceph 保持 `true`；AWS S3 虚拟主机域名模式设为 `false`。 |
| `ARKA_S3_AUTH_MODE` | `s3` 时使用 | `static` | `static`（配 `ARKA_S3_ACCESS_KEY` + `ARKA_S3_SECRET_KEY`）或 `aws_default`（使用 IAM 角色/IRSA，不可同时传静态键）。 |
| `ARKA_TRUSTED_PROXIES` | 反代前置时 | *(空)* | 逗号分隔的直连反向代理 IP/CIDR（如 `127.0.0.1,10.0.0.0/8`），用于安全识别真实客户端 IP 及文件系统卸载。 |
| `ARKA_METRICS_LISTEN_ADDR` | 可选 | *(空 — 复用主端口)* | 如设为 `127.0.0.1:9090`，将 Prometheus `/metrics` 隔离到内网独立端口。 |
| `ARKA_TLS_CA_CERTIFICATES` | 私有 CA 时 | *(空)* | 指向 PEM 证书捆绑包路径，追加到出站代理上游 HTTPS 信任链。 |

### 4. 执行迁移、启动服务并检查健康

```bash
set -a
source /etc/arka/arka.env
set +a

# 1. 显式执行数据库迁移（幂等且受 advisory lock 保护）
./bin/arka migrate

# 2. 启动 Arka 服务
./bin/arka serve
```

在另一个终端验证进程健康与实时依赖就绪：

```bash
# 存活检查（返回状态与构建版本）
curl -fsS http://127.0.0.1:8080/api/v1/health

# 就绪检查（实时探测 PostgreSQL 与默认 BlobStore 连通性）
curl -fsS http://127.0.0.1:8080/api/v1/ready
```

> **探针路径区分提醒**：Arka 主服务的健康与就绪端点是 **`/api/v1/health`** 和 **`/api/v1/ready`**；而 **`/healthz`** 与 **`/readyz`** 属于独立部署的 **`arka-scanner`**（默认端口 `:8091`）。

---

## 路径 C · 生产 Kubernetes 部署（OCI Helm Chart）

生产多副本高可用请直接使用已发布的 OCI Helm Chart（`oci://ghcr.io/ccsert/charts/arka`），接入外置 PostgreSQL 16、S3/RustFS/Azure Blob、HTTPS Ingress，并按需开启 `arka-scanner` 与 `scanner.dbUpdater` 双阶段漏洞库轮换。

请直接阅读完整的[生产 Kubernetes 与存储部署指南](deployment.md)（内含可直接复制的最小 `values-prod.yaml`、`ARKA_CREDENTIAL_KEY` 注入模板、大文件上传反代调优与扫描器配置）。

---

<a id="path-d"></a>

## 路径 D · 仅安装客户端 `arkactl`

研发本机或 CI/CD 节点只需下载独立的 `arkactl` 轻量归档（不含服务端二进制和管理台静态资源）。

### Linux / macOS

```bash
VERSION="v1.0.0-rc.1"
OS="darwin"     # linux 或 darwin
ARCH="arm64"    # amd64 或 arm64
REPO="https://github.com/ccsert/arka/releases/download/${VERSION}"

curl -fsSLO "${REPO}/arkactl-${VERSION}-${OS}-${ARCH}.tar.gz"
curl -fsSLO "${REPO}/SHA256SUMS.txt"
shasum -a 256 -c --ignore-missing SHA256SUMS.txt   # Linux 使用 sha256sum -c --ignore-missing SHA256SUMS.txt

tar xzf "arkactl-${VERSION}-${OS}-${ARCH}.tar.gz"
sudo install -m 0755 bin/arkactl /usr/local/bin/arkactl
arkactl version --json
```

### Windows（PowerShell，`amd64`）

```powershell
$Version = "v1.0.0-rc.1"
$Repo = "https://github.com/ccsert/arka/releases/download/$Version"

Invoke-WebRequest "$Repo/arkactl-$Version-windows-amd64.zip" -OutFile "arkactl-$Version-windows-amd64.zip"
Invoke-WebRequest "$Repo/SHA256SUMS.txt" -OutFile "SHA256SUMS.txt"

# 核对 SHA-256 校验和
$expected = (Select-String -Path SHA256SUMS.txt -Pattern "arkactl-$Version-windows-amd64\.zip$").Line.Split()[0]
$actual = (Get-FileHash "arkactl-$Version-windows-amd64.zip" -Algorithm SHA256).Hash.ToLower()
if ($actual -ne $expected) { throw "SHA-256 mismatch!" }

Expand-Archive "arkactl-$Version-windows-amd64.zip" -DestinationPath "$HOME\bin\arka" -Force
& "$HOME\bin\arka\arkactl.exe" version --json
```

### 登录与高频命令速查

```bash
# 登录并将凭据保存到 ~/.config/arka/config.json 的 prod profile
arkactl --url https://registry.example.com --profile prod login \
  --username admin --password "$ARKA_ADMIN_PASSWORD"

# 核对当前身份与集群就绪状态
arkactl --profile prod auth whoami --json
arkactl --profile prod ready --json

# 创建仓库并上传/下载文件
arkactl --profile prod repo create --name my-raw --format raw --type hosted --json
arkactl --profile prod asset upload my-raw releases/app.bin ./app.bin
arkactl --profile prod asset download my-raw releases/app.bin ./downloaded.bin

# 查看支持的 26 种格式或仓库许可证合规总览
arkactl --profile prod formats list
arkactl --profile prod security licenses summary "$REPO_ID" --json
```

在 CI 环境中无需执行 `login`，直接通过环境变量注入 `ARKA_URL` 和 `ARKA_TOKEN`（`arkat_*` 服务令牌）并附加 `--json` 即可。完整命令清单见[运维、清理与 `arkactl` 手册](operations-and-cli.md)。

---

<a id="images-and-upgrades"></a>

## 四客户端验收与升级说明

在测试实例上可一键验证 Maven、npm、PyPI、OCI 四大核心生态客户端：

```bash
./scripts/cli-matrix-core.sh --base-url http://127.0.0.1:18080
# 本机缺少 Maven / pip / crane 时可自动在隔离容器内运行客户端：
./scripts/cli-matrix-core.sh --docker-clients --base-url http://127.0.0.1:18080 > results.tsv
```

升级前请务必备份 PostgreSQL、对象存储及密钥（Quickstart 需连同 `identity` 卷一起备份），切换 `ARKA_IMAGE` 到目标版本后启动，Arka 会自动执行 advisory-lock 保护的数据库迁移。回滚时需同时恢复升级前的数据备份，详见[备份与恢复](operations-and-cli.md#backup-and-restore)。

<a id="read-only-demo"></a>

## 延伸阅读

- [生产 Kubernetes 与存储部署指南](deployment.md)
- [发行版验签与离线部署指南](release-verification.md)
- [安全扫描与许可证合规门禁指南](security-and-governance.md)
- [常见安装与排障 FAQ](troubleshooting.md)
- [26 种原生格式接入指南](guides/index.md)
- [自托管只读 Demo 与静态文档站](DEMO_AND_DOCS.md)
