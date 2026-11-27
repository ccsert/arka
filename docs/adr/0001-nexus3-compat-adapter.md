# ADR 0001 · Nexus Repository 3 CI REST 兼容适配器

**状态**　M1 记录架构决策。以下入站适配器及验收条件计划于 M3 实现。本版已提供协议客户端使用的 `/repository/{repo}/…` 和 OCI `/v2/…`；现有 `internal/migration/nexus3` 是读取远端 Nexus 的迁移驱动。

## 需要兼容的调用方

已有 CI 通常先通过 REST 查询组件、分页列出资产或选取下载地址，再调用 Maven、npm、pip、Docker。它们依赖 Nexus 的字段名、不透明 ID、continuationToken 和响应码。将这些约定直接并入 Arka 的 Huma DTO，会使新客户端也依赖第三方版本约定，还会使授权检查出现两套实现。

## 决策与边界

- 在同一 Arka 进程内，由 `cmd/arka` 按显式配置挂载独立的 `internal/compat/nexus3` 处理器。默认关闭。前缀限定为 `/service/rest/v1/`；关闭时应返回真实 404，同时检查 Console 的 SPA fallback。
- 适配器拥有 Nexus wire DTO、参数解析、分页游标、ID 映射和响应状态转换。它调用现有的领域服务或窄接口，沿用同一 Principal、仓库与成员授权、路径或坐标约束、上传校验、配额和审计。格式特有的 multipart 映射由受限扩展点提供。
- Arka 原生管理端点始终由 Huma 注册在 `/api/v1/*`。其 Code-First DTO、OpenAPI、Go SDK、Console SDK、集合封装和 Problem Details 保持原契约。兼容路径不进入原生 OpenAPI。将适配器开关、依赖装配、HTTP 前缀分派集中在组合根。
- 有副作用的候选路由需单独通过权限与审计验收后开放。实现无法保持授权或操作语义时，应明确返回不支持，禁止退化为全库扫描、管理员代办、跨仓库删除或代理调用任意远端地址。

## M3 的十二条候选 CI 路由

下表均相对于 `/service/rest/v1`。每一行是一种方法与路径的组合。字段、分页及响应码以选定 Nexus 版本的 OpenAPI 和脱敏 CI 请求样本冻结后再验收。

| # | 方法与路径 | 需要对齐的 CI 语义 |
| --- | --- | --- |
| 1 | `GET /status` | 启动探针的健康与不可用状态码 |
| 2 | `GET /repositories` | 调用者可见的仓库名称、格式、类型及 URL |
| 3 | `GET /components?repository=…` | 分页组件、版本、资产引用 |
| 4 | `GET /components/{id}` | 可见组件及资产，稳定的不透明组件 ID |
| 5 | `POST /components?repository=…` | 选定 Hosted 格式的 multipart 上传，校验和、配额及写审计 |
| 6 | `DELETE /components/{id}` | 精确删除目标组件及其关联资产，核对权限与审计 |
| 7 | `GET /assets?repository=…` | 可继续翻页的资产路径、校验和、下载地址 |
| 8 | `GET /assets/{id}` | 精确读取单个资产的元数据 |
| 9 | `DELETE /assets/{id}` | 单个资产的删除语义与共享 blob 引用保护 |
| 10 | `GET /search` | 按仓库和坐标过滤、排序与分页组件结果 |
| 11 | `GET /search/assets` | 过滤得到可见的资产与校验和 |
| 12 | `GET /search/assets/download` | 按过滤条件选中单一资产，验证空结果、歧义、重定向及权限 |

上游请求和数据模型可参考 [Sonatype Components API](https://help.sonatype.com/en/components-api.html) 与 [Search API](https://help.sonatype.com/en/search-api.html)。

## 合入 M3 的证据

1. `internal/archtest` 增加导入和路由注册检查。core、protocol、store、httpapi、各格式驱动不得依赖 compat 包。compat 不得依赖 postgres、pgx 或直接执行 SQL。检查原生路由仍使用 Huma，并维持现有架构测试。
2. 开关前后比较 `api/openapi.json` 和生成的客户端。关闭时逐条断言 HTTP 404；开启时只有白名单内的方法和路径进入适配器。覆盖相邻的 `/api/v1`、`/repository`、`/v2` 和 Console 路由。
3. 对相同脱敏样本向 Nexus 和 Arka 回放。在新 PostgreSQL 数据集核对字段、状态、顺序、下载内容及分页无重无漏。对不透明 ID 和游标测试跨用户、跨仓库与过期输入。
4. 验证匿名、只读、写入、管理员、受限路径或坐标以及不可见 Group 成员。上传与删除用独立仓库测试，回读资产、对象引用及审计，并验证出错后的状态。每条候选路由独立记录支持的格式和限制。
