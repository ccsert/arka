# Ansible Galaxy 集合仓库

通过 Ansible Galaxy v3 分发集合（collection）。Arka 提供集合版本、导入任务状态和归档下载。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name ansible-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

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

以上用户名和密码（`username/password`）配置使 Ansible Core 2.19.9 使用 HTTP Basic 认证，密码可以是 Arka 令牌。Galaxy 发布接口接受客户端发送的 multipart 请求，其中归档文件采用 Base64 编码。流水线中已有归档时，也可以直接上传。

```bash
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T acme-tools-1.2.3.tar.gz "$WRITE/artifacts/acme-tools-1.2.3.tar.gz"
```

## 安装集合

```bash
export ANSIBLE_GALAXY_SERVER_LIST=arka
export ANSIBLE_GALAXY_SERVER_ARKA_URL="$READ/api/"
export ANSIBLE_GALAXY_SERVER_ARKA_USERNAME="$ARKA_READ_USER"
export ANSIBLE_GALAXY_SERVER_ARKA_PASSWORD="$ARKA_READ_TOKEN"
ansible-galaxy collection install 'acme.tools:==1.2.3' --server arka -p "$(mktemp -d)"
```

Group 统一查找内部集合和上游集合。私有 Group 使用消费账号的 Basic 凭据。允许匿名读取时，可以省略用户名和密码。将 Proxy 上游设为提供 Galaxy v3 的站点根 URL，客户端 URL 则以 `/api/` 结尾。

| 现象 | 排查方法 |
|---|---|
| API 发现请求返回 401 | 确认客户端已配置 Basic 认证，再用有效凭据检查 `GET /api/` 是否返回 200。 |
| 找不到版本 | 核对 `galaxy.yml` 中的 `namespace`、`name` 和 `version`，并检查 `/api/v3/collections/<namespace>/<name>/versions/`。 |
| 发布一直等待导入任务 | 读取发布响应的 `Location` 头和任务 JSON，确认客户端可以解析公开域名。 |

[Ansible 集合发布](https://docs.ansible.com/projects/ansible-core/devel/dev_guide/developing_collections_distributing.html)
