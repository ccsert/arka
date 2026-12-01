"""Summaries and paired before/after comparisons (Python standard library)."""
import json
import math
from pathlib import Path


# The original Baseline A and the first provenance-aware runner measured the
# same workloads. Translate only these known historical hashes.
BASELINE_WORKLOAD_HASH = "4ea262adeea40843870105bd00ea6d96d833db3ef6991192946ecd519ce457be"
LEGACY_SUITE_HASHES = {
    "3618687d4231a38d40456c246a885d9af2dc05a1238bf4cfe504e6ea323bf691": BASELINE_WORKLOAD_HASH,
    "9742817ea49e77b1ee1e4f896b46d308ffa86bbb63e805cff748154c6639d553": BASELINE_WORKLOAD_HASH,
}


def percentiles(samples):
    ordered = sorted(samples)
    return {f"p{p}_ms": ordered[math.ceil(len(ordered)*p/100)-1] for p in (50, 95, 99)}


def save(prefix, data, markdown):
    for extension, content in [(".json", json.dumps(data, indent=2, ensure_ascii=False)), (".md", markdown)]:
        path = Path(str(prefix) + extension)
        staging = path.with_suffix(extension + ".tmp")
        staging.write_text(content.rstrip() + "\n")
        staging.replace(path)


def plan_summary(node):
    label = node["Node Type"]
    if "Index Name" in node:
        label += " " + node["Index Name"]
    if "Relation Name" in node:
        label += " (" + node["Relation Name"] + ")"
    children = [plan_summary(c) for c in node.get("Plans", [])]
    return label + (" → [" + ", ".join(children) + "]" if children else "")


def render(data):
    f = data["fixture"]
    lines = [f"# Arka PostgreSQL {data['mode']}", "",
             f"应用提交 `{data['sha']}`，dirty={data['provenance']['dirty']}，"
             f"构建版本 `{data['provenance']['build_version']}`，"
             f"{data['provenance']['go_version']} / {data['provenance']['os']}/{data['provenance']['arch']}。"
             f"数据库 {data['environment']['server_version']}，对象存储未参与。"
             f"种子 {f['seed_seconds']:.2f} 秒，数据库 {f['db_bytes']/2**20:.1f} MiB。", "",
             f"SQL 使用 {data['config']['clients']} 个客户端，Go 使用单客户端。"
             f"每项预热 {data['config']['warmup_seconds']} 秒、采样 {data['config']['seconds']} 秒，完成在途请求。"
             "分位数取成功交易原始延迟的最近秩，样本少于 100 时 p99 依赖尾部单个观测。", "",
             f"仓库 {f['repositories']:,}，资产 {f['assets']:,}，Blob {f['blobs']:,}，热仓 {f['hot']:,}，"
             f"fanout {f['fanout']:,}，审计 {f['audit']:,}，作业 {f['jobs']:,}。", "",
             "| 场景 | 样本 | p50 ms | p95 ms | p99 ms | ops/s | hit / read | 执行 ms | 计划输出行 |",
             "|---|---:|---:|---:|---:|---:|---:|---:|---:|"]
    for name, item in data["results"].items():
        plan = item.get("plan", {})
        buffers = f"{plan['shared_hit']} / {plan['shared_read']}" if plan else "—"
        execution = f"{plan['execution_ms']:.3f}" if plan else "—"
        lines.append(f"| {name} | {item['samples']} | {item['p50_ms']:.3f} | {item['p95_ms']:.3f} | "
                     f"{item['p99_ms']:.3f} | {item['ops_s']:.2f} | {buffers} | {execution} | {plan.get('rows','—')} |")
    lines += ["", "SQL 行为固定的对照查询。Go 场景调用当前版本管理 HTTP 和 Store。"
              "quota_hot_delta_model 读取预计算参考值，store_quota_rejected 运行真实拒绝事务。"
              "repo_stats_per_repo 测 1,000 次相关聚合，http_repositories 含应用的实际数据库往返。",
              "", "## 表和索引大小", "", "| Public 表 | 表 MiB（含 TOAST） | 索引 MiB |", "|---|---:|---:|"]
    for row in f["relations"]:
        lines.append(f"| {row['relname']} | {row['table_bytes']/2**20:.2f} | {row['index_bytes']/2**20:.2f} |")
    lines += ["", "## 执行计划", ""]
    for name, item in data["results"].items():
        if "plan" in item:
            lines.append(f"- **{name}** {item['plan']['summary']}")
    lines += ["", "## Go 调用成本", "",
              "| 场景 | 每次调用执行的已准备 SQL | Go 分配字节/次 |",
              "|---|---:|---:|"]
    for name, item in data["results"].items():
        if "prepared_calls_per_op" in item:
            lines.append(f"| {name} | {sum(item['prepared_calls_per_op'].values()):.2f} | "
                         f"{item['go_alloc_bytes_op']:.0f} |")
    lines += ["", "执行次数来自连接池各会话 pg_prepared_statements 的采样前后差值。"
              "JSON 按 SQL 保存明细，事务控制语句单独于此计数。", "",
              f"原始延迟、pgbench 日志与完整 JSON 计划位于 `{data['raw_dir']}`。"]
    return "\n".join(lines)


def compare(a_path, b_path, out):
    a, b = (json.loads(Path(p).read_text()) for p in (a_path, b_path))
    if (a["mode"], b["mode"]) != ("baseline", "candidate"):
        raise ValueError("expected baseline.json then candidate.json")
    a_hash, b_hash = (LEGACY_SUITE_HASHES.get(run["suite_hash"], run["suite_hash"]) for run in (a, b))
    if a_hash != b_hash:
        raise ValueError("incompatible A/B suite_hash")
    for key in ("fixture_hash", "config", "environment"):
        if a[key] != b[key]:
            raise ValueError("incompatible A/B " + key)
    if a["results"].keys() != b["results"].keys():
        raise ValueError("scenario sets differ")
    lines = ["# Arka Before / After", "", f"A `{a['sha']}` → B `{b['sha']}`。", "",
             "延迟倍数为 A p95 / B p95，吞吐倍数为 B ops/s / A ops/s。大于 1 表示 B 改善。", "",
             "| 场景 | 样本 A / B | p50 ms A / B | p95 ms A / B | p95 倍数 | ops/s A / B | 吞吐倍数 | hit+read A / B |",
             "|---|---:|---:|---:|---:|---:|---:|---:|"]
    pairs = {}
    for name, left in a["results"].items():
        right = b["results"][name]
        if left.get("signature") != right.get("signature"):
            raise ValueError("A/B result mismatch: " + name)
        if left.get("plan", {}).get("rows") != right.get("plan", {}).get("rows"):
            raise ValueError("A/B SQL result cardinality mismatch: " + name)
        delta = 100*(right["p95_ms"]/left["p95_ms"]-1)
        latency_ratio = left["p95_ms"]/right["p95_ms"]
        throughput_ratio = right["ops_s"]/left["ops_s"]
        pairs[name] = dict(before=left, after=right, p95_change_pct=delta,
                           p95_speedup=latency_ratio, throughput_speedup=throughput_ratio)
        def pages(row):
            p = row.get("plan")
            return p["shared_hit"] + p["shared_read"] if p else "—"
        lines.append(f"| {name} | {left['samples']} / {right['samples']} | {left['p50_ms']:.3f} / {right['p50_ms']:.3f} | "
                     f"{left['p95_ms']:.3f} / {right['p95_ms']:.3f} | {latency_ratio:.2f}× | "
                     f"{left['ops_s']:.2f} / {right['ops_s']:.2f} | {throughput_ratio:.2f}× | "
                     f"{pages(left)} / {pages(right)} |")
    lines += ["", "## 分位数与计划明细", "",
              "| 场景 | p50 ms A / B | p99 ms A / B | 执行 ms A / B | A hit / read | B hit / read |",
              "|---|---:|---:|---:|---:|---:|"]
    for name, pair in pairs.items():
        left, right = pair["before"], pair["after"]
        pa, pb = left.get("plan"), right.get("plan")
        execution = f"{pa['execution_ms']:.3f} / {pb['execution_ms']:.3f}" if pa else "—"
        def buffers(p):
            return f"{p['shared_hit']} / {p['shared_read']}" if p else "—"
        lines.append(f"| {name} | {left['p50_ms']:.3f} / {right['p50_ms']:.3f} | "
                     f"{left['p99_ms']:.3f} / {right['p99_ms']:.3f} | {execution} | {buffers(pa)} | {buffers(pb)} |")
    save(out / "arka-perf-comparison", dict(before=a["sha"], after=b["sha"], results=pairs), "\n".join(lines))
