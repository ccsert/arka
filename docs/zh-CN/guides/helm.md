# Helm Chart 仓库发布与锁版拉取

Arka 的 Helm 格式提供传统 Chart 仓库。客户端从 `index.yaml` 查找版本，再下载 `.tgz`。Proxy 上游应使用同样的 Chart 仓库布局。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name helm-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name helm-hosted --type hosted --format helm | jq -er .id)
proxy=$(arkactl --json repo create --name helm-proxy --type proxy --format helm \
  --upstream-url https://upstream.example.org/repository/helm/ | jq -er .id)
arkactl repo create --name helm-group --type group --format helm --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/helm-hosted"
READ="$ARKA_URL/repository/helm-group"
```

## 打包并上传到 Hosted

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

## 排障与完整性核对

`cmp` 核对锁定版本的归档字节，`helm template` 验证该归档能渲染。若索引提供 Chart digest，额外核对它和本地发布归档的 SHA-256。

| 现象 | 定位与处理 |
|---|---|
| 使用 helm push 收到错误 | `helm push` 使用 OCI。上面的 Hosted 是 Helm 格式，用 multipart `POST api/charts` 上传。 |
| 发布后搜索不到新版本 | 核对 Chart.yaml 的 `version`，刷新对应仓库并检查 `index.yaml` 中的 `entries.widget`。 |
| 索引可见但拉取失败 | 对照 `entries.widget[].urls`、外部可访问域名与成员读权限。检查 TLS 信任链，再用 `helm pull --debug` 重跑。 |

[Helm Chart 仓库](https://helm.sh/docs/topics/chart_repository/)
