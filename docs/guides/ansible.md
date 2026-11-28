# Ansible Galaxy 集合仓库

使用 Ansible Galaxy v3 交付 collections。服务提供集合版本、导入任务和归档。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name ansible-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name ansible-hosted --type hosted --format ansible | jq -er .id)
proxy=$(arkactl --json repo create --name ansible-proxy --type proxy --format ansible \
  --upstream-url https://galaxy.ansible.com | jq -er .id)
arkactl repo create --name ansible-group --type group --format ansible --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/ansible-hosted"
export READ="$ARKA_URL/repository/ansible-group"
```

## 发布集合

```bash
ansible-galaxy collection build ./my_collection
export ANSIBLE_GALAXY_SERVER_LIST=arka
export ANSIBLE_GALAXY_SERVER_ARKA_URL="$WRITE/api/"
export ANSIBLE_GALAXY_SERVER_ARKA_USERNAME="$ARKA_PUBLISH_USER"
export ANSIBLE_GALAXY_SERVER_ARKA_PASSWORD="$ARKA_WRITE_TOKEN"
ansible-galaxy collection publish acme-tools-1.2.3.tar.gz --server arka
```

Ansible Core 2.19.9 的内置 `token` 配置会发送 `Authorization: Token …`，Arka 对该认证方案返回 HTTP 401。上面的 `username/password` 配置让官方 CLI 使用 Basic，Arka Token 可作密码。当前认证后的 `POST /api/v3/artifacts/collections/` 仍会返回 HTTP 400 `invalid gzip package`。CLI 以 base64 传送 multipart 文件，Arka 将段内容直接交给 gzip 读取。修复前，CI 可用下列接口上传同一个归档。Wave 3 已验证直接上传后的冷缓存 `ansible-galaxy collection install`。

```bash
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T acme-tools-1.2.3.tar.gz "$WRITE/artifacts/acme-tools-1.2.3.tar.gz"
```

## 安装

```bash
export ANSIBLE_GALAXY_SERVER_LIST=arka
export ANSIBLE_GALAXY_SERVER_ARKA_URL="$READ/api/"
export ANSIBLE_GALAXY_SERVER_ARKA_USERNAME="$ARKA_READ_USER"
export ANSIBLE_GALAXY_SERVER_ARKA_PASSWORD="$ARKA_READ_TOKEN"
ansible-galaxy collection install 'acme.tools:==1.2.3' --server arka -p "$(mktemp -d)"
```

Group 统一查找内部集合和上游。私有 Group 使用消费账号的 Basic 凭据。开放匿名读取时可省略这两项。Proxy 上游填写提供 Galaxy v3 的站点根，客户端 URL 则以 `/api/` 结尾。

| 现象 | 定位与处理 |
|---|---|
| 发现返回 401 | 核对客户端是否配置 Basic，以及 `GET /api/` 在有效凭据下是否返回 200。 |
| 版本查不到 | 核对 `galaxy.yml` 的 namespace、name 与 version，以及 `/api/v3/collections/<namespace>/<name>/versions/`。 |
| 发布卡在任务等待 | 回读 publish 的 `Location` 与任务 JSON，确认公开域名能被客户端解析。 |

[Ansible 集合发布](https://docs.ansible.com/projects/ansible-core/devel/dev_guide/developing_collections_distributing.html)
