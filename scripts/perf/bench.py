#!/usr/bin/env python3
"""Run repeatable read workloads in the fixed local PostgreSQL 16 Compose container."""
import argparse
from datetime import datetime, timezone
import fcntl
import hashlib
import json
import os
from pathlib import Path
import tempfile

from fixture import BASE, CONTAINER, DB, HERE, container, fixture_hash, inventory, prepare, psql, read, run
from provenance import capture as capture_provenance
from measurement import measure_go, measure_sql
from report import compare, render, save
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


def workload_hash(root=HERE):
    inputs = [root / "workloads.py", root / "metadata_test.go", *sorted((root / "queries").glob("*.sql")),
              root / "measurement.py"]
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
    data["results"].update(measure_go(env, raw, args.seconds, args.warmup, f["repositories"]))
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
