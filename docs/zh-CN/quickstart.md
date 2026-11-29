# 安装与快速开始

Arka 以**单个 Go 静态二进制（内嵌 React 19 管理台）**、**双架构容器镜像**与 **OCI Helm Chart** 三种形态发布。你可以先在下方直接下载对应平台的安装包，或根据使用场景选择一条独立路径从零跑通。

<a id="downloads"></a>

## 获取与下载入口（当前版本 `v1.0.0-rc.2`）

| 交付形态 | 官方地址 / 直达链接 | 说明 |
| :--- | :--- | :--- |
| **GitHub Releases（安装包总览）** | [全部版本列表](https://github.com/ccsert/arka/releases) · [**`v1.0.0-rc.2` 发布页**](https://github.com/ccsert/arka/releases/tag/v1.0.0-rc.2) | 含多平台服务端归档、独立 `arkactl`、Helm `.tgz` 与校验/签名文件 |
| **服务端容器镜像（GHCR）** | [`ghcr.io/ccsert/arka`](https://github.com/ccsert/arka/pkgs/container/arka)（标签 `1.0.0-rc.2`） | `linux/amd64` + `linux/arm64`，内置 `arka`、`arkactl` 与前端管理台 |
| **扫描器边车镜像（GHCR）** | [`ghcr.io/ccsert/arka-scanner`](https://github.com/ccsert/arka/pkgs/container/arka-scanner)（标签 `1.0.0-rc.2`） | 可选独立 Syft + Grype 离线扫描边车 |
| **Kubernetes Helm Chart** | [`oci://ghcr.io/ccsert/charts/arka`](https://github.com/ccsert/arka/pkgs/container/charts%2Farka) · [下载 `arka-1.0.0-rc.2.tgz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-1.0.0-rc.2.tgz) | 生产多副本高可用部署（支持在线 OCI 或离线 `.tgz`） |
| **源码仓库与体验脚本** | [GitHub `ccsert/arka`](https://github.com/ccsert/arka) · [`docker-compose.quickstart.yml`](https://github.com/ccsert/arka/blob/v1.0.0-rc.2/docker-compose.quickstart.yml) · [`scripts/quickstart.sh`](https://github.com/ccsert/arka/blob/v1.0.0-rc.2/scripts/quickstart.sh) | Docker Compose 快速体验编排与源码构建入口 |

### 直接下载预编译包（`v1.0.0-rc.2`）

| 平台与架构 | 服务端完整包（`arka` + `arkactl` + 管理台） | 仅客户端（独立 `arkactl`） |
| :--- | :--- | :--- |
| **Linux x86_64 (`amd64`)** | [`arka-v1.0.0-rc.2-linux-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-linux-amd64.tar.gz) | [`arkactl-v1.0.0-rc.2-linux-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-linux-amd64.tar.gz) |
| **Linux ARM64 (`arm64`)** | [`arka-v1.0.0-rc.2-linux-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-linux-arm64.tar.gz) | [`arkactl-v1.0.0-rc.2-linux-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-linux-arm64.tar.gz) |
| **macOS Apple Silicon (`arm64`)** | [`arka-v1.0.0-rc.2-darwin-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-darwin-arm64.tar.gz) | [`arkactl-v1.0.0-rc.2-darwin-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-darwin-arm64.tar.gz) |
| **macOS Intel (`amd64`)** | [`arka-v1.0.0-rc.2-darwin-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-darwin-amd64.tar.gz) | [`arkactl-v1.0.0-rc.2-darwin-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-darwin-amd64.tar.gz) |
| **Windows x86_64 (`amd64`)** | *（服务端建议使用 Docker / Linux / WSL2）* | [`arkactl-v1.0.0-rc.2-windows-amd64.zip`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-windows-amd64.zip) |

校验与离线验签文件：[`SHA256SUMS.txt`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/SHA256SUMS.txt) · [`SHA256SUMS.txt.bundle`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/SHA256SUMS.txt.bundle) · [`release-manifest.json`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/release-manifest.json) · [验签与离线部署指南](release-verification.md)。

> **关于 Pre-release 与 `:latest` 标签**：`-rc.*` 预发布版本（例如 `v1.0.0-rc.2`）**绝不会移动 `:latest` 镜像标签**。拉取容器镜像或 Helm Chart 时，请显式指定版本号（如 `1.0.0-rc.2`）或不可变 `@sha256:...` 摘要。

---

## 选择你的安装路径

不要把 Docker Compose 体验、单机二进制部署、Kubernetes Helm 生产部署和仅装客户端混在一起——下面四条路径彼此独立，按你的目标直接跳转即可：

| 路径 | 适用场景 | 前置依赖 | 预计耗时 | 直达章节 |
| :--- | :--- | :--- | :--- | :--- |
| **路径 A · 本机 3 分钟快速体验（Docker Compose）** | 本机试用管理台、建第一个仓库并验证推拉包 | Docker Engine + Compose v2.17+、`curl` | ~3 分钟 | [路径 A](#path-a) |
| **路径 B · 单机 / 虚拟机部署（二进制 + PG 16）** | 无 Kubernetes 的 Linux / macOS 独立主机或 VM | PostgreSQL 16、上方服务端归档、`openssl` | ~10 分钟 | [路径 B](#path-b) |
| **路径 C · 生产 Kubernetes 部署（OCI Helm Chart）** | 多副本高可用、外置 PostgreSQL 16 + S3/Azure + Ingress TLS + 可选扫描器 | Kubernetes 1.23+、Helm 3.8+、外置 PG 16 与 S3 | ~15 分钟 | [路径 C](#path-c) / [完整部署指南](deployment.md) |
| **路径 D · 仅安装客户端 `arkactl`** | 研发本机或 CI 节点连接已有 Arka 服务（Linux / macOS / Windows） | 上方独立 `arkactl` 归档 | ~2 分钟 | [路径 D](#path-d) |

---

<a id="path-a"></a>

## 路径 A · 本机 3 分钟快速体验（Docker Compose）

本路径通过 [`docker-compose.quickstart.yml`](https://github.com/ccsert/arka/blob/v1.0.0-rc.2/docker-compose.quickstart.yml) 一键拉起 PostgreSQL 16、RustFS（兼容 S3 的对象存储）、自动建桶任务以及内嵌 React 19 管理台的 Arka，仅绑定本机回环地址 `127.0.0.1:18080`。

### 1. 获取编排文件并启动

根据你是否需要克隆源码，二选一即可：

#### 方式 1：只下载 Compose 文件直接启动（最快捷，无需克隆仓库）

只需从 GitHub 下载单个 [`docker-compose.quickstart.yml`](https://raw.githubusercontent.com/ccsert/arka/v1.0.0-rc.2/docker-compose.quickstart.yml) 并拉取已发布的双架构镜像：

```bash
mkdir -p arka-quickstart && cd arka-quickstart

# 1. 下载快速体验 Compose 编排文件
curl -fsSLO https://raw.githubusercontent.com/ccsert/arka/v1.0.0-rc.2/docker-compose.quickstart.yml

# 2. 启动 PostgreSQL 16 + RustFS + Arka（显式指定已发布镜像版本）
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.2 \
  docker compose -f docker-compose.quickstart.yml up -d

# 3. 等待服务健康就绪
curl -fsS --retry 30 --retry-all-errors --retry-delay 1 \
  http://127.0.0.1:18080/api/v1/health
```

停止或彻底清理时直接执行标准 Compose 命令：

```bash
# 停止容器（保留数据卷）
docker compose -f docker-compose.quickstart.yml down

# 彻底删除容器、网络与全部数据卷
docker compose -f docker-compose.quickstart.yml down -v
```

#### 方式 2：克隆仓库使用辅助脚本 `scripts/quickstart.sh`（支持自动验收与本地源码构建）

如果你想使用仓库自带的 [`scripts/quickstart.sh`](https://github.com/ccsert/arka/blob/v1.0.0-rc.2/scripts/quickstart.sh)（提供 `--verify` 自动收发验收、`--build` 本地构建镜像、`--stop` / `--clean` 快捷命令），先克隆 [ccsert/arka](https://github.com/ccsert/arka) 仓库：

```bash
# 1. 克隆仓库到本地
git clone --depth 1 --branch v1.0.0-rc.2 https://github.com/ccsert/arka.git
cd arka

# 2a. 使用已发布的 GHCR 镜像启动并自动验收
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.2 ./scripts/quickstart.sh --verify

# 2b. 或直接从本地源码构建镜像并启动（无需拉取 GHCR）
./scripts/quickstart.sh --build --verify
```

`--verify` 会等待 `GET /api/v1/health` 就绪，自动创建 `quickstart-raw` Hosted 仓库、上传 `hello.txt`、再下载并逐字节比对校验。后续启停与清理：

```bash
./scripts/quickstart.sh --stop                                 # 停止容器但保留数据与本地密钥卷
ARKA_IMAGE=ghcr.io/ccsert/arka:1.0.0-rc.2 ./scripts/quickstart.sh  # 恢复启动
./scripts/quickstart.sh --clean                                # 彻底删除容器、网络与全部数据卷
```

### 2. 登录管理台

服务就绪后，直接在浏览器打开：

- **管理台地址**：`http://127.0.0.1:18080/login`
- **匿名公开门户**：`http://127.0.0.1:18080/public`（默认新建仓库未开启匿名读，因此初始可能为空）
- **初始管理员**：`admin` / `arka-admin-dev`（如需自定义，在**首次启动前**设置 `ARKA_BOOTSTRAP_ADMIN_USER` 与 `ARKA_BOOTSTRAP_ADMIN_PASSWORD`）

### 3. 建第一个仓库并完成推拉验证

你可以在管理台「**仓库 → 新建仓库**」创建，也可以直接用 `curl` 验证数据面推拉：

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

常用覆盖变量（两种方式均支持）：
- `ARKA_PORT`：本机监听端口（默认 `18080`）。
- `ARKA_QUICKSTART_PROJECT`：Compose 项目名（默认 `arka-quickstart`），多实例并行时请分别指定不同的项目名和端口。
- `ARKA_IMAGE`：指定 Arka 服务端镜像标签或 `@sha256:...` 摘要。

> **为什么 Quickstart 没让你填 `ARKA_CREDENTIAL_KEY`？** 因为 `docker-compose.quickstart.yml` 设置了 `ARKA_ENV=development`，首次启动会自动在 `identity` 卷中生成 32 字节凭据加密主密钥（`/data/config/arka/credential.key`）和签名密钥（`/data/signing-key`）。**生产环境严禁开启 `ARKA_ENV=development`**，必须显式提供 `ARKA_CREDENTIAL_KEY`，见下文路径 B。

---

<a id="path-b"></a>

## 路径 B · 单机 / 虚拟机部署（二进制 + PostgreSQL 16）

适用于没有 Kubernetes 的 Linux / macOS 物理机或虚拟机（例如用 `systemd` 托管）。

### 1. 下载并校验服务端 Release 归档

你可以直接点击页面顶部的[预编译包下载表](#downloads)或在 [GitHub Releases (`v1.0.0-rc.2`)](https://github.com/ccsert/arka/releases/tag/v1.0.0-rc.2) 网页下载，也可以在目标主机用终端拉取并校验：

- **Linux x86_64**：[`arka-v1.0.0-rc.2-linux-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-linux-amd64.tar.gz)
- **Linux ARM64**：[`arka-v1.0.0-rc.2-linux-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-linux-arm64.tar.gz)
- **macOS Apple Silicon**：[`arka-v1.0.0-rc.2-darwin-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-darwin-arm64.tar.gz)
- **macOS Intel**：[`arka-v1.0.0-rc.2-darwin-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-v1.0.0-rc.2-darwin-amd64.tar.gz)

每个服务端归档解压后均包含 `bin/arka`、`bin/arkactl`、`console/dist/` 与 `BUILDINFO`。

```bash
VERSION="v1.0.0-rc.2"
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

Arka 要求 **PostgreSQL 16**（内置顺序 SQL 迁移，由 `pg_advisory_lock` 自动串行保护）。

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

<a id="path-c"></a>

## 路径 C · 生产 Kubernetes 部署（OCI Helm Chart）

生产多副本高可用请直接使用已发布的 OCI Helm Chart 或离线 `.tgz` 归档：

- **OCI Registry**：[`oci://ghcr.io/ccsert/charts/arka`](https://github.com/ccsert/arka/pkgs/container/charts%2Farka)（版本 `1.0.0-rc.2`）
- **离线 Chart 包下载**：[`arka-1.0.0-rc.2.tgz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arka-1.0.0-rc.2.tgz)
- **Chart 源码目录**：[`deploy/helm/arka`](https://github.com/ccsert/arka/tree/v1.0.0-rc.2/deploy/helm/arka)

快速预览安装命令（需先按部署手册准备好 `values-prod.yaml` 与包含 `ARKA_CREDENTIAL_KEY` 的 Secret）：

```bash
helm upgrade --install arka oci://ghcr.io/ccsert/charts/arka \
  --version 1.0.0-rc.2 \
  --namespace arka --create-namespace \
  -f values-prod.yaml
```

完整的生产配置模板、`ARKA_CREDENTIAL_KEY` 注入、大文件上传 Ingress 调优以及 `arka-scanner` + 双阶段漏洞库轮换配置，请阅读[生产 Kubernetes 与存储部署指南](deployment.md)。

---

<a id="path-d"></a>

## 路径 D · 仅安装客户端 `arkactl`

研发本机或 CI/CD 节点只需下载独立的 `arkactl` 轻量归档（约 3 MB，不含服务端二进制和管理台静态资源）。

直接下载链接（`v1.0.0-rc.2`）：
- **Linux x86_64**：[`arkactl-v1.0.0-rc.2-linux-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-linux-amd64.tar.gz)
- **Linux ARM64**：[`arkactl-v1.0.0-rc.2-linux-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-linux-arm64.tar.gz)
- **macOS Apple Silicon**：[`arkactl-v1.0.0-rc.2-darwin-arm64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-darwin-arm64.tar.gz)
- **macOS Intel**：[`arkactl-v1.0.0-rc.2-darwin-amd64.tar.gz`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-darwin-amd64.tar.gz)
- **Windows x86_64**：[`arkactl-v1.0.0-rc.2-windows-amd64.zip`](https://github.com/ccsert/arka/releases/download/v1.0.0-rc.2/arkactl-v1.0.0-rc.2-windows-amd64.zip)

### Linux / macOS 命令行安装

```bash
VERSION="v1.0.0-rc.2"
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
$Version = "v1.0.0-rc.2"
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

如果你已按[路径 A · 方式 2](#path-a) 克隆了 Arka 仓库，可以在仓库根目录下运行 [`scripts/cli-matrix-core.sh`](https://github.com/ccsert/arka/blob/v1.0.0-rc.2/scripts/cli-matrix-core.sh)，一键验证 Maven、npm、PyPI、OCI 四大核心生态客户端：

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
