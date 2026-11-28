# RubyGems 发布、获取与 Bundler 源配置

发布端将 `.gem` 作为请求体写入 Hosted。消费端按 RubyGems 索引查找版本与平台，再获取相应的归档。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name rubygems-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name rubygems-hosted --type hosted --format rubygems | jq -er .id)
proxy=$(arkactl --json repo create --name rubygems-proxy --type proxy --format rubygems \
  --upstream-url https://rubygems.org | jq -er .id)
arkactl repo create --name rubygems-group --type group --format rubygems --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/rubygems-hosted"
READ="$ARKA_URL/repository/rubygems-group"
```

## 发布并逐字节验收

```bash
gem build widget.gemspec
GEM_HOST_API_KEY="$ARKA_WRITE_TOKEN" gem push --host "$WRITE" widget-1.2.3.gem
mkdir pulled
(cd pulled && gem fetch widget --version 1.2.3 --clear-sources --source "$READ/")
cmp widget-1.2.3.gem pulled/widget-1.2.3.gem
```

`--host` 保持无尾斜杠。RubyGems 会追加 `/api/v1/gems` 并将 API key 直接放入 Authorization。旧版 RubyGems 可在当前用户 `~/.gem/credentials` 中写 `:arka: arkat_…`，设为 `0600`，再传 `--key arka`。上面的读取命令适用于对该客户端可匿名读取的 Group。

## 私有仓库和 Bundler

`~/.gemrc` 可集中配置下载源。下例中的域名使用 TLS。私有仓库按实际消费身份通过 Basic 传用户名和只读 Token。需要把凭据放入 URL 时应对用户名和 Token 分别做 URL 编码，并让 CI 生成权限为 `0600` 的临时配置。

```yaml
---
:sources:
  - https://packages.example.org/repository/rubygems-group/
:update_sources: true
```

Bundler 项目的 `Gemfile` 使用 `source "https://packages.example.org/repository/rubygems-group/"`。对私有源可在 CI 设置 `BUNDLE_PACKAGES__EXAMPLE__ORG="$ARKA_USER:$ARKA_READ_TOKEN"`，然后执行 `bundle install`。同域不同路径的读权限需要由服务端仓库授权控制。将 `Gemfile.lock` 连同平台要求一起提交。

## 排障

| 现象 | 定位与处理 |
|---|---|
| push 返回 permanent redirect | 检查 `--host`，双斜杠会触发重定向。重新发送写请求前先核对发布结果。 |
| 能 fetch 但无法安装 | 用 `gem specification widget-1.2.3.gem platform` 核对平台，检查必需的 Ruby 版本、本机扩展编译工具和 Group 中的传递依赖。 |
| 读取时 401 | `GEM_HOST_API_KEY` 用于写 API。检查读取源的 Basic 凭据、源 URL 和成员权限。 |

[RubyGems 命令参考](https://guides.rubygems.org/command-reference/)
