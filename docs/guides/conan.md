# Conan 2 Remote、上传与 revision 下载

Conan 2 将 recipe revision、package ID 和 package revision 分开寻址。构建和下载验收使用不同的 CONAN_HOME，以免本地包缓存遮住服务端问题。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name conan-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name conan-hosted --type hosted --format conan | jq -er .id)
proxy=$(arkactl --json repo create --name conan-proxy --type proxy --format conan \
  --upstream-url https://center2.conan.io | jq -er .id)
arkactl repo create --name conan-group --type group --format conan --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/conan-hosted"
READ="$ARKA_URL/repository/conan-group"
```

## 注册 Remote

```bash
conan remote add arka-write "$WRITE"
conan remote add arka-read "$READ"
# 交互式输入对应 Arka API Token 作为密码
conan remote login arka-write "$ARKA_USER"
conan remote login arka-read "$ARKA_USER"
conan remote list
```

`remote add` 的 URL 到仓库名称为止。客户端自动请求 `v1/ping` 或 `v2/ping`，使用 Basic 调 `v2/users/authenticate` 换取会话，再通过 Bearer 访问资源。CI 可给名为 `wave` 的 remote 注入 `CONAN_PASSWORD_WAVE` 后执行 `conan remote login wave "$ARKA_USER"`。

## 上传与下载

```bash
conan profile detect
conan create .
conan upload widget/1.2.3 --remote arka-write --confirm
conan list 'widget/1.2.3#*:*#*' --format=json
# 在已经配置 arka-read 的消费端工作目录执行
conan download widget/1.2.3 --remote arka-read
```

按名称下载时，Conan 会枚举 recipe revision 下的二进制 package ID。Arka 通过 revision 的 `search` 端点返回这些 ID 及其 settings 和 options。需要指定二进制时，记录上传输出中的完整引用 `widget/1.2.3#RREV:PACKAGE_ID#PREV`，用 `conan download '完整引用' --remote arka-read` 下载，随后用 `conan cache path '完整引用'` 定位文件并比对校验和。

| 现象 | 定位与处理 |
|---|---|
| 登录失败 | 检查 remote 根地址、账号读权限及 Token 有效期。避免在地址末尾手动追加 v2。 |
| 按名称下载找不到二进制 | 核对目标 recipe revision，以及二进制是否已上传、对消费账号可见。 |
| 构建出的包 ID 与预期不同 | 核对 host/build profiles、settings、options 和 recipe revision。先用相同 profiles 重建，再比较 package ID。 |

[Conan 2 下载命令与引用](https://docs.conan.io/2/reference/commands/download.html)
