# HarmonyOS OHPM 仓库、HAR 分发与客户端兼容性

Arka 存储 HAR 归档，提供包版本元数据和归档下载。官方 OHPM 5.0.2 客户端支持通过 RSA 签名登录或 Arka API 令牌发布，也可以安装指定版本。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。Group 按配置顺序先查 Hosted，再查 Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name ohpm-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name ohpm-hosted --type hosted --format ohpm | jq -er .id)
proxy=$(arkactl --json repo create --name ohpm-proxy --type proxy --format ohpm \
  --upstream-url https://ohpm.openharmony.cn/ohpm/ | jq -er .id)
arkactl repo create --name ohpm-group --type group --format ohpm --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/ohpm-hosted"
READ="$ARKA_URL/repository/ohpm-group"
```

## 配置 OHPM 客户端

安装华为 Command Line Tools 提供的官方 `ohpm` 客户端，运行 `ohpm --version` 确认版本。将下列内容写入用户的 `~/.ohpm/.ohpmrc`，也可执行 `ohpm install` 时显式指定仓库。发布和安装分别使用 Hosted 和 Group。

```ini
registry=https://packages.example.org/repository/ohpm-group/
publish_registry=https://packages.example.org/repository/ohpm-hosted/
strict_ssl=true
```

```bash
ohpm info widget --registry "$READ/"
ohpm install widget@1.2.3 --registry "$READ/"
```

## 通过签名登录发布

为发布者创建独立的 Arka 成员账号，授予 Hosted 仓库及目标包路径的写权限。由平台管理员登记发布 ID、成员 UUID 和 RSA 公钥，每个发布身份使用独立的发布 ID。私钥保留在发布端，并使用非空口令加密。

将 `PUBLISHER_USER_ID` 设为发布成员的 UUID，将 `HOSTED_REPO_ID` 设为前面创建 Hosted 仓库时返回的 ID。

```bash
ssh-keygen -t rsa -b 3072 -m PEM -f ohpm-publisher
jq -n --arg userId "$PUBLISHER_USER_ID" --rawfile publicKey ohpm-publisher.pub \
  '{ohpmPublishKeys:[{publishId:"project-a-publisher",userId:$userId,publicKey:$publicKey}]}' \
  > ohpm-format.json
arkactl repo update "$HOSTED_REPO_ID" --format-config ohpm-format.json
ohpm publish widget.har --publish_registry "$WRITE/" --publish_id project-a-publisher \
  --key_path "$PWD/ohpm-publisher"
```

更新 `formatConfig.ohpmPublishKeys` 会替换整个绑定列表，传入空数组可清除所有绑定。签名登录使用客户端原生的 RSA-SHA256 v1 请求。Arka 校验时间戳，通过 PostgreSQL 确保每个 nonce 只能使用一次。换取的令牌有效期为 5 分钟，仅能在对应仓库发起发布类请求。Arka 仍会对每次请求执行 RBAC 和内容选择器检查。禁用成员或撤销仓库写权限后，该成员无法继续发布。

自动化发布也可以在私有配置文件中将 `//packages.example.org/repository/ohpm-hosted/:_auth` 设为有写权限的 Arka API 令牌。安装私有包时，为 Group 路径设置 `:_read_auth`，值为消费账号的读取令牌。

## 通过数据面上传并验证 HAR

```bash
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T widget-1.2.3.har "$WRITE/widget/-/widget-1.2.3.har"
curl -fsS -H "Authorization: Bearer $ARKA_READ_TOKEN" "$READ/widget" \
  | jq '.versions["1.2.3"].dist'
curl -fsS -H "Authorization: Bearer $ARKA_READ_TOKEN" \
  "$READ/widget/-/widget-1.2.3.har" -o received.har
cmp widget-1.2.3.har received.har
```

驱动也接受向包根路径发起 PUT，提交含有 `versions`、`dist-tags` 和 `_attachments` 的发布文档。直接上传 HAR 时，Arka 读取归档内包名和版本匹配的 `oh-package.json5`，提取版本元数据，并在包元数据响应中返回 `package-type: ohpm` 响应头。如果仅通过归档提供版本，Arka 会为可见版本生成 `latest` 标签，优先选取最新的稳定版本。

| 现象 | 排查方法 |
|---|---|
| 取得元数据后报 `tool does not support this registry` | 检查包元数据响应是否包含 `package-type: ohpm`，并确认反向代理保留了该响应头。 |
| 能下载 HAR，按包名查不到版本 | 核对 `包名/-/包名-版本.har` 中的版本和 `versions`、`dist-tags` 字段，再检查 Group 成员的可见性。 |
| 私有源认证失败 | 先用同一账号的 Arka 令牌检查 HTTPS 数据面，再分别记录 OHPM 版本、访问路径和认证方式。 |

[华为官方 CLI 安装](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-command-line-building-app/) · [OHPM 客户端配置](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-ohpmrc/)
