# 供应链安全、权限与代理治理

将发布、消费、平台维护和安全审核分配给独立身份。按仓库和路径授予权限，明确规定代理的出站路径，再按制品类型启用下载隔离。上线前用生产同类的账号、上游及客户端验证允许和拒绝请求。

<a id="credential-rotation"></a>

## 凭据加密与轮换

Arka 以版本化 AES-256-GCM 信封 `enc:v1:<key-id>:…` 保护需要回读的凭据，包括上游和出站代理密码、存储池密钥、LDAP bind 密码、OIDC client secret、迁移源凭据和其他可恢复密钥。写入使用当前主密钥，已有记录按信封的 key ID 解密。API 读回只展示状态或掩码，有些配置以 `hasPassword` 一类字段标记是否已保存。

- `ARKA_CREDENTIAL_KEY` 是标准 Base64 或 64 个十六进制字符编码的 32 字节随机值。`openssl rand -hex 32` 可生成新值，生成结果应直接交由 Secret 管理系统保管。
- `ARKA_CREDENTIAL_KEY_ID` 默认 `primary`。轮换换用新的 ID。`ARKA_CREDENTIAL_PREVIOUS_KEYS` 是形如 `{"key-2026-01":"<32-byte key encoded in hex or Base64>"}` 的 JSON 对象，用于补充可读取的 key ID。当前 ID 不得重复写入该对象。
- 滚动轮换前备份数据库及其所需密钥。先为仍使用旧主密钥的全部副本补上新密钥作为可读键，确认部署完成。然后滚动切换所有副本和迁移任务，使新键成为主密钥、旧键成为可读键。全体切换后，在受控环境用 `ARKA_CREDENTIAL_REENCRYPT=true arka migrate` 重加密已有信封。核对存储池连接、私有上游、LDAP/OIDC 登录和迁移源，随后恢复默认设置。仅在运行实例和保留备份都满足解密要求时撤下旧密钥。
- `ARKA_AUTH_SIGNING_KEY` 独立管理。更换后浏览器会话 `arka1.*` 和短期 OCI Bearer Token 需重新获取。长期 CI `arkat_*` Token 的摘要保存在 PostgreSQL，签名密钥轮换后仍可使用。[凭据实现](../../internal/security/crypto/envelope.go) · [部署与密钥注入](deployment.md)

## OIDC、LDAP 与授权

在平台管理中创建 OIDC 或 LDAP 提供方，使用实际管理台公开地址配置回调与 TLS。在正式目录中先用测试群组验证正反例，再启用生产账号。

- **OIDC** 使用授权码和 PKCE。回调检查 state 和一次性 nonce，使用提供方 JWKS 验证 ID Token 的签名，并核对 issuer、audience、到期时间及 nonce。UserInfo 的 subject 要与 ID Token 一致。回读外部组、角色与本地团队同步结果，检查被移出组后权限是否收回。管理 API 为 `/api/v1/auth/oidc/providers`。
- **LDAP / Active Directory** 优先使用 `ldaps://` 或启用 StartTLS。服务 bind 用于查找用户 DN，然后以用户 DN 重新 bind 校验密码。可通过 `memberOf` 或 `groupBaseDn` 查组并同步到本地。使用 `POST /api/v1/auth/ldap/providers/{id}/test` 或管理台的连接测试验证基础配置，再实际登录核对角色。更新 bind 密码或 client secret 后完成登录和权限验证，再停用旧凭据。
- **RBAC** 使用用户与 Teams 的授权，并支持路径前缀、坐标约束和内容选择器。读 Group 时检查 Group 及目标成员路径，跨仓搜索也按调用者权限过滤。登录成功只建立身份，权限计算失败时默认拒绝。
- **Capability 委托** 可按团队分配 `audit:read`、`security:scan:read`、`security:waiver:manage`、`routing:manage`、`selector:manage`、`repo:admin`。检查每项操作本身的授权，一些扫描读取与豁免操作也接受相应的仓库权限。授予委托后用目标账号验证资源可见性及范围，限制有权改动团队和委托的人员。[安全政策](../../SECURITY.md) · [Capability 定义](../../internal/domain/governance.go)

## Portable CSEL 与预览

Portable CSEL 在规范化的 `format` 和 `path` 上运算。路径以 `/` 开头，`maven2` 可规范化为 `maven`。支持单引号或双引号字面量、`==`、`!=`、`=^`（前缀）、`=~`（整值 RE2 匹配），以及括号、`and`/`&&`、`or`/`||`。AND 优先于 OR。字面量中的反斜杠须写双反斜杠。表达式上限 8,192 字符、1,024 token 和 64 层嵌套分组。

```text
format == 'raw' && path =^ '/samples/'
format == 'maven' and (path =^ '/org/acme/' or path =~ '/org/example/.*')
```

在管理台用保存的 selector 或草稿预览，也可使用 `POST /api/v1/security/content-selectors/preview`。预览仅对调用者有权读取的资产求值，最多检查仓库中 10,000 项候选，最多返回 10 条匹配样本。查看 `scanned`、`total`、`totalExact` 和 `truncated`。超出候选窗口时，`total` 是已扫描结果，仍需用实际下载校验边界。表达式用于授权后，分别测试相邻目录、不同成员仓库和同名不同格式。

```bash
arkactl content-selectors preview --repository-id "$REPO_ID" \
  --expression "format == 'raw' && path =^ '/samples/'" --json
```

不可移植的 Nexus JEXL 按人工处置。迁移前确认等价的允许路径，并测试明确应拒绝的请求。[Nexus 3 权限对账](migration-nexus3.md)

## Routing Rules 在线测试器

Routing Rules 对 Proxy 的规范化仓库路径匹配全路径 RE2。`allow` 模式放行匹配的路径，`block` 模式拒绝匹配的路径。管理员或持有 `routing:manage` 的用户可以通过管理台测试已保存规则或草稿。`POST /api/v1/routing-rules/test` 接收 `ruleId` 或 `draft`，回读 `normalizedPath`、`allowed`、`matched` 和命中表达式 `matcher`。将规则通过仓库的 `routingRuleId` 绑定，再从客户端验证真实的冷请求和缓存请求。空字符串可解除绑定。

```bash
arkactl routing-rules test --rule-id "$RULE_ID" --path blocked/demo.txt --json
arkactl routing-rules test --data \
  '{"draft":{"mode":"block","matchers":["/blocked/.*"]},"path":"blocked/demo.txt"}' --json
```

## 出站代理、单仓断网与发布冷却期

在平台的出站代理配置全局 HTTP、HTTPS 或 SOCKS5 代理及可绕过的主机。通过仓库的 `proxyPolicy.outboundProxyMode` 控制具体 Proxy 的路径。

| 模式 | 行为 |
| --- | --- |
| `inherit` | 使用全局代理设置及其绕过规则。 |
| `repo` | 使用该仓库自己的出站代理和凭据。 |
| `direct` | 直接连接上游。 |

全局配置使用 `GET /api/v1/platform/outbound-proxy` 与 `PUT /api/v1/platform/outbound-proxy`。仓级策略随 `PATCH /api/v1/repositories/{id}` 更新，省略的策略字段保留。`allowedRedirectHosts` 控制允许的跨源重定向主机。私有上游证书按部署手册加载信任，转接后核对索引与实际下载端点。[TLS 与私有 CA](deployment.md)

将单仓 `proxyPolicy.outboundBlocked` 设为 `true`，运行时只读取已缓存资产，不发起该仓的回源或重验证请求。缓存未命中时拒绝从上游补齐。RBAC、路由规则和下载策略仍生效。先暖缓存并用冷客户端回放，再在隔离网络确认命中、未命中和上游调用计数。

```bash
arkactl repo update "$REPO_ID" --data '{"proxyPolicy":{"outboundBlocked":true}}'
arkactl repo get "$REPO_ID" --json
```

npm、Maven、PyPI、Go 的 Proxy 支持 `proxyPolicy.minimumReleaseAgeMinutes`，取值 `0` 至 `5256000`，`0` 关闭冷却。启用后，从该上游可信的发布时间计算最早可用时刻，按驱动在索引或直接文件下载链路限制未到期的版本。判断所需的发布时间缺失时默认拒绝。切换策略前分别用原生客户端、固定版本 URL、冷及热缓存验收，确认年龄足够的版本可用，未到期或无法建立证据的版本按策略处理。

## 流式代理下载与扫描门禁

Raw 和 OCI 的适用 Blob 可在 Proxy 的 `upstream.streamingDownloadEnabled` 打开后，边下载边写缓存，减少冷下载首字节等待。仅对满足条件的完整 GET 走流式路径。Range、条件请求、特殊内容校验、发布冷却要求或有效扫描门禁会回到缓冲路径。Group 一路适用的策略也参与判断。检查 `X-Arka-Proxy-Download-Mode` 和 `X-Arka-Proxy-Download-Reason`。流式过程中一旦发生故障，连接会终止以免客户端把截断的传输当作成功。

对必须审核后才可下载的 Hosted 或 Proxy，设置 `scanOnPublish`、`quarantineEnabled` 与 `blockUnscanned`，并按规则设置严重度与 CVE/GHSA 例外。强制缓冲先取得完整结果和证据，再决定放行。扫描器、库或证据不可用时确认下载仍被门禁拦截。对签名、SBOM 和例外分别验证，记录豁免作用域、原因和到期时间。[安全策略实现](../../internal/core/proxy_download.go)

## 部署 arka-scanner 与离线漏洞库

独立 `arka-scanner` 通过 HTTP 接收作业 worker 提交的 Blob 和 SHA-256，校验摘要后用 Syft 生成 CycloneDX / SPDX SBOM，并用 Grype 读取 Syft 结果生成漏洞发现。扫描器无需 PostgreSQL 或对象存储凭据。主服务通过 `ARKA_SCANNER_URL` 指向私有扫描器地址，两边注入同一随机 `ARKA_SCANNER_TOKEN`，跨主机或信任边界时使用 HTTPS。

在联网环境使用与实际扫描镜像同版本的 Grype。下面示例更新数据库并读取状态。

```bash
docker build -t registry.example/arka-scanner:0.5.0 \
  -f deploy/scanner/Dockerfile.scanner .
export SCANNER_IMAGE=registry.example/arka-scanner:0.5.0
export DB_STAGE="$(mktemp -d)"
mkdir "$DB_STAGE/grype"
docker run --rm --entrypoint /usr/local/bin/grype --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$DB_STAGE/grype,dst=/var/lib/grype" \
  "$SCANNER_IMAGE" db update
docker run --rm --entrypoint /usr/local/bin/grype --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$DB_STAGE/grype,dst=/var/lib/grype,readonly" \
  "$SCANNER_IMAGE" db status -o json
```

1. 打包整个 `grype` 目录，包括 schema 目录中的 `import.json`，连同镜像传入隔离区，传输前后校验归档的 SHA-256。把目录恢复到只读挂载或 PVC，确保 UID/GID `10001` 可读。若直接提供官方数据库归档，可设置 `ARKA_SCANNER_GRYPE_DB_ARCHIVE` 与 `ARKA_SCANNER_GRYPE_DB_ARCHIVE_SHA256`，并为启动导入提供可写的 `ARKA_SCANNER_GRYPE_DB_DIR`。校验失败会阻止扫描器就绪。
2. Compose 通过 `deploy/scanner/docker-compose.scanner.yml` 加入独立服务，预装镜像后用 `--no-build --pull never`，并设置 `ARKA_SCANNER_DB_PATH`、`ARKA_SCANNER_IMAGE`。Helm 配置 `scanner.enabled=true`、`scanner.existingSecret`、`scanner.dbExistingClaim`、`scanner.image`，Secret 的键为 `token`。Kustomize 可使用 `deploy/scanner/kustomize`，预建名为 `arka-scanner` 的 Secret 与 `arka-scanner-grype-db` PVC。
3. 在仓库策略使用 `scannerDriver=grype` 和 `scannerExecution=sidecar`。写入简式 `scannerDriver=sidecar` 等效。`arkactl security scanner status --json` 或 `GET /api/v1/security/scanner/status` 检查连接、版本与容量。扫描器自身 `/readyz` 在工具或校验过的数据库不可用时返回 503。用 `/metrics` 监控各实例的活跃 worker、队列、临时磁盘与拒绝。满队列返回 429，临时磁盘或数据库不可用返回 503，单件超限返回 413。
4. 使用 `GRYPE_DB_AUTO_UPDATE=false` 离线运行时，将经过校验的新库装到新卷后滚动更新。仍要检查库龄。通过 `GRYPE_DB_MAX_ALLOWED_BUILT_AGE` 设置业务能接受的最大库龄并监控数据库状态。为 `ARKA_SCANNER_WORK_DIR` 使用单独的受限空间，按并发及单个扫描保留空间给 tmpfs 和内存配额。[离线镜像、安装与容量参数](guides/scanner.md)

### 按 SHA-256 在 Group 复用证据

在 Group 安全策略设 `groupScanReuse=true`。成员制品的 SHA-256 和扫描输入 profile 相同，且数据库版本、证据及权限符合要求时，可复用已验证的 Sidecar 结果。Group 与成员分别用当前阈值、例外和有效期作决定，签名仍按源资产验证。策略变更推进 `policyRevision`，可直接用既有原始发现重新判定。复用扫描状态记录 `reused=true`。

```bash
arkactl security sboms get "$ASSET_ID" --repository-id "$GROUP_ID" --format cyclonedx --json
```

`GET /api/v1/assets/{id}/sbom` 可传 `repositoryId` 和 `format`。无 SBOM 时返回空列表，同一摘要和格式下优先使用生成文档。哈希以 PostgreSQL 的 JSON 表示为准，重新格式化会改变字节级摘要。[Scanner 接入](guides/scanner.md)
