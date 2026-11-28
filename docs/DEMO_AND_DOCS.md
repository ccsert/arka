# 自托管 Demo 与文档站

## 启动只读 Demo

需要 Docker Engine 和 Compose 2.24.4 或更高版本。在仓库根目录运行以下命令。Demo 使用自己的 Compose 项目、PostgreSQL、RustFS 和数据卷。默认只在 `127.0.0.1:18081` 发布 Nginx。

```bash
umask 077
export ARKA_DEMO_ENV_FILE="$HOME/.config/arka-demo/demo.env"
mkdir -p "$(dirname "$ARKA_DEMO_ENV_FILE")"
test -e "$ARKA_DEMO_ENV_FILE" || printf 'ARKA_BOOTSTRAP_ADMIN_PASSWORD=%s\n' \
  "$(openssl rand -hex 24)" > "$ARKA_DEMO_ENV_FILE"
./scripts/seed-demo.sh --build
```

浏览 `http://127.0.0.1:18081/` 查看入口和账户提示，从 `/public` 匿名浏览仓库。使用发布镜像时，在环境文件中设置 `ARKA_IMAGE` 为受信任的 Arka 镜像和明确版本，运行 `./scripts/seed-demo.sh`。容器健康后，临时 seed 容器在内部网络创建示例数据，再将 Hosted 仓库的写策略设为 `deny`。

| 示例 | 可以验证的行为 |
|---|---|
| `demo-raw`、`demo-maven`、`demo-pypi`、`demo-helm` | 匿名浏览和下载真实格式的样本。 |
| `demo-group`、`demo-proxy` | Raw Group 使用 Hosted 优先，Proxy 向本实例的 Raw 上游拉取，Routing Rule 阻断 `blocked/`。 |
| `demo-quota` 存储池 | `demo-raw` 的配额为 256 字节，告警阈值为 50%，seed 直接回读仓库告警及存储池计量。 |
| `demo-selector` | `demo-viewer` / `arka-demo-viewer` 可读取 `samples/visible.txt`。Portable CSEL `format == 'raw' && path =^ '/samples/'` 限制了读权限。 |

网关仅放行浏览所需的 UI、仓库读取和登录。写方法返回 405，管理路由未列入白名单。用自带成员账号登录后可打开 `/repositories` 查看授权仓库。运维人员在内部网络运行 seed 或访问管理 API。管理员密码和数据卷独立保管，公开的 `demo-viewer` 密码仅用于此专用实例。

```bash
base=http://127.0.0.1:18081
curl -fsS "$base/repository/demo-group/samples/welcome.txt"
curl -sS -o /dev/null -w '%{http_code}\n' "$base/repository/demo-proxy/blocked/demo.txt"
curl -sS -o /dev/null -w '%{http_code}\n' -X PUT --data 'test' \
  "$base/repository/demo-raw/samples/write-check.txt"
curl -fsS -u demo-viewer:arka-demo-viewer "$base/repository/demo-selector/samples/visible.txt"
```

第二和第三个请求分别预期为 HTTP 403 和 405。使用 `./scripts/seed-demo.sh --seed-only` 回读现有数据再补齐缺少项。在同一项目上使用同一份环境文件。

### 团队内网或公网

在环境文件中设置 `ARKA_DEMO_PUBLIC_URL=https://demo.example.org`。把现有 HTTPS 反向代理转发到 Demo 的 loopback 端口，保留 `Host`，并为登录与下载设置适合环境的请求频率限制。若反向代理位于另一台机器，设置 `ARKA_DEMO_BIND` 为内网监听地址并以主机防火墙限制来源。部署时只发布 Demo 网关，Arka、数据库、对象存储与种子服务都在 Compose 项目网络内。

停止时保留卷，重置时删除该 Demo 项目的样本与配置。使用自定义项目名时，以下命令追加同一个 `-p` 值。

```bash
docker compose --env-file "$ARKA_DEMO_ENV_FILE" -f docker-compose.demo.yml down
# 需要清空 Demo 数据时，再执行
docker compose --env-file "$ARKA_DEMO_ENV_FILE" -f docker-compose.demo.yml down -v
```

## 构建静态文档站

需要 Python 3 和 MkDocs 1.6，或者可运行 MkDocs 的 `uvx`。输出为普通静态文件，可放到任意静态站点。构建从当前检出复制 26 篇指南与部署手册，从原始 OpenAPI 3.1 JSON 生成操作索引，并原样提供契约下载。

```bash
site="$(mktemp -d)"
./deploy/demo/build-docs.sh "$site"
python3 -m http.server 18881 --bind 127.0.0.1 --directory "$site"
```

打开 `http://127.0.0.1:18881/`。落地静态站的输出目录应为空，部署时将该目录同步到静态服务器。仓库内也可直接打开[文档索引](index.md)或[部署手册](../deploy/README.md)。
