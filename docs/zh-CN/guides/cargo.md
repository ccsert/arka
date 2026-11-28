# Cargo sparse registry 发布、安装与撤回

Cargo 通过 sparse index 解析 crate 版本及校验和，并经发布 API 写入 Hosted。Proxy 上游需要同时提供 sparse index 和 crate 归档下载。

## 创建仓库

在已登录管理员 profile 的环境中运行以下 Bash 命令，需安装 `jq`。将示例地址换成实际 HTTPS 入口。Hosted 接收发布，Proxy 缓存上游，Group 按 Hosted、Proxy 的顺序读取。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和命中成员的 `read`。

首次发放凭据时，使用各自账号的 profile 执行 `arkactl --json tokens create --name cargo-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。CI 分别注入发布账号的写 Token 和消费账号的读 Token。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name cargo-hosted --type hosted --format cargo | jq -er .id)
proxy=$(arkactl --json repo create --name cargo-proxy --type proxy --format cargo \
  --upstream-url https://upstream.example.org/repository/cargo/ | jq -er .id)
arkactl repo create --name cargo-group --type group --format cargo --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/cargo-hosted"
READ="$ARKA_URL/repository/cargo-group"
```

## 注册读写源与凭据

在项目 `.cargo/config.toml` 中区分发布和消费。两个 index 都需要末尾斜杠。注入 `CARGO_REGISTRIES_ARKA_WRITE_TOKEN`，其值为写账号生成的原始 `arkat_…` Token。只有需要认证的读源才配置 `CARGO_REGISTRIES_ARKA_READ_TOKEN`。

```toml
[registries.arka-write]
index = "sparse+https://packages.example.org/repository/cargo-hosted/"
credential-provider = "cargo:token"

[registries.arka-read]
index = "sparse+https://packages.example.org/repository/cargo-group/"
credential-provider = "cargo:token"
```

```bash
cargo publish --registry arka-write
# 在消费项目、已声明依赖后执行
cargo fetch
cargo build --offline --locked
```

例如在消费项目的 `Cargo.toml` 写 `widget = { version = "=1.2.3", registry = "arka-read" }`。Arka 通过 `config.json` 提供 `api` 和 `dl`。本版生成的配置没有 `auth-required` 字段，隔离验收覆盖匿名读、Token 发布及撤回。私有索引和下载需用目标 Cargo 版本、实际账号单独验证。

## 撤回版本

```bash
cargo yank --registry arka-write --version 1.2.3 widget
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" "$WRITE/wi/dg/widget"
```

确认对应版本索引行中的 `yanked` 为 `true`。已有锁文件仍可引用该版本。恢复可用 `cargo yank --undo --registry arka-write --version 1.2.3 widget`。

## 排障与完整性核对

验证新发布 crate 时检查 sparse index 对应版本的 `cksum`，并用空 `CARGO_HOME` 消费已锁定版本。对比消费者下载的归档与发布归档的 SHA-256，并保留 `Cargo.lock`。

| 现象 | 定位与处理 |
|---|---|
| 找不到 credential provider | 检查配置段和环境变量是否对应同一 registry，变量名中的连字符应写成下划线。 |
| 索引可读、crate 下载 404 | 查看 `config.json` 的 `dl` 和服务公共基址。Proxy 依次尝试 `api/v1/crates/名称/版本/download` 与仓库存储路径。公共 crates.io 的索引与包文件分域，直接填索引域名可能缺少包。 |
| 本机可构建、CI 找不到版本 | 用空 `CARGO_HOME` 复跑，确认 Group 成员可读，检查 sparse 索引中版本及撤回标记。 |

[Cargo registry 认证](https://doc.rust-lang.org/cargo/reference/registry-authentication.html)
