# Hex / Elixir 私有包仓库

Hosted 接收 Hex 归档，Arka 维护包和 release 的 HTTP 查询。原生 Hex 依赖解析涉及额外的 registry 数据和签名格式，上线前应运行对应矩阵。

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
mix hex.build
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T acme_widget-1.2.3.tar "$WRITE/tarballs/acme_widget-1.2.3.tar"
```

## 配置消费

```bash
mix hex.repo add arka "$READ"
```

```elixir
{:acme_widget, "== 1.2.3", repo: "arka"}
```

Hex 2.7.0 执行 `mix deps.get` 时访问 `/packages/<name>`，当前返回 HTTP 400 `invalid Hex repository path`。Arka 的 `/api/packages/<name>` 返回 JSON，Hex 原生解析器还需要二进制 registry 记录。部署要求原生依赖解析时，应等待该路径及格式修复并保持签名和来源校验。对于已审核的固定版本，CI 可显式下载归档，对照独立制品摘要并以受控源码依赖安装。

```bash
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_READ_TOKEN" \
  "$READ/tarballs/acme_widget-1.2.3.tar" -o acme_widget-1.2.3.tar
sha256sum -c acme_widget-1.2.3.tar.sha256
```

Group 按成员读取 Arka 提供的元数据与归档。Hex 上游的 registry API 和 CDN 可能分属不同域名，需要逐项验证代理接口与出站路由。

| 现象 | 定位与处理 |
|---|---|
| mix deps.get 说包不存在，但归档可下载 | 检查 `GET /packages/<name>` 和 `GET /names` 的格式；原生 Hex 使用二进制 registry 记录。 |
| 签名验证失败 | 检查公钥、签名和 registry 名称。禁止在生产禁用验证。 |
| Token 不生效 | 核对客户端是否发送 Bearer，并用受控 HTTPS 请求独立验证权限。 |

[Hex 仓库配置](https://hex.hexdocs.pm/Mix.Tasks.Hex.Repo.html) · [Hex Registry 构建](https://hex.hexdocs.pm/Mix.Tasks.Hex.Registry.html)
