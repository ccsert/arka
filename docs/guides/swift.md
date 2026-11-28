# Swift Package Registry

SwiftPM 使用 scope.name 标识包，通过 SE-0292 Registry 请求版本、manifest 和 ZIP。发布与登录以生产 HTTPS 为前提。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name swift-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name swift-hosted --type hosted --format swift | jq -er .id)
proxy=$(arkactl --json repo create --name swift-proxy --type proxy --format swift \
  --upstream-url https://swift-registry.example.org | jq -er .id)
arkactl repo create --name swift-group --type group --format swift --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/swift-hosted"
export READ="$ARKA_URL/repository/swift-group"
```

## 登录并发布

```bash
swift package-registry login "$WRITE/login" --username "$ARKA_PUBLISH_USER"
swift package-registry publish acme.widget 1.2.3 --url "$WRITE"
```

将 Arka 写 Token 作为 Basic 密码。CI 若必须非交互登录，按 SwiftPM 的选项向进程安全注入凭据并隔离 `.netrc` 或系统 keychain，避免记录命令参数。发布工程应包含有效的根 `Package.swift`。SwiftPM 6.2.4 的原生发布请求会收到 HTTP 400 `exactly one source-archive is required`。该客户端在 multipart 段中省略 `filename`，当前 Arka 只从文件段读取归档。可用以下命令提交 SwiftPM 生成的 ZIP。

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

私有读取应单独对 `"$READ/login"` 登录并使用读 Token。SwiftPM 按 registry 主机存储认证，在同一主机上切换读、写身份时应使用不同 CI home 或账号管理策略。Group 查找 Hosted 和 Proxy 版本。Proxy 填上游实际的 Swift Package Registry 根 URL。

| 现象 | 定位与处理 |
|---|---|
| 注册表登录失败 | 检查 HTTPS 信任链、完整的 `/login` 路径和 Basic 凭据。 |
| 上传收到 400 | 检查 ZIP 内的根目录、manifest 和 SwiftPM 发布的 multipart 字段。 |
| resolve 失败 | 使用干净项目及缓存，核对版本 JSON、API 版本头、`.zip` 和 Digest。 |

[SwiftPM Registry 登录](https://docs.swift.org/latest/documentation/packagemanagerdocs/packageregistrylogin/) · [Swift Registry 发布协议](https://github.com/swiftlang/swift-package-manager/blob/main/Documentation/PackageRegistry/Registry.md#46-publish-a-package-release)
