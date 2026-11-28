# R / CRAN 软件包仓库

源码包放在 `src/contrib` 下。Windows 和 macOS 按 R 版本使用各自的二进制包目录。Arka 根据包内的 `DESCRIPTION` 生成索引。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name cran-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name cran-hosted --type hosted --format cran | jq -er .id)
proxy=$(arkactl --json repo create --name cran-proxy --type proxy --format cran \
  --upstream-url https://cloud.r-project.org | jq -er .id)
arkactl repo create --name cran-group --type group --format cran --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/cran-hosted"
export READ="$ARKA_URL/repository/cran-group"
```

## 构建并上传源码包

```bash
R CMD build acmewidget
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T acmewidget_1.2.3.tar.gz "$WRITE/src/contrib/acmewidget_1.2.3.tar.gz"
```

## 安装与认证

支持匿名读取或已通过部署网关完成认证的 Group 可直接配置为 R 的软件包仓库。

```r
options(repos = c(Arka = "https://packages.example.org/repository/cran-group"))
install.packages("acmewidget", type = "source")
stopifnot(packageVersion("acmewidget") == "1.2.3")
```

如果只安装一个已知版本的私有归档，可以通过支持 HTTP 请求头的 R 下载接口传递令牌。依赖由项目锁文件及已配置的仓库另行提供。

```r
artifact <- tempfile(fileext = ".tar.gz")
stopifnot(download.file(
  paste0(Sys.getenv("READ"), "/src/contrib/acmewidget_1.2.3.tar.gz"),
  artifact, method = "libcurl", mode = "wb",
  headers = c(Authorization = paste("Bearer", Sys.getenv("ARKA_READ_TOKEN")))
) == 0L)
install.packages(artifact, repos = NULL, type = "source")
```

确保 `READ` 已导出到 R 进程的环境中。Proxy 的上游地址为 CRAN 镜像的站点根 URL，R 会自动追加平台目录。Group 提供 `PACKAGES` 和 `PACKAGES.gz` 格式的可见包索引。

| 现象 | 排查方法 |
|---|---|
| R 回退后再次发起下载 | R 可能先尝试 `PACKAGES.rds`，再尝试 `PACKAGES.gz` 或 `PACKAGES`，应检查最终使用的索引响应。 |
| 提示当前 R 版本无法使用该包 | 检查 `Depends: R`、`type`、二进制包目录和正在运行的 R 版本。 |
| 编译失败 | 在安装环境中补齐编译器和系统依赖。本指南的安装示例使用源码包。 |

[R 的 utils 包文档](https://cran.r-project.org/doc/manuals/r-release/packages/utils/refman/utils.html)
