# CocoaPods CDN 仓库

Arka 提供 CocoaPods CDN 的版本索引、分片和 podspec。将归档和 podspec 上传至私有 Hosted，在消费项目的 `Podfile` 中配置 CDN。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name cocoapods-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name cocoapods-hosted --type hosted --format cocoapods | jq -er .id)
proxy=$(arkactl --json repo create --name cocoapods-proxy --type proxy --format cocoapods \
  --upstream-url https://cdn.cocoapods.org | jq -er .id)
arkactl repo create --name cocoapods-group --type group --format cocoapods --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/cocoapods-hosted"
export READ="$ARKA_URL/repository/cocoapods-group"
```

## 发布归档和 podspec

在 Ruby podspec 的 `s.source` 中填写客户端最终访问的归档 URL 及归档的 SHA-256 校验值。归档应包含 podspec 声明的源码。

```ruby
s.source = { :http => 'https://packages.example.org/repository/cocoapods-group/pods/AcmeKit/1.2.3/AcmeKit-1.2.3.tar.gz',
             :sha256 => '<64 位 SHA-256>' }
```

```bash
pod ipc spec AcmeKit.podspec > AcmeKit.podspec.json
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T AcmeKit-1.2.3.tar.gz "$WRITE/pods/AcmeKit/1.2.3/AcmeKit-1.2.3.tar.gz"
curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T AcmeKit.podspec.json "$WRITE/specs/AcmeKit/1.2.3/AcmeKit.podspec.json"
```

## 安装

```ruby
# Podfile
source 'https://packages.example.org/repository/cocoapods-group/'
platform :ios, '15.0'
target 'ExampleApp' do
  pod 'AcmeKit', '1.2.3'
end
```

执行 `pod install --repo-update`，提交 `Podfile.lock`。Group 按成员顺序查找 podspec，归档地址由对应 podspec 的 `source` 决定。公开 CDN 的 podspec 可能指向外部 Git 或 HTTP 源，生产网络策略也应考虑这些域名。

客户端测试矩阵通过匿名入口安装。私有 CDN 上线前，应分别验证 CocoaPods 的 CDN 元数据请求和归档下载能否使用部署网关提供的认证方式。将令牌交由凭据管理工具保管，避免写入 `Podfile` 或 podspec。

| 现象 | 排查方法 |
|---|---|
| 找不到 Pod | 检查 `CocoaPods-version.yml`、`all_pods_versions_*.txt` 和 `Specs/<三段分片>/...`。 |
| 归档校验失败 | 检查 `s.source` 的下载地址、SHA-256 校验值和归档目录结构。 |
| Linux 测试缺少 `rsync` | 安装 `rsync`。可在 Linux 上验证 CDN 和源码安装，Xcode 构建须在 macOS 上执行。 |

[CocoaPods Podfile](https://guides.cocoapods.org/syntax/podfile.html) · [podspec 的 HTTP 归档](https://guides.cocoapods.org/syntax/podspec.html)
