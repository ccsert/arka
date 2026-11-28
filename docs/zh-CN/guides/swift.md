# Swift Package Registry

SwiftPM 使用 `scope.name` 标识包，按 SE-0292 Registry 协议请求版本、清单和 ZIP 归档。登录和发布需要生产环境的 HTTPS 端点。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name swift-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name swift-hosted --type hosted --format swift | jq -er .id)
proxy=$(arkactl --json repo create --name swift-proxy --type proxy --format swift \
  --upstream-url https://swift-registry.example.org | jq -er .id)
arkactl repo create --name swift-group --type group --format swift --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/swift-hosted"
export READ="$ARKA_URL/repository/swift-group"
```

## 登录与发布

```bash
swift package-registry login "$WRITE/login" --username "$ARKA_PUBLISH_USER"
swift package-registry publish acme.widget 1.2.3 --url "$WRITE"
```

登录时使用 Arka 写入令牌作为 HTTP Basic 密码。CI 如需非交互登录，可通过 SwiftPM 提供的选项向进程安全注入凭据，并隔离 `.netrc` 或系统钥匙串，避免将命令参数写入日志。发布项目须在根目录包含有效的 `Package.swift`。Arka 支持 SwiftPM 6.2.4 的 multipart 发布，也接受直接上传的 ZIP 归档。

```bash
swift package archive-source --output acme-widget-1.2.3.zip
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T acme-widget-1.2.3.zip "$WRITE/acme/widget/1.2.3"
```

## 解析依赖

```bash
swift package-registry set --scope acme "$READ"
swift package resolve
```

```swift
.package(id: "acme.widget", exact: "1.2.3")
```

访问私有 Group 时，应单独登录 `"$READ/login"`，使用读取令牌。SwiftPM 按仓库主机名保存认证信息。在同一主机上使用不同的读写身份时，应使用不同的 CI 主目录或分别管理这些账号的凭据。Group 在 Hosted 和 Proxy 中查找版本。Proxy 的上游地址应为实际的 Swift Package Registry 根 URL。

| 现象 | 排查方法 |
|---|---|
| 仓库登录失败 | 检查 HTTPS 证书信任链、完整的 `/login` 路径和 Basic 凭据。 |
| 上传返回 400 | 检查 ZIP 内的根目录、包清单和 SwiftPM 发布请求的 multipart 字段。 |
| 依赖解析失败 | 使用全新的项目和缓存，核对版本 JSON、API 版本响应头、`.zip` 归档及 `Digest` 响应头。 |

[SwiftPM Registry 登录](https://docs.swift.org/latest/documentation/packagemanagerdocs/packageregistrylogin/) · [Swift Registry 发布协议](https://github.com/swiftlang/swift-package-manager/blob/main/Documentation/PackageRegistry/Registry.md#46-publish-a-package-release)
