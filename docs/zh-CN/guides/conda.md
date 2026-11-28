# Conda / Mamba 私有频道

Hosted 接收 `.conda` 或 `.tar.bz2` 包，根据归档中的 `info/index.json` 生成 `repodata`。按目标平台发布到 `linux-64`、`linux-aarch64`、`osx-arm64`、`win-64` 或 `noarch`。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name conda-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name conda-hosted --type hosted --format conda | jq -er .id)
proxy=$(arkactl --json repo create --name conda-proxy --type proxy --format conda \
  --upstream-url https://conda.anaconda.org/conda-forge | jq -er .id)
arkactl repo create --name conda-group --type group --format conda --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/conda-hosted"
export READ="$ARKA_URL/repository/conda-group"
```

## 发布软件包

使用项目的 Conda 构建流水线生成软件包，检查 `info/index.json` 的 `name`、`version`、`build` 和 `subdir`。以下命令以 `noarch` 包为例。

```bash
file=acme-widget-1.2.3-py_0.conda
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T "$file" "$WRITE/noarch/$file"
curl -fsS -H "Authorization: Bearer $ARKA_READ_TOKEN" "$READ/noarch/repodata.json"
```

## 认证与安装

支持认证插件的 Conda 可通过 `conda-auth` 配置 HTTP Basic 认证，以 Arka 用户名和令牌登录私有频道。客户端进程和 CI 环境均应配置企业 CA。以下命令省略认证交互，使用全新的环境路径验证安装。

```bash
conda create --override-channels -c "$READ" --no-repodata-use-zst \
  --prefix "$(mktemp -d)/env" 'acme-widget=1.2.3'
```

使用 Micromamba 时，在 `.condarc` 中设置 `repodata_use_zst: false`，然后执行 `micromamba create --override-channels -c "$READ" -p ./env 'acme-widget=1.2.3'`。

Proxy 的上游地址为单个频道的根 URL。Group 合并可见的平台索引。配置时明确频道顺序并锁定构建号。

| 现象 | 排查方法 |
|---|---|
| `PackageNotFoundError` | 检查目标 `subdir` 和 `noarch` 的 `repodata.json`，核对 `build` 和依赖包的架构。 |
| `repodata.json.zst` 返回 400 | 使用未压缩的 `repodata.json`。 |
| 安装内容或哈希不符 | 使用新的 `MAMBA_ROOT_PREFIX` 或 `CONDA_PKGS_DIRS` 重新安装，核对索引中的 `sha256`。 |

[Conda 频道认证](https://docs.conda.io/projects/conda/en/stable/user-guide/tasks/authenticated-channels.html)
