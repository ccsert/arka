# Helm Chart 仓库发布与锁版拉取

Arka 的 Helm 格式提供传统 Chart 仓库，客户端从 index.yaml 发现版本，再下载 .tgz。示例上游应提供相同布局的 Chart 仓库。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name helm-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name helm-hosted --type hosted --format helm | jq -er .id)
proxy=$(arkactl --json repo create --name helm-proxy --type proxy --format helm \
  --upstream-url https://upstream.example.org/repository/helm/ | jq -er .id)
arkactl repo create --name helm-group --type group --format helm --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/helm-hosted"
READ="$ARKA_URL/repository/helm-group"
```

## 打包和发布

`Chart.yaml` 至少给出 `apiVersion: v2`、`name: widget` 和 `version: 1.2.3`。在 chart 的上级目录执行，保留发布归档用于稍后比对。

```bash
helm lint ./widget
helm package ./widget
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -F chart=@widget-1.2.3.tgz "$WRITE/api/charts"
```

## 消费项目

```bash
printf '%s\n' "$ARKA_READ_TOKEN" | helm repo add arka "$READ" \
  --username "$ARKA_USER" --password-stdin
helm repo update arka
helm search repo arka/widget --versions
mkdir -p pulled
helm pull arka/widget --version 1.2.3 --destination pulled
cmp widget-1.2.3.tgz pulled/widget-1.2.3.tgz
helm template review pulled/widget-1.2.3.tgz >/dev/null
```

Helm 将仓库配置保存在 `helm env HELM_REPOSITORY_CONFIG` 指示的位置。CI 设置独立的 `HELM_CONFIG_HOME`、`HELM_CACHE_HOME` 和 `HELM_DATA_HOME`，限制凭据文件权限。将 Helm 依赖版本及 `Chart.lock` 随应用提交。

| 现象 | 定位与处理 |
|---|---|
| 使用 helm push 收到错误 | `helm push` 使用 OCI。上面的 Hosted 是 Helm 格式，用 multipart `POST api/charts` 上传。 |
| 发布后搜索不到新版本 | 核对 Chart.yaml 的 `version`，刷新对应仓库并检查 `index.yaml` 中的 `entries.widget`。 |
| 索引可见但拉取失败 | 对照 `entries.widget[].urls`、外部可访问域名与成员读权限。检查 TLS 信任链，再用 `helm pull --debug` 重跑。 |

[Helm Chart 仓库](https://helm.sh/docs/topics/chart_repository/)
