# Dart / Flutter Pub 私有包发布与依赖解析

Pub 源在 api/packages 下提供版本列表、pubspec、archive_url 和 SHA-256。上传至 Hosted 后，可以用 Dart 或 Flutter 依赖同一个仓库中的包。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name pub-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name pub-hosted --type hosted --format pub | jq -er .id)
proxy=$(arkactl --json repo create --name pub-proxy --type proxy --format pub \
  --upstream-url https://pub.dev | jq -er .id)
arkactl repo create --name pub-group --type group --format pub --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/pub-hosted"
READ="$ARKA_URL/repository/pub-group"
```

## 发布包

在库的 `pubspec.yaml` 指定发布目标。包名使用小写字母、数字或下划线并以字母开头，版本使用 SemVer。

```yaml
name: acme_widget
version: 1.2.3
environment:
  sdk: '>=3.0.0 <4.0.0'
publish_to: https://packages.example.org/repository/pub-hosted
```

在生产 HTTPS 环境，通过 `dart pub token add "$WRITE" --env-var ARKA_WRITE_TOKEN` 配置发布 Token，执行 `dart pub publish --dry-run` 检查内容，再运行 `dart pub publish`。服务支持 `api/packages/versions/new`、multipart 上传及 finalize。矩阵采用下面的归档 PUT 准备包，实测的是 Dart 解析和运行依赖。

```bash
tar -czf ../acme_widget-1.2.3.tar.gz pubspec.yaml lib/
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T ../acme_widget-1.2.3.tar.gz "$WRITE/packages/acme_widget/versions/1.2.3.tar.gz"
```

## 配置消费工程

```yaml
dependencies:
  acme_widget: 1.2.3
```

```bash
export PUB_HOSTED_URL="$READ"
dart pub token add "$PUB_HOSTED_URL" --env-var ARKA_READ_TOKEN
PUB_CACHE="$(mktemp -d)" dart pub get
dart pub deps
```

Flutter 项目可使用 `flutter pub get`。检查应用的 `pubspec.lock` 中版本、hosted URL 和 SHA-256。仅一个依赖来自私服时，也可以在该依赖的 `hosted` 属性中指定 Group 的完整 URL。

| 现象 | 定位与处理 |
|---|---|
| 提示配置 Token | 用 `dart pub token list` 查看登记的 URL，检查 `--env-var` 指定的变量在当前进程中可读，并确认使用 HTTPS。 |
| 有归档但无法解析版本 | 查看 `api/packages/acme_widget`，核对 archive_url、archive_sha256、版本号和 SDK 约束。归档内的 pubspec.yaml 必须能从根目录读到。 |
| pub get 成功但 CI 仍找错源 | 检查锁文件、PUB_HOSTED_URL 和单个依赖的 hosted 配置。用新的 PUB_CACHE 验证。 |

[Dart Pub 的 Token 存储和环境变量](https://dart.dev/tools/pub/cmd/pub-token)
