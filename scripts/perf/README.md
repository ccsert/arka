# Arka 性能测试

1 KiB PUT + GET 基线、同仓混合大小上传和热索引 200 / 304 压测统一从 [`scripts/bench.sh`](../bench.sh) 启动。命令、参数和 JSON 报告说明见 [性能指南](../../docs/PERFORMANCE.md#2-reproduce-and-record-a-run)。

## 容器资源上限与重建验收

使用已加载到本机 Docker 的 Arka 发行镜像，镜像内的 `arkactl version --json` 需携带提交号。需要 Python 3.10+、Git、Go、Docker Compose 和支持 `memory.peak` 的 Linux cgroup v2。为存储和写入预留空间，实际写入量随并发和耗时变化。

```bash
python3 scripts/perf/quickstart.py --image "$ARKA_IMAGE" --requests 2000 > load.json
python3 -B -m unittest discover -s scripts/perf -p 'test_quickstart.py'
```

脚本创建独立的 Quickstart 项目，使用本机随机端口、临时密码和专用数据卷。Arka 使用非 root 身份、只读根文件系统、2 核和 1 GiB 内存上限。4 路小文件写入与 2 路 16 MiB 上传并行，随后替换服务容器，沿用原会话逐个读取文件，核对路径、大小、SHA-256 和仓库汇总。退出时清理该项目的容器与卷。

只在命令成功退出后使用报告。`results` 的小文件延迟仅统计全程与大文件上传重叠的请求。`server_cgroup` 记录上传阶段 CPU 和服务从启动到上传结束的内存峰值，包含计入容器的页缓存，不含 PostgreSQL、RustFS 和压测机。`verified_after_recreate` 记录重建后校验通过的全部文件数与字节数。

## 百万资产 PostgreSQL A/B 压测

在 Arka 工作树根目录运行。需要本机 Go、Python 3.9+、Git、Docker 和 Compose 的 PostgreSQL 16 容器 `arka-postgres-1`。容器内已包含 psql 和 pgbench。Go 使用 `127.0.0.1:5439/arka_perf_bench`，pgbench 使用同一容器的 Unix socket。数据库密码默认取 Compose 的开发配置，修改过密码的环境可设置 `ARKA_PERF_PG_PASSWORD`。

## 采集与对比

```sh
./scripts/perf/run_ab_bench.sh --mode baseline --db arka_perf_bench --out /tmp
# 在包含套件和已提交优化的 Candidate B 工作树中执行
./scripts/perf/run_ab_bench.sh --mode candidate --db arka_perf_bench --out /tmp
./scripts/perf/run_ab_bench.sh --compare /tmp/arka-perf-baseline-a.json /tmp/arka-perf-candidate-b.json --out /tmp
```

首次自动建库、执行 `arka migrate`、灌数并执行 `VACUUM (ANALYZE, PARALLEL 0)`。种子事务提交后保存完成标记，后续复用同一份数据。单次运行会在输出目录生成 `arka-perf-baseline-a.{json,md}` 或 `arka-perf-candidate-b.{json,md}` 及唯一的原始数据目录。采集报告的 `provenance` 记录完整 Git SHA、dirty 状态、Go 构建版本（未注入版本号的本地测试为 `dev`）、Go 工具链、OS/Arch 和 PostgreSQL 版本。A/B 工作负载只测元数据，因此对象存储记录为未参与。对比文件是 `arka-perf-comparison.{json,md}`。保留历次报告可为每轮指定不同输出目录。

`--rebuild` 从头重建，`--clean` 删除压测库并退出。两者仅接受完整库名 `arka_perf_bench`。Baseline 检查业务源码与 `01abb510bb29d3143df9013881321600374da22f` 一致。Candidate 复用 A 数据后执行当前提交的迁移，再对隔离库执行 ANALYZE，为回填列和新表达式索引生成统计信息。如果 B 需要从空库启动，脚本先用固定基线的迁移加载相同种子，再运行 B 的迁移，让计数回填等迁移能看到百万行数据。回到旧版本时如隔离库已有新版迁移，可使用 `--rebuild`。

## 固定数据

| 内容 | 数量与分布 |
|---|---|
| hosted 仓库 | 1,000 个。热仓 `perf-r0000` 有 250,000 个资产，其余 750,000 个按仓轮转 |
| 资产 / Blob / 制品 | 1,000,000 / 100,000 / 799,601。每个 Blob 被引用 10 次，同仓制品 `fanout` 关联 2,000 个资产 |
| 搜索 | 空词 1,000,000 条，`rare-key` 100 条，`packages` 999,900 条，指定 SHA-256 有 10 条，`perf-r0001` 有 751 条 |
| 审计 | 1,000,000 条，每 4 条共享同一分钟，`rare.audit` 100 条。多维筛选固定为 2026 年 6 月 1–7 日 UTC |
| 作业 | 1,000,000 个 succeeded，另有可执行、延迟、租约过期各 1 个。延迟时间为 infinity，跨日复用时仍能检验候选集合 |
| 热仓配额 | 20,000,000,000 字节。独立参考表保存各仓 SQL 聚合的资产数与用量 |

元数据使用确定性 ID、时间、路径和摘要。数据库里没有这些 Blob 对应的对象字节。API 基准通过 `httptest.NewServer` 监听随机本地端口，使用真实管理员会话、SDK、路由、内核和 PostgreSQL Store。整个套件只运行迁移、SQL、HTTP 读请求和预期回滚的超额写入，后台任务消费者保持关闭。

可在两轮均加 `--overlay`，增加 100 个 group，每个有 10 个有序成员，同时加入 1 个匿名可读仓、1 个普通用户和限定热仓前缀 `packages/01/` 的直接授权。默认管理员场景使用 1,000 个 hosted 仓；overlay 的管理员场景使用 1,100 仓。恢复默认数据时使用 `--rebuild`。

## 场景与指标

| 文件 | 测量内容 |
|---|---|
| queries/01_catalog.sql | 各仓分别聚合的执行计划、一次性分组聚合；同一路径覆盖的全仓 SUM 与参考计数差额点查 |
| queries/02_search.sql | 基线 Store 的完整列投影、固定可见仓 ID 数组、五种检索条件与真实排序 |
| queries/03_browse.sql | 浅页、OFFSET 200,000 及同位置 path 游标、2,000 关联资产的前 50 条、25 万后代的根目录树 |
| queries/04_audit.sql | 五列稀有词的 count / 详情页，多维联合过滤，OFFSET 10,000 与同位置双键游标 |
| queries/05_jobs.sql | claim 候选选择、JSONB 恢复查询命中与未命中，均保留全部历史 |
| metadata_test.go | 管理 HTTP 仓库列表和五种搜索；真实 Store 热仓统计、超过配额时的事务判定 |

SQL 文件中每个 `-- scenario` 定义一个独立语句。运行器在计时前解析 fixture 常量，并校验两个聚合、两个配额估值、两组深页的逐行相等性。每项保存可直接重放的 `query.sql`、`explain.json`、预热和采样文本及 `latency.*`。pgbench 以 `-n -M prepared` 执行，默认 1 个客户端、独立预热 3 秒、采样 12 秒，完成在途请求。预热与采样使用不同连接。单次 EXPLAIN 在预热前采集，报告根节点缓冲页、实际行数和执行时间。Go 使用 1 个调用方、连接池上限 8，校验页长、总数、结果顺序签名和配额结果，原始延迟与进程分配量在 `go.json` 中。

读 SQL 在 A/B 间保持固定，可用于观察相同查询在不同索引与统计信息下的变化。集合聚合和 quota 差额点查是 SQL 对照样本。逐仓聚合计划包含 1,000 次相关聚合，真实的 N+1 往返计入 `http_repositories`。当前提交的搜索策略和计数策略由 Go 场景实测。配额拒绝探针使用不存在的 Blob ID；误放行也会因外键而中止。成功上传、写入提交、对象存储和多客户端锁竞争需要另设工作负载。

JSON 的 SQL 指标包含完整采样数、p50/p95/p99、ops/s、错误数、临时块和计划摘要。Go 分位数覆盖请求、结果解码与正确性检查。Go JSON 还按语句保存每次操作的 prepared SQL 执行次数，通过对连接池各会话的 `pg_prepared_statements` 前后取差得到。对比会校验运行参数、数据库设置、fixture 和测量脚本摘要、HTTP 结果签名与 SQL 输出基数。对比表按场景列出两轮的 p50、p95 和 ops/s。延迟倍数取 A p95 / B p95，吞吐倍数取 B ops/s / A ops/s。单次短跑适合定位热点，观察尾延迟时同时查看样本数。可用 `--seconds 300 --warmup 60 --clients 16` 调整 SQL 压力，分别保存多轮数据。共享 PG 和 OS 缓存状态未受控。

开发库验收计数可单独只读回读。采集脚本本身没有开发库连接。

```sh
docker exec -e PGOPTIONS='-c default_transaction_read_only=on' arka-postgres-1 \
  psql -XAt -U arka -d arka -c 'SELECT current_database(), (SELECT count(*) FROM repositories), (SELECT count(*) FROM assets)'
```
