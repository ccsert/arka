# 运维、清理与 `arkactl` 命令手册

`arkactl` 复用 Arka 自动生成的 Go SDK（`pkg/client`），覆盖 100% 非浏览器 `/api/v1/*` 管理操作。日常运维使用管理员 profile，CI/CD 请使用最小权限的 `arkat_*` Token。

---

## 1. `arkactl` 登录与命令速查

```bash
# 登录并保存到 ~/.config/arka/config.json 的 prod profile
arkactl --url https://registry.example.com --profile prod login \
  --username admin --password "$ARKA_ADMIN_PASSWORD"

arkactl --profile prod auth whoami --json
arkactl --profile prod ready --json
```

配置生效优先级：`--url` / `--token` 参数 → `ARKA_URL` / `ARKA_TOKEN` 环境变量 → `~/.config/arka/config.json` 中所选 profile → `http://localhost:8080`。CI 脚本请始终附加 `--json` 并检查退出码。通过 `arkactl completion bash|zsh|fish|powershell` 可生成命令补全。

| 场景 | 常用命令 |
| :--- | :--- |
| **健康、身份与版本** | `health`、`ready`、`auth whoami`、`auth logout`、`auth change-password`、`version`、`overview`、`observability`、`branding get|update|reset` |
| **格式与仓库** | `formats list`、`repo list`、`repo get <id>`、`repo create`、`repo update <id>`、`repo delete <id>`、`repo snippets <id>`、`repo promote <id>` |
| **资产、属性与全局搜索** | `asset list|tree|inspect|upload|download|review|space`、`properties get|set|delete`、`search --sha256 <hash> --property key=value` |
| **构建与不可变晋级** | `builds list|get|create|delete|promote --dry-run` |
| **用户、团队与 Workload OIDC** | `users`、`teams`、`grants`、`tokens create --scope read --expires-in-days 30`、`tokens revoke <id>`、`auth workload-providers`、`auth exchange-oidc`、`ldap`、`oidc` |
| **供应链与许可证门禁** | `security scanner status`、`security policy get|set <repo-id>`、`security licenses get|set|summary <repo-id>`、`security scans list|get|trigger`、`security allowlists`、`security sboms`、`security signatures`、`security signing-keys` |
| **代理治理、审计与 Webhook** | `outbound-proxy get|set`、`routing-rules list|create|update|delete|test`、`content-selectors list|create|update|delete|preview`、`audits list|export`、`webhook list|get|events|create|update|delete|test|deliveries|replay`（[Webhooks 集成与事件目录](guides/webhooks.md)） |
| **存储池与异步任务** | `pools list`、`pools usage <id>`、`pools test <id>`、`pools create|update|delete`、`jobs list`、`jobs get <id>`、`jobs enqueue <kind>`、`jobs retry <id>`、`jobs cancel <id>` |
| **保留清理与迁移** | `retention preflight`、`retention get|set|run <repo-id>`、`repo delete-directory <repo-id> <prefix>`、`gc run --dry-run`、`migration preflight|provision|start|reconciliation|retry-failed|sync|verify|cutover-check`、`nexus3-compat` |

也可按 OpenAPI 操作 ID 直接调用任意管理接口：

```bash
arkactl api list --json
arkactl api call getStoragePoolUsage --param "id=$POOL_ID" --json
```

---

## 系统品牌配置（`v1.2`）

管理员可在 **Console → 平台与运维 → 品牌与外观** 或通过 `arkactl` 自定义站点名称、登录副标题及亮/暗双主题 Logo（单张 ≤ 256 KiB，支持 PNG、WebP、JPEG、ICO 及安全校验后的 SVG）：

```bash
arkactl branding get --json
arkactl branding update --data '{"siteName":"Acme Registry","subtitle":"内部制品中心"}' --json
arkactl branding reset --json
```

保存后无需重启服务，立即同步生效于侧边栏、登录页、浏览器标题与 favicon。

---

## 仓库访问和统计

控制台新建仓库时默认关闭匿名读取。新建 Hosted 仓库默认采用 `allow_once`，阻止重复发布不可变文件。可更新的索引、快照和标签仍遵循格式驱动的写入规则。存量仓库、直接调用 API 和 CLI 的默认行为保持不变。自动化脚本需要同样的设置时，请显式传入 `anonymousRead: false` 和 `writePolicy: "allow_once"`。

管理员可在 **制品仓库** 列表勾选本页仓库，批量开启或关闭匿名读取。只提交确认清单里的仓库，不改写权限或 Group 成员。遇到部分失败可只重试未确认项。

用同一组勾选项还可以执行以下操作。翻页或改变筛选条件会清空选择。

- **批量授权**　选择一个用户或团队，指定目标权限与路径前缀。先核对每个仓库的直接授权变化，再确认提交。只更改完全相同前缀、未绑定内容选择器的授权。
- **批量配额**　托管仓库和代理仓库可以一起设置。每个仓库分别使用设定的容量上限和预警比例。界面展示已用量与变更前后的配置，容量填 0 会取消上限。提交时若任一仓库的配置已变化、用量超过新上限或包含组合仓库，整批不生效。请刷新后重新核对。
- **绑定留存策略**　仅选择托管仓库，从已发布版本中选择清理或保护策略，核对仓库列表并分析影响后再绑定。同名策略已绑定时请到策略库升级或回滚。后台分析可从任务中心继续。绑定变更会暂停相关仓库的自动清理。

- **总览**　管理员看到全站统计。成员的 `GET /api/v1/overview` 返回 `scoped: true`，只统计可读取的在线仓库和文件。多个可见文件引用同一个制品版本或 Blob 时只计一次。可见容量不能用来预测删除后释放的空间。
- **部分可见**　仓库列表和详情中的 `usageRestricted: true` 表示未提供全仓用量，不能把占位的 0 当成空仓。打开资产页查看授权范围内的文件数。主动传入 `skipStats=true` 时请忽略用量字段。
- **构建**　构建详情中的 `promotionTargets` 按来源列出有权写入全部对应产物路径的目标仓库。`canDelete` 表示能否删除构建记录。缺失的操作字段不授予权限。预演仍需检查制品、配额和下载策略，提交时会重新鉴权。

### 预览并提交批量授权

平台管理员可用 `POST /api/v1/repository-grants/batch` 或 `arkactl grants batch --data @batch.json --json` 处理 1 至 100 个不同仓库。每批只能指定一个用户或团队。以下文件展示用户授权的预览请求，团队授权将 `userId` 字段换成 `teamId`。

```json
{
  "mode": "preview",
  "userId": "<user-id>",
  "pathPrefix": "builds/",
  "permission": "read",
  "targets": [{"repoId":"<first-id>"},{"repoId":"<second-id>"}]
}
```

1. 比对 `items` 中的 `before`、`after` 和仓库名。`none` 表示该主体在这个前缀下没有直接授权。用户仍可能通过团队、其他前缀、匿名读取、平台权限或内容选择器访问仓库。预览不写入授权。
2. 核对每仓的 `activeAccounts`（启用账号数）、`changedAccounts`（预计授权级别改变的账号数）、`remainingAccounts`（变更后仍有覆盖整个目标范围的授权的账号数）。团队按启用成员去重，个人最多计 1 人。估算考虑管理员、匿名读取、全仓授权和相同前缀授权。其他前缀和内容选择器仍可能允许部分文件访问。仓库在线状态、写入策略与令牌范围另行限制实际操作。
3. 保持主体、前缀和目标权限不变，改用 `mode=apply`。每个目标从预览中带回 `repoId`、`before` 和 `impactRevision`，已有授权还要带回 `grantId`。Console 自动回传这些字段。兼容旧客户端时，缺少 `impactRevision` 的目标仅检查直接授权。
4. 若匹配授权的 ID、权限或回传的账号影响版本已经变化，整批返回 409。重新预览并核对后再提交。提交成功后仅对有变更的仓库发出授权变更事件。

权限可选 `read`、`write`、`admin`、`none`。目标为 `none` 只撤销对应的直接授权。留空前缀表示整个仓库。`admin` 不接受路径前缀。填写前缀时使用仓库内相对路径或坐标，不加开头的斜杠和首尾空格。

### 复核权限与账号活动

平台管理员打开 **访问与令牌 → 权限复核**。检查不会自动删除授权或停用用户。点击仓库名可进入设置，点击「仓库权限」可查看账号的实际授权来源。`GET /api/v1/access-review` 支持 `kind`、`days`、`limit` 和 `offset`。

| 类型 | 复核依据 |
| --- | --- |
| `redundant` | 启用账号的个人授权已被管理员角色、匿名读取、团队授权或全仓个人授权覆盖。只识别可确认的覆盖关系，不推断任意前缀或选择器表达式之间的包含关系 |
| `broad` | 未限制路径前缀和内容选择器的个人或团队全仓写入、管理授权。请结合账号职责确认是否需要缩小范围 |
| `idle` | 账号已启用且创建超过指定天数，默认 90 天。取现存成功登录审计与 API 令牌最近使用时间的较新值。缺失记录、审计过期、部分协议访问可能使活跃账号出现在列表中 |

```bash
arkactl grants review --kind redundant --json
arkactl grants review --kind broad --limit 20 --offset 0 --json
arkactl grants review --kind idle --days 90 --json
```

### 从复核结果撤销授权

在重复授权或全仓高权限列表点击「预览撤销」。核对主体、仓库、权限、路径前缀、选择器和预计影响人数。勾选确认项后才可撤销。若检测到直接授权或影响版本变化，关闭对话框并刷新复核列表。撤销后可点击「变更记录」按该条授权 ID 查询审计日志。重新创建同一范围的授权会产生新 ID。长期无活动记录的账号只提供核查入口。

`arkactl grants review` 返回的 `grantId` 标识具体授权。使用批量授权接口预览时设置 `permission=none`，填写对应的 `userId` 或 `teamId`、`pathPrefix` 和单个仓库。若结果含 `selectorId`，必须原样传入。核对预览中返回的授权 ID 与复核记录相同，再携带 `before`、`grantId` 和 `impactRevision` 提交。带选择器的请求仅允许针对单条授权执行撤销，省略选择器时只匹配无选择器的直接授权。

### 查询和管理账号的仓库权限

平台管理员可在 **访问与令牌 → 平台用户列表** 按用户名、姓名或邮箱找到账号，打开「仓库权限」。默认收起仅匿名可读的在线仓库。展开后可查看这些仓库，按名称搜索或核对仓库内相对路径时也会纳入匿名来源。停用账号返回空列表。

点击「添加权限」选择最多 100 个在线仓库，填写路径前缀并选择权限，核对变更预览后确认。仓库管理员权限只能用于整仓。普通直接授权可以在原前缀上调整或撤销，含内容选择器的个人授权可撤销。团队和平台角色需要在对应来源管理。移除直接授权后，账号仍可能通过团队或匿名访问读取文件。

查询 API 默认包含匿名来源。传入 `assignedOnly=true` 可在分页前排除仅匿名可读的仓库，`publicOnly` 返回匹配的此类仓库数量。

```bash
arkactl grants explain "$USER_ID" --limit 20 --offset 0 --json
arkactl grants explain "$USER_ID" --q releases --path builds/101/index.html --json
```

`GET /api/v1/users/{id}/repository-access` 返回个人授权、团队授权、账号或团队的平台管理员角色及匿名可读来源。来源中的 `permission` 表示授予的级别。`writable` 同时考虑托管类型和写入策略。未指定路径时，可能只对部分路径可写。此查询不读取文件，也不验证文件存在。组成员权限、单独委派的设置管理能力、令牌范围、禁止覆盖和下载安全策略仍需单独核对。

### 跨仓库制品治理

平台管理员从 **平台与治理 → 制品治理** 进入。列表读取目录数据，批量操作可以设置保护或启动预演，不执行删除。点击路径可以打开文件详情。文件保护标记仅反映显式文件保护，判断最终去留请使用仓库的清理预演。

| 视图 | 判断条件 |
| --- | --- |
| 保护即将到期 | 路径和 SHA-256 仍匹配，且保护将在未来 7 天内到期 |
| 长期未下载 | 最近下载和更新都早于所选期限，默认 90 天。缺少下载时间的文件不列入 |
| 重复内容 | 同一 SHA-256 在全库出现至少两次。先按全库统计路径数，再筛选仓库或路径。点击路径数可查看该摘要的所有副本 |
| 大文件 | 按逻辑大小降序排列，可设置最小字节数 |

点击「常用筛选」可为当前视图、仓库、路径搜索、闲置天数和大小门槛命名。记录保存在当前浏览器，按登录账号区分。仓库不可用时不能应用该筛选。应用后从第一页开始，不保存文件选择。

每页展示 20 项，逐条勾选时支持跨页选择最多 100 条路径。表头勾选框仅改变当前页。点击已选数量可核对仓库、路径及摘要，逐条移出或清空。更换视图、筛选条件或展开某个摘要的全部副本时会清空选择。同一路径的摘要或保护版本变化后，需显式重新勾选。

- **全选重复内容**　在重复内容超过一页时点击「全选匹配的 … 项」。后端按当前仓库、路径关键字或摘要处理全部匹配路径。翻页保留选择，清空后可逐条勾选。空间分析按全部结果汇总，明细每页最多 100 个物理对象。批量保护仍按托管仓库分别确认，不会删除副本或解除保护。
- **导出 CSV**　可导出当前页、勾选时记录的跨页清单或全部筛选结果。完整导出从第一页开始，每次最多读取 1,000 行，支持取消。若总数、分页长度或结果版本不一致，将停止并丢弃本次下载。繁忙仓库可按仓库或路径缩小范围后重试。导出包含仓库、路径、摘要、大小、时间、保护状态及重复视图的副本数。
- **空间分析**　核对所选文件的逻辑大小、去重后的登记对象大小和预计可释放上限。该操作仅查询元数据。
- **批量保护**　按托管仓库分别核对路径、摘要、期限并确认。每个仓库独立提交，已永久保护的文件会跳过。页面提交 `extendOnly: true`，数据库拒绝缩短期限。文件摘要或保护版本发生变化时，当前仓库整批失败，请刷新后重新选择。解除保护或缩短期限需在文件或留存设置中另行操作。
- **整仓清理预演**　所选文件决定要评估的仓库。每个仓库按已保存策略独立生成后台预演，范围包括未选文件。点击任务链接查看候选清单。尚未配置策略的仓库可从提示进入留存设置。

`GET /api/v1/asset-review` 支持 `repoId`、`q`、`sha256`、`limit` 和 `offset`。路径搜索不区分大小写。设置 `includeRevision=true` 后，非空页额外返回匹配全集的变化指纹 `revision`，客户端可比较连续请求是否一致。它无法锁定数据或授权执行清理。

```bash
arkactl asset review --view expiring --json
arkactl asset review --view idle --days 90 --json
arkactl asset review --view duplicates --q release --json
arkactl asset review --view large --min-bytes 104857600 --json
```

### 核对共享对象占用

全选时，可在 `POST /api/v1/asset-review/space` 请求中使用 `duplicates` 代替 `targets`。将重复内容列表的筛选条件、`total` 和 `revision` 一并传入。保护时使用返回的 `repositories.items` 中相应仓库的 `repoId`、`paths`（作为 `total`）和 `revision`，保留原关键字和摘要，操作只能为 `protect` 且 `extendOnly=true`。若匹配结果变化，请刷新后重新核对。

`POST /api/v1/asset-review/space` 仅允许平台管理员调用。从治理结果中提取 `repoId`、`path`、`sha256` 和 `holdRevision`，每条路径只提交一次。任一文件缺失、摘要或保护版本不匹配时，整批返回 409。刷新清单后重新选择。

```bash
arkactl asset review --view duplicates --limit 100 --json \
  | jq '{targets: [.items[] | {repoId, path, sha256, holdRevision}]}' > selected.json
arkactl asset space --data @selected.json --json
```

同一份 24 B 文件在同一存储池被两条路径引用，选一条时仍有其他引用，可释放上限为 0 B。全部选中时，逻辑大小为 48 B，登记对象为 24 B。若另一存储池保存了同摘要的独立对象，则按该池单独计算。

| 对象状态 | 判断依据，按表中顺序取首个命中项 |
| --- | --- |
| `shared` | 尚有未选路径引用同一对象，包含当前筛选范围以外的引用 |
| `protected` | 所选路径中至少一条存在有效文件保护 |
| `recovery` | 回收站仍引用该对象，或对应仓库已配置恢复期 |
| `legacy` | 旧版存储地址可能被多个存储池共用，需由实际垃圾回收流程核实 |
| `exclusive` | 仅所选路径引用，且未命中前述条件，计入 `exclusiveBytes` |

估算只覆盖所选对象，未执行留存策略或构建、版本分组检查。整仓预演还可能包含未选择的文件。以实际执行记录和存储池垃圾回收结果核对释放量。

### 排查代理仓库

在 **平台与运维 → 系统出站代理** 可以搜索代理仓库，查看并编辑各仓库的出站模式、路由规则和代理治理策略。点击仓库名进入仓库设置，维护独立的代理地址与凭据。系统代理仅对选择「跟随系统代理」的仓库生效。

平台管理员在代理仓库 **访问与设置 → 代理运行诊断** 查看本实例的缓存统计、最近上游请求、最近异常原因与耗时。打开或刷新面板只读取本地记录。点击「检查上游」会向已保存的上游基地址发送一次 HEAD 请求，超时 5 秒。沿用仓库路由、出站代理、凭据和重定向策略。仓库离线或禁止出站时不发出请求。检查不会填充缓存或替换面板中的业务请求记录。

```bash
arkactl repo proxy-status "$REPO_ID" --json
arkactl repo check-upstream "$REPO_ID" --json
```

- `GET /api/v1/repositories/{id}/proxy-diagnostics` 返回本进程内的观测。按仓库 ID 累计，最多保留 2,048 个仓库，重启或记录被淘汰后重新计数。修改上游配置后可能仍包含此前的请求。多副本需分别核对。
- 命中率按 `hits / (hits + misses + missing)` 计算。没有样本时展示横线。负缓存、重新验证、旧缓存回退、错误和禁止出站时的冷请求单列。并发合并的回源只按实际缓存处理次数统计。
- 跨副本趋势可在 `deploy/grafana/arka-dashboard.json` 的 **Proxy cache hit ratio** 和 **Upstream 5xx ratio** 查看。Prometheus 应逐个抓取实例，不能通过负载均衡地址交替采样。面板先按实例计算请求速率，再按采集任务 `job` 和格式 `format` 汇总分子与分母。一个任务应只覆盖同一部署。历史跨度取决于 Prometheus 保留期，无法从格式汇总反推单仓数据。
- 缓存命中率与控制台采用相同的事件口径。上游失败比例以全部回源请求为分母，包含记录为 599 的传输错误，4xx 单独查看 **Upstream errors**。有请求但没有命中或失败时对应比例为零，没有可统计的请求时曲线留空。
- `POST /api/v1/repositories/{id}/proxy-diagnostics/check` 返回本次检查结果。状态码为 0 表示未收到 HTTP 响应。401、403、407 可先检查凭据和访问范围。404、405 可能只表示基地址不提供资源或不支持 HEAD。结合已知制品的实际请求判断，避免仅凭基地址认定上游不可用。

## 浏览和下载制品

在 **全局制品检索** 中按制品名称、版本或路径搜索，按格式和仓库缩小范围。结果分列展示制品名称和版本，保留命名空间。没有坐标时显示文件名。悬停名称可查看原路径，点击名称可定位到原文件。完整 SHA-256、坐标和属性过滤在「高级筛选」中。

- Console 主搜索使用 `/api/v1/search?view=primary`。主文件和可用变体都会返回，包含独立发布的 POM。打开高级搜索中的「包含配套文件和底层对象」可查看其余文件。精确摘要查询仍覆盖所有可读对象。Raw 和模型仓库不会按扩展名隐藏文件。
- 仓库的 `assets` 和 `assets/tree` 支持 `order=version`。服务端在分页前排序，版本详情优先展示归档。跨格式搜索按格式分组，在组内使用驱动的比较规则。目录树传入精确的 `focus` 路径时，页外命中单独返回，不改变页大小和游标。使用路径授权的账号只会看到可读文件对应的组件和版本。
- 私有下载在协议请求中发送 `X-Arka-Download: stream`，使用当前身份同源读取。反向代理应转发此请求头和 `Range`。该请求头只关闭对象存储预签名跳转，不授予额外权限。未发送请求头的客户端继续沿用原有卸载策略。
- 迁移 `0038` 为每个文件增加变体属性和内容角色字段。老文件可从路径恢复部分展示信息。迁移不会扫描历史 Blob，也不会批量改写已有坐标。升级前请在副本中核对历史 OCI 附件、RPM epoch、Terraform 模块与提供程序。旧版服务不会更新新增字段，回退期间应暂停写入并核对恢复后的文件属性。

### 独立 HTML 目录和静态报告

在仓库详情的 **HTML 目录** 点「打开独立目录」，新标签页会定位到当前目录。

- **私有仓库和已登录的组合仓库** 使用 `/directory/{仓库 ID}`。同一浏览器中复用控制台会话，目录、报告和下载仍按当前账号授权。未登录时先显示控制台登录页，使用账号或企业 SSO 登录后返回目标目录或报告。此入口需要 JavaScript，反向代理应将 `/directory/` 路径转发给控制台。
- **公开仓库和匿名访问的组合仓库** 保留无脚本 HTML 入口 `/browse/`，由 Arka 直接返回页面。下面的示例适用于这一入口。

| 操作 | 示例 |
| --- | --- |
| 浏览仓库根目录 | `/browse/releases/` |
| 进入带空格的目录 | `/browse/releases/ci/build%2042/` |
| 打开静态报告 | `/browse/releases/ci/build%2042/?report=index.html` |
| 限制每页条数 | `/browse/releases/?limit=25`，后续跟随 `rel="next"` 的链接 |

`/browse/` 每页默认 100 项，`limit` 可选 1 到 100。文件名链接下载原文件，「预览」读取同目录下的指定报告。路径按段编码，`report` 只接受文件名。访问者只能看到自己有权读取的目录、文件和计数。Proxy 只列已缓存的内容。Group 按解析顺序列出可访问的成员仓库，同一成员只出现一次。选择成员会进入该仓库，按成员仓库自身权限浏览和下载。Raw 和 Maven 还支持下方的合并目录。

**控制台预览**　打开报告后，地址栏保留目录及报告文件名。可刷新页面或复制控制台预览链接直接定位。上下篇只在当前目录已加载、可预览的报告间切换。需要更多报告时关闭弹窗并继续加载目录。独立报告链接沿用所在目录的访问方式。分享链接不会授予读取权限。

**旧链接和命令行**　直接访问私有仓库的 `/browse/` 仍需要 HTTP Basic 或 Bearer 请求头，浏览器可能弹出身份验证框。需要复用控制台登录状态时，请从「HTML 目录」重新复制链接。不要把凭据放入 URL。

**报告限制**　Raw 托管仓库支持不超过 1 MiB 的 UTF-8 `.html` 和 `.htm` 文件。预览会保留标题、段落、列表、表格和代码块等结构，使用统一样式。脚本、原始样式、图片、表单及外部资源不加载。仅靠脚本生成内容的报告会显示提示。原文件不变。预览受下载策略约束，成功读取会计入下载记录，影响基于闲置天数的留存判断。只看目录或对独立报告发送 HEAD 不计下载。

```bash
arkactl asset tree "$GROUP_ID" --include-members --json
arkactl asset html-report "$REPO_ID" --path 'ci/build 42/index.html' --json
```

管理接口 `GET /api/v1/repositories/{id}/assets/html-report?path=...` 返回路径、原文件 SHA-256 和静态 `fragment`。自建页面嵌入时应使用禁止脚本和同源访问的沙箱。目录客户端可以通过 `assets/tree` 返回的 `htmlReports` 判断是否提供预览。

### 跨目录查找同名报告

在支持静态报告的托管仓库中，打开 **HTML 目录 → 报告中心**。可按路径搜索 `.html` 和 `.htm` 文件，按最近更新时间倒序显示。点击「同名历史」可查找不同构建目录中的同名文件。历史来自现存文件，不会找回同一路径被覆盖前的内容。点击目录返回对应位置，预览中的上下篇在当前结果页内切换。

星标用于收藏报告，房屋图标用于设置个人首页。登录后按账号和仓库同步到服务器，每仓最多收藏 20 份。旧版本的浏览器数据可通过「导入本机可见收藏和首页」主动合并。导入时优先保留服务器首页，未导入的记录保留在原浏览器。

平台管理员可在报告行选择「设置团队首页」，选择团队并核对原首页后保存。同一仓库可为不同团队设置不同首页。团队首页不会授予读取权限，也不会覆盖个人首页。账号退出团队后相应入口消失。成员仅能看到所属团队中当前可读且可预览的入口。

报告目录只查询元数据。访问权限变更后，重新加载不会返回不可读的首页和收藏路径。未明确清理时，失效收藏仍占用名额。点击「移除不可用的首页和收藏」可清除这些个人记录。团队配置需由平台管理员更新。

使用 `GET /api/v1/repositories/{id}/report-settings` 读取个人设置和可用团队入口。个人设置通过 `PUT` 同一路径保存，团队首页使用 `PUT /api/v1/repositories/{id}/report-settings/team`。保存时带上对应记录的 `revision`，首次创建传 0。版本过期返回 409，请重新读取并核对。清除团队首页时传空 `path`，仍需保留版本检查。

预览 `builds/101/index.html`、`build-101/coverage/index.html` 等报告时，可输入构建编号跳转到相同目录结构中的另一份报告。编号保留前导零。目标必须存在、可读且可预览。点击「对比构建」并排查看两份报告，窄屏上下排列。系统比较文件摘要与静态预览内容，分别标明文件相同、文件不同但预览相同或内容不同。每份报告均独立校验下载策略并在沙箱中展示，打开后记录下载。

`GET /api/v1/repositories/{id}/reports` 先按读取权限筛选，再计数和分页。`q` 表示不区分大小写的路径子串，`filename` 表示区分大小写的完整文件名。可重复传递 `paths`，限定最多 20 个精确的仓库内路径。查询不读取文件正文，不增加下载计数。超过 1 MiB 的报告可从文件详情下载。预览时仍检查内容、读取权限和下载策略。

```bash
arkactl asset reports "$REPO_ID" --filename index.html --limit 20 --offset 0 --json
arkactl asset report-settings "$REPO_ID" --json
arkactl asset save-report-settings "$REPO_ID" --data @personal-reports.json --json
arkactl asset team-home "$REPO_ID" --data @team-home.json --json
```

个人设置示例 `personal-reports.json`

```json
{"revision":0,"home":"builds/101/index.html","favorites":["builds/100/index.html","builds/101/index.html"]}
```

团队首页示例 `team-home.json`

```json
{"teamId":"<team-id>","revision":0,"path":"builds/101/index.html"}
```

### 浏览组合仓库的合并目录

在控制台或公开门户打开 Raw 或 Maven 组合仓库，默认进入「HTML 目录」。也可以直接打开 `/browse/{仓库名}/`。目录上方列出可访问的成员，点击成员名会在该成员仓库中打开相同目录。其他格式保留成员导航，OCI 仓库仍默认进入镜像浏览。

- **同路径文件**　同一完整路径只列一次。按组合仓库配置的顺序显示第一个有权限且本地存有该文件的成员、文件大小和更新时间。其他来源的数量只计算也可访问的不同成员。目录计数按可见文件路径去重。同名文件和目录分别展示。
- **嵌套与权限**　每条访问路径都要同时满足组合仓库、各级父组及成员仓库的读取授权。若某成员在两条路径下出现，按具体文件选择第一条允许读取的路径。无权查看的文件不会参与目录、来源计数或分页。
- **下载与缓存**　点击文件名或复制下载链接使用组合仓库地址。下载时重新检查顺序、授权和下载策略，目录不锁定文件版本。浏览只读本地元数据，不访问上游。代理只列已缓存且通过路由规则的文件，更靠前的代理在下载时仍可能从上游取回文件。
- **格式范围**　Maven 的合成校验和与合并元数据可能由协议动态生成，合并目录不列校验文件和 `maven-metadata.xml` 等动态入口。各成员的原有目录和构建工具使用的协议地址保持不变。

```bash
arkactl asset tree "$GROUP_ID" --merge-members --include-members --prefix 'releases/' --limit 100 --json
```

`GET /api/v1/repositories/{id}/assets/tree` 通过 `mergeMembers=true` 请求合并，`includeMembers=true` 可同时获取成员导航。`merged=true` 时读取 `directories` 与 `groupFiles`。后者含 `source`、`otherSources`、`sizeBytes`、`updatedAt` 和 `downloadPath` 等字段。未支持的格式仍可读取 `members`。合并只支持路径排序，不能同时请求版本排序、焦点定位或扫描证据。不传 `mergeMembers` 时保留原接口行为。翻页使用返回的 `nextCursor`，每页使用当次读取的快照。调整成员或权限后请从首页重新核对。

## Artifactory 与 Harbor v2.0 迁移导入

使用 `arkactl migration sources add --driver artifactory` 或 `--driver harbor` 注册迁移源：Basic 认证（含 Harbor Robot 账号）使用 `--username` / `--password`，Bearer 令牌使用 `--bearer-token`，Artifactory API Key 可只传 `--password` 并留空用户名。非回环地址上的认证请求强制使用 HTTPS，Harbor 的 `/v2/token` realm 必须与源地址同源。

先运行 `migration preflight` 与 `migration discover` 核对权限与拓扑：Artifactory 支持 `--mode preserve_topology` 还原 `LOCAL` / `REMOTE` / `VIRTUAL` 仓库；Harbor 为每个项目创建 Hosted OCI 仓库并保留嵌套镜像名。私有 Harbor 项目与带凭据发现的 Artifactory 仓库均强制要求私有目标（拒绝 `--anonymous-read`）。全量导入后用 `migration verify` 校验一致性，增量同步可通过 `arkactl migration start --since RFC3339_TIMESTAMP` 推进，部分失败的任务可用 `migration resume JOB_ID` 沿原水位续跑。

## 2. 存储池用量钻取与配额

```bash
arkactl pools list --json
arkactl pools usage "$POOL_ID" --json
arkactl repo get "$REPO_ID" --json
```

管理员在 **存储池 → 用量明细** 查看容量构成、趋势与清理、仓库排名。`GET /api/v1/storage-pools/{id}/usage` 和 `arkactl pools usage` 使用相同口径。查询读取一致性快照，不触发扫描对象存储或清理。

| 指标 | 计算范围 |
| --- | --- |
| 登记容量 `physicalBytes` | 池内当前登记对象按 Blob ID 去重，等于以下三项之和。 |
| 文件正在引用 `activeBytes` | 至少一个文件仍引用的对象。同一对象也在回收站时只计在本项。 |
| 仅回收站保留 `heldBytes` | 文件引用已清空，仍有恢复引用。已到期但尚未被 GC 解除的引用也算在这里。 |
| 无引用候选 `reclaimableBytes` | 同时没有文件引用和恢复引用。GC 提交时仍需检查并发写入和跨池共享后端。 |
| 等待 GC 确认 `pendingBytes` | 已移出登记清单但还没有完成删除确认的原登记对象，单独展示。`retryBlobs` 为其中尝试失败的对象数。 |
| 仓库逻辑占用 `logicalBytes` | 各仓库的文件大小之和。减去 `activeBytes` 得到池内重复引用节省量，不能减去回收站及无引用对象的容量。 |

**如何读趋势**　迁移 `0044` 后开始记录。集群租约持有者每小时采样一次，每个 UTC 日保留最新样本，最多展示近 30 天。今天显示查询时的实时容量。界面可切换 7 天和 30 天，变化量取区间首尾有效样本的差。`history` 缺少某天或记录没有 `sampledAt` 表示没有容量观测，不能填成 0。该日若有清理记录，仍计入操作总数。升级前的历史数据不会回填。

**如何核对清理收益**　`removedBytes`、`restoredBytes` 与留存清理、恢复的提交事务一起记账，不含预演、超限拦截或失败回滚。`collectedBytes` 只在本池已登记对象完成存储删除确认时累计。失败重试只在最终确认时记一次，移除一条跨池共享别名不计入。未登记的暂存对象、旧代次清扫和升级前已排队的对象不计入这一项。删除确认可能包括后端已不存在的对象，也可能源于本池其他操作。不能据此推算某批留存策略节约的账单金额。

例如两个 10 MiB 文件共用一个对象，清理并保护这批文件时，留存移除量为 20 MiB，仅回收站保留 10 MiB，GC 确认删除为 0。恢复后逻辑占用增加 20 MiB，登记容量保持不变。若等到保护到期且没有其他引用，GC 成功回收该对象时才记录 10 MiB。

仓库配额（`quotaBytes`、`quotaWarnPercent`）按逻辑字节计算，超额上传会原子返回 `HTTP 507 quota_exceeded`。仓库排名支持按名称筛选，按照各仓库实际配置的阈值提示预警。`arkactl pools list --json` 还会返回每个存储池的 `capabilities`（`uploadStaging`、`generationCleanup`、`presignedDownload`），便于核对分块暂存、孤儿清扫与预签名直下能力。

---

### 批量设置仓库配额

管理员可用 `PUT /api/v1/repository-quotas` 或 `arkactl repo quotas --data @quotas.json --json` 一次调整 1 至 100 个仓库。先通过 `arkactl repo get "$REPO_ID" --json` 读取每个目标的 `updatedAt`。以下配置给每个仓库 2 GiB 上限和 80% 预警。

```json
{
  "quotaBytes": 2147483648,
  "quotaWarnPercent": 80,
  "targets": [
    {"repoId":"<first-id>","expectedUpdatedAt":"<first-updatedAt>"},
    {"repoId":"<second-id>","expectedUpdatedAt":"<second-updatedAt>"}
  ]
}
```

## 3. 保留策略、Hosted 目录删除与 Blob GC

在 **平台与运维 → 存储维护** 点击「扫描可回收对象」。一次处理 1 到 2,000 个对象，默认 500 个。扫描和回收分别提交后台任务。当前浏览器标签页会按账号记录最近一次任务，刷新或切换页面后会重新查询。其他历史记录可在任务中心按 Blob GC 筛选。

扫描只读。核对候选数量和估计值后才可确认回收。修改上限后请重新扫描。回收会重新核对引用，实际释放量可能与扫描结果不同。

### 共享策略与仓库绑定

管理员进入 **数据与调度 → 留存策略库**。同一策略可供多个 Hosted 仓库使用，一个仓库可同时绑定多个策略。共享策略默认使用手动确认，绑定或发布不会执行清理。示例采用 CI 和正式发布两个目录。

1. 新建「CI 临时构建」，选择 `ci/`，保留最新 10 份，超过 7 天可清理。再建「正式发布」，选择 `release/`，保留最新 5 份，超过 180 天可清理。可为 `release/lts/` 单独创建「始终保护」策略。目录按边界匹配，`ci` 会规范化成 `ci/`，不会命中 `ci-old/`。
2. 在每个版本旁点击「绑定仓库」。一次最多选择 100 个仓库。有启用中的本地策略时，先到仓库将它设为「仅预演」并保存。任一目标冲突则整批回滚。解绑最后一个版本后，本地策略仍停用。
3. 点击仓库名查看生效版本和合并预演。每条策略独立保留最新 N 份。任一策略可以提出删除，明确保护和各策略保留底线优先，同一文件只删除一次。年龄条件限制该策略的候选，跨策略禁止删除应使用「始终保护」。Maven 快照按每个版本的构建批次计数，OCI 按每个镜像的不同摘要计数。
4. 发布新版本不自动迁移仓库。在旧版旁点击「升级至」并选择目标，变更绑定后重新预演。建议先升级一个仓库查看合并效果，再逐批扩大范围。共享策略暂不支持闲置天数、正则或体积筛选。

命令行示例假设已经设置仓库 ID 变量。绑定时将 `POLICY_ID` 设为上一步发布结果中的 ID。使用 `action=detach` 解除绑定，升级用新版 ID 并在请求中传递 `previousId` 指向原版本。

```bash
arkactl retention library publish --data '{"name":"CI","pathPrefix":"ci/","maxAgeDays":7,"keepLatest":10}' --json
arkactl retention library list --json
arkactl retention library bind "${POLICY_ID:?}" --data "{\"repoIds\":[\"${REPO_ID:?}\"],\"action\":\"attach\"}" --json
arkactl retention run "$REPO_ID" --dry-run --json
```

### 对比、停用与恢复策略版本

在「留存策略库」打开「版本详情」，可选择同名版本对比目录、规则类型、保留数量和天数。下方按时间倒序显示以此版本为目标的审计记录，包括发布、绑定、解绑、归档和恢复。升级和回滚的切换记录在目标版本下。

只有未绑定的版本可以停用并归档。正在使用的版本请先切换或解绑，尤其要核对原有保护规则。归档后默认隐藏，不能用于绑定、升级或回滚。打开「显示已归档版本」可查看并恢复，恢复不会自动绑定仓库。新版本编号始终接续最高已发布版本，归档不会释放编号。

管理接口 `PUT /api/v1/retention-policies/{id}/archive` 需要管理员权限。先用 `arkactl retention library list --json` 读取目标版本的 `stateRevision`。每次归档或恢复后重新读取该值，状态过期或已有绑定时会返回 409。以下命令假设把本次读取的整数保存为 `REVISION`，恢复时将 `archived` 改为 `false`。

```bash
arkactl retention library archive "$POLICY_ID" --data "{\"archived\":true,\"expectedRevision\":$REVISION}" --json
```

### 批量分析绑定影响

在策略库打开绑定、升级或解绑窗口，选择仓库后点「分析影响」。结果按仓库列出变更前后的候选数量、变更后候选的逻辑容量，以及新增和移出清单的路径。每类最多显示 3 条样例。即使总数相同，升级后也可能选中不同文件。例如把保留规则从 `ci/` 改到 `release/`，两边各 1 个候选时，仍应检查新增和移出各 1 条的明细。

- 每个仓库使用一份文件快照、同一评估时间和现有保护设置，比较当前绑定与拟议组合。解绑最后一条策略时，变更后的候选数为 0。本地已启用的策略、绑定版本不符会单独标记，冲突仓库不计入汇总。
- 选中正在每日清理的仓库时会提示变更后暂停调度。分析不会修改调度、绑定或文件，也不会签发计划。重新选择仓库会清空旧结果。确认绑定后按新的实际状态再次预演。
- 每次最多分析 100 个托管仓库。服务端按仓顺序执行。普通文件仓库在同一只读快照内按从新到旧的顺序扫描一次，分别计算两套保留数量，只保存计数和路径样例。按构建或依赖分组的格式仍读取完整文件快照，涉及镜像依赖时还需要读取清单。大仓库可选择「后台分析」，关闭弹窗后任务继续执行。容量按路径累计，不代表底层 GC 释放的空间。

`POST /api/v1/retention-policies/{id}/impact` 与绑定接口共用请求体。使用 `attach`、`detach` 分别分析绑定和解绑，升级时将路径中的 ID 设为新版本，并提供旧版本的 `previousId`。

```bash
arkactl retention library impact "$POLICY_ID" --data "{\"repoIds\":[\"$REPO_ID\",\"$SECOND_REPO_ID\"],\"action\":\"attach\"}" --json
```

### 后台分析与版本回滚

在已绑定仓库的版本行点「回滚版本」，选择同名策略的某个旧版本和要切换的仓库。控制台要求先分析影响。可搜索仓库并点「全选匹配项」，已有选择会保留。合计超过 100 个时请缩小范围。「清空全部选择」也会取消被筛选隐藏的仓库。修改目标版本或仓库后需重新分析。回滚会暂停相关仓库的每日调度，保留已发布的各个版本，不会还原文件。需要找回文件时，在仓库的清理记录中查看是否仍在恢复期内。

「后台分析」将只读任务提交到 `POST /api/v1/retention-policies/{id}/impact-jobs`。任务中心按仓库显示完成进度，可取消、重试，也可点「查看分析」返回。重试会从第一个仓库重新读取快照。任务详情 `bindingImpact.report` 仅在成功时提供，列表省略路径样例。点「核对绑定变更」可带回原来的选择。报告记录的是分析时的情况，文件变化后应再次分析。绑定时服务器会逐仓校验原版本，任何冲突都会取消整批变更。后台任务本身不会修改绑定。

```bash
# TARGET_ID 是目标旧版本，CURRENT_ID 是这些仓库当前绑定的版本。
CHANGE="{\"action\":\"attach\",\"previousId\":\"$CURRENT_ID\",\"repoIds\":[\"$REPO_ID\",\"$SECOND_REPO_ID\"]}"
arkactl retention library impact-job "$TARGET_ID" --data "$CHANGE" --json
arkactl jobs get "$JOB_ID" --json
# 核对报告后单独执行绑定变更。
arkactl retention library bind "$TARGET_ID" --data "$CHANGE" --json
```

### 跨仓库清理总览

策略库的「清理总览」默认显示最近 7 天，可切换 1 天或 30 天。`GET /api/v1/retention-policies/overview` 和 `arkactl retention library overview --days 7 --limit 20 --offset 0 --json` 支持 1 至 30 天。按执行时间统计，包含本地与共享策略，按净清理量从高到低分页。汇总覆盖全部匹配的仓库。

- 净清理量等于已删除文件的逻辑大小减去其中已整批恢复的大小。恢复归入原清理批次。预演不计入，超限拦截只记次数。物理空间请另查存储池和垃圾回收记录。
- 点击仓库名可查看最近 30 天的记录。迁移 `0047` 配套版本执行的新批次会展示同一事务内删除前、元数据写入后的全仓文件数和逻辑容量。旧回执和被拦截的批次没有这两份快照。恢复后仍保留原清理时的对比。

### 每日自动清理和记录

在留存策略库点击已绑定的仓库名，先预演合并清单，再点「设置每日清理」。只有包含清理规则的共享策略组合可以启用。管理员必须使用本人未执行、未过期的预演，仓库内容修订和策略版本必须匹配。保存后旧清单失效。预演供评估影响，后续自动任务每天重新计算候选，可能包含新文件。

- **执行窗口**　每个仓库单独设置时区和一个整点开始的一小时窗口。集群每分钟检查一次，窗口内保存可能立即触发。每个仓库按当地日期最多入队一次，同日暂停再恢复不会追加任务。夏令时缺失的整点跳过，重复的整点只领取一次。错过窗口不补跑。服务器 `ARKA_RETENTION_SCHEDULE_INTERVAL=0` 关闭调度。正值控制本地策略轮询间隔，共享策略仍每分钟检查。
- **自动删除上限**　合并所有绑定，计入连带删除的文件。文件数、逻辑字节数、占仓库快照全部文件的百分比都必须设置。任一项超出时整批拦截，不拆分执行。等于上限允许执行。例如 4 个文件中拟删 2 个，比例上限 10% 时删除 0 个，50% 时还要检查数量和容量。手动确认独立于这些上限。
- **超限处理**　新建每日清理时，控制台默认选择超限后自动暂停。选择「只拦截本次」会保留后续调度。旧配置和 API 未指定 `pauseOnBlock` 时保留原行为。自动暂停与拦截回执同时提交，重新预演和启用后仍受当日领取限制。升级所有工作进程后再启用此选项。
- **通知**　可订阅 `retention.blocked`，按仓库和格式筛选。事件包含超限原因、候选文件数和逻辑容量、全仓文件数、版本及是否已暂停，不含候选路径。超限不会发出清理成功事件。只接收实际执行结果时，请订阅 `retention.run` 并在接收端筛选 `dryRun=false`，`scheduled=true` 表示共享策略每日执行。
- **暂停与变更**　暂停不影响保护规则或手动预演。绑定、升级或解绑后自动暂停，必须重新预演并授权。旧版本的排队任务不能提交。只发布新版本不会改变已固定的仓库。
- **记录**　「清理记录」按时间倒序分页展示最近 30 天已完成和超限拦截的清单，展开可查当时的路径、策略命中和格式连带原因。未执行预演不进入历史，其他失败请查任务中心。记录从迁移 `0042` 后产生，依附仓库和策略行，删除父记录时会清除。逻辑容量与底层 GC 实际回收分开计算。只有在清理前已启用回收站并且保护期未过的批次才可恢复。

命令行通过 `arkactl retention get "$REPO_ID" --json` 读取 `updatedAt`，再预演获得 `planId`。将两者填入 `schedule.json` 中的 `expectedUpdatedAt` 和 `planId`。以下为示例，启用前需替换占位符并核对范围。

```json
{
  "mode": "daily",
  "expectedUpdatedAt": "<updatedAt>",
  "planId": "<planId>",
  "schedule": {"zone":"Asia/Shanghai","hour":2,"maxFiles":100,"maxBytes":1073741824,"maxPercent":10,"pauseOnBlock":true}
}
```

```bash
arkactl retention schedule "$REPO_ID" --data @schedule.json --json
arkactl retention history "$REPO_ID" --limit 20 --offset 0 --json
arkactl retention items "$REPO_ID" "$PLAN_ID" --limit 20 --offset 0 --json
```

暂停时只发送 `mode` 为 `manual` 和最新的 `expectedUpdatedAt`，无需预演。

### 按文件设置留存保护

管理员可在托管仓库的 **HTML 目录 → 批量保护** 中选择同目录的文件。也可在 **资产文件 → 查询文件去留** 中为单个文件设置保护。无需先启用清理策略。保护只阻止留存清理，仍允许通过其他已授权操作手动删除或覆盖文件。Maven 快照和 OCI 镜像的关联保护沿用构建及依赖分组逻辑。

- 保护按仓库、存储路径和 SHA-256 共同匹配。相同路径的新内容不会继承旧保护。原内容重新出现且记录未过期时会再次匹配。需要保护新内容时，请先核对并解除旧记录。
- **留存清理 → 文件保护记录** 展示永久、即将到期、过期和不匹配的记录。到期提醒只统计 7 天内到期且仍匹配的文件。可在本页勾选多条记录修改期限或解除保护。期限从本次设置时重新计算。缩短、解除或到期后，文件可能进入下次自动清理。修改保护会使先前的执行计划失效。
- `GET /api/v1/repositories/{id}/retention/holds` 支持按完整路径查询及分页。对应的 `PUT` 接口一次提交 1 至 100 个文件，摘要或记录版本不符时整批返回 409。新增使用 `revision=0`，修改和解除使用列表中的当前 `revision`。`days` 取 1 至 3650，每天为 24 小时，0 表示永久。解除时设置 `action=release` 和 `days=0`。
- 部署迁移 `0049` 后，旧工作进程无法提交有未到期保护记录的仓库清理回执，请升级所有副本再使用。文件保护独立于回收站，不能还原已删除的内容。

```bash
arkactl retention holds "$REPO_ID" --limit 20 --offset 0 --json
arkactl retention hold "$REPO_ID" --data '{"action":"protect","days":30,"targets":[{"path":"reports/index.html","sha256":"<64位小写十六进制摘要>","revision":0}]}' --json
```

### 查询文件去留和设置清理保护

管理员在 **仓库 → 留存清理** 保存本地策略，或从策略库绑定策略后，可以查看「清理保护」。支持按文件清理的托管仓库，以及 Maven 和 OCI 托管仓库。代理和组合仓库不开放此设置。

**查询文件去留**　管理员可在资产文件详情中直接点「查询文件去留」，由系统带入存储路径。未配置策略时可跳转至仓库留存页。也可在留存页输入仓库内完整路径，如 `ci/app.zip`，点「查询」。结果显示拟清理或保留、评估时间、各组条件和影响最终结果的保护规则。共享策略显示绑定版本。若一条策略满足清理条件，另一条仍须保留最新 1 份，文件会保留。没有下载时间的文件不会仅因闲置条件而入选。查询使用当前保存的策略，不写入下载记录，不签发清理计划。文件变动后请重新查询。大仓库需要按新旧顺序检查排在该文件之前的记录。

**保护设置**　默认不额外保护构建产物，保护目录为空。修改前暂停自动清理并保存其他草稿。此设置属于仓库，在本地和共享策略间切换时保留。保存会使旧计划失效，重新预演后再执行或恢复自动清理。

| 构建保护选项 | 保留范围 |
| --- | --- |
| `off` | 仍检查留存规则、文件保护和独立保护目录 |
| `promoted` | 已完成晋级的源产物以及目标仓库中内容一致的副本，包括因内容相同跳过复制的文件 |
| `all` | 在上述范围上，增加所有已登记的构建产物，不含依赖清单中的文件 |

源仓和目标仓各自选择保护模式。构建匹配同时核对仓库、路径和 SHA-256。同路径换成不同内容后不会继承旧构建的保护。删除构建记录会移除该记录及对应晋级记录提供的保护，其他匹配记录仍生效。

需要独立于构建记录保留正式版本时，可填写一个仓库相对目录，如 `release/lts/`。结尾的斜杠必填，`release/lts-next/` 不在范围内。多个目录可以在共享策略库发布并绑定多条「始终保护」策略。清空目录即可取消这一层保护。保护只作用于留存清理，不能阻止手工删除、覆盖或删除仓库。

**分组保护**　以下范围适用于仓库的构建产物和目录保护设置。

- Maven 按版本目录、时间戳和构建编号识别快照。同一批次中任一文件受保护时，同批次的主包、分类包、签名和校验文件一起保留。若快照元数据或对应校验文件受到保护，保留该版本目录的快照，避免清理后重写受保护的元数据。其他普通文件按原文件规则判断。
- OCI 保护镜像清单时，同时保留该镜像内同摘要的标签和别名，依赖图会保留仍需使用的子清单、配置和层。不同镜像名的标签独立评估。旧式全局摘要没有镜像名，同摘要保护适用于所有镜像。单独保护 Blob 不会反向固定所有引用它的标签。保护目录需用实际存储路径，例如 `manifests/tags/team/app/`。
- 查询关联文件时可查看使整组保留的文件路径。依赖文件、派生清理及元数据更新有单独说明。分组查询会执行完整的格式规划，建议直接从详情页发起，避免手工拼接存储路径。

新增保护在原有保留数量和条件计算之后剔除候选，开启时不会让其他文件进入清理范围。同步和后台预演中的 `guardedFiles` 仅统计原本入选、最终被构建或保护目录留下的文件，同一文件只计一次。运行前如果构建变化影响了候选，旧计划会被拒绝。提交时还会在仓库写锁内复核构建引用。

```bash
arkactl retention get "$REPO_ID" --json
# 将返回的 updatedAt 原样设置为 UPDATED_AT
arkactl retention protection "$REPO_ID" --data "{\"buildProtection\":\"promoted\",\"protectedPrefix\":\"release/lts/\",\"expectedUpdatedAt\":\"$UPDATED_AT\"}" --json
arkactl retention explain "$REPO_ID" --path 'ci/app.zip' --json
```

对应接口为 `PUT /api/v1/repositories/{id}/retention/protection` 和 `GET /api/v1/repositories/{id}/retention/explain?path=...`。设置时必须同时给出两项保护配置和当前版本。升级时请先应用迁移 `0046` 并更新全部工作进程。对已开启保护的仓库，旧工作进程提交缺少保护检查标记的执行回执时，数据库会回滚清理事务。

### 大仓库后台预演

管理员在 **仓库 → 留存清理** 选择 **后台预演**，使用已保存的本地策略或已绑定的共享策略。未保存的草稿可以直接同步预演。已配置的策略在入队时固定版本，开始计算前若已变化，请刷新并重新发起。文件范围按工作进程实际读取时的快照计算。

- **查看进度**　可以关闭窗口、刷新页面或从任务中心重新打开。已扫描数包括范围外的文件，评估数取决于规则范围和格式。候选容量按路径累计，含连带文件，不能据此估算底层 GC 释放量。普通文件分批报告进度，涉及构建分组和镜像依赖的格式会先完成全仓计算。
- **核对清单**　成功后可在 7 天内分页查看路径、大小和命中原因，或选择「导出全部 JSONL」。运行中可取消，重试会重新扫描，无法读取前次未完成的清单。到期后任务仍可保留摘要和样例路径。
- **确认清理**　后台预演只读，不产生 `planId`，不能据此启用调度或执行删除。需要实际清理时，回到仓库同步预演并核对最新计划。已有自动调度仍按原配置运行。

```bash
arkactl jobs enqueue retention_run --repo-id "$REPO_ID" --dry-run --json
# 用上一步返回的 id 设置 JOB_ID，等待任务状态为 succeeded
arkactl jobs get "$JOB_ID" --json
arkactl jobs preview-items "$JOB_ID" --limit 100 --offset 0 --json
arkactl jobs export-preview "$JOB_ID" > candidates.jsonl
```

浏览器会汇集全部分页后下载。大清单建议使用 CLI，逐页写入标准输出，追加 `--json` 可输出带 `items` 和 `total` 的集合。仅在命令成功退出后使用导出文件，中断时文件可能不完整。

**接口兼容提示**　新后台预演的 `result.deletedPaths` 最多保留前 50 条，更多时 `pathsTruncated` 为真。按 `retentionPreview.candidateCount` 核对总数，通过 `GET /api/v1/jobs/{id}/retention-preview` 读取完整清单。`offset` 从 0 开始，`limit` 默认 50，最大 500。旧任务不会补建明细。

### 托管仓库的清理回收站 {#raw-托管仓库的清理回收站}

回收站默认关闭。Raw、Maven、npm、OCI 托管仓库均可开启。每个仓库的留存清理和受支持的控制台删除共用恢复期限。其他格式、代理仓、组合仓、整仓删除、覆盖写入、协议删除和未指定恢复天数的接口请求均不在保护范围内。上线前完成数据库迁移 `0051` 并升级所有服务副本和控制台。旧服务可能忽略新参数，混合版本期间请暂停手动删除。保留独立备份。

1. 在 **仓库 → 留存清理** 保存本地策略，或从策略库绑定一个版本。修改恢复期限前，先暂停自动清理并保存表单中的其他改动。
2. 打开 **回收站设置**，开启保护并设置 1 至 30 天。初始建议值为 7 天。修改后旧的清理预演失效，重新预演并核对清单。调整天数或关闭开关只影响以后的清理，无法提前解除已有保护。
3. 管理员在仓库资产页打开 **回收站**，可直接查看尚未恢复且未过期的批次。也可在 **留存清理 → 清理记录** 查找最近 30 天的历史。核对原路径和时间，选择 **预演恢复**。界面列出原路径、文件数、恢复前后逻辑用量和期限。已删除的文件若被同名新文件占用，会阻止整批恢复，即使字节相同。请先保留现有文件并核实冲突来源。配额不足时调整配额后再预演。
4. 确认整批恢复。预演只供发起人使用，有效期最长 15 分钟且不超过原保护期限。同一批次以最新预演为准。仓库、策略或文件修订变化时须重新预演。服务端读取并校验原对象，所有路径在一个事务中恢复。恢复后原上传时间不变，**自动清理会暂停**。先检查命中原因和保护条件，再决定是否重新启用。

#### 跨仓库找回文件

管理员从 **数据与调度 → 全局回收站** 或 **留存策略库 → 全局回收站** 进入。输入仓库名、批次 ID、删除目标或文件路径的一部分即可搜索。搜索忽略大小写，`%` 和 `_` 按普通字符匹配。列表按到期时间升序排列，可筛选删除来源、24 小时、72 小时或 7 天内到期的批次。

选择 **查看批次**，核对仓库、批次 ID、完整清单和保护期限。搜索命中单个文件时，**预演恢复** 和确认仍作用于整批。预演最多列出前 10 处冲突，`conflicts` 保留总数。普通路径展示删除时与当前文件的 SHA-256，索引展示清理完成时的预期摘要与当前摘要。索引缺失时没有当前摘要。请核对后续发布记录，解决冲突后重新预演。

```bash
arkactl retention bin --q 'test_notes.txt' --expires-within-hours 24 --json
arkactl retention bin --repo-id "$REPO_ID" --source directory --limit 20 --offset 0 --json
```

`GET /api/v1/retention-policies/recycle-bin` 支持 `q`、`repoId`、`source`、`expiresWithinHours`（0 表示不限）、`limit` 和 `offset`。`source` 可选 `manual`（手动确认留存清理）、`scheduled`（定时清理）、`file`、`directory`、`tags`。用返回的 `repoId` 和 `planId` 执行下文的预演和确认。

- `total`、`expiring`（24 小时内到期）、`files`、`logicalBytes` 覆盖筛选命中的所有完整批次，翻页不改变统计范围。
- `heldBytes` 和 `sharedBytes` 按匹配批次引用的对象去重。只要任意仓库还有在用文件引用，就计入 `sharedBytes`，其余计入 `heldBytes`。同一对象可能还受其他批次保护，分次查询的结果不能直接相加。
- 过期批次会退出列表，存储池在 GC 解除引用之前仍会统计占用。查看 **存储池** 的回收记录核对实际释放量。

#### 各格式的恢复范围

| 格式 | 预演和恢复时的处理 |
| --- | --- |
| Raw | 按已删除文件清单恢复原路径和内容。 |
| Maven | 还原制品坐标。若留存清理改写了快照索引或它的校验文件，恢复会合并现存及待恢复的构建，按扩展名和分类器选取最新可用版本。若清理写入的索引或校验文件随后被修改或移除，整批停止，避免覆盖后续发布。 |
| npm | 还原作用域、包名、版本和发布属性。同一坐标已有的属性优先。只恢复压缩包时保留当前包索引和标签。整包目录删除时，批次内的索引文件与压缩包一起恢复。 |
| OCI | 支持留存清理、控制台单个 Tag 和批量 Tag 删除。手动删除只移除选中的 Tag。留存批次还可包含清单别名、镜像层、配置和关联制品索引。恢复前核对本仓依赖，任一缺失则整批停止。 |

Maven 恢复预演中的 `metadataFiles` 表示需要重建的文件数，`metadataBytesDelta` 表示重建前后的净字节变化。`bytes` 只统计已删除文件本身。服务端还会计入写入过程中的峰值，配额不足时不返回确认令牌。索引内容有变化时，请先核对当前发布记录和首个冲突路径，不要删除新索引来强行恢复。手动删除只保护选中的路径，删除一个 JAR 不会自动带走整个版本或重新生成未参与清理的索引。

npm 对带本仓下载地址和校验信息的版本核对压缩包是否存在。缺少压缩包时，读取包索引、标签和搜索结果会过滤对应版本，底层发布记录不变。若该版本是 `latest`，系统不会自行将标签转给另一版本。恢复压缩包后，按当前索引重新展示版本。此规则不负责重建原本缺失的索引，也不推断其他来源的下载地址。

控制台对可恢复的删除显示 **移至回收站**。API 或 CLI 使用者须先预览，再传入预览返回的非零 `recoveryDays` 和相应的确认字段。省略天数保留原来的永久删除行为。仓库保护期限发生变化时，带原天数提交会返回 409。请重新预览，不能删掉参数重试。

| 操作 | 预览返回 | 确认参数 |
| --- | --- | --- |
| 文件 | `sha256`、`recoveryDays` | `expectedSha256`、`recoveryDays` |
| 目录 | `prefix`、`fingerprint`、`recoveryDays` | `prefix`、`confirmPrefix`、`expectedFingerprint`、`recoveryDays` |
| OCI 标签批次 | 逐个核对 `sha256` 和 `recoveryDays` | `subject`、`items`（每个标签名和带 `sha256:` 前缀的摘要）、`recoveryDays` |

目录指纹覆盖全部文件的标识、路径和摘要，包括未显示在前 20 条样例中的文件。提交后若发现变化，整批拒绝。手动删除记录的 `manualTarget` 为原路径，目录以 `/` 结尾。若 `namedReferences` 为真，该字段表示镜像名，具体标签见批次文件清单。手动批次不更新策略的最后执行时间，不计入留存清理与恢复收益。实际存储池仍统计受保护的底层对象。

文件按原路径重新发布，恢复内容、时间戳、来源、下载记录、自定义属性和匹配的已完成扫描记录。当前仓库的权限和下载策略仍然生效。文件会获得新的资产 ID，旧构建关联、人工上传的 SBOM、签名审批及未完成的扫描任务不会随批次恢复。恢复后按需重新提交可信证据。大批次恢复同步校验所有去重对象，需要预留足够的请求时间。

保护期内文件不计入在线仓库配额，原对象仍占用存储池容量。存在保护引用时，仓库删除和存储后端位置变更会被拒绝。保护期结束后无法恢复。下一次实际 GC 分批释放到期引用，每轮最多 100 批。只有没有其他引用的对象才会进入物理回收。GC 预演不移除引用。

CLI 先通过 `arkactl retention get "$REPO_ID" --json` 获取 `updatedAt`，用它设置 `UPDATED_AT`。恢复时先从历史中核对原始清理计划 ID，确认时使用恢复预演返回的 `token`。

```bash
arkactl retention recovery "$REPO_ID" --data "{\"days\":7,\"expectedUpdatedAt\":\"$UPDATED_AT\"}" --json
arkactl retention history "$REPO_ID" --recoverable-only --json
arkactl retention items "$REPO_ID" "$PLAN_ID" --json
arkactl retention restore "$REPO_ID" "$PLAN_ID" --data '{"action":"preview"}' --json
# 复核以上清单后再执行
arkactl retention restore "$REPO_ID" "$PLAN_ID" --data "{\"action\":\"restore\",\"token\":\"$RESTORE_TOKEN\"}" --json
```

### 留存清理升级预检

按[管理 API 与升级策略](API_STABILITY.md)，v1.4.0 后的功能版本允许调整管理操作。使用旧脚本的实例需要迁移手动执行流程。已有制品、仓库配置和访问授权继续保留。

先在管理机使用候选版本的 `arkactl`，通过 `ARKA_URL` 和 `ARKA_TOKEN` 或已登录的管理员配置连接目标实例。已在 v1.3.0 和 v1.4.0 服务端验证预检。命令只读取审计与任务列表，不会暂停调度、取消任务、修改策略或删除文件。报告含操作者与仓库标识，请限制访问。

```bash
# 升级前暂停调度和外部调用，记录检查截止时间。此例需要 jq。
arkactl retention preflight --days 30 --json > before.json &&
  cutover=$(jq -er '.to' before.json)
# 核对 before.json 中的发现项和外部脚本，处理旧任务后再切换。

# 所有副本切换后，检查从上次截止时间起的请求。
arkactl retention preflight --since "${cutover:?}" --json --fail-on-findings
```

`--days` 默认 30 天，支持 1 至 3650 天。也可用 `--since` 指定过去 3650 天内的 RFC3339 时间。两者互斥，只限制审计窗口，起止时间均包含在内。检查前校准管理机与服务器时钟。`queued` 和 `running` 的 `retention_run` 任务不受时间限制。

| 报告中的 reason | 处置建议 |
| --- | --- |
| `legacy_execution` | 找到无计划的历史执行。按仓库、操作者与最近一次审计 ID 核对脚本。旧版本的自动调度也可能在内。 |
| `unversioned_job` | 旧执行任务未绑定策略版本。暂停切换，按任务 ID 确认状态与范围，避免盲目重试。 |
| `rejected_run`、`rejected_enqueue` | 新服务已拒绝无计划执行或手动入队实际清理。排查仍在使用旧请求的调用方。 |
| `unknown_audit`、`unknown_job` | 信息不足。回查原始审计或任务，核实后再决定是否继续。 |

`total` 为发现项数。审计按仓库、操作者和原因合并，`count` 是次数，`auditId` 指向最近一条。任务逐个列出。`--fail-on-findings` 在有发现时先输出报告再以非零状态退出。权限不足或发现分页变化时检查失败，请暂停任务来源后重查。审计存在保留期限，拒绝记录也可能写入失败。即使 `total` 为零，仍需检查低频调用、外部流水线和调度配置。

旧服务上仅使用预检。所有服务和工作进程切换后，先用预演核对范围，再按下节确认。新版 CLI 的文件、`--data` 和 `api call` 入口同样检查执行参数，不能将预演结果直接串联为无人复核的删除命令。

### 仓库本地策略与执行确认

在 **制品仓库 → 留存清理** 中，模板只填入草稿，替换草稿中的所有清理组。可以直接预演，不会写入策略或删除文件。年龄从最后更新算起。主组和附加组共用一个保留数量，单独填写前缀无法清理。组合仓库请到成员仓库分别配置。

- **仅预演** 只查看清单。**手动确认** 允许执行已核对的清单，后台不会自动删除。**自动调度** 允许按服务器周期独立清理。切换为自动调度或修改自动策略时，控制台要求先预演草稿。保存前原配置继续生效。
- 已保存且启用的策略同步预演会返回 `planId` 和 `expiresAt`。同一管理员须在 15 分钟内确认。策略、目录内容或候选文件下载记录变化会使计划失效，遇到 409 请重新预演。重复提交已完成的计划返回原回执，已完成回执在 30 天后可被清除，未执行计划过期一天后可被清除。任务中心仅允许提交预演，手动删除请到仓库核对。
- 自动调度沿用服务器间隔 `ARKA_RETENTION_SCHEDULE_INTERVAL`。入队时绑定策略版本，工作进程第一次评估时生成清单，按任务 ID 去重。超过 15 分钟尚未执行的任务不再自动重算，留待后续调度。

**升级注意**　所有副本升级完成后再启用新模式。旧副本不理解计划确认。暂停调度并排空旧任务，检查调用 `POST /api/v1/repositories/{id}/retention/run` 的脚本。直接提交 `{"dryRun":false}` 和手动入队实际清理会返回 409。迁移后手动执行示例如下。已有策略可通过 `--data` 提交完整配置和 `expectedUpdatedAt` 防止并发覆盖，从手动模式切换到其他模式时必须携带该字段。

```bash
# 新仓库示例。手动确认模式不会让后台自动清理。
arkactl retention set "$REPO_ID" --enabled --manual-only --keep-last-versions 5 --max-age-days 30 \
  --path-prefix org/example/ --exclude-regex 'keep/' --json
arkactl retention run "$REPO_ID" --dry-run --json

# 人工核对清单后，将返回的 planId 赋给 PLAN_ID，再执行下一条命令。
arkactl retention run "$REPO_ID" --dry-run=false --plan-id "${PLAN_ID:?}" --json

# 预演 Blob GC（注意：job kind 为位置参数）
arkactl gc run --dry-run --json
arkactl jobs enqueue blob_gc --dry-run --json
```

- **Maven**：`keepLastVersions` 按 SNAPSHOT 构建组（`maven_snapshot_build`）成组保留或清理，并在 Hosted 仓自动重建 `maven-metadata.xml`。
- **OCI**：`keepLastVersions` 按不同的带标签 manifest digest（`oci_manifest_digest`）计数，自动保护所有保留清单引用的共享 layer。
- **Hosted 目录删除**（支持 26 种格式中的 24 种，OCI 与 Git LFS 走各自原生删除）：
  ```bash
  prefix="old-builds/widgets"
  arkactl repo delete-directory "$REPO_ID" "$prefix" --dry-run --json
  # 确认预览的 fingerprint 和 recoveryDays 后，仅对已开启恢复的 Raw 仓执行
  arkactl repo delete-directory "$REPO_ID" "$prefix" --confirm "$prefix" \
    --expected-fingerprint "${FINGERPRINT:?}" --recovery-days "${RECOVERY_DAYS:?}" --json
  ```

后台调度默认周期：`ARKA_RETENTION_SCHEDULE_INTERVAL=1h`、`ARKA_GC_SCHEDULE_INTERVAL=6h`。Blob GC 通过 PostgreSQL 写意向租约保护在途上传，按世代键与单对象退避清扫孤立对象，并在回收前基于无凭据的 `backend_identity` 防止共享同一物理桶/容器/挂载点的跨池误删。

<ThemeDiagram name="storage-reliability" alt="Arka v1.0.0 存储可靠性与世代隔离 Blob GC 架构：写意向租约与写锁外暂存、PostgreSQL 单事务原子提交资产与 Webhook Outbox、以及带物理后端身份隔离的分页孤儿清扫。" />

---

## 4. Prometheus 指标与健康探针

- **Arka 主服务**：存活 `GET /api/v1/health/live`（兼容 `GET /api/v1/health`），就绪 `GET /api/v1/ready`，指标 `GET /metrics`（Helm/Kustomize 生产默认独立监听 `:9090`，或在 `:8080` 配合 `ARKA_METRICS_AUTH_TOKEN`；设置 `ARKA_METRICS_REQUIRE_AUTH=true` 后若未配置 Token 将在启动阶段 Fail-Closed 拒绝启动）。Grafana 仪表板见 `deploy/grafana/arka-dashboard.json`。
- **Arka Scanner**：存活 `GET :8091/healthz`，就绪 `GET :8091/readyz`，指标 `GET :8091/metrics`（`/readyz` 503 时仍返回 HTTP `200`）。
- **`/tmp` 临时盘预算与事务型 Webhook Outbox**：大包与分片上传会在数据库写锁外暂存，生产部署（Compose / Kustomize / Helm）请为 `/tmp` 预留至少 **2 GiB** 临时存储空间。Webhook 事件随发布事务原子落库（稳定 `event_id` 与独立重试 `attempt_id`），优雅停机时按阶段有界排空。

| 观测维度 | 关键 Prometheus 指标 |
| :--- | :--- |
| **HTTP 流量与时延** | `arka_http_requests_total`、`arka_http_request_duration_seconds` |
| **代理缓存与上游** | `arka_proxy_cache_requests_total`、`arka_proxy_upstream_duration_seconds` |
| **零拷贝卸载与对象存储** | `arka_presign_redirects_total`、`arka_http_range_requests_total`、`arka_http_not_modified_total`、`arka_blobstore_operations_total`、`arka_blobstore_operation_duration_seconds` |
| **许可证合规门禁** | `arka_license_policy_evaluations_total{mode,outcome}` |
| **任务队列、GC 与容量** | `arka_async_job_queue_depth`、`arka_async_job_attempt_duration_seconds`、`arka_gc_deleted_blobs_total`、`arka_gc_reclaimed_bytes_total`、`arka_storage_total_bytes`、`arka_repository_bytes`、`arka_repository_assets` |
| **Scanner 漏洞库库龄** | `arka_scanner_db_ready`、`arka_scanner_db_built_at_timestamp_seconds`、`arka_scanner_db_age_seconds`、`arka_scanner_db_max_age_seconds`、`arka_scanner_db_status{state}` |

---

<a id="backup-and-restore"></a>

## 5. 备份与灾难恢复

PostgreSQL 是全库一致性锚点，Blob 在对象存储/文件系统中按 SHA-256 不可变存储。

1. **密钥与备份分离保管**：将 `ARKA_CREDENTIAL_KEY`、`ARKA_CREDENTIAL_KEY_ID`、`ARKA_CREDENTIAL_PREVIOUS_KEYS` 与 `ARKA_AUTH_SIGNING_KEY` 单独存于密钥管理系统。
2. **先保 Blob 再备数据库**：先启用对象存储版本保留/快照或在冷备窗口暂停 Blob GC，确保数据库恢复点引用的全部 Blob 均存在。
3. **恢复到隔离的 PostgreSQL 16 实例**：
   ```bash
   pg_restore --clean --if-exists --no-owner --dbname="$ARKA_DATABASE_URL" arka-backup.dump
   arka migrate
   ```
4. **切流前验收**：检查 `/api/v1/ready`、抽查下载 SHA-256 与权限、运行 `arkactl gc run --dry-run --json` 确认无意外孤立对象。本地可运行 `./scripts/backup-drill.sh` 做自动化恢复演练。

---

## 6. 三套黑盒验真脚本

在仓库根目录于隔离环境执行：

```bash
# 26 种原生包管理器全链路矩阵（输出四态 JSON 报告：passed/failed/skipped/missing_tool）
./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"

# 真实大型项目（npm/pnpm/Yarn 754 节点、Go + sumdb、PyPI、Maven）冷/热/离线安装
./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"

# Sonatype Nexus OSS 3.76.1 实机迁移、502 重试与 CI 门禁验收
ARKA_NEXUS_LIVE_EVIDENCE="$(mktemp -d)" ./scripts/verify-nexus3-live-migration.sh

# 实时 PostgreSQL 16 + Azurite / RustFS 存储与重载基准验收
make test-e2e && make test-s3
# 使用已加载到本地、携带构建提交号的发行镜像
python3 scripts/perf/quickstart.py --image "$ARKA_IMAGE" --requests 2000 > load.json
```

Maven 用例先在全新的本地仓库准备固定版本的插件，支持用 `ARKA_MATRIX_MAVEN_CENTRAL` 指定可信镜像。仅对临时传输故障重试，最多尝试三次。发布和解析时将 Central 指向空目录，每次读取 Hosted 或 Group 前移除本地测试制品。详见[资源上限与重建验收](../../scripts/perf/README.md#容器资源上限与重建验收)和[混合上传、热索引压测参数](../PERFORMANCE.md)。

Helm 和 Conan 优先使用 `ARKA_MATRIX_IMAGE_HELM` 与 `ARKA_MATRIX_IMAGE_CONAN` 指定的镜像。未指定时，第二组用例会在禁网且不传入凭证的容器中检查本地 `ARKA_MATRIX_CLIENT_IMAGE`（默认 `arka-cli-matrix:local`）。仅匹配 Helm 3.19.0 或 Conan 2.22.2 时按镜像 ID 复用。镜像缺失或版本不符时沿用各自的安装步骤。

验收时同时检查命令退出码和 `summary.json`。四项计数只统计客户端用例。即使每一项都通过，清理和报告生成仍可能失败。`failedWaves` 会列出异常退出的组，请按名称查看对应日志。

更多排查指南见[常见安装与排障 FAQ](troubleshooting.md)与[发行版验签与离线部署指南](release-verification.md)。

### 单文件删除前核对关联

在仓库详情选择文件并点击删除。确认框读取当前路径、大小和 SHA-256。平台管理员还可以查看同仓同内容的其他路径、同版本其他文件数、匹配的文件保护、构建产物、仓库内依赖及已完成晋级记录。点击构建可在新页打开详情。同内容路径最多展示 10 条，按构建与关系类型去重后最多展示最近 20 条。带写权限的普通账号只返回当前文件信息。

```bash
arkactl asset delete-impact "$REPO_ID" --path ci/app.zip --json
arkactl asset delete-impact "$REPO_ID" --subject team/app --name stable --json
```

`GET /api/v1/repositories/{id}/assets/delete-impact` 按仓库、路径和摘要核对已登记的构建关系。平台管理员还可查看共享同一个底层对象的其他仓库数、路径数和至多 10 个仓库名。其他存储池中的同摘要文件不计入。共享对象不能证明构建依赖。文件留存保护不会阻止手动删除。

Console 删除时带回 `expectedSha256`，在仓库写锁内重新核对权限和文件摘要。文件缺失或内容改变时返回 409。自动化可在人工复核后向 `arkactl asset delete` 传入 `--expected-sha256`，可恢复删除还须带上 `--recovery-days`。仅传路径仍执行永久删除。关联信息是预览时的快照，确认条件不锁定新增构建或保护记录。

### 查看 OCI 镜像依赖关系

在仓库的镜像视图选择镜像和标签，点击 **依赖关系**。桌面默认打开拓扑图，手机默认打开可搜索列表。通过 **共享** 筛选出被多个节点或其他仓库引用的对象。点击节点可复制摘要、查看大小和上游、下游节点。选择 **只看相邻节点** 可聚焦一个对象，选择 **返回总览** 重新浏览。画布支持平移、缩放和适应画布。

- 实线从标签指向清单、从索引指向平台清单、从清单指向配置或层。虚线从主体指向关联制品。关联关系来自登记记录及清单声明，不代表签名已经验证。
- 托管仓库的管理员可以查看递归清单。共享层按摘要合并，显示同一存储对象被其他仓库引用的数量。此数量不能用来计算删除标签可释放的容量。缺失或摘要不匹配会显示警告，其他仓库中的对象无法替代本仓库依赖。
- 普通读者、公开浏览以及代理和组合仓库只展示已读取清单中的直接关系。选中一个平台后可查看该平台清单的配置和层。不会为画图额外拉取远程镜像。
- 管理员在标签删除预演和回收站恢复预演中也可以打开依赖图。图中节点选择仅用于查看，不会改变操作范围。删除时逐个标签查看。恢复时同批标签共用一张图。恢复仍需预演通过并单独确认。

管理员可用 `arkactl asset dependencies "$REPO_ID" --subject team/service --name stable --json`，或请求 `GET /api/v1/repositories/{id}/assets/dependencies?subject=team/service&name=stable`。`topology.links` 的 `source`、`target` 是 `topology.items` 的从零开始的下标，不能跨查询复用。

检查结果的 `complete` 和展示数据的 `topology.truncated` 分别表示依赖核对是否完整、图数据是否截断。图数据最多返回 384 个节点、768 条连线，画布每次展示至多 32 个节点，列表可搜索已返回的所有节点。展示上限不缩减恢复检查。ELK 在浏览器工作线程中进行分层布局和正交走线，尽量减少交叉。复杂关系仍可能交叉，建议用相邻节点模式核对。

### 按镜像批量删除 OCI 标签

在可写的 OCI Hosted 仓库「镜像」视图选择一个镜像，点击「批量选择」。每批最多选 20 个具体 Tag。预演列出 Tag 和当前指向的 digest，管理员还可看到构建关联数、文件保护以及同仓指向同一摘要且不在本批中的标签数量。先在 CI、部署清单和定时任务中确认不再使用这些 Tag，再输入镜像名确认。每个 Tag 都需要读写权限。只要任一个 Tag 在预演后被改指或移除，整批停止，不删除任何 Tag。此操作不会删除同一 digest 的其他标签、清单或镜像层，也不会自动识别外部部署引用。

管理员可以分别查看以下两种信息。

- **直接引用** 展示当前清单声明的子清单、镜像层、其他对象和前 10 个摘要。
- **递归核对** 遍历本仓多架构清单、配置、层和通过 OCI `subject` 关联的制品。清单按镜像名和摘要去重，包括起始清单。镜像层与其他对象分别按摘要去重。跨仓库数字只统计其他仓库仍引用的同一底层对象。标签逐项预览，不要直接相加。

删除预览限制起始清单为 1 MiB，最多遍历 128 个清单、累计读取 8 MiB 清单内容，引用对象计数上限为 2,048。超限或无法读取时标为不完整。此时不要据此判断镜像可恢复。预览只检查本地记录，不从上游拉取缺失文件。关联制品统计依赖原生 Referrers 索引及清单声明，不能代替签名验真，也不保证发现只按历史标签命名的外部签名。

**保护期内**，后续留存清理会把回收站中尚未到期的清单纳入依赖判断。即使最后一个在线标签已删除，仍需使用的别名、子清单、配置、层和附件也会保留。直接通过协议或其他接口移除依赖仍可能导致批次无法恢复。到期后，后续留存清理重新判断剩余引用，实际 GC 才会回收失去引用的物理对象。

**恢复时**，在仓库回收站选择批次，先检查同名冲突和 `dependencies`。预演和确认都会检查本仓现存路径与当前批次是否能共同满足依赖。发现缺失时，核对 `firstMissing`，补回对应摘要的对象后重新预演。其他仓库有相同内容也不能替代本仓缺失的路径。恢复不覆盖同名标签，不会更改本批以外的标签，也不会重新授予签名审批。

自动化可先生成审核清单，再使用 `arkactl asset delete-refs <repo-id> --data @reviewed.json`。请求需要 `subject`（例如 `team/app`）及 `items`（每项含 `name`、`digest`）。要进入回收站，须在请求顶层提供预演返回的 `recoveryDays`。省略即永久移除这些标签。删除 Tag 不等于释放存储，物理回收由独立的 GC 处理。

### 组合清理规则，并预演入选原因

Hosted 仓可在原有条件之外加最多 8 个清理组。组内填写了几个条件，就要同时满足几个；命中任一组即可入选。「排除正则」及「保留最新 N」跨组生效，优先于清理条件。保留单位沿用格式逻辑：文件、Maven SNAPSHOT 构建或 OCI 清单 digest。预演会展示命中的组，或标出由格式依赖或索引决定的条目。不增加清理组时，原规则语义不变。

按文件评估的仓库可在附加组填写「距上次下载超过」。没有下载记录不会当成长期未使用；最近下载或更新过的制品也不会因这一条件入选。迁移前的使用情况、外部缓存命中不能由 Arka 推断。容器和 Maven 暂不支持这一条件。建议先禁用保存、运行预演，核对后再启用。真正删除提交前会检查期间的下载和规则修改。

数据库迁移 0036 保留旧规则。回滚旧版程序时，含组合条件的规则会跳过，不会只拿第一组执行。要编辑或执行组合规则，需恢复到兼容版本。

### 归档后台任务告警，保留原始失败记录

仪表盘只把未归档的失败和死信任务计为待处理告警。管理员在「任务中心 → 待处理失败」可以填写原因并点击「归档告警」，例如相关制品已验收，或剩余问题已转人工跟踪。归档不重试任务、不把失败改成成功，也不删除错误和审计记录。「已归档失败」随时可查看或恢复告警；重试会清除旧归档标记，新一次失败会重新出现。CLI 可用 `arkactl jobs summary` 看全量计数，或用 `arkactl jobs list --attention open` 看待处理失败。
