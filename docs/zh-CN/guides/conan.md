# Conan 2 Remote、上传与 revision 下载

Conan 2 单独寻址 recipe revision、package ID 与 package revision。生产验收应为发布端和消费端配置不同的 `CONAN_HOME`，验证冷缓存下载。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name conan-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name conan-hosted --type hosted --format conan | jq -er .id)
proxy=$(arkactl --json repo create --name conan-proxy --type proxy --format conan \
  --upstream-url https://center2.conan.io | jq -er .id)
arkactl repo create --name conan-group --type group --format conan --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/conan-hosted"
READ="$ARKA_URL/repository/conan-group"
```

## 注册并登录 Remote

```bash
conan remote add arka-write "$WRITE"
conan remote add arka-read "$READ"
# 交互式输入对应 Arka API Token 作为密码
conan remote login arka-write "$ARKA_USER"
conan remote login arka-read "$ARKA_USER"
conan remote list
```

`remote add` 的 URL 到仓库名称为止。客户端自动请求 `v1/ping` 或 `v2/ping`，使用 Basic 调 `v2/users/authenticate` 换取会话，再通过 Bearer 访问资源。CI 可给名为 `wave` 的 remote 注入 `CONAN_PASSWORD_WAVE` 后执行 `conan remote login wave "$ARKA_USER"`。

## 上传、锁定完整引用并下载

```bash
conan profile detect
conan create .
conan upload widget/1.2.3 --remote arka-write --confirm
conan list 'widget/1.2.3#*:*#*' --format=json
# 在已经配置 arka-read 的消费端工作目录执行
conan download widget/1.2.3 --remote arka-read
```

按名称下载时，Conan 会枚举 recipe revision 下的二进制 package ID。Arka 通过 revision 的 `search` 端点返回这些 ID 及其 settings 和 options。需要指定二进制时，记录上传输出中的完整引用 `widget/1.2.3#RREV:PACKAGE_ID#PREV`，用 `conan download '完整引用' --remote arka-read` 下载，随后用 `conan cache path '完整引用'` 定位文件并比对校验和。

## 排障

| 现象 | 定位与处理 |
|---|---|
| 登录失败 | 检查 remote 根地址、账号读权限及 Token 有效期。避免在地址末尾手动追加 v2。 |
| 按名称下载找不到二进制 | 核对目标 recipe revision，以及二进制是否已上传、对消费账号可见。 |
| 构建出的包 ID 与预期不同 | 核对 host/build profiles、settings、options 和 recipe revision。先用相同 profiles 重建，再比较 package ID。 |

[Conan 2 下载命令与引用](https://docs.conan.io/2/reference/commands/download.html)
