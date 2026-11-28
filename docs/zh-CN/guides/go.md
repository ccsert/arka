# Go Modules 发布、依赖解析与校验

Go 工具链通过 `GOPROXY` 解析模块。每个已发布版本由 `.info`、`.mod`、`.zip` 三个对象组成。用空模块缓存按版本下载，再对照消费项目的 `go.sum` 校验。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name go-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name go-hosted --type hosted --format go | jq -er .id)
proxy=$(arkactl --json repo create --name go-proxy --type proxy --format go \
  --upstream-url https://proxy.golang.org | jq -er .id)
arkactl repo create --name go-group --type group --format go --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/go-hosted"
READ="$ARKA_URL/repository/go-group"
```

## 上传模块

以 `example.org/acme/widget@v1.2.3` 为例。`v1.2.3.info` 包含 `{"Version":"v1.2.3","Time":"2026-01-01T00:00:00Z"}`，`.mod` 是该版本的 go.mod。ZIP 内的每个路径均以 `example.org/acme/widget@v1.2.3/` 开头。由 CI 注入具备写权限的 `ARKA_WRITE_TOKEN`。

```bash
for ext in mod zip info; do
  curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
    -T "v1.2.3.$ext" "$WRITE/example.org/acme/widget/@v/v1.2.3.$ext" || exit 1
done
```

## 消费项目配置

用 `go env -w GOPROXY=https://packages.example.org/repository/go-group` 设置开发机默认值。CI 可仅在作业环境导出以下配置，缺包时直接报告错误。私有模块跳过公共校验服务，公共依赖仍按 Go 的校验策略处理。

```bash
export GOPROXY="$READ" GONOPROXY=none GONOSUMDB='example.org/acme/*'
export GOMODCACHE="$(mktemp -d)"
go mod download -json example.org/acme/widget@v1.2.3
go mod download
go mod verify
```

登录私有 HTTPS Group 时，在权限为 `0600` 的 `~/.netrc` 中配置 `machine packages.example.org login READER password READ_TOKEN`，由 CI 替换凭据。检查 `go env GOPROXY GOPRIVATE GONOPROXY GONOSUMDB` 的最终值。提交经过审核的 `go.sum`，供后续构建对照。

## 公共校验数据库与离线验收

保留公共模块的 `GOSUMDB=sum.golang.org`。支持的查询经过 `GOPROXY` 下的 `sumdb/sum.golang.org/` 路径，Go 客户端仍验证校验数据库的签名与 tile。为需要断网安装的项目先暖缓存，再从独立模块缓存使用 `go mod download -json all` 验收，同时核对客户端校验记录和上游调用计数。[真实项目验真](../operations-and-cli.md)

## 排障

| 现象 | 定位与处理 |
|---|---|
| 列表可见但指定版本 404 | 分别检查 `@v/v1.2.3.info`、`.mod` 和 `.zip`。URL 中大写字母按 Go 规则转义，例如 `Azure` 编码为 `!azure`。 |
| 下载时报告 ZIP 前缀错误 | 解压查看根目录，核对模块路径、主版本后缀与版本号。 |
| 校验和与 go.sum 冲突 | 比对构建来源及已发布版本字节。为修改后的源码发布新版本，保留原校验记录。 |

[Go 模块代理协议与校验](https://go.dev/ref/mod#goproxy-protocol)
