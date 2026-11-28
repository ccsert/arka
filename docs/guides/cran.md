# R / CRAN 软件包仓库

源码包使用 src/contrib，Windows 和 macOS 依 R 版本采用各自的二进制目录。Arka 根据包的 DESCRIPTION 生成索引。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name cran-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name cran-hosted --type hosted --format cran | jq -er .id)
proxy=$(arkactl --json repo create --name cran-proxy --type proxy --format cran \
  --upstream-url https://cloud.r-project.org | jq -er .id)
arkactl repo create --name cran-group --type group --format cran --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/cran-hosted"
export READ="$ARKA_URL/repository/cran-group"
```

## 构建及上传源码包

```bash
R CMD build acmewidget
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T acmewidget_1.2.3.tar.gz "$WRITE/src/contrib/acmewidget_1.2.3.tar.gz"
```

## 安装和认证

匿名读取或已由部署网关认证的 Group 可直接供 R 使用。

```r
options(repos = c(Arka = "https://packages.example.org/repository/cran-group"))
install.packages("acmewidget", type = "source")
stopifnot(packageVersion("acmewidget") == "1.2.3")
```

只安装一个已知版本的私有归档时，可使用支持 HTTP 头的 R 下载接口传递 Token。依赖另由项目锁文件和已配置的仓库提供。

```r
artifact <- tempfile(fileext = ".tar.gz")
stopifnot(download.file(
  paste0(Sys.getenv("READ"), "/src/contrib/acmewidget_1.2.3.tar.gz"),
  artifact, method = "libcurl", mode = "wb",
  headers = c(Authorization = paste("Bearer", Sys.getenv("ARKA_READ_TOKEN")))
) == 0L)
install.packages(artifact, repos = NULL, type = "source")
```

`READ` 需导出给 R 进程。Proxy 填 CRAN 镜像的站点根，R 自动追加平台目录。Group 的可见索引支持 `PACKAGES` 与 `PACKAGES.gz`。

| 现象 | 定位与处理 |
|---|---|
| R 回退后二次下载 | R 可能先试 `PACKAGES.rds`，再试 `PACKAGES.gz` 或 `PACKAGES`。检查最终索引响应。 |
| 提示包对该 R 版本不可用 | 检查 `Depends: R`、`type`、二进制目录和正在运行的 R 版本。 |
| 编译失败 | 在消费环境补齐编译器和系统依赖，确认文档中的例子使用源码包。 |

[R utils 包文档](https://cran.r-project.org/doc/manuals/r-release/packages/utils/refman/utils.html)
