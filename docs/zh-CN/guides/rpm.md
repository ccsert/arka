# YUM / DNF 仓库、RPM 包与元数据签名

Arka 从 RPM 文件头生成仓库元数据。Proxy 上游设为实际包含 `repodata/repomd.xml` 的版本及架构目录。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name rpm-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name rpm-hosted --type hosted --format rpm | jq -er .id)
proxy=$(arkactl --json repo create --name rpm-proxy --type proxy --format rpm \
  --upstream-url https://upstream.example.org/linux/9/BaseOS/x86_64/os/ | jq -er .id)
arkactl repo create --name rpm-group --type group --format rpm --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/rpm-hosted"
READ="$ARKA_URL/repository/rpm-group"
```

## 发布 RPM

```bash
rpm -qp --qf '%{NAME} %{VERSION}-%{RELEASE} %{ARCH}\n' widget-1.2.3-1.noarch.rpm
rpm --checksig widget-1.2.3-1.noarch.rpm
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T widget-1.2.3-1.noarch.rpm "$WRITE/widget-1.2.3-1.noarch.rpm"
```

Hosted 接收裸文件名或 `packages/…`。客户端按 repodata 中的 location 下载实际文件。向生产环境发布前，用组织的 RPM 包签名流程签署包体。

## 按发行版和架构生成 repodata

`repodataDepth` 为 0–5，默认 0，沿用仓库根目录的 `repodata/`。设为 2 时，使用两个目录段定位各自的 YUM 仓库根。每个根独立生成 `repomd.xml`、`primary.xml.gz`、`filelists.xml.gz` 和 `other.xml.gz`，索引记录的包路径相对于对应根。

```bash
arkactl repo create --name rpm-multi --type hosted --format rpm --repodata-depth 2
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T widget-1.2.3-1.x86_64.rpm \
  "$ARKA_URL/repository/rpm-multi/el9/x86_64/packages/widget-1.2.3-1.x86_64.rpm"
```

将客户端 `baseurl` 配到具体子树，例如 `/repository/rpm-multi/el9/x86_64/` 或 `/repository/rpm-multi/el8/aarch64/`。Group 需要设置匹配的深度才能提供相同子树。多层 Proxy 的上游基址放在这些层级之前，且上游目录树须与请求路径对应。启用分层前，将现有软件包导入目标目录。

## 配置 DNF 源与双层验签

为 Group 绑定 Arka RSA 签名密钥并分发已核对指纹的公钥。`gpgcheck` 校验包签名，`repo_gpgcheck` 校验 repomd 签名。两类公钥可能由不同团队维护。

```ini
# /etc/yum.repos.d/arka.repo
[arka]
name=Arka RPM
baseurl=https://packages.example.org/repository/rpm-group/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/ARKA-METADATA file:///etc/pki/rpm-gpg/ORG-RPM
username=READER
password=READ_TOKEN
```

对私有源，通过密钥部署系统写入凭据并限制文件读取权限。Arka 元数据公钥可从 `$READ/repodata/repomd.xml.key` 取得。DNF 5 提供 download。使用 DNF 4 的机器需安装对应下载插件。

```bash
dnf --disablerepo='*' --enablerepo=arka makecache
dnf --disablerepo='*' --enablerepo=arka download widget-1.2.3-1.noarch
rpm --checksig widget-1.2.3-1.noarch.rpm
```

## 排障与完整性核对

核对下载包的 Name、EVR 和 Arch，将它与构建产物逐字节或按 SHA-256 比对。分别检查仓库元数据签名和软件包签名。

| 现象 | 定位与处理 |
|---|---|
| repomd.xml 返回 404 | 检查 baseurl 是否多加 repodata，Proxy 是否指向含 repodata 的仓库根目录。 |
| GPG 校验失败 | 分别检查 `repodata/repomd.xml.asc`、RPM 自身签名、两份可信公钥及轮换时间。矩阵覆盖临时无签名仓库的元数据下载与字节校验。 |
| dnf 找不到包但已上传 | 对照 `rpm -qp` 输出的名称、EVR 和架构。核对客户端启用的仓库及 `primary` 索引。 |

[Arka 签名密钥运维](../../OPERATIONS.md) · [供应链安全](../security-and-governance.md) · [DNF 配置参考](https://dnf.readthedocs.io/en/latest/conf_ref.html)
