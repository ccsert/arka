"""Turn the live scale test and Go benchmark output into a release record."""
import json
from pathlib import Path
import re
import shlex
import sys

from provenance import capture


def report(metadata, log):
    environment = re.search(r"scale environment: PostgreSQL (.+?), (\d+) repositories, (\d+) workers,"
                            r" (\d+)-byte payload", log)
    scale = re.findall(r"V10_SCALE (\S+) (\d+) ([\d.]+)", log)
    load = re.findall(r"V10_PROTOCOL (\d+) (\d+) ([\d.]+) ([\d.]+) ([\d.]+) ([\d.]+) ([\d.]+)", log)
    benchmarks = re.findall(r"^(BenchmarkV10(?:ConcurrentProtocolThroughput|ScopedRBACAuthorize)"
                            r"(?:-\d+)?)[ \t]+(\d+)[ \t]+(.+)$", log, re.M)
    if not environment or len(scale) != 4 or len(load) != 1 or len(benchmarks) != 2:
        raise ValueError("expected live scale and benchmark results were not collected")
    pg, repositories, workers, payload = environment.groups()
    pairs, load_workers, elapsed, ops, p50, p95, p99 = load[0]
    if load_workers != workers:
        raise ValueError("scale fixture and protocol worker counts differ")
    results = [dict(name=f"{pairs}-repo scale load (PUT + GET)", operations=int(pairs),
                    elapsed_ms=float(elapsed), ops_per_second=float(ops),
                    p50_ms=float(p50), p95_ms=float(p95), p99_ms=float(p99))]
    for name, operations, row in benchmarks:
        values = {unit: float(value) for value, unit in zip(row.split()[::2], row.split()[1::2])}
        results.append(dict(name=name, operations=int(operations), ops_per_second=values["ops/s"],
                            p50_ms=values["p50-ms"], p95_ms=values["p95-ms"], p99_ms=values["p99-ms"]))
    bench_time = metadata.pop("bench_time")
    metadata.update(postgres_version=pg, postgres_version_source="scale fixture SHOW server_version")
    return dict(metadata=metadata,
                parameters=dict(repositories=int(repositories), workers=int(workers), payload_bytes=int(payload),
                                protocol_pairs=int(pairs), bench_time=bench_time),
                scale=[dict(name=name, calls=int(calls), elapsed_ms=float(elapsed)) for name, calls, elapsed in scale],
                results=results)


def markdown(data):
    print("\n```json")
    print(json.dumps({key: data[key] for key in ("metadata", "parameters")}, indent=2))
    print("```\n")
    print("| 1,000-repo operation | Calls | Elapsed (ms) |")
    print("|---|---:|---:|")
    for row in data["scale"]:
        print("| {name} | {calls} | {elapsed_ms:.3f} |".format(**row))
    print(f"\n| Workload ({data['parameters']['workers']} workers) | Operations | Ops/s | "
          "p50 (ms) | p95 (ms) | p99 (ms) |")
    print("|---|---:|---:|---:|---:|---:|")
    for row in data["results"]:
        print("| {name} | {operations} | {ops_per_second:.2f} | {p50_ms:.3f} | "
              "{p95_ms:.3f} | {p99_ms:.3f} |".format(**row))


if __name__ == "__main__":
    try:
        if sys.argv[1] == "capture":
            _, _, ldflags, bench_time, backend = sys.argv
            version = next(flag.split("=", 1)[1] for flag in shlex.split(ldflags)
                           if flag.startswith("github.com/ccsert/arka/internal/buildinfo.Version="))
            print(json.dumps(dict(capture(version), bench_time=bench_time, storage_backend=backend)))
        else:
            _, mode, meta_path, log_path = sys.argv
            data = report(json.loads(Path(meta_path).read_text()), Path(log_path).read_text())
            if mode == "json":
                print(json.dumps(data, indent=2))
            else:
                markdown(data)
    except (KeyError, ValueError, StopIteration) as error:
        sys.exit(f"scale report: {error}")
