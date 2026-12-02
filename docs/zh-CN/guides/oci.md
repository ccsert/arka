# Docker 与 OCI 镜像发布和拉取

## 仓库、地址与权限

在管理台建格式为 `oci` 的 Hosted `images-hosted` 和 Proxy `images-cache`，按该顺序加入 Group `images-public`。Proxy 的上游是 OCI Distribution 服务根地址，例如 `https://registry.example.org`。驱动拼接 `v2/<image>/manifests/…` 与 `v2/<image>/blobs/…`。私有上游按对方要求配置 Basic 或 Bearer，用未缓存的镜像核对 manifest 与 layer 均可下载。

Docker 登录使用对外主机名，非标准端口应一并写入。镜像引用中主机之后的第一段为 Arka 仓库名，后接可含命名空间的镜像名。Docker CLI 使用标准 `/v2/`，Arka 也支持 `/repository/<repo>/v2/…` 数据面路由。把 `ARKA_BASE_URL` 设为客户端可达的根 URL，避免 `/v2/token` 的 Bearer challenge 或上传 Location 指向内网。

## 推送与拉取

将账号与 Token 通过 CI 密钥注入。发布身份需要 Hosted 的 `write`（含读取），消费身份需要 Group 和命中成员的 `read`。

```bash
REGISTRY=packages.example.org
printf '%s\n' "$ARKA_TOKEN" | docker login "$REGISTRY" -u "$ARKA_USER" --password-stdin
# 本机已有应用镜像 my-app:1.0.0
docker tag my-app:1.0.0 "$REGISTRY/images-hosted/team/my-app:1.0.0"
docker push "$REGISTRY/images-hosted/team/my-app:1.0.0"
docker pull "$REGISTRY/images-public/team/my-app:1.0.0"
```

用 crane 记录远端 manifest digest，并用该 digest 固定拉取内容。跨仓验收时可对照 Hosted 与 Group 的 digest，解包检查 rootfs 样本字节。

```bash
ref="$REGISTRY/images-public/team/my-app"
digest=$(crane digest "$ref:1.0.0")
crane pull "$ref@$digest" image.tar
```

## 生产独立域名、匿名拉取与安全限制

- **独立域名路由（`ARKA_OCI_HOST_ROUTES`）**：可将专用域名（如 `registry.example.com/team/my-app:1.0.0`）映射到读写分离的 OCI 仓库，镜像引用无需携带 Arka 仓库名前缀。详见 [OCI 独立域名与匿名拉取运维配置](../../OPERATIONS.md#oci-docker-registry-hosts-and-anonymous-pulls)。
- **匿名冷拉取**：开启 `anonymousRead` 的仓库支持免登录执行 `docker pull` / `crane pull`（含代理冷回源），由 `/v2/token` 自动签发仅限单镜像 `pull` 作用域的短期 Bearer Token。
- **清单体积上限与按镜像安全删除**：超过 **16 MiB** 的 manifest 上传统一返回 `HTTP 413 MANIFEST_INVALID`；按 digest 删除单个镜像清单时采用按镜像隔离的别名与 tombstone，不会误伤同仓库内共享该摘要的其他镜像，保留策略也会自动保护被留存清单引用的共享 layer。
- **OCI 1.1 Referrers API 与 ORAS 附件**：推送带合法 `subject` 的 manifest 时自动建立索引并返回 `OCI-Subject`，原生支持 `GET /v2/<image>/referrers/<digest>?artifactType=...`（含 `OCI-Filters-Applied`、Proxy 的 `sha256-<hex>` 标签回退与 Group 跨成员合并），开箱适配 `oras attach`/`oras discover`、Cosign 签名与 Syft SBOM，且保留策略会自动保护被留存镜像所挂载的附件。

## 排障

| 现象 | 定位与处理 |
| --- | --- |
| 登录成功但推送返回 403 | 确认目标是允许写入的 Hosted、镜像名的首段正确，并核对发布身份的授权。 |
| 客户端收到内网地址 | 检查 challenge 的 `realm`、分块上传 `Location` 和 `ARKA_BASE_URL`。 |
| 经入口拉取或推送失败 | 确保代理转发 `/v2/`（含 `/v2/token`）并支持大请求、分块上传和所需超时。 |
| 本机 HTTP 验收连接失败 | 在隔离 Quickstart 可使用 `crane --insecure`，生产使用 HTTPS。 |

[按 manifest digest 保留及清理](../operations-and-cli.md) · [入口配置](../deployment.md)
