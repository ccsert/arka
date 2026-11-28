# Terraform 模块和 Provider Registry

Arka 按模块版本和 provider 平台保存归档，并提供版本、下载和校验元数据。Terraform CLI 使用 HTTPS 按主机名完成服务发现。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name terraform-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name terraform-hosted --type hosted --format terraform | jq -er .id)
proxy=$(arkactl --json repo create --name terraform-proxy --type proxy --format terraform \
  --upstream-url https://registry.terraform.io | jq -er .id)
arkactl repo create --name terraform-group --type group --format terraform --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/terraform-hosted"
export READ="$ARKA_URL/repository/terraform-group"
```

## 发布 Hosted 模块或 Provider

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

多个平台应发布同一份完整校验清单。上线前验证所用 provider 的签名、受信任签名者、checksum 文件及锁文件。Wave 3 使用官方 Terraform 验证模块流程。

## 设置发现与认证

让 HTTPS 反向代理把 `GET /.well-known/terraform.json` 转发到选定的 Arka Group 的同名发现端点。该端点返回 `modules.v1` 和 `providers.v1`，服务 URL 应和 Terraform 所访问的公网主机一致。Terraform namespace 及模块 provider segment 不包含仓库名。私有服务通过 Terraform CLI 凭据块或 `TF_TOKEN_packages_example_org` 交付读 Token。

```hcl
module "network" {
  source  = "packages.example.org/acme/network/aws"
  version = "1.2.3"
}
```

用新的工作目录运行 `terraform init -input=false` 和 `terraform validate`。私有模块需要单独验证归档下载器能使用部署提供的认证方式，服务发现和归档下载属于不同的 HTTP 步骤。Proxy 上游选择能够提供相同版本接口的 registry，Group 按独立的 Hosted、Proxy 顺序配置。

| 现象 | 定位与处理 |
|---|---|
| host 不提供模块服务 | 检查根发现路由、HTTPS CA、服务标识和返回 URL。 |
| 拉不到模块归档 | 检查版本 API、download 响应和 `X-Terraform-Get` URL，确认指向预期 Group。 |
| Provider 安装或校验失败 | 核对 OS/架构、ZIP 文件名、SHA256SUMS、签名和 `.terraform.lock.hcl`。 |

[Terraform Module Registry 协议](https://developer.hashicorp.com/terraform/internals/module-registry-protocol) · [Terraform Provider Registry 协议](https://developer.hashicorp.com/terraform/internals/provider-registry-protocol)
