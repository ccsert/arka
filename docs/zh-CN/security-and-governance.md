# 安全扫描、许可证合规门禁与代理治理

将身份认证、细粒度授权、代理出站控制、漏洞扫描隔离和 SBOM 许可证门禁组合使用，让进入与离开 Arka 的每个制品都满足 Fail-Closed 安全基线。

<a id="credential-rotation"></a>

## 1. 凭据加密与在线无感轮换

Arka 以版本化 AES-256-GCM 信封（`enc:v1:<key-id>:...`）加密 PostgreSQL 中的可恢复密钥，涵盖上游及出站代理密码、S3/Azure 存储池密钥、LDAP bind 密码、OIDC client secret 与迁移源凭据。管理 API 永不回传明文，只返回 `hasPassword` 等状态布尔位。

- `ARKA_CREDENTIAL_KEY`：严格 32 字节（`openssl rand -hex 32` 生成 64 位十六进制，或标准 Base64）。生产环境对 `arka migrate` 与 `arka serve` 均为必填。
- `ARKA_CREDENTIAL_KEY_ID`：当前主密钥 ID，默认 `primary`。
- `ARKA_CREDENTIAL_PREVIOUS_KEYS`：轮换期间附加的可读历史密钥 JSON 映射，例如 `{"key-2026-01":"<32字节密钥>"}`，不可与当前主密钥 ID 重复。
- **零停机轮换步骤**：
  1. 先备份数据库，并将新旧密钥与数据库备份分离保存。
  2. 先把新密钥加入所有副本的 `ARKA_CREDENTIAL_PREVIOUS_KEYS` 并滚动上线。
  3. 再把新密钥切为主密钥（`ARKA_CREDENTIAL_KEY` / `ARKA_CREDENTIAL_KEY_ID`）、旧密钥移入 `ARKA_CREDENTIAL_PREVIOUS_KEYS`，滚动重启全部副本。
  4. 执行 `ARKA_CREDENTIAL_REENCRYPT=true arka migrate` 对历史密文重加密，核验存储池、私有上游与 LDAP/OIDC 正常后，确认无保留备份依赖旧密钥再撤下旧密钥。
- **`ARKA_AUTH_SIGNING_KEY`** 独立管理：轮换会使浏览器会话（`arka1.*`）和短期 OCI Bearer Token 失效，但长期 CI `arkat_*` Token（数据库中存 SHA-256 摘要）不受影响。

---

## 2. OIDC、LDAP、RBAC 与 Capability 委托

- **OIDC（授权码 + PKCE）**：校验 state、一次性 nonce、JWKS 签名、issuer、audience、有效期与 UserInfo subject，并自动同步外部组到本地 Teams（`/api/v1/auth/oidc/providers`）。
- **LDAP / Active Directory**：纯 Go RFC 4511，优先使用 `ldaps://` 或 StartTLS，通过服务 bind 查用户 DN 再以用户 DN 重 bind，支持 `memberOf` / `groupBaseDn` 组同步；启用前用 `POST /api/v1/auth/ldap/providers/{id}/test` 验证。
- **Fail-Closed RBAC 与 Teams**：支持用户/团队动态角色继承、路径/坐标前缀与 Portable CSEL 授权；经 Group 读取时会同时校验 Group 与成员仓库的访问权限。
- **API Token 作用域上限**：通过 `arkactl tokens create --name ci --scope read`（可选 `read`、`write`、`admin`）签发最小权限 CI 令牌。作用域上限与所属账号实时权限取交集，受限 Token 不可管理凭据，也不可换取无作用域协议会话。
- **CI Workload OIDC 无密钥联邦（`v1.1`）**：通过 `/api/v1/auth/workload-providers` 或 **管理台 → 访问控制 → Workload OIDC** 配置信任策略，允许 GitHub Actions、GitLab CI、Kubernetes ServiceAccount 使用短期 OIDC JWT（`POST /api/v1/auth/oidc/exchange` / `arkactl auth exchange-oidc`）换取短期 `read`/`write` 令牌（TTL ≤ 3600 秒，零静态密钥）。策略强制要求具体身份约束、拨号级 SSRF 防护，且停用或删除策略会立即吊销已签发令牌。
- **Capability 委托**：可按团队下放 `audit:read`、`security:scan:read`、`security:waiver:manage`、`routing:manage`、`selector:manage`、`repo:admin`，避免过度授予平台管理员权限。

---

## 3. Portable CSEL 与代理治理

### Portable CSEL 内容选择器

Portable CSEL 基于规范化 `format` 与前导 `/` 的 `path` 求值（`maven2` 自动规范化为 `maven`），支持 `==`、`!=`、`=^`（前缀）、`=~`（整值 RE2）、括号、`and`/`&&`、`or`/`||`（AND 优先于 OR）。绑定授权前先预览命中样本：

```bash
arkactl content-selectors preview --repository-id "$REPO_ID" \
  --expression "format == 'raw' && path =^ '/samples/'" --json
```

### Routing Rules、出站代理、单仓断网与发布冷却期

- **Routing Rules**：对 Proxy 规范化路径做全路径 RE2 `allow` / `block` 匹配，绑定到仓库 `routingRuleId` 前先在线测试：
  ```bash
  arkactl routing-rules test --rule-id "$RULE_ID" --path blocked/demo.txt --json
  ```
- **出站代理（`inherit` / `repo` / `direct`）**：配置全局 HTTP/HTTPS/SOCKS5 出站代理（`arkactl outbound-proxy set`），并按仓设置 `proxyPolicy.outboundProxyMode`。
- **单仓仅缓存断网模式**：设 `proxyPolicy.outboundBlocked: true` 后仅读取已缓存资产，彻底拒绝回源：
  ```bash
  arkactl repo update "$REPO_ID" --data '{"proxyPolicy":{"outboundBlocked":true}}'
  ```
- **最小发布冷却期**：npm、Maven、PyPI、Go 的 Proxy 支持 `proxyPolicy.minimumReleaseAgeMinutes`（`0`–`5256000`），阻断刚发布未满冷却期的版本（上游缺失可信发布时间时默认拒绝）。

---

## 4. 漏洞扫描、下载隔离与 `arka-scanner`

在仓库安全策略中设置 `scannerDriver=grype` 与 `scannerExecution=sidecar`（或简写 `scannerDriver=sidecar`），开启 `scanOnPublish: true`；按需开启 `quarantineEnabled: true` 与 `blockUnscanned: true`，即可在存在高危漏洞或尚未取得扫描证据时按 Fail-Closed 原则返回 HTTP `403`。

- **隔离 Sidecar 架构**：`arka-scanner`（双架构镜像 `ghcr.io/ccsert/arka-scanner:<version>`）内置 Syft（生成 CycloneDX 1.5 / SPDX 2.3 SBOM）与 Grype，只读挂载离线漏洞库，**无需数据库或对象存储凭据，且 NetworkPolicy 强制零外网出口（`egress: []`）**。
- **双阶段漏洞库自动轮换（`scanner.dbUpdater.enabled=true`）**：Helm 内置单写者 CronJob（`concurrencyPolicy: Forbid`），先在暂存目录拉取并校验新库，通过后原子切换 `/var/lib/grype/current` 软链并保留 `keepReleases: 2` 代际，扫描器主 Pod 全程只读无外网。
- **漏洞库库龄监控与 96h 提前告警**：即使 `/readyz` 因库过期/缺失返回 HTTP `503`，`/metrics` 依然稳定返回 HTTP `200`，暴露 `arka_scanner_db_ready`、`arka_scanner_db_built_at_timestamp_seconds`、`arka_scanner_db_age_seconds`、`arka_scanner_db_max_age_seconds` 和 `arka_scanner_db_status`。建议在 **96 小时（`345600s`）** 触发告警，远早于 Grype 默认 **120 小时（`432000s`）** 过期门槛。
- **Group 跨成员 SHA-256 证据复用**：在 Group 安全策略开启 `groupScanReuse: true`，可在摘要和扫描输入配置相同的成员间复用已验证的 Sidecar 扫描结果和 SBOM，同时独立应用 Group 自身阈值与豁免。

详细部署、96h Prometheus 告警规则与纯断网手动搬运漏洞库步骤见[独立扫描器与双阶段漏洞库轮换指南](guides/scanner.md)。

---

<a id="license-compliance-gate"></a>

## 5. SBOM 许可证合规门禁（`v1.1+`）

Arka 提供仓库级 **SBOM 许可证合规门禁**，在每次受保护下载时基于摘要绑定的扫描器 SBOM（CycloneDX / SPDX），通过内置纯 Go **SPDX 2.3 表达式引擎**实时判定合规性。

### 三态策略与 SPDX 2.3 语义

| 模式 | 下载行为 | 推荐上线阶段 |
| :--- | :--- | :--- |
| `off` | 继续展示扫描 SBOM 中的许可证信息，暂停门禁判定 | 既有仓库默认状态 |
| `audit` | 实时计算合规结果、展示违规清单并上报 Prometheus 指标，**不阻断下载** | **强烈建议灰度先开**：先摸清真实违规率与未知许可证占比 |
| `enforce` | 对未豁免的违规下载返回 **HTTP 403** 及结构化 `LicensePolicyProblem` JSON 响应 | 确认 `audit` 零误报且必要豁免已配置后再切换 |

纯 Go SPDX 2.3 解析引擎的关键防误杀设计：
- **双许可（`OR`）防误杀**：`MIT OR GPL-3.0-only` 在允许 `MIT`（或仅拒绝 `GPL-3.0-only`）时会**放行**，因为使用方可以合法选择 `MIT` 分支。
- **合取许可（`AND`）**：`MIT AND GPL-3.0-only` 在拒绝 `GPL-3.0-only`（或不在非空允许清单内）时会被**拦截**。
- **例外条款（`WITH`）与自定义标识**：完整支持 `GPL-2.0-only WITH Classpath-exception-2.0`、`LicenseRef-*`、`DocumentRef-*:LicenseRef-*` 及旧写法规范化（如 `GPL-3.0+` → `GPL-3.0-or-later`）。
- **未知许可证（`NONE`、`NOASSERTION`、空值或非法表达式）**：由独立开关 `blockUnknownLicense`（`--block-unknown`）控制。灰度初期建议保持 `false`。
- **带过期时间的豁免**：按精确 `purl`、`packageName` 或仓内相对 `assetPath` 匹配（可叠加 `licenseExpression`），强制填写 `reason` 与 RFC 3339 `expiresAt`，到期自动失效。

### 推荐渐进上线步骤（`audit` → `enforce`）

#### 第 1 步：确认仓库已产生扫描器 SBOM 证据

许可证门禁依赖 `arka-scanner` 生成的摘要绑定 SBOM，请先确认目标仓库已开启 `scanOnPublish` 与 `scannerExecution=sidecar`。

#### 第 2 步：先开启 `audit` 观测模式（Console 或 CLI）

**Console 入口**：进入目标仓库 → **安全与合规（Security）** → **许可证（Licenses）**，将门禁模式选为「**审计观测（audit）**」，添加拒绝清单或允许清单后保存；查看单个资产的组件明细请打开**资产详情 → 组件许可证**面板。

**CLI（`arkactl`）**：

```bash
# 1. 查看当前仓库安全与许可证策略
arkactl security licenses get "$REPO_ID" --json

# 2. 先开 audit 观测（配置常见强传染许可证拒绝清单，不阻断下载）
arkactl security licenses set "$REPO_ID" \
  --mode audit \
  --deny AGPL-3.0-only \
  --deny GPL-3.0-only \
  --deny SSPL-1.0 \
  --json

# 3. 查看全仓许可证合规总览、未知占比、SPDX 分布与需关注资产
arkactl security licenses summary "$REPO_ID" --json
arkactl security licenses summary "$REPO_ID" --outcome attention --limit 50 --json
```

#### 第 3 步：录入带过期时间的豁免，再切 `enforce` 强阻断

通过 `--data` 配置带过期时间的豁免（或在 Console「**仓库 → 安全与合规 → 许可证 → 许可证豁免**」图形化录入）：

```bash
arkactl security licenses set "$REPO_ID" --data '{
  "licensePolicyMode": "enforce",
  "deniedLicenses": ["AGPL-3.0-only", "GPL-3.0-only", "SSPL-1.0"],
  "blockUnknownLicense": false,
  "licenseExemptions": [
    {
      "purl": "pkg:npm/legacy-lib@1.2.3",
      "licenseExpression": "GPL-3.0-only",
      "reason": "LEGAL-1042 法务审批内部工具临时豁免",
      "expiresAt": "2027-06-01T00:00:00Z"
    }
  ]
}' --json
```

- 在 Prometheus 中通过 `arka_license_policy_evaluations_total{mode="...",outcome="..."}` 观测实际放行/审计/阻断/豁免趋势。
- 如需清空允许清单或拒绝清单，可在 `arkactl security licenses set` 中使用 `--clear-allowlist` 或 `--clear-denylist`。
- 遇突发误阻断需要秒级回退时，直接切回 `audit` 即可：
  ```bash
  arkactl security licenses set "$REPO_ID" --mode audit --json
  ```

---

## 6. 双层全面审计拦截与语义化审计控制台（`v1.2`）

Arka 采用基于 PostgreSQL 的**双层审计模型**，确保关键变更与越权尝试无遗漏落盘：

1. **高保真领域审计**：覆盖账号登录（成功与失败）、OIDC 单点登录、修改密码、用户增改与角色/禁用变更、团队与成员管理、API 令牌签发与吊销、OIDC/LDAP/Workload OIDC 提供方、OpenPGP 签名密钥、存储池、Webhook 与系统品牌配置等操作，记录资源名称快照、来源 IP 与认证方式，绝不记录密码、密钥或 Base64 Logo 原文。
2. **全局 Huma 安全网中间件**：挂载于 `enforceAPITokenScope` 之前，结合请求级去重标记（`auth.WithAuditTracker`），对所有未显式写入领域审计的写操作、`exportAuditEvents` 以及 `401/403` 越权拒绝自动兜底记录；拒绝事件按 IP+路径限流（30 条/分钟）防止暴力泛洪打爆数据库，写入失败通过 `slog.Warn` 显式告警。

在 **Console → 审计日志（`/audits`）** 中，90+ 动作代码与 29 类资源类型自动映射为中英文可读标签、分类与风险提示，并提供一句话目标/变更摘要、可搜索动作筛选器、结构化元数据卡片（动作代码 / 资源 ID / 来源 IP / Request ID）及可折叠原始 JSON。
