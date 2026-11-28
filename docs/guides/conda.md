# Conda / Mamba 私有 Channel

Hosted 接收 .conda 或 .tar.bz2，根据归档中的 info/index.json 生成 repodata。按目标平台发布到 linux-64、linux-aarch64、osx-arm64、win-64 或 noarch。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name conda-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name conda-hosted --type hosted --format conda | jq -er .id)
proxy=$(arkactl --json repo create --name conda-proxy --type proxy --format conda \
  --upstream-url https://conda.anaconda.org/conda-forge | jq -er .id)
arkactl repo create --name conda-group --type group --format conda --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/conda-hosted"
export READ="$ARKA_URL/repository/conda-group"
```

## 发布

用项目维护的 Conda 构建流水线产出包并校验 `info/index.json` 的 name、version、build、subdir。以下是 noarch 示例。

```bash
file=acme-widget-1.2.3-py_0.conda
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T "$file" "$WRITE/noarch/$file"
curl -fsS -H "Authorization: Bearer $ARKA_READ_TOKEN" "$READ/noarch/repodata.json"
```

## 认证与安装

支持认证插件的 Conda 可配置 `conda-auth` 的 HTTP Basic，以 Arka 用户名和 Token 登录私有 Channel。应用进程与 CI 应配置企业 CA。下面省略认证交互，验证时使用一个空的环境路径。

```bash
conda create --override-channels -c "$READ" --no-repodata-use-zst \
  --prefix "$(mktemp -d)/env" 'acme-widget=1.2.3'
```

Micromamba 可通过 `.condarc` 设置 `repodata_use_zst: false` 后运行 `micromamba create --override-channels -c "$READ" -p ./env 'acme-widget=1.2.3'`。Proxy 上游为单个 Channel 根 URL。Group 会合并可见平台索引，建议明确 Channel 顺序并锁定构建号。

| 现象 | 定位与处理 |
|---|---|
| PackageNotFoundError | 检查目标 subdir 和 noarch 的 repodata.json，核对 build 及依赖架构。 |
| repodata.json.zst 返回 400 | 使用未压缩的 repodata.json。 |
| 安装内容或哈希不符 | 用新 MAMBA_ROOT_PREFIX 或 CONDA_PKGS_DIRS 重跑并核对索引中的 sha256。 |

[Conda 已认证 Channel](https://docs.conda.io/projects/conda/en/stable/user-guide/tasks/authenticated-channels.html)
