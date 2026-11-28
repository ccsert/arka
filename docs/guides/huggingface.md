# Hugging Face 模型文件仓库

Hosted 提供模型 resolve 路径与元数据，Proxy 适用于拉取上游模型。消费使用官方 hf 或 huggingface_hub。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name huggingface-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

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

为已审核文件使用固定的 40 位十六进制修订号。CI 发布时记录文件清单与 SHA-256。

```bash
revision=0123456789abcdef0123456789abcdef01234567
for file in config.json model.safetensors; do
  curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN"   \
  -T "$file" "$WRITE/acme/model/resolve/$revision/$file"
done
```

## 下载及认证

```bash
export HF_ENDPOINT="$READ"
export HF_TOKEN="$ARKA_READ_TOKEN"
export HF_HOME="$(mktemp -d)"
hf download acme/model config.json model.safetensors --revision "$revision" --local-dir ./model
```

Group 按成员查找模型及其文件。需要跨成员下载多文件时，签入并核对完整文件清单。访问受限上游时，由管理员为 Proxy 配置上游服务账号 Token，确保部署允许其合法访问对应 gated 模型；客户端使用 Arka 发放的读 Token。

| 现象 | 定位与处理 |
|---|---|
| hf 不识别端点 | 确认 HF_ENDPOINT 在导入 huggingface_hub 前设置，并保留 `/repository/<name>`。 |
| HEAD 成功但文件提取失败 | 对照 `X-Repo-Commit`、ETag、内容长度和重定向目标。可先关闭客户端 Xet 扩展排除额外协议。 |
| 读到意外文件版本 | 使用完整 revision 和新的 HF_HOME 重跑，核对文件清单及内容哈希。 |

[Hugging Face CLI](https://huggingface.co/docs/huggingface_hub/en/guides/cli) · [客户端环境变量](https://huggingface.co/docs/huggingface_hub/package_reference/environment_variables)
