# 在本机启动 Arka

从仓库根目录运行。需要 Docker Engine、Docker Compose v2.17 或更新版本（支持 `dockerfile_inline`）和 curl 7.71 或更新版本。首次运行需要下载基础镜像。默认仅在本机回环地址发布 18080，PostgreSQL 和 RustFS 仅在项目网络内可见。

```bash
# 当前检出版本，构建带 Console 的镜像，并做一次端到端验证
./scripts/quickstart.sh --build --verify

# 使用已发布的镜像时可省略构建
./scripts/quickstart.sh --verify
```

打开 [管理台](http://127.0.0.1:18080/login) 或 [公开门户](http://127.0.0.1:18080/public)。本地首次登录使用 `admin` / `arka-admin-dev`。也可以在首次启动前导出 `ARKA_BOOTSTRAP_ADMIN_USER`、`ARKA_BOOTSTRAP_ADMIN_PASSWORD`。已有用户的密码存放在 PostgreSQL 中。验证创建的 `quickstart-raw` 默认仅登录后可读，因此空门户属于预期结果。

### 凭据主密钥

Quickstart 显式启用 `ARKA_ENV=development`。首次启动会生成随机的 32 字节凭据主密钥，存放在 `identity` 卷的 `/data/config/arka/credential.key`。该卷还保存独立的登录签名密钥。停止并重新创建容器会复用两把密钥，备份本地体验数据时应同时保管这个卷。

生产环境使用 Secret 管理器，向每个 `arka serve` 副本和执行 `arka migrate` 的进程注入同一把稳定的 `ARKA_CREDENTIAL_KEY`。该值是 32 字节随机数据的标准 Base64 或 64 个十六进制字符。同一把密钥使用同一个 `ARKA_CREDENTIAL_KEY_ID`，缺省为 `primary`。备份数据库时单独保管对应解密密钥。

### 验证上传和持久化

`--verify` 创建或复用 `quickstart-raw`，将固定文本写入 `hello.txt`，再下载并逐字节比较。要验证重启后的数据，先保留一份下载样本，再在重新启动后读取同一路径。

```bash
BASE=http://127.0.0.1:18080
curl -fu admin "$BASE/repository/quickstart-raw/hello.txt" -o before.txt
./scripts/quickstart.sh --stop
./scripts/quickstart.sh --build
curl -fu admin "$BASE/repository/quickstart-raw/hello.txt" -o after.txt
cmp before.txt after.txt
```

要上传自己的文件，运行 `curl -fu admin -T ./example.zip "$BASE/repository/quickstart-raw/example.zip"`。curl 会提示输入密码。日常 CI 可在访问管理页 `/access` 使用服务账号创建 API Token，将 Token 作为 Basic 密码。管理员授予上传账号目标 Hosted 的 `write` 权限，下载账号需要仓库的 `read` 权限。Group 同时检查成员仓库的可见性。

### 四客户端验收

```bash
./scripts/cli-matrix-core.sh --base-url http://127.0.0.1:18080
# 在独立容器运行客户端，适合缺少 Maven、pip 工具链或 crane 的主机
./scripts/cli-matrix-core.sh --docker-clients --base-url http://127.0.0.1:18080 > results.tsv
```

矩阵需要专用测试实例和具备建仓权限的账号。使用 `ARKA_MATRIX_USER`、`ARKA_MATRIX_PASSWORD` 覆盖本地示例凭据。每次运行创建随机命名的仓库和短期 Token，退出时删除仓库并撤销 Token。容器模式复用 `arka-cli-matrix:local`，缺少镜像时根据仓库的 `scripts/cli-matrix.Dockerfile` 构建。指定其他已安装相同客户端的镜像可设置 `ARKA_MATRIX_CLIENT_IMAGE`。容器必须能访问与服务器 `ARKA_BASE_URL` 一致的地址。本机回环目标需 Linux host 网络或在 Docker Desktop 中启用 host networking。远程实例也可设置 `ARKA_MATRIX_DOCKER_NETWORK=bridge`。

| 链路 | 验收内容 |
| --- | --- |
| Maven | Maven 发布 release 和时间戳 SNAPSHOT，清除本地样本后分别从 Hosted 和 Group 解析、解包并比对内容。插件下载需要 Maven Central 或 `ARKA_MATRIX_MAVEN_CENTRAL` 指定的镜像。 |
| npm | 发布 scoped 包，核对 lockfile 的 tarball 地址和 integrity，然后用两份独立缓存执行 `npm ci` 并加载模块。 |
| PyPI | 用 setuptools 和 wheel 打包，通过 Twine 上传（缺少 Twine 时用 curl 发送 multipart 表单），pip 两次无缓存安装到不同目录并导入模块。 |
| OCI | crane 从本地文件生成镜像，比对本地及远端 manifest digest，两次按 digest 拉取并核对 rootfs 文件。 |

标准输出为 `FORMAT / STATUS / REASON` 三列 TSV，客户端详细日志写入标准错误。退出码 `0` 表示四链全过，`1` 表示用例或清理失败，`2` 表示参数有误或依赖缺失。缺依赖的链明确标为 `SKIPPED`。

### 版本选择、升级和清理

| 选项 | 用途 |
| --- | --- |
| `ARKA_PORT` | 默认 18080。自定义时用同一端口启动、访问和验收。 |
| `ARKA_QUICKSTART_PROJECT` | 默认为 `arka-quickstart`。独立实例使用不同项目名称和不同端口。后续启停保持同一项目名称。 |
| `ARKA_IMAGE` | 默认拉取 `ghcr.io/ccsert/arka:latest`。升级时指定 Release 对应标签（例如 tag `vX.Y.Z` 对应镜像 `:X.Y.Z`），或固定 `@sha256:…`。 |
| `--stop` | 移除本项目容器和网络，保留 PostgreSQL、RustFS 和保存两把密钥的 identity 卷。 |
| `--clean` | 永久删除本项目容器、网络和数据卷。用于丢弃体验数据。 |

升级前按运维手册备份数据库和对象存储，并备份项目的 `identity` 卷。设置目标 `ARKA_IMAGE` 后再次执行 `./scripts/quickstart.sh --verify`。Arka 在启动时执行数据库迁移。随后检查已存在的样本及协议客户端；需要恢复旧版本时使用升级前配套的数据备份。[备份与恢复](OPERATIONS.md)

若下载 Release 压缩包，在同一目录放置四个包及 `SHA256SUMS.txt`，运行 `sha256sum -c SHA256SUMS.txt`（macOS 用 `shasum -a 256 -c SHA256SUMS.txt`）。每个包包含 `bin/arka`、`bin/arkactl`、`console/dist/` 和 `BUILDINFO`。直接运行服务器时设置 `ARKA_CONSOLE_DIST_DIR="$PWD/console/dist"` 并配置数据库和存储。可用 `go tool buildid bin/arka` 查看版本 tag、提交与构建时间。当前健康接口报告源码内置版本，核对发布身份时使用归档校验和、BUILDINFO 或镜像 digest。

### 排障速查

| 现象 | 检查 |
| --- | --- |
| 拉取 Arka 镜像被拒绝或 tag 不存在 | 核对镜像所有者、发布标签和 GHCR 登录权限。本地源码可直接用 `--build`。 |
| 宿主端口被占用 | 选择另一个 `ARKA_PORT`，例如 `ARKA_PORT=28080 ./scripts/quickstart.sh --build --verify`。 |
| 无法访问 Console | 用 `curl -fsS "$BASE/api/v1/health"` 确认进程，再检查 `/api/v1/ready`。确认访问的是输出中的端口和 `/login`。 |
| bucket-init / Arka 启动失败 | `docker compose -p arka-quickstart -f docker-compose.quickstart.yml ps -a`，用同一前缀执行 `logs bucket-init rustfs postgres arka`。自定义项目替换 `-p` 值。配置过 S3 凭据时需保持一致。 |
| 本机认证失败 | 检查当前项目卷最初使用的账号，密码已轮换时将新密码提供给验证命令。 |

分格式客户端配置见 [Maven](guides/maven.md)、[npm](guides/npm.md)、[PyPI](guides/pypi.md) 和 [OCI](guides/oci.md)。
