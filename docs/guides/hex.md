# Hex / Elixir 私有包仓库

Hosted 接收 Hex 归档。Arka 为 Hosted、Proxy 和 Group 提供签名的 Hex Registry v2 索引，并保留 `/api/packages/<name>` JSON 查询。

## 配置签名

为 Arka 挂载至少 2048 位的 RSA PEM 私钥。默认路径为 `/run/secrets/arka_hex_signing_key`，也可用 `ARKA_HEX_SIGNING_KEY_FILE` 指定路径。多副本部署使用同一把私钥，并将导出的 PEM 公钥通过受信渠道分发给客户端。`/repository/<仓库名>/public_key` 提供当前公钥，可用于核对。

Proxy 通过上游 HTTPS 的 `public_key` 取得验证密钥。Arka 可识别 Hex.pm 及 `/repos/<名称>`、`/repository/<名称>` 路径的上游名称。自定义地址可用 `ARKA_HEX_UPSTREAMS_JSON` 指定上游仓库名，例如 `{"hex-proxy":{"upstreamRepository":"vendor"}}`。在同一条目中设置 `upstreamPublicKey` 可固定上游 PEM 公钥。非 HTTPS 上游必须固定公钥。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name hex-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name hex-hosted --type hosted --format hex | jq -er .id)
proxy=$(arkactl --json repo create --name hex-proxy --type proxy --format hex \
  --upstream-url https://repo.hex.pm | jq -er .id)
arkactl repo create --name hex-group --type group --format hex --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/hex-hosted"
export READ="$ARKA_URL/repository/hex-group"
```

## 构建及发布

```bash
HEX_API_URL="$WRITE/api" HEX_API_KEY="$ARKA_WRITE_TOKEN" mix hex.publish package --yes
```

## 配置消费

```bash
mix hex.repo add hex-group "$READ" --public-key ./trusted-hex-public.pem
```

```elixir
{:acme_widget, "== 1.2.3", repo: "hex-group"}
```

客户端配置名需与 Arka 仓库名一致。私有消费仓可在 `mix hex.repo add` 时用 `--auth-key "$ARKA_READ_TOKEN"` 提供读 Token。直接下载归档也可以使用 Bearer Token。

```bash
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_READ_TOKEN" \
  "$READ/tarballs/acme_widget-1.2.3.tar" -o acme_widget-1.2.3.tar
sha256sum -c acme_widget-1.2.3.tar.sha256
```

Group 按成员顺序合并发布版本，并用自己的仓库名重新签名。

| 现象 | 定位与处理 |
|---|---|
| mix deps.get 说包不存在，但归档可下载 | 检查 `GET /packages/<name>` 和 `GET /names` 的格式；原生 Hex 使用二进制 registry 记录。 |
| 签名验证失败 | 核对客户端固定的公钥，以及配置名是否与 Arka 仓库名一致。 |
| Token 不生效 | 核对 Token 的仓库权限，以及发布用 `HEX_API_KEY` 或消费用 `--auth-key` 是否生效。 |

[Hex 仓库配置](https://hex.hexdocs.pm/Mix.Tasks.Hex.Repo.html) · [Hex Registry 构建](https://hex.hexdocs.pm/Mix.Tasks.Hex.Registry.html)
