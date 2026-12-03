# Webhooks 集成与事件目录

Arka 为制品发布、构建与不可变晋级、安全扫描、许可证门禁、保留清理 / Blob GC、仓库管理与迁移切换提供持久化、带 HMAC-SHA256 签名的 HTTP `POST` Webhook 通知。

所有事件均通过 PostgreSQL 事务型 Outbox（`async_jobs`）按 `(eventId, webhookId)` 幂等入队，由后台 Worker 异步投递与重试，并将每次投递尝试记录在 `webhook_deliveries` 中，支持详情排查与一键重放。

---

## 1. 快速开始（`arkactl` 与控制台）

管理员可在 Web 控制台 **平台管理 → Webhooks** 标签页、`/api/v1/webhooks/*` 管理 API 或 `arkactl webhook` CLI 中管理订阅：

```bash
# 查看当前 Arka 实例支持的全部事件目录
arkactl webhook events --json

# 创建限定生产仓库与 OCI / npm 格式的 Webhook（附带 HMAC 密钥与加密 Bearer 请求头）
arkactl webhook create \
  --name prod-cd-trigger \
  --url https://cd.example.com/hooks/arka \
  --events asset.published,build.promoted \
  --repo-id "$PROD_REPO_ID" \
  --format oci --format npm \
  --secret "$WEBHOOK_HMAC_SECRET" \
  --header "Authorization=Bearer $CD_API_TOKEN" \
  --json

# 发送一次同步 webhook.ping 探活并查看状态码与耗时
arkactl webhook test "$WEBHOOK_ID" --json

# 在线轮换密钥、修改范围或启停（无需删旧重建）
arkactl webhook update "$WEBHOOK_ID" --secret "$NEW_HMAC_SECRET" --json
arkactl webhook update "$WEBHOOK_ID" --disable --json

# 查询最近投递记录并重放失败投递
arkactl webhook deliveries "$WEBHOOK_ID" --limit 20 --json
arkactl webhook replay "$DELIVERY_ID" --json
```

> **凭据安全**：Webhook 的 `secret` 与自定义 `headers` 均使用 Arka 静态信封密钥（`ARKA_CREDENTIAL_KEY`）加密落库，并支持 `arka rotate-credentials` 密钥轮换。管理 API 仅返回 `hasSecret: true` 与排序后的 `headerNames`，绝不回显明文密钥或请求头值。

---

## 2. HTTP 请求头与载荷结构

每次投递发送 HTTP `POST` 请求，固定设置 `Content-Type: application/json`、`User-Agent: Arka-Webhook/1.0`、已配置的自定义请求头（禁止覆盖 `Host`、`Content-Length`、`Content-Type`、`User-Agent` 及所有 `X-Arka-*` 保留头）以及以下标准头：

| 请求头 | 说明 |
| :--- | :--- |
| `X-Arka-Event` | 标准事件名（例如 `build.promoted`、`asset.published`、`webhook.ping`）。 |
| `X-Arka-Event-Id` | 领域事件的稳定 UUID。在自动重试和手动重放期间保持不变，供接收端做幂等去重。 |
| `X-Arka-Attempt-Id` | 本次 HTTP 投递尝试的唯一 UUID。 |
| `X-Arka-Delivery` | `X-Arka-Attempt-Id` 的兼容别名。 |
| `X-Arka-Signature-256` | 配置密钥时附加：`sha256=<hex(HMAC-SHA256(secret, rawBody))>`。 |

### JSON 载荷示例

```json
{
  "action": "build.promoted",
  "actor": "ci-bot",
  "resourceType": "build",
  "resourceId": "ba61df5b-1cd6-47ce-bee7-22d375bf7883",
  "outcome": "success",
  "requestId": "req-01j9...",
  "repositoryId": "96ad5f63-d4b4-4c9e-a200-1bcfdfaa18ca",
  "repositoryName": "prod-npm",
  "format": "npm",
  "repositoryIds": [
    "9f42835f-2161-4dde-9dcf-9f5e23077437",
    "96ad5f63-d4b4-4c9e-a200-1bcfdfaa18ca"
  ],
  "formats": ["npm"],
  "detail": {
    "promotionId": "0f0a4b95-6f9f-4c23-8906-31f5f4e615c3",
    "sourceRepositoryId": "9f42835f-2161-4dde-9dcf-9f5e23077437",
    "targetRepositoryId": "96ad5f63-d4b4-4c9e-a200-1bcfdfaa18ca",
    "promotedCount": 2,
    "skippedCount": 0,
    "enforcePolicyGate": true
  },
  "occurredAt": "2026-12-03T01:23:45.678Z"
}
```

### 订阅过滤规则（Fail-Closed）

- **事件匹配**：支持 `*`（全部事件）、精确动作名（`asset.published`）以及点分隔前缀通配（`asset.*`、`build.*`、`migration_job.*`）。
- **仓库过滤（`repositoryIds`）**：留空匹配所有仓库；配置后仅投递包含匹配 `repositoryId` 或 `repositoryIds` 的事件，不带仓库上下文的全局事件不会误发。
- **格式过滤（`formats`）**：留空匹配所有格式；配置后仅投递包含匹配小写 `format` 或 `formats` 的事件。
- **修改订阅安全保护**：排队任务与手动重放都会按最新订阅重新校验启用状态、事件模式、仓库/格式范围及目标 URL 版本。修改目标 URL 后，历史事件绝不会发往新地址（在相同 URL 下轮换 `secret` 或 `headers` 不影响重试与重放；启用中的 Webhook 始终允许重放 `webhook.ping`）。

---

## 3. 校验 `X-Arka-Signature-256` 签名

请务必在 JSON 反序列化之前，对**原始请求体字节流**计算 HMAC-SHA256，并使用常量时间比较函数验签。

### Go

```go
func verifyArkaSignature(secret string, rawBody []byte, header string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(header)))
}
```

### Node.js（TypeScript / JavaScript）

```ts
import { createHmac, timingSafeEqual } from 'node:crypto';

export function verifyArkaSignature(secret: string, rawBody: Buffer, header: string): boolean {
  const expected = Buffer.from(
    'sha256=' + createHmac('sha256', secret).update(rawBody).digest('hex'),
    'utf8',
  );
  const actual = Buffer.from(header.trim(), 'utf8');
  return expected.length === actual.length && timingSafeEqual(expected, actual);
}
```

### Python

```python
import hashlib
import hmac

def verify_arka_signature(secret: str, raw_body: bytes, header: str) -> bool:
    expected = "sha256=" + hmac.new(secret.encode(), raw_body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, header.strip())
```

---

## 4. 出站网络与 SSRF 防护策略

默认情况下，Arka 在**创建、更新与 DNS 拨号阶段**强制执行公网出站 SSRF 防护：

- 仅允许 `http://` 与 `https://` 且不含 `userinfo` 与 `fragment` 的 URL。
- **始终禁用 HTTP 3xx 重定向**，防止接收端通过跳转探测内网地址或窃取自定义鉴权请求头。
- 拨号前逐一校验所有 DNS 解析出的 IP（防止 DNS 重绑定），且不走环境变量中的 `HTTP_PROXY` / `HTTPS_PROXY`。
- 写入 `webhook_deliveries.error_message` 的失败诊断均采用固定安全分类文案，避免接收端在异常响应或畸形 `Location` 头中回显凭据。

如果企业内网部署需要将 Webhook 推送至内网 Jenkins、GitLab、ArgoCD 或内部网关，可显式开启：

```bash
ARKA_WEBHOOK_ALLOW_PRIVATE_NETWORKS=true
```

即使开启该开关，Arka 仍会**强制拦截**云平台元数据与凭据端点（`169.254.0.0/16`、`fe80::/10`、AWS EC2/EKS `fd00:ec2::/32`、阿里云 `100.100.100.200/32`）、未指定地址（`0.0.0.0` / `::`）、组播地址、带 zone 的 IPv6 地址以及一切 HTTP 重定向。

---

## 5. 完整事件目录（Event Catalog）

也可通过 `GET /api/v1/webhooks/events` 或 `arkactl webhook events --json` 在运行时动态拉取完整目录与 `exampleDetail`。

### 制品与自定义属性

| 事件动作 | 支持仓库/格式过滤 | 说明 |
| :--- | :---: | :--- |
| `asset.published` | 是 | Hosted 仓库发布新制品或 Proxy 仓库缓存新制品。 |
| `asset.deleted` | 是 | 按路径删除制品（与事务原子落库 Outbox）。 |
| `asset.delete` | 是 | 通过目录/管理接口删除单个制品。 |
| `component.delete` | 是 | 从目录删除组件及其关联制品。 |
| `asset.download.presign` | 是 | 制品下载已重定向至预签名对象存储直链。 |
| `asset.download.quarantined` | 是 | 制品下载被安全隔离策略拦截。 |
| `asset.download.license_evaluated` | 是 | 制品下载触发许可证合规策略评估（`audit` / `enforce`）。 |
| `asset.properties.updated` | 是 | 制品自定义属性合并或全量替换完成。 |
| `asset.properties.deleted` | 是 | 制品自定义属性键被删除。 |

### 构建与不可变晋级

| 事件动作 | 支持仓库/格式过滤 | 说明 |
| :--- | :---: | :--- |
| `build.published` | 是 | CI 构建记录及其产出的制品引用已写入。 |
| `build.promoted` | 是 | 构建已跨仓库晋级（`repositoryIds` 同时包含源仓与目标仓）。 |

### 仓库与治理

| 事件动作 | 支持仓库/格式过滤 | 说明 |
| :--- | :---: | :--- |
| `repository.create` | 是 | 新建仓库。 |
| `repository.update` | 是 | 更新仓库配置或写策略。 |
| `repository.delete` | 是 | 删除仓库。 |
| `repository.directory.delete` | 是 | Hosted 仓库目录前缀批量删除完成。 |
| `repository.reindex` | 是 | 仓库原生元数据索引重建完成。 |
| `repository.promote` | 是 | 迁移过渡期 Proxy 仓库晋级为 Hosted 仓库。 |
| `repository.quota.warning` | 是 | 仓库用量达到配额告警阈值。 |
| `repository.quota.exceeded` | 是 | 写入超配额并被 `HTTP 507 quota_exceeded` 拒绝。 |
| `repository.grant.upsert` | 是 | 新增或更新仓库级 RBAC 授权。 |
| `repository.grant.delete` | 是 | 删除仓库级 RBAC 授权。 |
| `repository.publish.login` | 是 | 原生包客户端完成发布认证登录。 |

### 安全与维护

| 事件动作 | 支持仓库/格式过滤 | 说明 |
| :--- | :---: | :--- |
| `security.scan.completed` | 是 | 制品漏洞扫描完成。 |
| `retention.run` | 是 | 仓库保留清理（或 Dry-Run 预演）完成。 |
| `blob_gc.run` | 否 | 全局物理 Blob 垃圾回收完成。 |

### 迁移与切换

| 事件动作 | 支持仓库/格式过滤 | 说明 |
| :--- | :---: | :--- |
| `migration_source.create` | 否 | 新增外部迁移源（Nexus 3、Artifactory、Harbor 或 Arka）。 |
| `migration_source.provision` | 否 | 根据迁移源拓扑批量预置目标仓库完成。 |
| `migration_job.start` | 是 | 迁移导入任务开始执行。 |
| `migration_job.complete` | 是 | 迁移导入任务执行结束。 |
| `migration_job.resume` | 是 | 迁移任务从断点水位续跑。 |
| `migration.verify` | 是 | 源站与 Arka 一致性校验完成。 |
| `migration_cutover.sync` | 是 | 切流增量同步任务已入队。 |
| `migration_cutover.retry` | 是 | 切流失败项重试任务已入队。 |

### 连通性诊断

| 事件动作 | 支持仓库/格式过滤 | 说明 |
| :--- | :---: | :--- |
| `webhook.ping` | 否 | 通过 `POST /api/v1/webhooks/{id}/test` 或 `arkactl webhook test` 发起的同步测试投递。 |
