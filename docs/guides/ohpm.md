# HarmonyOS OHPM 仓库、HAR 分发与客户端兼容性

Arka 可存储 HAR、提供包版本元数据和归档下载。官方 OHPM 5.0.2 在读取由直接上传 HAR 推导出的元数据后拒绝安装；已有 HTTP 校验结果不足以验收真机或 CI 安装。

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

华为 ohpm-repo 支持其自有的发布身份、密钥或路径限定 `:_auth` / `:_read_auth` 凭据。Arka 数据面支持 Basic 和 Arka Bearer Token。本次未验证两者的发布凭据交换；部署前使用目标 CLI 及服务账号测试私有读写。官方命令的形式为 `ohpm publish widget.har --publish_registry "$WRITE"`。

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

驱动还接受在包根 PUT 带 `versions`、`dist-tags` 和 `_attachments` 的发布文档；归档放在 `包名/-/文件名`。直接上传 HAR 推导出来的版本记录仅包含 name、version 及 dist。固定版本能避免依赖缺失的 latest 标签，但无法解决客户端对仓库类型的判断。

| 现象 | 定位与处理 |
|---|---|
| 已获取元数据，随后报 tool does not support this registry | 5.0.2 对自建源检查响应头 `package-type: ohpm` 或版本元数据的 `_ohpmVersion`。当前直接上传样本两者均缺失，CLI 在下载前终止。 |
| 可以下载 HAR，按包名找不到版本 | 核对 `包名/-/包名-版本.har` 中的版本，检查 `versions` 和 `dist-tags`，再查 Group 成员可见性。 |
| 私有源认证失败 | 先用同一账号的 Arka Token 检查 HTTPS 数据面，分别记录 OHPM 版本、访问路径和认证方式。 |

[华为官方 CLI 安装](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-command-line-building-app/) · [OHPM 客户端配置](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-ohpmrc/)
