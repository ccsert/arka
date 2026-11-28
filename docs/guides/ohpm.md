# HarmonyOS OHPM 仓库、HAR 分发与客户端兼容性

Arka 可存储 HAR、提供包版本元数据和归档下载。官方 OHPM 5.0.2 可通过 RSA 签名登录或 Arka API Token 发布，并安装指定版本。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name ohpm-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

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

安装华为 Command Line Tools 中的官方 ohpm，先运行 `ohpm --version`。可将下列内容写入用户的 `~/.ohpm/.ohpmrc`，或向 `ohpm install` 明确传入目标。发布和消费分别使用 Hosted 与 Group。

```ini
registry=https://packages.example.org/repository/ohpm-group/
publish_registry=https://packages.example.org/repository/ohpm-hosted/
strict_ssl=true
```

```bash
ohpm info widget --registry "$READ/"
ohpm install widget@1.2.3 --registry "$READ/"
```

## 签名登录与发布

为发布者创建独立 Arka 成员账号，授予 Hosted 仓库及目标包路径的写权限。由平台管理员登记发布 ID、成员 UUID 和 RSA 公钥。每个发布身份使用独立 ID。私钥留在发布端，使用非空口令加密。

```bash
ssh-keygen -t rsa -b 3072 -m PEM -f ohpm-publisher
jq -n --arg userId "$PUBLISHER_USER_ID" --rawfile publicKey ohpm-publisher.pub \
  '{ohpmPublishKeys:[{publishId:"project-a-publisher",userId:$userId,publicKey:$publicKey}]}' \
  > ohpm-format.json
arkactl repo update "$HOSTED_REPO_ID" --format-config ohpm-format.json
ohpm publish widget.har --publish_registry "$WRITE/" --publish_id project-a-publisher \
  --key_path "$PWD/ohpm-publisher"
```

更新 `formatConfig.ohpmPublishKeys` 会替换绑定列表，空数组可清除绑定。签名登录使用客户端原生的 RSA-SHA256 v1 请求，校验时间戳并在 PostgreSQL 中保证 nonce 单次使用。交换出的 5 分钟令牌仅能发起对应仓的发布类请求，每次请求仍执行 RBAC 和内容选择器。禁用成员或撤销仓写权限会阻止继续发布。

自动化发布也可通过私有配置文件，将 `//packages.example.org/repository/ohpm-hosted/:_auth` 设为有写权限的 Arka API Token。私有安装将 Group 路径限定的 `:_read_auth` 设为消费账号的 Token。

## 通过数据面交付并检查 HAR

```bash
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T widget-1.2.3.har "$WRITE/widget/-/widget-1.2.3.har"
curl -fsS -H "Authorization: Bearer $ARKA_READ_TOKEN" "$READ/widget" \
  | jq '.versions["1.2.3"].dist'
curl -fsS -H "Authorization: Bearer $ARKA_READ_TOKEN" \
  "$READ/widget/-/widget-1.2.3.har" -o received.har
cmp widget-1.2.3.har received.har
```

驱动还接受在包根 PUT 带 `versions`、`dist-tags` 和 `_attachments` 的发布文档。直接上传 HAR 时，Arka 从归档内与包名、版本匹配的 `oh-package.json5` 读取版本元数据，并在包元数据响应上提供 `package-type: ohpm`。只通过归档提供版本时，Arka 为可见版本生成 `latest`，优先选择最新的稳定版本。

| 现象 | 定位与处理 |
|---|---|
| 已获取元数据，随后报 tool does not support this registry | 检查包元数据响应和反向代理是否提供 `package-type: ohpm`。 |
| 可以下载 HAR，按包名找不到版本 | 核对 `包名/-/包名-版本.har` 中的版本，检查 `versions` 和 `dist-tags`，再查 Group 成员可见性。 |
| 私有源认证失败 | 先用同一账号的 Arka Token 检查 HTTPS 数据面，分别记录 OHPM 版本、访问路径和认证方式。 |

[华为官方 CLI 安装](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-command-line-building-app/) · [OHPM 客户端配置](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-ohpmrc/)
