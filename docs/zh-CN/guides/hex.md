# Hex / Elixir 私有包仓库

Hosted 接收 Hex 归档。Arka 为 Hosted、Proxy 和 Group 提供经过签名的 Hex Registry v2 索引，同时保留 `/api/packages/<name>` JSON 查询接口。

## 配置签名

为 Arka 挂载一把至少 2048 位、采用 PEM 格式的 RSA 私钥。默认挂载路径为 `/run/secrets/arka_hex_signing_key`，也可通过 `ARKA_HEX_SIGNING_KEY_FILE` 指定路径。多副本部署使用同一把私钥，并通过可信渠道向客户端分发从该私钥导出的 PEM 公钥。可通过 `/repository/<仓库名>/public_key` 核对当前公钥。

Proxy 通过上游 HTTPS 的 `public_key` 端点获取验签公钥。Arka 可识别 Hex.pm，以及使用 `/repos/<名称>` 或 `/repository/<名称>` 路径的上游仓库名。自定义地址可用 `ARKA_HEX_UPSTREAMS_JSON` 指定上游仓库名，例如 `{"hex-proxy":{"upstreamRepository":"vendor"}}`。在同一条目中设置 `upstreamPublicKey` 可固定上游的 PEM 公钥。连接非 HTTPS 上游时必须固定公钥。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name hex-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name hex-hosted --type hosted --format hex | jq -er .id)
proxy=$(arkactl --json repo create --name hex-proxy --type proxy --format hex \
  --upstream-url https://repo.hex.pm | jq -er .id)
arkactl repo create --name hex-group --type group --format hex --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/hex-hosted"
export READ="$ARKA_URL/repository/hex-group"
```

## 构建与发布

```bash
HEX_API_URL="$WRITE/api" HEX_API_KEY="$ARKA_WRITE_TOKEN" mix hex.publish package --yes
```

## 配置客户端

```bash
mix hex.repo add hex-group "$READ" --public-key ./trusted-hex-public.pem
```

```elixir
{:acme_widget, "== 1.2.3", repo: "hex-group"}
```

客户端配置中的名称必须与 Arka 仓库名一致。访问私有仓库时，可在 `mix hex.repo add` 命令中加上 `--auth-key "$ARKA_READ_TOKEN"`。直接下载归档时也可使用 Bearer 令牌。

```bash
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_READ_TOKEN" \
  "$READ/tarballs/acme_widget-1.2.3.tar" -o acme_widget-1.2.3.tar
sha256sum -c acme_widget-1.2.3.tar.sha256
```

Group 按成员顺序合并已发布版本，并以自身仓库名重新签名。

| 现象 | 排查方法 |
|---|---|
| `mix deps.get` 报告包不存在，归档仍可下载 | 检查 `GET /packages/<name>` 和 `GET /names` 的响应格式。Hex 客户端使用二进制索引记录。 |
| 签名验证失败 | 核对客户端固定的公钥，确认客户端配置名与 Arka 仓库名一致。 |
| 令牌不生效 | 核对令牌所属账号的仓库权限，检查发布时的 `HEX_API_KEY` 或读取时的 `--auth-key` 是否生效。 |

[Hex 仓库配置](https://hex.hexdocs.pm/Mix.Tasks.Hex.Repo.html) · [构建 Hex Registry](https://hex.hexdocs.pm/Mix.Tasks.Hex.Registry.html)
