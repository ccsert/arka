"""Exercise a local Arka image with disposable Quickstart storage and a bounded server."""
import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
REPO = "load-fixture"


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def request(port, path, token=None, payload=None, expected=200):
    # Never follow redirects or use proxy settings for the disposable credentials.
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=60)
    headers = {}
    if token:
        headers["Authorization"] = "Bearer " + token
    if payload is not None:
        headers["Content-Type"] = "application/json"
    try:
        conn.request("POST" if payload is not None else "GET", path,
                     json.dumps(payload) if payload is not None else None, headers)
        response = conn.getresponse()
        require(response.status == expected, f"{path} returned HTTP {response.status}")
        if path.startswith("/api/"):
            return json.load(response)
        digest = hashlib.sha256()
        size = 0
        while chunk := response.read(128 * 1024):
            size += len(chunk)
            digest.update(chunk)
        return size, digest.hexdigest()
    finally:
        conn.close()


def usage(compose):
    # cgroup v2 counters belong to the server container, excluding the DB and storage.
    data = compose("exec", "-T", "arka", "sh", "-ec", """
        cd /sys/fs/cgroup
        awk '{print "cpu_limit", $1 / $2}' cpu.max
        echo memory_current $(cat memory.current)
        echo memory_peak $(cat memory.peak)
        echo memory_max $(cat memory.max)
        awk '$1=="usage_usec" || $1=="throttled_usec"' cpu.stat
        awk '$1=="oom_kill"' memory.events
    """)
    return {name: int(value) for name, value in (line.split() for line in data.splitlines())}


def readback(compose, port, token, report):
    # Check the aggregate and the individual rows independently before hashing every GET.
    query = """
        SELECT r.asset_count, r.used_bytes, a.path, a.size_bytes, a.sha256
        FROM repositories r JOIN assets a ON a.repo_id = r.id
        WHERE r.name = 'load-fixture' ORDER BY a.path
    """
    rows = compose("exec", "-T", "postgres", "psql", "-XAt", "-U", "arka", "-d", "arka",
                   "-v", "ON_ERROR_STOP=1", "-c", query).splitlines()
    params = report["parameters"]
    expected = {}
    for name, result, start in zip(("small", "large"), report["results"], (0, 1), strict=True):
        for i in range(start, start + result["requests"]):
            expected[f"{report['object_prefix']}/{name}-{i}.bin"] = params[name + "_bytes"]
    total = sum(expected.values())
    require(report["results"][0]["requests"] == params["requests_per_phase"],
            "incomplete foreground workload")
    require(len(rows) == len(expected) > 0, "unexpected stored object count")
    for row in rows:
        count, used, path, size, sha256 = row.split("|")
        require((int(count), int(used)) == (len(rows), total), "repository usage drift")
        require(expected.pop(path, None) == int(size), f"unexpected object or size: {path}")
        actual = request(port, f"/repository/{REPO}/{path}", token)
        require(actual == (int(size), sha256), f"readback mismatch: {path}")
    return {"objects": len(rows), "bytes": total}


def image_id(container):
    return subprocess.check_output(["docker", "inspect", "--format", "{{.Image}}", container],
                                   text=True).strip()


def exercise(compose, port, password, requests):
    compose("up", "-d", "--no-build", "--wait", "--wait-timeout", "150")
    initial = compose("ps", "-q", "arka")
    initial_image = image_id(initial)
    require(int(compose("exec", "-T", "arka", "id", "-u")) != 0, "Arka is running as root")
    build = json.loads(compose("exec", "-T", "arka", "arkactl", "version", "--json"))
    postgres = compose("exec", "-T", "postgres", "psql", "-XAt", "-U", "arka", "-d", "arka",
                       "-c", "SHOW server_version")
    ready = request(port, "/api/v1/ready")
    require(ready["status"] == "ready" and ready["version"] == build["version"], "version mismatch")
    token = request(port, "/api/v1/auth/login", payload={"username": "admin", "password": password})["token"]
    request(port, "/api/v1/repositories", token,
            {"name": REPO, "format": "raw", "type": "hosted", "anonymousRead": False}, 201)
    with tempfile.TemporaryDirectory() as directory:
        runner = Path(directory) / "httpbench"
        subprocess.run(["go", "build", "-o", runner, "./scripts/perf/httpbench"], cwd=ROOT, check=True)
        before = usage(compose)
        require(before["cpu_limit"] == 2, "server CPU limit not applied")
        require(before["memory_max"] == 1 << 30, "server memory limit not applied")
        start = time.monotonic()
        result = subprocess.check_output([
            runner, "--scenario", "mixed-upload", "--url", f"http://127.0.0.1:{port}",
            "--repo", REPO, "--requests", str(requests), "--large-mib", "16",
            "--workers", "4", "--large-workers", "2", "--storage", "s3/RustFS-1.0.4",
            "--postgres-version", postgres, "--server-commit", build["commit"],
        ], cwd=ROOT, env={**os.environ, "ARKA_TOKEN": token, "ARKA_PERF_DATABASE_URL": "",
                          "NO_PROXY": "127.0.0.1"})
        elapsed = time.monotonic() - start
        after = usage(compose)
    report = json.loads(result)
    require(after["oom_kill"] == 0 and after["usage_usec"] >= before["usage_usec"], "server interrupted")
    report["image_id"] = initial_image
    report["server_cgroup"] = {
        "baseline_bytes": before["memory_current"], "peak_bytes_since_start": after["memory_peak"],
        "cpu_limit": after["cpu_limit"], "limit_bytes": after["memory_max"], "wall_seconds": elapsed,
        "cpu_seconds": (after["usage_usec"] - before["usage_usec"]) / 1e6,
        "throttled_seconds": (after["throttled_usec"] - before["throttled_usec"]) / 1e6,
    }
    compose("up", "-d", "--no-build", "--no-deps", "--force-recreate", "--wait",
            "--wait-timeout", "120", "arka")
    replacement = compose("ps", "-q", "arka")
    require(replacement and replacement != initial, "server was not replaced")
    require(image_id(replacement) == initial_image, "image changed during recreation")
    require(request(port, "/api/v1/ready")["status"] == "ready", "replacement not ready")
    report["verified_after_recreate"] = readback(compose, port, token, report)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", required=True, help="local release image with build metadata")
    parser.add_argument("--requests", type=int, default=500, help="number of small uploads")
    args = parser.parse_args()

    # Let the finally block tear down this invocation's Compose project on cancellation.
    def terminate(signum, _frame):
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGTERM, terminate)

    if not 1 <= args.requests <= 1_000_000:
        parser.error("--requests must be in the range 1..1000000")
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    project = "arka-load-" + secrets.token_hex(6)
    password = secrets.token_hex(24)
    env = {**os.environ, "ARKA_IMAGE": args.image, "ARKA_PORT": str(port),
           "ARKA_BOOTSTRAP_ADMIN_USER": "admin", "ARKA_BOOTSTRAP_ADMIN_PASSWORD": password,
           "ARKA_S3_ACCESS_KEY": secrets.token_hex(8), "ARKA_S3_SECRET_KEY": secrets.token_hex(20),
           "RUSTFS_RPC_SECRET": secrets.token_hex(24)}
    with tempfile.TemporaryDirectory() as directory:
        override = Path(directory) / "limits.json"
        override.write_text(json.dumps({"services": {"arka": {
            "cpus": 2, "mem_limit": "1g", "read_only": True, "cap_drop": ["ALL"],
            "security_opt": ["no-new-privileges:true"], "volumes": ["stage:/tmp"],
            "pull_policy": "never", "restart": "no",
        }}, "volumes": {"stage": {}}}))

        def compose(*args):
            return subprocess.check_output([
                "docker", "compose", "-p", project, "-f", "docker-compose.quickstart.yml",
                "-f", override, *args,
            ], cwd=ROOT, text=True, env=env).strip()

        try:
            report = exercise(compose, port, password, args.requests)
        finally:
            compose("down", "-v")
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
