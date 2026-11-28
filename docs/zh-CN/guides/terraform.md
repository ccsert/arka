# Terraform 模块与 Provider 仓库

Arka 按模块版本和 Provider 平台保存归档，并提供版本、下载和校验元数据。Terraform CLI 根据主机名通过 HTTPS 发现仓库服务。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name terraform-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name terraform-hosted --type hosted --format terraform | jq -er .id)
proxy=$(arkactl --json repo create --name terraform-proxy --type proxy --format terraform \
  --upstream-url https://registry.terraform.io | jq -er .id)
arkactl repo create --name terraform-group --type group --format terraform --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/terraform-hosted"
export READ="$ARKA_URL/repository/terraform-group"
```

## 向 Hosted 发布模块或 Provider

```bash
tar -czf network.tar.gz -C modules/network .
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T network.tar.gz "$WRITE/modules/acme/network/aws/1.2.3/network.tar.gz"

file=terraform-provider-widget_1.2.3_linux_amd64.zip
sha256sum "$file" > SHA256SUMS
for item in "$file" SHA256SUMS; do
  curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN"   \
  -T "$item" "$WRITE/providers/acme/widget/1.2.3/$item"
done
```

发布多个平台的 Provider 时，应使用同一份完整的校验清单。上线前核对 Provider 的签名、受信任的签名者、校验和文件及锁文件。第三批客户端测试使用官方 Terraform CLI 验证了模块流程。

## 配置服务发现与认证

配置 HTTPS 反向代理，将 `GET /.well-known/terraform.json` 转发到选定 Arka Group 的同名发现端点。该端点返回 `modules.v1` 和 `providers.v1`，返回的服务 URL 应与 Terraform 实际访问的公网主机一致。Terraform 命名空间及模块地址中的 Provider 段均不包含 Arka 仓库名。对于私有服务，通过 Terraform CLI 的凭据块或 `TF_TOKEN_packages_example_org` 环境变量提供读取令牌。

```hcl
module "network" {
  source  = "packages.example.org/acme/network/aws"
  version = "1.2.3"
}
```

在新的工作目录中运行 `terraform init -input=false` 和 `terraform validate`。服务发现和归档下载各有独立的 HTTP 请求。使用私有模块时，应单独验证归档下载器能否使用部署提供的认证方式。Proxy 上游应提供相同的版本接口，Group 按 Hosted、Proxy 的顺序添加两个独立的仓库。

| 现象 | 排查方法 |
|---|---|
| 主机不提供模块服务 | 检查主机根路径下的发现端点、HTTPS CA、服务标识和返回的 URL。 |
| 无法下载模块归档 | 检查版本 API、下载接口的响应和 `X-Terraform-Get` URL，确认指向预期的 Group。 |
| Provider 安装或校验失败 | 核对操作系统、CPU 架构、ZIP 文件名、`SHA256SUMS`、签名和 `.terraform.lock.hcl`。 |

[Terraform 模块仓库协议](https://developer.hashicorp.com/terraform/internals/module-registry-protocol) · [Terraform Provider 仓库协议](https://developer.hashicorp.com/terraform/internals/provider-registry-protocol)
