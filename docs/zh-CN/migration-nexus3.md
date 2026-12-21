# Sonatype Nexus 3 迁移与切换

让 Nexus 3 在全量导入、重复校验和增量追平期间持续对外服务。保留仓库名称和路径，验证身份与权限后再切换 Ingress、DNS 或负载均衡。客户端依赖 `/repository/<repo>/…`、标准 OCI `/v2/…` 或 `/service/rest/v1/…` 时，应分别演练这些路径。尽量缩短最终写入冻结窗口，并记录冻结、切换和恢复写入的时间。

<ThemeDiagram name="nexus3-cutover" alt="Nexus 3 五阶段切换流程。源站保持在线，依次完成预检、导入、对账与增量同步，通过 CI 门禁后切流。" />

## 1. 注册迁移源与 Preflight

在「Nexus 迁移」工作台注册源站，驱动选 `nexus3`，Base URL 指向 Arka 能访问的 Nexus 根地址。通过安全渠道提供源站凭据，使迁移身份能列举仓库和资产、读取制品，并读取安全 API 与仓库设置。用 `SOURCE_ID` 表示返回的迁移源 UUID，以下命令在指向目标 Arka 的管理员 `arkactl` profile 下运行。

```bash
arkactl migration sources test "$SOURCE_ID" --json
arkactl migration preflight "$SOURCE_ID" --json
arkactl migration discover "$SOURCE_ID" --json
```

预检接口为 `POST /api/v1/migrations/sources/{id}/preflight`。检查源站版本、`securityApiReadable`、`repositorySettingsReadable`、仓库拓扑及报告中列出的限制。至少对照 Hosted、Proxy、Group 类型、成员顺序、上游 URL 和现有命名。连通性成功后仍需检查安全和配置 API 的可读性。把预检结果、目标映射、只读和写入身份的脱敏样本存入切换记录。

## 2. 建仓并全量导入

先预演 `preserve_topology`，核对 `items` 中的 `outcome` 和 `reason`。同名仓库如果报告 `skipped_existing`，回读类型、格式、上游及 Group 成员后再复用。对 `unsupported` 或 `failed` 逐仓处置。切换既有路径时保留原名，且仅对明确允许匿名读取的仓库授予匿名读。

```bash
arkactl migration provision "$SOURCE_ID" --mode preserve_topology --dry-run --json
arkactl migration provision "$SOURCE_ID" --mode preserve_topology --json
arkactl migration start --source-id "$SOURCE_ID" --source-repo maven-releases \
  --target-repo-id "$TARGET_REPO_ID" --cutover --json
arkactl migration jobs get "$JOB_ID" --json
```

从建仓结果取得 `TARGET_REPO_ID`，从启动结果取得 `JOB_ID`。为实际切换范围中的源仓和目标仓建立对应任务，并用 `--cutover` 启用治理对账及增量水位。导入按驱动归一化原生路径、验证源制品校验和，并将内容写入目标池。有些索引或协议元数据由目标驱动重建，应核对 `skippedGeneratedCount` 和实际客户端解析。中断的任务可以用 `arkactl migration resume "$JOB_ID"` 从保存的 continuation token 恢复。

如果需要让 Arka 在切换前向 Nexus 回源，使用独立的 `pull_through_proxy` 方案。建仓时设置 `mode: "pull_through_proxy"`，生成指向 Nexus 的 Proxy，并配置 `pullThroughPersist: true` 实现持久缓存。计划启用本地发布时，先冻结源写入、完成全量与增量核对，再通过 `arkactl repo promote "$TARGET_REPO_ID"`（`POST /api/v1/repositories/{id}/promote`）提升为 Hosted，并验证正式写策略。`preserve_topology` 建出的 Hosted 可直接按其写策略工作。

### 迁移吞吐与验收

普通导入（未启用 `--cutover`）会为相邻、互不依赖的摘要寻址对象持续补位：目标仓未启用配额时，单任务最多八路传输，一条完成就可以取下一条。在处理派生记录、复合记录、可变引用或保存分页检查点前，先等前面的传输完成。这不会改变切换对账模式的调度，也不会跳过内容校验。

即使源站和 Arka 同机，S3 后端的普通导入仍会通过源 HTTP 端点读取、暂存并计算摘要，再向目标 S3 端点写入。调并发前，分别测源端读取、目标存储写入和已对账的唯一字节数；源站或网关限速可能比并发更关键。普通导入默认不会做桶间复制。应从客户端拉取并与清单对账，不以任务百分比作为切换依据。

#### 可选：同一 S3 服务内的校验复制

普通 OCI 导入可以显式启用。把 `ARKA_MIGRATION_COPY_INVENTORY` 指向运维维护的 JSON 常规文件（绝对路径，不允许组或其他用户写入）。清单绑定一个迁移源 ID、一个源仓、一个目标仓 ID 和目标存储的精确 `endpoint/bucket`。用可信库存生成源对象键、完整 SHA-256、大小与版本 ID 或带引号的 ETag；不要采信源接口自报的对象键，不要把这份清单提交到仓库。目标存储身份需要能读取同服务中指定的源对象、写入自己的桶。变更清单后需重启 Arka。[查看 JSON 示例](../migration-nexus3.md#opt-in-verified-copy-on-one-s3-compatible-service)。

仅对清单匹配的独立 OCI blob 使用复制，单个对象最多 5 GB。清单和标签、未列入对象、启用配额的仓库及切换对账模式仍走原路径。选中的复制如果失败，不会悄悄切回流式下载或发布后续标签。修正源或权限后从原任务续跑。ETag 只用于判断源对象是否变化，Arka 仍会完整回读并验证目标大小和 SHA-256 后再登记。先在实际使用的 S3 实现上验证，不把小样本结果当全量提速承诺。

## 3. 严格对账与定向重试

```bash
arkactl migration reconciliation "$JOB_ID" --json
arkactl migration reconciliation "$JOB_ID" --kind asset --status failed --json
```

在 Console 或 `GET /api/v1/migrations/jobs/{id}/reconciliation` 按 `kind`、`status` 和 `repository` 查看证据，结果可以分页。除资产外，至少逐项核对以下内容。

| 对账项 | 需要核验的语义 |
| --- | --- |
| 用户、角色与权限 | 核对 `user`、`role`、`privilege` 的映射、继承关系、停用状态及实际仓库读写范围。为需登录的导入用户重置密码并重新发放凭据，用最小权限账号跑正反例。Nexus 用户密码不会随安全元数据导入。 |
| Portable CSEL | 只有可保守转换的 CSEL 表达式可自动映射。复核路径和格式条件，包括旧 CI 是否还能读取获准资产。不可移植的规则与依赖权限保留为 `manual_required`。 |
| Routing Rules | 核对 `routing_rule` 的放行、拒绝和仓库绑定。迁移仅接受能证明一致的路径匹配子集。用 Routing Rules 测试器验证规则匹配及不匹配路径，再以真实数据面请求对照。 |
| Write Policy 与仓库设置 | 核对 `repository_config`，按源站配置检查 `allow`、`allow_once`、`deny` 的首次发布、重发和覆盖行为及 Proxy/Group 设置。未知策略需人工处置。 |

JEXL、含不可移植谓词的表达式及无法确认语义的授权都应按默认拒绝处理。保持该仓门禁，逐项在源侧改写为可证明等价的 Portable CSEL，或移除已确认不再需要的规则和关联权限，之后重新同步和对账。用允许路径、拒绝路径、匿名和 Group 成员分别回放。避免将不明确的 JEXL 映射成全仓授权或通配权限。[Portable CSEL 与代理规则](security-and-governance.md)

对 HTTP 502 等逐项失败，先修复原因，再用报告里的精确 `itemId` 选中失败记录。下列命令演示定向重试。重试排队后，继续查看任务状态和失败计数。

```bash
arkactl migration retry-failed "$JOB_ID" --kind asset --repository raw-hosted \
  --item-id "samples/retry-me.txt" --json
arkactl migration jobs get "$JOB_ID" --json
arkactl migration reconciliation "$JOB_ID" --kind asset --status failed --json
```

将 `--repository` 和 `--item-id` 换成失败项的实际值。可重复传 `--item-id`。`POST /api/v1/migrations/jobs/{id}/retry-failed` 仅重试选中的失败记录，保留已有水位。一次全量任务的 `completed` 仍可能包含失败项，切换按实际对账结果判断。报目标治理已变更时，执行新的同步、校验和门禁。

## 4. 增量同步与 CI 门禁

```bash
arkactl migration sync "$JOB_ID" --json
arkactl migration jobs get "$JOB_ID" --json
arkactl migration reconciliation "$JOB_ID" --json
```

`POST /api/v1/migrations/jobs/{id}/sync` 使用保存的水位启动增量扫描，可通过 `--since` 传入预期的 RFC3339 水位以防使用过期检查点。等待任务结束，核对新水位、导入数、失败项和实际字节。切换前冻结 Nexus 写入，再跑一轮增量同步和校验。

```bash
arkactl migration verify \
  --source "$SOURCE_ID" \
  --source-repo maven-releases \
  --target-repo "$TARGET_REPO_ID" \
  --shadow-read 25 --strict-extra --json
arkactl migration cutover-check "$JOB_ID" --source-wide --json
```

`verify` 通过 `POST /api/v1/migrations/sources/{id}/verify` 核对归一化路径和可用校验和，可抽样逐字节影读。要求 `readyForCutover: true`，检查 `missingCount`、`checksumMismatchCount`、`shadowReadFailed` 为 0，以及预期的 `extraInArkaCount`。默认允许目标有额外路径，示例启用 `--strict-extra` 将额外路径计入失败。`--shadow-read` 范围为 0 至 100。非就绪时 CLI 返回非零。

`cutover-check` 通过 `GET /api/v1/migrations/jobs/{id}/cutover-readiness` 检查已登记仓库的当前证据。`verified` 表示检查通过，`manual_required` 表示需人工处置，`blocked` 表示存在阻断检查。使用 `--source-wide` 检查同源的全部已登记仓库。另外将报告仓库名单与计划切换清单比对。CLI 只在报告非空且所有仓均为 `verified` 时返回 `0`。将 JSON 门禁输出同预检与协议回放记录归档。

## 5. 旧 CI 的 12 条 REST 路由

可在 Arka 进程内开启 `ARKA_NEXUS3_COMPAT_ENABLED=true` 并滚动重启。该配置默认关闭。关闭时 `/service/rest/v1/…` 返回真实 HTTP 404。用管理员身份运行 `arkactl nexus3-compat --json`，或访问 `GET /api/v1/platform/compat/nexus3` 查看开关及路由。该适配器只注册下列方法及路径，原生管理 API 仍使用 `/api/v1/*`。

| 方法和路径（相对于 `/service/rest/v1`） | 旧 CI 用法 |
| --- | --- |
| `GET /status` | 探测目录服务健康。 |
| `GET /repositories` | 列出调用者可见仓库及名称、类型、格式、地址。 |
| `GET /components?repository=…` | 分页查询组件、版本与资产引用。 |
| `GET /components/{id}` | 根据不透明 ID 读取可见组件及资产。 |
| `POST /components?repository=…` | 对 Hosted 执行 multipart 上传，受权限、校验和与配额约束。支持 Raw、Maven（Nexus 线协议 `maven2`）、npm 和 PyPI。 |
| `DELETE /components/{id}` | 按 ID 删除组件及对应资产，受权限和审计约束。 |
| `GET /assets?repository=…` | 分页列出资产路径、校验和及下载地址。 |
| `GET /assets/{id}` | 读取单个可见资产的元数据。 |
| `DELETE /assets/{id}` | 删除指定资产，保护仍有引用的 Blob。 |
| `GET /search` | 过滤并分页查询可见组件。 |
| `GET /search/assets` | 查询可见资产及校验和。 |
| `GET /search/assets/download` | 筛选唯一资产并处理下载重定向。同时演练空结果、歧义和被拒请求。 |

在预发布环境使用来自生产并已脱敏的请求样本，验证字段、分页游标、重定向、状态码和 Basic/Bearer 权限。切换时让客户端重新查询 Arka，取得当前 ID 和 continuation token。写、删调用用隔离样本核对回读、共享引用与审计。需要额外 Nexus REST 路由的调用方应先迁移到 Arka 对应原生接口，再切换。[兼容适配器设计](adr/0001-nexus3-compat-adapter.md) · [实际路由实现](../../internal/compat/nexus3/router.go)

## 6. 切流与回滚

1. 让 Arka 与 Nexus 并行，逐仓跑协议读写及 SHA 校验。先影读或切一组只读流量到 Arka，保留旧源地址和恢复路径。监控 HTTP 5xx、Proxy 命中、对象存储 302 及成功率，对照关键 CI 流程。
2. 冻结 Nexus 写入，完成最后的增量同步、资产与治理校验及 source-wide 门禁。保留 Nexus 的数据面可读，切换目标 Ingress、DNS 或负载均衡，并启用经验证的 Arka 写入身份。原路径兼容且客户端能信任目标 TLS、重新获得凭据时，旧 CI 可只改 Base URL。
3. 开启 Arka 写入前，如需回滚，恢复原读入口即可。恢复耗时取决于入口和 DNS 缓存。开启写入后，如需回滚，先冻结 Arka 新写入并通知调用方。回切读流量，按切换记录和 `asset.published` 审计找出新发布，从资产列表导出并回灌到 Nexus，验证校验和和策略后再恢复 Nexus 写入。同步核对切换期间的覆盖与删除，避免双边同时写入。[原运维手册](../OPERATIONS.md)

可以在隔离 Compose 环境用 `./scripts/verify-nexus3-live-migration.sh` 演练。Nexus OSS 3.76.1 实机报告在共 3,376 项资产上完成 SHA-256 校验，增量同步为 4.64 s，逐项重试无重复拉取。脚本覆盖 502、默认拒绝的规则迁移、CLI 门禁和旧 CI 基址切换。[实机脚本与报告参数](../../scripts/verify-nexus3-live-migration.sh) · [验真脚本速查](operations-and-cli.md)
