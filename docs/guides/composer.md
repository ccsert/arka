# Composer V2 源、dist 发布与锁文件安装

Composer 使用 packages.json 发现 p2 元数据，再从 dist.url 获取 ZIP。Hosted 提供归档上传接口，Composer 客户端负责依赖解析、生成锁文件和安装。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name composer-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name composer-hosted --type hosted --format composer | jq -er .id)
proxy=$(arkactl --json repo create --name composer-proxy --type proxy --format composer \
  --upstream-url https://repo.packagist.org | jq -er .id)
arkactl repo create --name composer-group --type group --format composer --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/composer-hosted"
READ="$ARKA_URL/repository/composer-group"
```

## 发布 ZIP

包内的 `composer.json` 应位于 ZIP 根目录或唯一的顶层子目录；`name` 是 `vendor/package`，显式声明的 `version` 应和上传 URL 一致。下例从已有的 `acme/widget` 1.2.3 项目目录打包。

```bash
composer validate
zip -r ../widget-1.2.3.zip composer.json src/
curl -fsS -H "Authorization: Bearer $ARKA_WRITE_TOKEN" \
  -T ../widget-1.2.3.zip "$WRITE/dists/acme/widget/1.2.3.zip"
```

## 消费项目 composer.json

```json
{
  "repositories": [
    {"type": "composer", "url": "https://packages.example.org/repository/composer-group"},
    {"packagist.org": false}
  ],
  "require": {"acme/widget": "1.2.3"}
}
```

在 CI 通过密钥注入 `COMPOSER_AUTH`，其 JSON 结构为 `{"http-basic":{"packages.example.org":{"username":"READER","password":"READ_TOKEN"}}}`。凭据按主机匹配。开发机可通过个人 auth.json 管理相同设置。首次解析后提交 composer.lock；部署从锁文件安装。

```bash
composer update acme/widget --prefer-dist   # 已有锁文件时定向更新
# 新项目首次运行 composer install 也会生成锁文件
COMPOSER_CACHE_DIR="$(mktemp -d)" composer install --prefer-dist --no-interaction
composer show acme/widget
```

| 现象 | 定位与处理 |
|---|---|
| 上传被拒绝 | 检查 ZIP 内 composer.json 的位置、包名和版本，确认目标以 `dists/acme/widget/1.2.3.zip` 结尾。 |
| 总是从其他源下载 | 检查 `composer.lock` 的 `dist.url` 及项目的 Packagist 默认源。Proxy 可以将上游的外部 HTTPS dist 地址返回给客户端，需要该域名可达。 |
| 根索引 200 但包不可见 | 使用同一读身份查 `packages.json` 和 `p2/acme/widget.json`，核对版本约束及 Group 成员权限。 |

[Composer 仓库与 p2 元数据](https://getcomposer.org/doc/05-repositories.md)
