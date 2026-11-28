# Hugging Face 模型文件仓库

Hosted 提供模型的 `resolve` 路径和元数据，Proxy 用于从上游拉取模型。客户端可使用官方 `hf` 命令或 `huggingface_hub` 库。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name huggingface-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name huggingface-hosted --type hosted --format huggingface | jq -er .id)
proxy=$(arkactl --json repo create --name huggingface-proxy --type proxy --format huggingface \
  --upstream-url https://huggingface.co | jq -er .id)
arkactl repo create --name huggingface-group --type group --format huggingface --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/huggingface-hosted"
export READ="$ARKA_URL/repository/huggingface-group"
```

## 发布文件

为已审核的文件指定固定的 40 位十六进制修订号。CI 发布时记录文件清单及各文件的 SHA-256 校验值。

```bash
revision=0123456789abcdef0123456789abcdef01234567
for file in config.json model.safetensors; do
  curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN"   \
  -T "$file" "$WRITE/acme/model/resolve/$revision/$file"
done
```

## 下载与认证

```bash
export HF_ENDPOINT="$READ"
export HF_TOKEN="$ARKA_READ_TOKEN"
export HF_HOME="$(mktemp -d)"
hf download acme/model config.json model.safetensors --revision "$revision" --local-dir ./model
```

Group 按成员顺序查找模型及其文件。需要跨成员下载多个文件时，将完整的文件清单签入版本库，并用它核对实际下载结果。访问受限的上游时，由管理员为 Proxy 配置上游服务账号的令牌，并确认该部署有权访问对应的受限（gated）模型。客户端使用 Arka 签发的读取令牌。

| 现象 | 排查方法 |
|---|---|
| `hf` 未使用指定端点 | 确认在导入 `huggingface_hub` 前已设置 `HF_ENDPOINT`，并保留 `/repository/<name>` 路径。 |
| HEAD 成功，文件下载失败 | 核对 `X-Repo-Commit`、`ETag`、内容长度和重定向目标。可先关闭客户端的 Xet 扩展，排除额外协议的影响。 |
| 下载到非预期版本的文件 | 指定完整的修订号，使用新的 `HF_HOME` 重新下载，然后核对文件清单和内容哈希。 |

[Hugging Face CLI](https://huggingface.co/docs/huggingface_hub/en/guides/cli) · [客户端环境变量](https://huggingface.co/docs/huggingface_hub/package_reference/environment_variables)
