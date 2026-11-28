# Git LFS 对象仓库

Git 仓库和提交仍由 Git 服务托管。Arka 提供 Git LFS 的批处理（batch）接口，以及对象上传、内容校验和下载。

## 创建仓库

管理员使用已登录的 `arkactl` 配置，在安装了 `jq` 的环境中运行以下 Bash 命令。将示例中的服务地址和上游 URL 替换为实际地址。发布账号需要 Hosted 的写权限，消费账号需要 Group 及目标成员的读权限。示例中 Group 的成员顺序为 Hosted、Proxy。

由发布账号和消费账号分别运行 `arkactl --json tokens create --name gitlfs-ci --expires-in-days 30 | jq -er .plaintext` 签发令牌，将输出直接存入密钥库。运行后续示例时，将发布令牌注入 `ARKA_WRITE_TOKEN`，将读取令牌注入 `ARKA_READ_TOKEN`。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name gitlfs-hosted --type hosted --format gitlfs | jq -er .id)
proxy=$(arkactl --json repo create --name gitlfs-proxy --type proxy --format gitlfs \
  --upstream-url https://git.example.org/team/project.git/info/lfs | jq -er .id)
arkactl repo create --name gitlfs-group --type group --format gitlfs --member "$hosted,$proxy"
export WRITE="$ARKA_URL/repository/gitlfs-hosted"
export READ="$ARKA_URL/repository/gitlfs-group"
```

## 配置与推送

Git LFS 通过 Git 凭据助手获取 HTTPS Basic 凭据。写入时使用拥有 Hosted 写权限的 Arka 用户名和令牌。由 CI 或系统凭据管理器提供这些凭据。

```bash
git lfs install --local
git config lfs.url "$READ"
git config lfs.pushurl "$WRITE"
git config "lfs.$WRITE.access" basic
git config lfs.locksverify false
git lfs track '*.bin'
git add .gitattributes model.bin
git commit -m 'Track model with Git LFS'
git lfs push origin HEAD
```

如果 Group 或 Hosted 要求认证，请为消费端配置相应 URL 的 Basic 凭据。仅在 Git 远端未提供单独的文件锁服务时设置 `lfs.locksverify=false`。

## 拉取并验证对象

```bash
GIT_LFS_SKIP_SMUDGE=1 git clone "$GIT_REMOTE" clean
git -C clean config lfs.url "$READ"
git -C clean lfs pull
sha256sum clean/model.bin
```

将计算出的 SHA-256 与同一提交中 LFS 指针的 `oid sha256:` 值比对。Proxy 的上游地址为 Git LFS API 根 URL，通常在上游 Git 项目 URL 末尾附加 `/info/lfs`。Group 按对象 OID 查找。

| 现象 | 排查方法 |
|---|---|
| 文件内容仍是 LFS 指针 | 检查 `git lfs env` 中的 `Endpoint`、batch 响应、对象权限和 smudge 配置。 |
| batch 请求返回 200，下载仍失败 | 逐项检查 `objects[].error` 或 `actions.download.href`，并核对公开 URL 和证书。 |
| 对象大小或 OID 不符 | 对照 Git LFS 指针中的 `size` 和 `oid`，重新上传并执行 verify 请求。 |

[Git LFS 配置项及加载顺序](https://github.com/git-lfs/git-lfs/blob/main/docs/man/git-lfs-config.adoc)
