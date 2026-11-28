# Git LFS 对象仓库

Git 仓库与提交继续放在 Git 服务。Arka 为 Git LFS 提供 batch、对象上传、内容校验及下载。

## 创建仓库

使用已登录的管理员 `arkactl` profile，在 Bash 中运行以下命令（依赖 jq）。替换服务地址和上游。为发布账号授予 Hosted 写权限，为消费账号授予 Group 和目标成员读权限。发布和读取凭据分别由对应账号执行 `arkactl --json tokens create --name gitlfs-ci --expires-in-days 30 | jq -er .plaintext` 取得，输出直接写入密钥库。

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

Git LFS 用 Git credential helper 获取 HTTPS Basic 凭据。写入时使用有 Hosted 写权限的 Arka 用户名和 Token。凭据应由 CI 或系统凭据管理器提供。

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

如 Group 或 Hosted 需认证，给消费端配置对应 URL 的 Basic 凭据。仅在 Git 远端不提供单独文件锁服务时设置 `lfs.locksverify=false`。

## 拉取与核验

```bash
GIT_LFS_SKIP_SMUDGE=1 git clone "$GIT_REMOTE" clean
git -C clean config lfs.url "$READ"
git -C clean lfs pull
sha256sum clean/model.bin
```

将 SHA-256 与相同提交中的 LFS 指针 `oid sha256:` 比对。Proxy 填上游 Git LFS API 根，通常是上游 Git 项目 URL 加 `/info/lfs`。Group 按对象 OID 查找。

| 现象 | 定位与处理 |
|---|---|
| 文件还显示 LFS 指针 | 核对 `git lfs env` 的 Endpoint、batch 响应、对象授权和 smudge 配置。 |
| batch 200 但下载失败 | 逐项检查 `objects[].error` 或 `actions.download.href`，核对公开 URL 和证书。 |
| 对象大小或 OID 不符 | 对照 Git LFS 指针中的 `size` 与 `oid`，重走上传及 verify。 |

[Git LFS 配置及读取顺序](https://github.com/git-lfs/git-lfs/blob/main/docs/man/git-lfs-config.adoc)
