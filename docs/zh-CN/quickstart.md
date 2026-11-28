# 1 分钟快速开始

在仓库根目录运行。需要 Docker Engine、Docker Compose 2.17 或更新版本（支持 `dockerfile_inline`），以及 curl 7.71 或更新版本。首次运行会下载基础镜像。`docker-compose.quickstart.yml` 启动 PostgreSQL 16、RustFS、初始化存储桶的任务和 Arka。数据库与对象存储仅在 Compose 项目网络内可见，管理台默认监听 `127.0.0.1:18080`。

```bash
# 构建当前检出的源码，启动并验证上传和下载
./scripts/quickstart.sh --build --verify

# 使用发布镜像时可省略 --build
./scripts/quickstart.sh --verify
```

## 首次登录、建仓和发布

1. 打开[管理台](http://127.0.0.1:18080/login)并以 `admin` / `arka-admin-dev` 登录。可在首次启动前通过 `ARKA_BOOTSTRAP_ADMIN_USER` 和 `ARKA_BOOTSTRAP_ADMIN_PASSWORD` 设置初始管理员。已有账号的密码在 PostgreSQL 中保存，应通过 Arka 更新。
2. `--verify` 会创建或复用 `quickstart-raw`，上传固定内容到 `hello.txt`，下载后逐字节比对。手动操作时，在「仓库」创建一个格式为 `raw`、类型为 Hosted 的仓库，然后用对应仓库名替换下列命令。默认需登录才能读取，匿名访问[公开门户](http://127.0.0.1:18080/public)可能看不到仓库。
3. 日常 CI 在访问管理（`/access`）为服务账号创建 API Token，将它用作 Basic 密码。发布账号需要目标 Hosted 的 `write`，消费账号需要 `read`。通过 Group 读取时，同样会检查成员仓库的读权限。

```bash
BASE=http://127.0.0.1:18080
printf 'hello from Arka\n' > example.txt
curl -fu admin -T ./example.txt "$BASE/repository/quickstart-raw/example.txt"
curl -fu admin "$BASE/repository/quickstart-raw/example.txt" -o fetched.txt
cmp example.txt fetched.txt
```

curl 会交互提示输入密码。也可验证 Compose 重启后原始样本保持一致。

```bash
curl -fu admin "$BASE/repository/quickstart-raw/hello.txt" -o before.txt
./scripts/quickstart.sh --stop
./scripts/quickstart.sh --build
curl -fu admin "$BASE/repository/quickstart-raw/hello.txt" -o after.txt
cmp before.txt after.txt
```

## 四客户端验收

```bash
./scripts/cli-matrix-core.sh --base-url http://127.0.0.1:18080
./scripts/cli-matrix-core.sh --docker-clients --base-url http://127.0.0.1:18080 > results.tsv
```

使用专用测试实例和具备建仓权限的账号。`ARKA_MATRIX_USER`、`ARKA_MATRIX_PASSWORD` 可覆盖默认凭据。每次运行创建随机命名的仓库和短期 Token，退出时删除仓库并撤销 Token。容器模式复用 `arka-cli-matrix:local`，缺少镜像时由 `scripts/cli-matrix.Dockerfile` 构建，也可通过 `ARKA_MATRIX_CLIENT_IMAGE` 指定含同等客户端的镜像。容器必须能访问和 `ARKA_BASE_URL` 一致的外部地址。访问本机回环地址需要 Linux host 网络或在 Docker Desktop 中开启 host networking，远程地址可使用 `ARKA_MATRIX_DOCKER_NETWORK=bridge`。

| 链路 | 验收内容 |
| --- | --- |
| [Maven](guides/maven.md) | 发布 release 和时间戳 SNAPSHOT，清除本地样本后分别从 Hosted、Group 解析并解包比对。插件需从 Maven Central 或 `ARKA_MATRIX_MAVEN_CENTRAL` 指定镜像下载。 |
| [npm](guides/npm.md) | 发布 scoped 包，核对 lockfile 的 tarball 地址和完整性字段，使用两份独立缓存执行 `npm ci` 并加载模块。 |
| [PyPI](guides/pypi.md) | 用 setuptools 和 wheel 打包，Twine 上传（缺少 Twine 时用 curl 发送 multipart），pip 两次无缓存安装后导入模块。 |
| [OCI](guides/oci.md) | crane 从本地文件生成镜像，比对本地和远端 manifest digest，两次按 digest 拉取并核对 rootfs。 |

标准输出为 `FORMAT / STATUS / REASON` 三列 TSV，详细日志写入标准错误。退出码 `0` 表示四条链路均通过，`1` 表示用例或清理失败，`2` 表示参数有误或依赖缺失。缺依赖的链会标为 `SKIPPED`。

<a id="images-and-upgrades"></a>

## 镜像、密钥和升级

| 配置 | 作用 |
| --- | --- |
| `ARKA_PORT` | 默认 `18080`。自定义后，启动、访问和验收均使用该端口。 |
| `ARKA_QUICKSTART_PROJECT` | 默认 `arka-quickstart`。并行实例用不同项目名和端口，后续启停继续使用同一个项目名。 |
| `ARKA_IMAGE` | 默认 `ghcr.io/ccsert/arka:latest`。升级时可用 Release 对应标签（`vX.Y.Z` 对应镜像 `:X.Y.Z`）或固定 `@sha256:…`。 |
| `--stop` | 移除本项目的容器和网络，保留 PostgreSQL、RustFS 和 identity 卷。 |
| `--clean` | 移除本项目的容器、网络及全部数据卷。 |

Quickstart 启用 `ARKA_ENV=development`。首次启动生成随机的 32 字节凭据主密钥，保存到 identity 卷的 `/data/config/arka/credential.key`。该卷还保存独立的登录签名密钥，重新创建容器时两者都会复用。升级前备份 PostgreSQL、对象存储与 identity 卷，设置目标 `ARKA_IMAGE` 后运行 `./scripts/quickstart.sh --verify`。服务启动时执行数据库迁移，升级后再检查已有样本和协议客户端。恢复旧版本时使用与升级前版本匹配的数据备份。[备份与恢复](operations-and-cli.md#backup-and-restore)

下载 Release 压缩包时，将四个归档和 `SHA256SUMS.txt` 放在同一目录，执行 `sha256sum -c SHA256SUMS.txt`（macOS 为 `shasum -a 256 -c SHA256SUMS.txt`）。每个包包含 `bin/arka`、`bin/arkactl`、`console/dist/` 和 `BUILDINFO`。直接运行归档里的服务时设置 `ARKA_CONSOLE_DIST_DIR="$PWD/console/dist"`，并配置数据库和存储。用 `go tool buildid bin/arka` 查看版本 tag、提交及构建时间。发布身份以归档校验和、BUILDINFO 或镜像 digest 为准，健康接口报告源码内置版本。[生产部署](deployment.md)

<a id="read-only-demo"></a>

## 启动只读演示站

`docker-compose.demo.yml` 需要 Docker Compose 2.24.4 或更新版本。演示站使用独立的 PostgreSQL、RustFS、项目网络和数据卷，只在 `127.0.0.1:18081` 暴露 Nginx。初始化脚本在内部网络创建样本，再将 Hosted 写策略置为 `deny`。

```bash
umask 077
export ARKA_DEMO_ENV_FILE="$HOME/.config/arka-demo/demo.env"
mkdir -p "$(dirname "$ARKA_DEMO_ENV_FILE")"
test -e "$ARKA_DEMO_ENV_FILE" || printf 'ARKA_BOOTSTRAP_ADMIN_PASSWORD=%s\n' \
  "$(openssl rand -hex 24)" > "$ARKA_DEMO_ENV_FILE"
./scripts/seed-demo.sh --build
```

打开[演示首页](http://127.0.0.1:18081/)和[匿名门户](http://127.0.0.1:18081/public)。可用演示账号 `demo-viewer` / `arka-demo-viewer` 登录，在 `/repositories` 查看获准读取的仓库。网关只放行浏览、仓库读取和登录使用的路由，写请求返回 405。使用发布镜像时，在环境文件中设置明确且受信任的 `ARKA_IMAGE`，然后运行 `./scripts/seed-demo.sh`。对现有实例补齐样本时，用同一环境文件执行 `./scripts/seed-demo.sh --seed-only`。

| 样本 | 可验证的行为 |
| --- | --- |
| `demo-raw`、`demo-maven`、`demo-pypi`、`demo-helm` | 匿名浏览并下载各格式样本。 |
| `demo-group`、`demo-proxy` | Raw Group 优先查询 Hosted，Proxy 从同实例 Raw 上游读取，Routing Rule 拒绝 `blocked/`。 |
| `demo-quota` | `demo-raw` 设有 256 字节配额和 50% 告警阈值，seed 回读存储池计量与仓库告警。 |
| `demo-selector` | `format == 'raw' && path =^ '/samples/'` 授权演示用户读取 `samples/visible.txt`。 |

```bash
base=http://127.0.0.1:18081
curl -fsS "$base/repository/demo-group/samples/welcome.txt"
curl -sS -o /dev/null -w '%{http_code}\n' "$base/repository/demo-proxy/blocked/demo.txt"
curl -sS -o /dev/null -w '%{http_code}\n' -X PUT --data 'test' \
  "$base/repository/demo-raw/samples/write-check.txt"
curl -fsS -u demo-viewer:arka-demo-viewer "$base/repository/demo-selector/samples/visible.txt"
```

第二、第三条分别应返回 HTTP 403、405。自托管到团队内网或公网时，在环境文件设置 `ARKA_DEMO_PUBLIC_URL=https://demo.example.org`，让现有 HTTPS 反向代理保留 `Host` 并对登录、下载限流。反代位于另一台机器时，使用 `ARKA_DEMO_BIND` 绑定内网地址并限制访问来源。只暴露 Demo 网关。停止和重置命令如下，自定义项目名时使用相同的 `-p`，默认项目名为 `arka-demo`。

```bash
docker compose --env-file "$ARKA_DEMO_ENV_FILE" -f docker-compose.demo.yml down
# 仅在确认要清空演示数据时执行
docker compose --env-file "$ARKA_DEMO_ENV_FILE" -f docker-compose.demo.yml down -v
```

## 构建静态文档站

需要 Node.js 24 和 pnpm 10。脚本使用仓库内的双语内容，并从 OpenAPI 3.1 JSON 生成双语操作索引。示例用站点根路径构建。GitHub Pages 默认使用 `/arka/`，Demo 网关使用 `/docs/`。[构建与部署说明](DEMO_AND_DOCS.md)

```bash
pnpm --dir docs-site install --frozen-lockfile
site="$(mktemp -d)"
ARKA_DOCS_BASE=/ ./deploy/demo/build-docs.sh "$site"
ARKA_DOCS_BASE=/ ARKA_DOCS_OUT_DIR="$site" pnpm --dir docs-site run preview --port 18881
```

打开[本机文档预览](http://127.0.0.1:18881/)。

## 排障

| 现象 | 检查 |
| --- | --- |
| 镜像无法拉取或 tag 不存在 | 核对镜像所有者、发布标签、GHCR 权限，或用源码 `--build`。 |
| 端口被占用 | 使用其他 `ARKA_PORT`，例如 `ARKA_PORT=28080 ./scripts/quickstart.sh --build --verify`。 |
| 管理台打不开 | 查 `curl -fsS "$BASE/api/v1/health"` 和 `/api/v1/ready`，核对端口与 `/login`。 |
| 初始化桶或服务失败 | 执行 `docker compose -p arka-quickstart -f docker-compose.quickstart.yml ps -a`。同一命令前缀可执行 `logs bucket-init rustfs postgres arka`。配置过 S3 凭据时检查各服务是否一致。 |
| 登录或 Curl 认证失败 | 核对当前项目卷首次启动所用的账号及现密码，以及访问的是 Quickstart 还是只读 Demo。 |
