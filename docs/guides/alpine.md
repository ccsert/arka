# Alpine APK 发布、架构索引与包校验

Alpine 使用一行一个仓库基址，apk 自动追加系统架构和 APKINDEX.tar.gz。发布显式写入分支、组件和架构可避免默认分支与客户端不一致。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name alpine-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name alpine-hosted --type hosted --format alpine | jq -er .id)
proxy=$(arkactl --json repo create --name alpine-proxy --type proxy --format alpine \
  --upstream-url https://dl-cdn.alpinelinux.org/alpine | jq -er .id)
arkactl repo create --name alpine-group --type group --format alpine --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/alpine-hosted"
READ="$ARKA_URL/repository/alpine-group"
```

## 发布和配置仓库

```bash
arch=$(apk --print-arch)
pkg=widget-1.2.3-r0.apk
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T "$pkg" "$WRITE/v3.22/main/$arch/$pkg"
```

驱动从 APK v2 的 `.PKGINFO` 读取包名、版本和架构。显式路径的架构要与包内字段一致；`noarch` 包应按实际可用索引验证。上传裸文件名时默认分支为 `v3.20/main`。示例的 `/etc/apk/repositories` 行如下。

```text
https://packages.example.org/repository/alpine-group/v3.22/main
```

私有 HTTPS 源需要 Basic 时，可在受限的临时 repositories 文件中写 `https://READER:URL_ENCODED_READ_TOKEN@packages.example.org/repository/alpine-group/v3.22/main`。使用 `--repositories-file` 指向该文件，避免凭据进入仓库或共享构建日志。服务端也接受 Bearer，用于 CI 上传和直接检查文件。

## 更新与验收

Proxy 可转发上游原始签名索引；配置发行版可信密钥后用 `apk update` 和 `apk fetch widget` 验证。当前 Hosted 和 Group 合成的 APKINDEX 未签名。要求从源到客户端全程验签的环境，使用已签名上游的 Proxy，并先用原生客户端验证信任链。

以下命令仅用于独立的验收容器，用 `/tmp/wave.repositories` 仅指向本次仓库。`--allow-untrusted` 允许未签名索引；用已可信的发布制品再次比对下载字节。

```bash
printf '%s/v3.22/main\n' "$READ" >/tmp/wave.repositories
mkdir -p pulled
apk --repositories-file /tmp/wave.repositories --allow-untrusted update
apk --repositories-file /tmp/wave.repositories --allow-untrusted fetch --output pulled widget
cmp "$pkg" "pulled/$pkg"
```

| 现象 | 定位与处理 |
|---|---|
| UNTRUSTED signature | 核对访问的是签名 Proxy 还是 Group 生成的未签名索引。将发行版可信密钥部署至 apk 密钥目录。 |
| 只有索引，找不到包 | 检查 `v3.22/main/架构/APKINDEX.tar.gz`，核对 `P:`、`V:`、`A:` 字段以及依赖是否可解析。 |
| 上传时架构不符 | 查看包内 .PKGINFO 的 arch，按这个架构上传。仓库根地址不要重复包含架构。 |

[Alpine 包管理文档](https://wiki.alpinelinux.org/wiki/Alpine_Package_Keeper)
