#!/usr/bin/env python3
"""Run repeatable read workloads in the fixed local PostgreSQL 16 Compose container."""
import argparse
from datetime import datetime, timezone
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tempfile

from fixture import BASE, CONTAINER, DB, HERE, ROOT, container, fixture_hash, inventory, prepare, psql, read, run
from provenance import capture as capture_provenance
from report import compare, percentiles, plan_summary, render, save
from workloads import sql_controls


def environment():
    settings = json.loads(psql("""SELECT json_object_agg(name,setting) FROM pg_settings WHERE name IN
        ('server_version','server_encoding','shared_buffers','work_mem','block_size','plan_cache_mode',
         'max_parallel_workers_per_gather','jit','track_io_timing','effective_cache_size','random_page_cost')"""))
    settings["locale"] = psql("SELECT datcollate||' / '||datctype FROM pg_database WHERE datname=current_database()")
    settings["go"] = read(["go", "version"])
    settings["pgx"] = read(["go", "list", "-m", "github.com/jackc/pgx/v5"])
    settings["pgbench"] = read(container("pgbench", "--version"))
    settings["docker_vm_cpus_memory"] = read(["docker", "info", "--format", "{{.NCPU}} {{.MemTotal}}"])
    settings["container_cpu_memory"] = read(["docker", "inspect", "--format",
        "{{.HostConfig.NanoCpus}} {{.HostConfig.CpusetCpus}} {{.HostConfig.Memory}} {{.HostConfig.ShmSize}}", CONTAINER])
    settings["database_endpoint"] = "127.0.0.1:5439/arka_perf_bench (Go pool_max_conns=8); local container socket (SQL)"
    return settings


def plan_for(query, dest):
    plan = json.loads(psql("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + query))[0]
    dest.write_text(json.dumps(plan, indent=2) + "\n")
    node = plan["Plan"]
    return dict(shared_hit=node["Shared Hit Blocks"], shared_read=node["Shared Read Blocks"],
                temp_blocks_read=node["Temp Read Blocks"], temp_blocks_written=node["Temp Written Blocks"],
                execution_ms=plan["Execution Time"], planning_ms=plan["Planning Time"],
                rows=node["Actual Rows"], summary=plan_summary(node))


def measure_sql(name, query, args, raw, scratch):
    expected_rows = dict(search_empty=1000000, search_rare=100, search_common=999900,
                         search_sha256=10, search_one_repo=751, tree_hot_root=2, job_claim_candidate=1)
    # Prepare each connection from the same rendered statement, and retain it for standalone replay.
    dest = raw / name
    dest.mkdir()
    (dest / "query.sql").write_text(query + "\n")
    plan = plan_for(query, dest / "explain.json")
    if name in expected_rows and plan["rows"] != expected_rows[name]:
        raise ValueError(f"{name}: EXPLAIN returned {plan['rows']} rows")
    cmd = container("env", "PGOPTIONS=-c default_transaction_read_only=on", "pgbench", "-n",
                    "-M", "prepared", "-U", "arka", "-c", str(args.clients), "-j", str(min(4, args.clients)),
                    "--random-seed=42", "-f", "-")
    def bench(options, filename):
        output = read([*cmd, *options, DB], input=query+"\n")
        (dest / filename).write_text(output+"\n")
        if not re.search(r"^number of failed transactions: 0 ", output, re.M):
            raise ValueError(f"{name}: pgbench failed; see {dest}")
        return output
    bench(["-T", str(args.warmup)], "warmup.txt")
    remote = scratch + "/" + name
    run(container("mkdir", remote))
    output = bench(["-T", str(args.seconds), "-l", "--log-prefix="+remote+"/latency"], "sample.txt")
    run(["docker", "cp", CONTAINER+":"+remote+"/.", str(dest)])
    samples = []
    for path in sorted(dest.glob("latency.*")):
        with path.open() as log:
            samples.extend(int(line.split()[2])/1000 for line in log)
    count = int(re.search(r"number of transactions actually processed: (\d+)", output)[1])
    if not samples or len(samples) != count:
        raise ValueError(f"{name}: {len(samples)} latency records for {count} successful transactions")
    return dict(samples=count, errors=0, ops_s=float(re.search(r"^tps = ([\d.]+)", output, re.M)[1]),
                plan=plan, **percentiles(samples))


def workload_hash():
    inputs = [HERE / "workloads.py", HERE / "metadata_test.go", *sorted((HERE / "queries").glob("*.sql"))]
    return hashlib.sha256(b"".join(path.read_bytes() for path in inputs)).hexdigest()


def capture(args, out):
    provenance = capture_provenance("dev")
    raw = Path(tempfile.mkdtemp(prefix="arka-perf-"+args.mode+"-raw-", dir=out))
    print("原始记录", raw, flush=True)
    env, migrate_s = prepare(args.mode, args.rebuild, args.overlay, raw)
    f = inventory()
    if f["repositories"] != 1000 + 100*args.overlay:
        raise ValueError("unexpected repository count")
    env_info = environment()
    provenance.update(postgres_version=env_info["server_version"], postgres_version_source="pg_settings",
                      storage_backend="not exercised (metadata only)")
    data = dict(mode=args.mode, sha=provenance["git_commit"], provenance=provenance, baseline_app_sha=BASE,
                fixture_hash=fixture_hash(args.overlay), fixture=f, environment=env_info,
                config=dict(clients=args.clients, seconds=args.seconds, warmup_seconds=args.warmup,
                            go_clients=1, overlay=args.overlay, cache="one warmed run; OS cache uncontrolled"),
                raw_dir=str(raw), started_at=datetime.now(timezone.utc).isoformat(),
                migrate_process_seconds=migrate_s, results={})
    queries = sql_controls()
    scratch = read(container("mktemp", "-d", "/tmp/arka-perf.XXXXXXXX"))
    try:
        for name, query in queries.items():
            print(name, flush=True)
            data["results"][name] = measure_sql(name, query, args, raw, scratch)
    finally:
        run(container("rm", "-rf", "--", scratch))
    print("Go HTTP / Store", flush=True)
    env.update(ARKA_PERF_GO_OUT=str(raw/"go.json"), ARKA_PERF_SECONDS=str(args.seconds),
               ARKA_PERF_WARMUP=str(args.warmup), ARKA_PERF_REPOS=str(f["repositories"]))
    with (raw/"go-test.log").open("w") as log:
        run(["go", "test", "-v", "-timeout", "0", "-count=1", "-run", "^TestMetadataWorkloads$",
             "./scripts/perf"], env=env, stdout=log, stderr=log)
    for name, item in json.loads((raw/"go.json").read_text()).items():
        samples = item.pop("latency_ms")
        data["results"][name] = dict(samples=len(samples), errors=0, **item, **percentiles(samples))
    data["suite_hash"] = workload_hash()
    data["finished_at"] = datetime.now(timezone.utc).isoformat()
    prefix = out / ("arka-perf-baseline-a" if args.mode=="baseline" else "arka-perf-candidate-b")
    save(prefix, data, render(data))
    print(str(prefix)+".md", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db", choices=[DB], default=DB)
    parser.add_argument("--mode", choices=["baseline","candidate"], default="baseline")
    actions = parser.add_mutually_exclusive_group()
    actions.add_argument("--rebuild", action="store_true", help="drop only arka_perf_bench before loading")
    actions.add_argument("--clean", action="store_true", help="drop only arka_perf_bench and exit")
    actions.add_argument("--compare", nargs=2, metavar=("BASELINE","CANDIDATE"))
    parser.add_argument("--overlay", action="store_true", help="100 ordered groups and scoped read grant")
    parser.add_argument("--out", type=Path, default=Path("/tmp"))
    parser.add_argument("--clients", type=int, default=1)
    parser.add_argument("--seconds", type=int, default=12)
    parser.add_argument("--warmup", type=int, default=3)
    args = parser.parse_args()
    if min(args.seconds,args.warmup,args.clients)<1:
        parser.error("durations and clients must be positive")
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    if args.compare:
        compare(*args.compare, out)
        print(out / "arka-perf-comparison.md")
        return
    with (Path(tempfile.gettempdir())/"arka-perf-bench.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.clean:
            run(container("dropdb", "-U", "arka", "--if-exists", DB))
        else:
            capture(args, out)


if __name__ == "__main__":
    main()
