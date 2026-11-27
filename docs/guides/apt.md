# Debian / Ubuntu 的 APT 仓库与 Release 验签

Hosted 从 .deb 的 control 信息生成 pool 路径、Packages 和 Release。客户端按发行版、组件和架构选择索引。示例使用 stable/main。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name apt-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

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

在 `./widget/DEBIAN/control` 声明包名、版本、维护者、描述及真实架构。Arka 解析 gzip 压缩或未压缩的 control.tar，将裸文件名映射为 `pool/main/…`。索引里的 `Filename` 是实际下载路径。

## 配置消费端

在 Arka 安全管理中为对外提供索引的 Hosted 或 Group 配置 RSA 签名密钥。组生成自己的 Release；从对应 Group 的 `key.gpg` 取公钥，核对运维发布的指纹，安装到 `/etc/apt/keyrings/arka.asc`（允许 `_apt` 读取）。直连 Proxy 时使用上游发行版密钥和 suite。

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

| 现象 | 定位与处理 |
|---|---|
| 上传返回 unsupported Debian control archive compression | 将构建切换为 `dpkg-deb -Zgzip`，再检查 control 压缩格式。 |
| NO_PUBKEY 或仓库没有签名 | 核验签名密钥是否绑定到客户端访问的仓库、`dists/stable/InRelease` 和 keyring 指纹。矩阵的 `trusted=yes` 只用于未配置签名的临时实例。 |
| Unable to locate package | 检查 `dpkg --print-architecture` 和 `dists/stable/main/binary-架构/Packages`，核对 Group 成员和包的 Architecture。 |

[Arka 签名密钥运维](../OPERATIONS.md) · [APT 源配置](https://manpages.debian.org/stable/apt/sources.list.5.en.html)
