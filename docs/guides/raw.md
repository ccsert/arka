# Raw 通用文件仓库

Raw 按路径存储二进制文件，适合保存构建产物、压缩包和附带校验文件。发布和消费使用 HTTPS 上的标准 HTTP。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name raw-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name raw-hosted --type hosted --format raw | jq -er .id)
proxy=$(arkactl --json repo create --name raw-proxy --type proxy --format raw \
  --upstream-url https://downloads.example.org/releases | jq -er .id)
arkactl repo create --name raw-group --type group --format raw --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/raw-hosted"
export READ="$ARKA_URL/repository/raw-group"
```

## 发布与读取

```bash
sha256sum app-linux-amd64.tar.gz > app-linux-amd64.tar.gz.sha256
for file in app-linux-amd64.tar.gz app-linux-amd64.tar.gz.sha256; do
  curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_WRITE_TOKEN"   \
  --upload-file "$file" "$WRITE/releases/1.2.3/$file"
done

mkdir -p clean && cd clean
for file in app-linux-amd64.tar.gz app-linux-amd64.tar.gz.sha256; do
  curl --fail-with-body -sS -H "Authorization: Bearer $ARKA_READ_TOKEN"   \
  "$READ/releases/1.2.3/$file" -o "$file"
done
sha256sum -c app-linux-amd64.tar.gz.sha256
```

Proxy 原样拼接上游路径。Group 按成员顺序查找同一路径。用 `allow_once` 保护发布归档，生产 CI 应从独立可信渠道获取期望 SHA-256 或签名。

| 现象 | 定位与处理 |
|---|---|
| HTTP 401 / 403 | 检查客户端 Token、Group 和目标成员的读取授权，以及路径或内容选择器。 |
| HTTP 404 | 核对大小写、上游根、组成员顺序和负缓存 TTL。 |
| SHA-256 不符 | 检查版本路径是否复用、Group 是否解析到别的成员，以及下载结果是否为代理错误页。 |

[curl 参数说明](https://curl.se/docs/manpage.html)
