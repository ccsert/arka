# Raw 通用文件仓库

Raw 按路径存储二进制文件，适合保存构建产物、压缩包及配套的校验文件。上传和下载都通过 HTTPS 发起标准 HTTP 请求。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name raw-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name raw-hosted --type hosted --format raw | jq -er .id)
proxy=$(arkactl --json repo create --name raw-proxy --type proxy --format raw \
  --upstream-url https://downloads.example.org/releases | jq -er .id)
arkactl repo create --name raw-group --type group --format raw --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/raw-hosted"
export READ="$ARKA_URL/repository/raw-group"
```

## 发布、下载与校验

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

Proxy 将请求路径原样拼接到上游 URL。Group 按成员顺序查找相同路径。用 `allow_once` 保护已发布归档。生产 CI 应通过独立的可信渠道获取预期的 SHA-256 校验值或签名。

| 现象 | 排查方法 |
|---|---|
| HTTP 401 或 403 | 核对客户端令牌、Group 和目标成员的读取权限，以及路径或内容选择器。 |
| HTTP 404 | 检查路径大小写、上游根 URL、Group 成员顺序和负缓存的 TTL。 |
| SHA-256 校验不符 | 检查版本路径是否被复用，Group 是否从另一个成员返回了文件，以及下载内容是否是代理错误页。 |

[curl 参数参考](https://curl.se/docs/manpage.html)
