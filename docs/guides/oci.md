# Docker 与 OCI 镜像

在管理台创建格式 `oci` 的 Hosted `images-hosted`。Proxy `images-cache` 的上游填写 OCI Distribution 服务根地址，例如 `https://registry.example.org`。驱动自己拼接 `v2/<image>/manifests/…` 和 `v2/<image>/blobs/…`。私有上游按对方要求配置可用的 Basic 或 Bearer 凭据，并用冷缓存镜像验证清单和层都能下载。再建立 Group `images-public`，依次加入 Hosted、Proxy。

Docker 登录使用对外可达的主机名（含非标准端口）。镜像引用的第一段路径是 Arka 仓库名，随后是可包含命名空间的镜像名。常规 Docker CLI 自动访问标准 `/v2/`。服务器另支持 `/repository/<repo>/v2/…` 数据面路由。请把 `ARKA_BASE_URL` 设为客户端可访问的根 URL，它也用于生成 `/v2/token` 的 Bearer challenge 和上传 Location。

```bash
REGISTRY=packages.example.org
printf '%s\n' "$ARKA_TOKEN" | docker login "$REGISTRY" -u "$ARKA_USER" --password-stdin
# 本机已有应用镜像 my-app:1.0.0
docker tag my-app:1.0.0 "$REGISTRY/images-hosted/team/my-app:1.0.0"
docker push "$REGISTRY/images-hosted/team/my-app:1.0.0"
docker pull "$REGISTRY/images-public/team/my-app:1.0.0"
```

为 Token 所属的 CI 用户授予 Hosted 的 `write`（包含读）；拉取 Group 时还需要 Group 与其相应成员的 `read`。CI 锁定内容时，可用 crane 读取最终清单 digest，然后按 digest 拉取：

```bash
ref="$REGISTRY/images-public/team/my-app"
digest=$(crane digest "$ref:1.0.0")
crane pull "$ref@$digest" image.tar
```

登录成功但推送报 403 时检查目标是否为可写 Hosted、镜像名的仓库前缀及账号授权。若客户端跳到内网地址，检查 challenge 的 `realm`、分块上传 `Location` 和 `ARKA_BASE_URL`；经反向代理时要转发 `/v2/`（含 `/v2/token`）并支持大请求体。本机明文 HTTP 验收可使用矩阵中的 `crane --insecure`，生产示例使用 HTTPS。
