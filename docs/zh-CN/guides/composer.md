# Composer 2 软件包源、归档发布与锁文件安装

Composer 通过 `packages.json` 发现 `p2` 版本元数据，再从 `dist.url` 下载 ZIP 归档。将归档上传到 Hosted 后，可使用 Composer 客户端解析依赖、生成锁文件和安装。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。Group 按配置顺序先查 Hosted，再查 Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name composer-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name composer-hosted --type hosted --format composer | jq -er .id)
proxy=$(arkactl --json repo create --name composer-proxy --type proxy --format composer \
  --upstream-url https://repo.packagist.org | jq -er .id)
arkactl repo create --name composer-group --type group --format composer --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/composer-hosted"
READ="$ARKA_URL/repository/composer-group"
```

## 发布 ZIP 归档

将 `composer.json` 放在 ZIP 根目录或唯一的顶层子目录中。`name` 使用 `vendor/package` 格式。如果显式声明了 `version`，其值必须与上传 URL 中的版本一致。以下命令在现有的 `acme/widget` 1.2.3 项目目录中运行。

```bash
composer validate
zip -r ../widget-1.2.3.zip composer.json src/
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T ../widget-1.2.3.zip "$WRITE/dists/acme/widget/1.2.3.zip"
```

## 配置消费项目的 composer.json

```json
{
  "repositories": [
    {"type": "composer", "url": "https://packages.example.org/repository/composer-group"},
    {"packagist.org": false}
  ],
  "require": {"acme/widget": "1.2.3"}
}
```

在 CI 中从密钥库注入 `COMPOSER_AUTH`，其 JSON 结构为 `{"http-basic":{"packages.example.org":{"username":"READER","password":"READ_TOKEN"}}}`。Composer 按主机名匹配凭据。开发者也可在个人的 `auth.json` 中设置相同凭据。首次解析依赖后提交 `composer.lock`，部署时按锁文件安装。

```bash
composer update acme/widget --prefer-dist   # 已有锁文件时定向更新
# 新项目首次运行 composer install 也会生成锁文件
COMPOSER_CACHE_DIR="$(mktemp -d)" composer install --prefer-dist --no-interaction
composer show acme/widget
```

| 现象 | 排查方法 |
|---|---|
| 上传被拒绝 | 检查 ZIP 中 `composer.json` 的位置、包名和版本，确认目标路径以 `dists/acme/widget/1.2.3.zip` 结尾。 |
| 总是从其他源下载 | 检查 `composer.lock` 的 `dist.url` 和项目的默认 Packagist 源。Proxy 可能直接返回上游的外部 HTTPS 归档地址，此时客户端须能访问该域名。 |
| 根索引返回 200，包仍不可见 | 使用同一读取身份请求 `packages.json` 和 `p2/acme/widget.json`，核对版本约束及 Group 成员权限。 |

[Composer 仓库与 p2 元数据](https://getcomposer.org/doc/05-repositories.md)
