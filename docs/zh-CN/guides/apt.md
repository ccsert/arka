# Debian / Ubuntu 的 APT 仓库与 Release 验签

Hosted 根据 `.deb` 中的 control 信息生成 pool 路径、`Packages` 与 `Release`。客户端按发行版、组件、架构选取索引，以下示例使用 `stable/main`。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name apt-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name apt-hosted --type hosted --format apt | jq -er .id)
proxy=$(arkactl --json repo create --name apt-proxy --type proxy --format apt \
  --upstream-url https://deb.debian.org/debian | jq -er .id)
arkactl repo create --name apt-group --type group --format apt --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/apt-hosted"
READ="$ARKA_URL/repository/apt-group"
```

## 发布 Debian 包

```bash
dpkg-deb --root-owner-group -Zgzip --build ./widget widget_1.2.3_arm64.deb
dpkg-deb -f widget_1.2.3_arm64.deb Package Version Architecture
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T widget_1.2.3_arm64.deb "$WRITE/widget_1.2.3_arm64.deb"
```

在 `./widget/DEBIAN/control` 声明包名、版本、维护者、描述及真实架构。Arka 原生解析 `control.tar.gz`、`control.tar.xz`、`control.tar.zst` 与未压缩 `control.tar`，将裸文件名映射为 `pool/main/…`。索引里的 `Filename` 是实际下载路径。

## 部署可信公钥并配置消费端

在 Arka 安全管理中为对外提供索引的 Hosted 或 Group 配置 RSA 签名密钥。组生成自己的 Release。从对应 Group 的 `key.gpg` 取公钥，核对运维发布的指纹，安装到 `/etc/apt/keyrings/arka.asc`（允许 `_apt` 读取）。直连 Proxy 时使用上游发行版密钥和 suite。

```text
# /etc/apt/sources.list.d/arka.list
deb [signed-by=/etc/apt/keyrings/arka.asc] https://packages.example.org/repository/apt-group stable main
```

由部署工具生成 `/etc/apt/auth.conf.d/arka.conf`，仅 root 可读，替换下列占位符。将凭据限定到 Arka 仓库路径。

```text
machine packages.example.org/repository/apt-group
login READER
password READ_TOKEN
```

```bash
sudo apt-get update
apt-cache policy widget
apt-get download widget=1.2.3
dpkg-deb -I widget_1.2.3_arm64.deb
```

## 自动刷新签名与轮换密钥

为已绑定 RSA 签名密钥的 Hosted 或 Group 开启刷新。下例每 6 小时生成新的 Release，声明 24 小时有效期。

```bash
arkactl repo update "$REPO_ID" --apt-signature-refresh-seconds 21600 \
  --apt-signature-validity-seconds 86400
arkactl jobs enqueue metadata_reindex --repo-id "$HOSTED_REPO_ID"
```

API 对应 `formatConfig.aptSignatureRefreshSeconds` 和 `formatConfig.aptSignatureValiditySeconds`。刷新间隔为 60–604800 秒，填 0 关闭。有效期须长于刷新间隔，最长 30 天，省略时取 24 小时与三倍刷新间隔中的较大值。Hosted 和 Group 在读取索引时按时间窗口、包内容及活动密钥生成签名。直连 Proxy 继续使用上游签名。Hosted 的元数据重建任务也会生成三个文件。

检查 `Release`、`InRelease` 或 `Release.gpg` 响应的 `X-Arka-APT-Signed-At`、`X-Arka-APT-Refresh-At` 和 `X-Arka-APT-Valid-Until`。临近到期的响应带有 `Warning`。客户端以 Release 正文的 `Valid-Until` 为准。

轮换时先创建预置密钥，再把旧公钥和新公钥一起分发到客户端 keyring。确认客户端已部署更新后，原子激活新密钥。新的索引请求自动使用新密钥签名。待旧 Release 的有效期结束后，可从客户端移除旧公钥。

```bash
jq -n --arg id "$REPO_ID" \
  '{name:"apt-next",algorithm:"rsa-2048",repoId:$id,staged:true}' > apt-next.json
new_key=$(arkactl --json security signing-keys generate apt-next.json | jq -er .id)
arkactl --json security signing-keys public-key "$new_key" | jq -er .publicKeyArmored > apt-next.asc
# 分发并核对客户端 keyring，再启用。
arkactl security signing-keys activate "$new_key"
```

## 排障与完整性核对

APT 通过可信 Release 签名验证索引，并按索引属性核对包。验收时额外比对精确版本 `.deb` 的 SHA-256，检查 `Filename` 和架构与业务构建一致。

| 现象 | 定位与处理 |
|---|---|
| 上传拒绝 Debian control 归档 | 检查 `control.tar` 是否为 gzip、xz、zstd 或未压缩 tar，压缩前后体积不超过 16 MiB，且 `control` 文件不超过 1 MiB。 |
| NO_PUBKEY 或仓库没有签名 | 核验签名密钥是否绑定到客户端访问的仓库、`dists/stable/InRelease` 和 keyring 指纹。矩阵的 `trusted=yes` 只用于未配置签名的临时实例。 |
| Unable to locate package | 检查 `dpkg --print-architecture` 和 `dists/stable/main/binary-架构/Packages`，核对 Group 成员和包的 Architecture。 |

[Arka 签名密钥运维](../../OPERATIONS.md) · [供应链安全](../security-and-governance.md) · [APT 源配置](https://manpages.debian.org/stable/apt/sources.list.5.en.html)
