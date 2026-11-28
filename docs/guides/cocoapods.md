# CocoaPods CDN 仓库

Arka 提供 CocoaPods CDN 的版本索引、分片和 podspec。由私有 Hosted 发布归档和 spec，消费机器使用 Podfile 配置 CDN。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name cocoapods-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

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

在 Ruby podspec 的 `s.source` 中填最终消费地址和归档 SHA-256。归档应包含 podspec 声明的源码。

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

执行 `pod install --repo-update`，提交 `Podfile.lock`。Group 按顺序查找 spec，归档地址取决于各 podspec 的 `source`。公开 CDN 的 podspec 可能指向外部 Git 或 HTTP 源，生产网络策略应同时考虑这些域名。矩阵使用匿名消费入口。私有 CDN 在上线前应验证 CocoaPods 的 CDN 元数据请求和下载器能否分别使用部署网关的认证，避免把 Token 写进 Podfile 或 podspec。

| 现象 | 定位与处理 |
|---|---|
| 找不到 pod | 检查 `CocoaPods-version.yml`、`all_pods_versions_*.txt` 和 `Specs/<三段分片>/...`。 |
| 归档校验失败 | 检查 `s.source` 的消费地址、SHA-256 和压缩包目录结构。 |
| Linux 测试缺少 rsync | 安装 rsync。Linux 可以验证 CDN 和源码安装，Xcode 构建应在 macOS 执行。 |

[CocoaPods Podfile](https://guides.cocoapods.org/syntax/podfile.html) · [podspec HTTP 归档](https://guides.cocoapods.org/syntax/podspec.html)
