# PyPI 上传、索引与 pip 安装

在管理台创建格式 `pypi` 的 Hosted `python-hosted`。Proxy `python-mirror` 的上游填一个可同时提供 `simple/<project>/` 和 `packages/…` 的镜像根地址，例如另一个 Arka 实例上的 `https://mirror.example.org/repository/python-hosted/`。驱动会把上游链接改写为本地 `packages/…`，再相对配置的上游根地址读取文件。接入索引和 wheel 分属不同域名的上游时，要实际安装一个冷缓存 wheel 验证文件路径。创建 Group `python-public` 并将 Hosted 放在 Proxy 前面。

在构建目录使用 PyPA build 和 Twine。通过 CI 密钥注入服务账号 `ARKA_USER` 和它的 `ARKA_TOKEN`，账号需要 Hosted 的 `write` 权限。

```bash
python -m build
TWINE_USERNAME="$ARKA_USER" TWINE_PASSWORD="$ARKA_TOKEN" \
  python -m twine upload --non-interactive \
  --repository-url https://packages.example.org/repository/python-hosted/ dist/*
```

pip 从 Group 的 PEP 503 Simple Index 读取元数据。在 pip 用户配置 `pip.conf` 中设置：

```ini
[global]
index-url = https://packages.example.org/repository/python-public/simple/
```

私有索引可由 CI 创建一个临时用户目录，供 pip 的 `.netrc` 认证。先给消费账号在 Group 和相关成员授予 `read` 权限。

```bash
(
  set -eu
  umask 077
  pip_home=$(mktemp -d)
  trap 'rm -rf "$pip_home"' EXIT
  printf 'machine packages.example.org login %s password %s\n' "$ARKA_USER" "$ARKA_TOKEN" >"$pip_home/.netrc"
  NETRC="$pip_home/.netrc" python -m pip install --no-cache-dir --index-url https://packages.example.org/repository/python-public/simple/ example-package==1.0.0
)
```

上传地址是 Hosted 根路径；消费地址带 `/simple/`。404 时核对项目名（Simple Index 会规范化大小写、下划线等）、版本、wheel 的 Python/平台标签，以及 Group 中 Hosted 的顺序和权限。HTTPS 证书错误时在客户端安装组织 CA。只对本机 HTTP Quickstart，可在 pip 命令中显式添加 `--trusted-host 127.0.0.1`。
