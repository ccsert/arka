"""Execute and sample the fixed SQL and Go workloads."""
import json
import math
import re

from fixture import CONTAINER, DB, container, psql, read, run
from report import plan_summary


def percentiles(samples):
    ordered = sorted(samples)
    return {f"p{p}_ms": ordered[math.ceil(len(ordered)*p/100)-1] for p in (50, 95, 99)}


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


def measure_go(env, raw, seconds, warmup, repositories):
    env.update(ARKA_PERF_GO_OUT=str(raw/"go.json"), ARKA_PERF_SECONDS=str(seconds),
               ARKA_PERF_WARMUP=str(warmup), ARKA_PERF_REPOS=str(repositories))
    with (raw/"go-test.log").open("w") as log:
        run(["go", "test", "-v", "-timeout", "0", "-count=1", "-run", "^TestMetadataWorkloads$",
             "./scripts/perf"], env=env, stdout=log, stderr=log)
    results = {}
    for name, item in json.loads((raw/"go.json").read_text()).items():
        samples = item.pop("latency_ms")
        results[name] = dict(samples=len(samples), errors=0, **item, **percentiles(samples))
    return results
