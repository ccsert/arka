# YUM / DNF 仓库、RPM 包与元数据签名

Arka 从 RPM 头生成 repository metadata。Proxy 的上游基址应指向含 repodata/repomd.xml 的具体版本及架构目录。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name rpm-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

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

## 消费端 .repo

为 Group 绑定 Arka RSA 签名密钥并分发已核对指纹的公钥。`gpgcheck` 校验包签名，`repo_gpgcheck` 校验 repomd 签名；两类公钥可能由不同团队维护。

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

对私有源，通过密钥部署系统写入凭据并限制文件读取权限。Arka 元数据公钥可从 `$READ/repodata/repomd.xml.key` 取得。DNF 5 提供 download；使用 DNF 4 的机器需安装对应下载插件。

```bash
dnf --disablerepo='*' --enablerepo=arka makecache
dnf --disablerepo='*' --enablerepo=arka download widget-1.2.3-1.noarch
rpm --checksig widget-1.2.3-1.noarch.rpm
```

| 现象 | 定位与处理 |
|---|---|
| repomd.xml 返回 404 | 检查 baseurl 是否多加 repodata，Proxy 是否指向含 repodata 的仓库根目录。 |
| GPG 校验失败 | 分别检查 `repodata/repomd.xml.asc`、RPM 自身签名、两份可信公钥及轮换时间。矩阵覆盖临时无签名仓库的元数据下载与字节校验。 |
| dnf 找不到包但已上传 | 对照 `rpm -qp` 输出的名称、EVR 和架构。核对客户端启用的仓库及 `primary` 索引。 |

[Arka 签名密钥运维](../OPERATIONS.md) · [DNF 配置参考](https://dnf.readthedocs.io/en/latest/conf_ref.html)
