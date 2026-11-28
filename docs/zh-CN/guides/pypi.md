# PyPI 上传、索引与 pip 安装

## 仓库与上游

创建格式为 `pypi` 的 Hosted `python-hosted`、Proxy `python-mirror` 和 Group `python-public`。Group 先查询 Hosted，再查询 Proxy。Proxy 上游填可同时提供 `simple/<project>/` 和 `packages/…` 的镜像根地址，例如 `https://mirror.example.org/repository/python-hosted/`。驱动将上游链接改写为本地 `packages/…`，再相对配置的上游根地址读取文件。若上游索引与文件分属不同域名，使用空客户端缓存实际安装一个 wheel，核对分发文件路径。

## 构建并上传

构建环境安装 PyPA build 和 Twine。用 CI 密钥注入服务账号的 `ARKA_USER` 与 `ARKA_TOKEN`，并授予该账号 Hosted 的 `write`。将示例域名换成实例的 HTTPS 地址。

```bash
python -m build
TWINE_USERNAME="$ARKA_USER" TWINE_PASSWORD="$ARKA_TOKEN" \
  python -m twine upload --non-interactive \
  --repository-url https://packages.example.org/repository/python-hosted/ dist/*
```

## 配置 pip 并验收

pip 通过 Group 的 PEP 503 Simple Index 解析。在用户配置 `pip.conf` 设置索引地址。

```ini
[global]
index-url = https://packages.example.org/repository/python-public/simple/
```

访问私有源时，确保读账号有 Group 和相关成员的 `read`。CI 可用权限受限的临时 `.netrc` 提供凭据。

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

在隔离的消费环境检查导入和 `python -m pip check`。需要字节级验收时，用 `python -m pip download --no-cache-dir` 配合同一 `--index-url` 和凭据下载已发布的同名归档，与 `dist/` 的样本比较 SHA-256。带哈希的依赖文件可用 `--require-hashes` 做安装验收。

## 排障

- Twine 上传使用 Hosted 根路径，pip 使用带 `/simple/` 的读取入口。401 时核对凭据及写仓和读仓权限。
- 404 时核对项目名规范化（大小写、下划线等）、版本、wheel 的 Python 和平台标签，以及 Group 成员顺序和权限。
- 遇到 HTTPS 证书错误时安装组织 CA。`--trusted-host 127.0.0.1` 只用于本机明文 HTTP Quickstart。
