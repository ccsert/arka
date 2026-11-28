# Dart / Flutter Pub 私有包发布与依赖解析

Pub 仓库通过 `api/packages` 提供包的版本列表、`pubspec`、`archive_url` 和 SHA-256。将包上传至 Hosted 后，Dart 和 Flutter 项目即可从该仓库解析依赖。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。Group 按配置顺序先查 Hosted，再查 Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name pub-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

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

在库的 `pubspec.yaml` 中指定发布目标。包名以字母开头，可包含小写字母、数字和下划线。版本遵循 SemVer。

```yaml
name: acme_widget
version: 1.2.3
environment:
  sdk: '>=3.0.0 <4.0.0'
publish_to: https://packages.example.org/repository/pub-hosted
```

在生产 HTTPS 环境中，运行 `dart pub token add "$WRITE" --env-var ARKA_WRITE_TOKEN` 配置发布令牌。先执行 `dart pub publish --dry-run` 检查包内容，再运行 `dart pub publish`。Arka 支持通过 `api/packages/versions/new` 开始发布，随后提交 multipart 上传并完成发布。客户端测试矩阵使用以下 PUT 请求预置归档，实际验证了 Dart 的依赖解析和运行。

```bash
tar -czf ../acme_widget-1.2.3.tar.gz pubspec.yaml lib/
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T ../acme_widget-1.2.3.tar.gz "$WRITE/packages/acme_widget/versions/1.2.3.tar.gz"
```

## 配置消费项目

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

Flutter 项目可运行 `flutter pub get`。检查应用的 `pubspec.lock` 中记录的版本、`hosted` URL 和 SHA-256。如果只有一个依赖来自私有仓库，可在该依赖的 `hosted` 属性中指定 Group 的完整 URL。

| 现象 | 排查方法 |
|---|---|
| 客户端提示配置令牌 | 运行 `dart pub token list` 查看已登记的 URL，确认使用 HTTPS，并检查 `--env-var` 指定的环境变量对当前进程可见。 |
| 归档存在，版本无法解析 | 检查 `api/packages/acme_widget` 返回的 `archive_url`、`archive_sha256`、版本号和 SDK 约束。确认可从归档根目录读取 `pubspec.yaml`。 |
| 本地解析成功，CI 仍使用错误的软件包源 | 检查锁文件、`PUB_HOSTED_URL` 和各依赖的 `hosted` 配置，然后用新的 `PUB_CACHE` 重新验证。 |

[Dart Pub 的令牌存储与环境变量](https://dart.dev/tools/pub/cmd/pub-token)
