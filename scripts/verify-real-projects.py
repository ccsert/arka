"""Run the real-project registry matrix using fresh client and server caches."""

import argparse
import base64
import hashlib
import json
import os
import re
import secrets
import shlex
import shutil
import signal
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
UPSTREAMS = {
    "npm": "https://registry.npmjs.org",
    "go": "https://goproxy.cn",
    "pypi": "https://mirrors.aliyun.com/pypi",
    "maven": "https://maven.aliyun.com/repository/central",
}
DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def check(condition, detail):
    if not condition:
        raise RuntimeError(detail)


def call(command, **kwargs):
    return subprocess.check_output(command, text=True, **kwargs).strip()


def available_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        check(port not in {8080, 5439}, f"Protected local port {port}")
        return port


def status_request(url, method="GET", data=None, headers=None):
    req = urllib.request.Request(url, data, headers or {}, method=method)
    try:
        response = DIRECT.open(req, timeout=60)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return response.status, response.headers, response.read()


def file_hash(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def logged(command, log, *, cwd=ROOT, env=None, timeout=1800):
    with log.open("w") as target:
        target.write(f"$ {shlex.join(command)}\n")
        target.flush()
        with subprocess.Popen(command, cwd=cwd, env=env, stdout=target,
                              stderr=subprocess.STDOUT, start_new_session=True) as proc:
            try:
                return proc.wait(timeout=timeout)
            except (subprocess.TimeoutExpired, KeyboardInterrupt):
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait()
                raise


class DenyClientProxy(BaseHTTPRequestHandler):
    def reject(self):
        self.server.record(self.command, self.path)
        self.send_error(403, "Matrix clients may only access the local registry")

    do_CONNECT = do_GET = do_HEAD = do_POST = do_PUT = reject

    def log_message(self, *_):
        pass


class Matrix:
    def __init__(self, output, binary, upstreams):
        self.output, self.binary, self.upstreams = output, binary, upstreams
        self.project = f"arka-real-{secrets.token_hex(6)}"
        self.compose_file = output / "compose.json"
        self.compose = ["docker", "compose", "-p", self.project, "-f", str(self.compose_file)]
        self.server = None
        self.started = False
        self.blocker = None
        self.blocker_thread = None
        self.attempts_lock = threading.Lock()
        self.attempts = []
        self.corepack_home = None
        self.repos = {}
        self.token = ""
        self.rows = []
        self.failures = []
        self.source = output / "source"

    def start(self):
        self.output.mkdir(parents=True, exist_ok=True)
        self.source.mkdir()
        with (self.output / "source.tar").open("wb") as archive:
            subprocess.run(["git", "archive", "HEAD"], cwd=ROOT, check=True, stdout=archive)
        subprocess.run(["tar", "xf", str(self.output / "source.tar"), "-C", str(self.source)], check=True)
        (self.output / "source.tar").unlink()
        (self.output / "baseline.txt").write_text(call(["git", "rev-parse", "HEAD"], cwd=ROOT) + "\n")
        if not self.binary:
            self.binary = self.output / "arka"
            check(logged(["go", "build", "-o", str(self.binary), "./cmd/arka"],
                         self.output / "build-server.log") == 0, "Arka build failed")
        self.compose_file.write_text(json.dumps({
            "services": {
                "postgres": {
                    "image": "postgres:16-alpine", "ports": ["127.0.0.1::5432"],
                    "environment": {"POSTGRES_USER": "arka", "POSTGRES_DB": "arka", "POSTGRES_PASSWORD": "matrix-db"},
                    "healthcheck": {"test": ["CMD", "pg_isready", "-U", "arka", "-d", "arka"],
                                    "interval": "1s", "timeout": "3s", "retries": 40},
                    "volumes": ["postgres:/var/lib/postgresql/data"],
                },
                "rustfs": {
                    "image": "rustfs/rustfs:1.0.4", "ports": ["127.0.0.1::9000"],
                    "environment": {"RUSTFS_VOLUMES": "/data", "RUSTFS_ADDRESS": "0.0.0.0:9000",
                                    "RUSTFS_CONSOLE_ENABLE": "false", "RUSTFS_ACCESS_KEY": "matrix-rustfs",
                                    "RUSTFS_SECRET_KEY": "matrix-rustfs-password",
                                    "RUSTFS_RPC_SECRET": "matrix-rustfs-rpc-secret-32chars"},
                    "volumes": ["rustfs:/data"],
                },
            }, "volumes": {"postgres": {}, "rustfs": {}},
        }, indent=2) + "\n")
        self.started = True
        check(logged([*self.compose, "up", "-d", "--wait"], self.output / "compose-up.log") == 0,
              "Isolated Compose startup failed")
        pg = call([*self.compose, "port", "postgres", "5432"])
        s3 = call([*self.compose, "port", "rustfs", "9000"])
        check(all(re.fullmatch(r"127\.0\.0\.1:(\d+)", addr) and addr.rsplit(":", 1)[1] not in {"8080", "5439"}
                  for addr in (pg, s3)), f"Unexpected fixture ports: {pg}, {s3}")
        port = available_port()
        self.url = f"http://127.0.0.1:{port}"
        self.db = f"postgres://arka:matrix-db@{pg}/arka?sslmode=disable"
        self.s3 = f"http://{s3}"
        password = secrets.token_hex(16)
        self.credential_key = secrets.token_hex(32)
        env = {key: value for key, value in os.environ.items() if not key.startswith(("ARKA_", "OTEL_"))}
        env.update(ARKA_LISTEN_ADDR=f"127.0.0.1:{port}", ARKA_BASE_URL=self.url, ARKA_DATABASE_URL=self.db,
                   ARKA_STORAGE_DRIVER="s3", ARKA_S3_ENDPOINT=self.s3, ARKA_S3_BUCKET="arka-real-projects",
                   ARKA_S3_ACCESS_KEY="matrix-rustfs", ARKA_S3_SECRET_KEY="matrix-rustfs-password",
                   ARKA_CREDENTIAL_KEY=self.credential_key, ARKA_AUTH_SIGNING_KEY=secrets.token_hex(32),
                   ARKA_BOOTSTRAP_ADMIN_PASSWORD=password)
        (self.output / "environment.json").write_text(json.dumps({
            "project": self.project, "arka": self.url, "postgres": pg, "rustfs": s3,
            "upstreams": self.upstreams,
        }, indent=2) + "\n")
        with (self.output / "arka.log").open("w") as target:
            self.server = subprocess.Popen([str(self.binary), "serve"], cwd=self.output,
                                           env=env, stdout=target, stderr=subprocess.STDOUT)
        for _ in range(100):
            check(self.server.poll() is None, "Arka exited during startup, see arka.log")
            try:
                status, _, body = status_request(self.url + "/api/v1/ready")
                if status == 200:
                    (self.output / "ready.json").write_bytes(body)
                    break
            except OSError:
                pass
            time.sleep(.3)
        else:
            raise RuntimeError("Arka readiness timed out")
        self.token = self.api("POST", "/auth/login", {"username": "admin", "password": password})["token"]
        site_proxy = os.environ.get("ARKA_REAL_UPSTREAM_PROXY")
        if site_proxy:
            self.api("PUT", "/platform/outbound-proxy", {"url": site_proxy})
        self.blocker = ThreadingHTTPServer(("127.0.0.1", 0), DenyClientProxy)
        self.blocker.record = self.record_client_egress
        self.blocker_thread = threading.Thread(target=self.blocker.serve_forever)
        self.blocker_thread.start()

    def record_client_egress(self, method, target):
        # The authority is enough evidence. Avoid storing query strings from injected client settings.
        with self.attempts_lock:
            self.attempts.append({"method": method, "target": target.split("?", 1)[0]})

    def cleanup(self):
        if self.blocker:
            self.blocker.shutdown()
            self.blocker.server_close()
            self.blocker_thread.join()
        (self.output / "client-egress.json").write_text(json.dumps(self.attempts, indent=2) + "\n")
        if self.server and self.server.poll() is None:
            self.server.terminate()
            try:
                self.server.wait(timeout=20)
            except subprocess.TimeoutExpired:
                self.server.kill()
                self.server.wait()
        if not self.started:
            return
        logged([*self.compose, "logs", "--no-color"], self.output / "compose-services.log")
        check(logged([*self.compose, "down", "-v", "--remove-orphans"],
                     self.output / "compose-down.log") == 0, "Isolated Compose teardown failed")
        log = {}
        for kind in ("container", "volume", "network"):
            flag = "-aq" if kind == "container" else "-q"
            ids = call(["docker", kind, "ls", flag, "--filter", f"label=com.docker.compose.project={self.project}"])
            log[kind] = ids.splitlines()
        (self.output / "cleanup.json").write_text(json.dumps(log, indent=2) + "\n")
        check(not any(log.values()), f"Compose resources remain: {log}")

    def api(self, method, path, data=None):
        body = json.dumps(data).encode() if data is not None else None
        headers = {"Content-Type": "application/json"}
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        status, _, response = status_request(self.url + "/api/v1" + path, method, body, headers)
        check(200 <= status < 300, f"{method} {path}: HTTP {status} {response[:1500]!r}")
        return json.loads(response) if response else None

    def repo(self, fmt, name, kind, **settings):
        repo = self.api("POST", "/repositories", {
            "format": fmt, "name": name, "type": kind, "anonymousRead": True, **settings,
        })
        self.repos[name] = repo
        return repo["id"]

    def pair(self, ecosystem, prefix, hosted=False, cooldown=0):
        fmt = "go" if ecosystem == "go" else ecosystem
        policy = {}
        if cooldown:
            policy["minimumReleaseAgeMinutes"] = cooldown
        origin = {"url": self.upstreams[ecosystem], "cacheTtlSeconds": 86400,
                  "metadataCacheTtlSeconds": 86400, "negativeCacheTtlSeconds": 3600}
        settings = {}
        members = []
        if hosted:
            rule = self.api("POST", "/routing-rules", {
                "name": "private-npm-scope", "mode": "block", "matchers": ["^/?@arka-internal/.*$"],
            })
            settings["routingRuleId"] = rule["id"]
            members.append(self.repo(fmt, prefix + "-hosted", "hosted"))
        members.append(self.repo(fmt, prefix + "-proxy", "proxy", upstream=origin, proxyPolicy=policy, **settings))
        self.repo(fmt, prefix + "-group", "group", memberIds=members)
        return self.repos[prefix + "-group"]["endpointUrl"].rstrip("/") + "/"

    def block(self, prefix):
        repo_id = self.repos[prefix + "-proxy"]["id"]
        self.api("PATCH", f"/repositories/{repo_id}", {"proxyPolicy": {"outboundBlocked": True}})
        repo = self.api("GET", f"/repositories/{repo_id}")
        check(repo["proxyPolicy"]["outboundBlocked"], "Failed to confirm outboundBlocked")
        (self.output / f"{prefix}-offline.json").write_text(json.dumps(repo, indent=2) + "\n")

    def metrics(self, fmt):
        status, _, data = status_request(self.url + "/metrics")
        check(status == 200, f"Metrics HTTP {status}")
        totals = {}
        for line in data.decode().splitlines():
            if f'format="{fmt}"' not in line:
                continue
            if line.startswith("arka_proxy_cache_requests_total{"):
                key = re.search(r'result="([^"]+)"', line).group(1)
            elif line.startswith("arka_proxy_upstream_duration_seconds_count{"):
                key = "upstream"
            elif line.startswith("arka_http_requests_total{"):
                key = "http_" + re.search(r'status_class="([^"]+)"', line).group(1)
            else:
                continue
            totals[key] = totals.get(key, 0) + int(float(line.rsplit(" ", 1)[1]))
        return totals

    def postgres_activity(self):
        sql = """
SELECT json_build_object('deadlocks', deadlocks, 'max_connections', current_setting('max_connections')::int,
  'backends', numbackends - 1, 'lock_waiters', (SELECT count(*) FROM pg_stat_activity
  WHERE datname = current_database() AND wait_event_type = 'Lock'))
FROM pg_stat_database WHERE datname = current_database();
"""
        return json.loads(call([*self.compose, "exec", "-T", "postgres", "psql", "-U", "arka", "-d", "arka",
                                "-XAt", "-v", "ON_ERROR_STOP=1", "-c", sql], timeout=10))

    def phase(self, fmt, name, jobs, *, offline=False):
        before = self.metrics(fmt)
        denied_before = len(self.attempts)
        pg = [self.postgres_activity()] if len(jobs) > 1 else []
        started = time.monotonic()
        pg_next = started + 1
        peak = 0

        def run(label, command, folder, env):
            begin = time.monotonic()
            code = logged(command, self.output / f"{name}-{label}.log", cwd=folder, env=env)
            return {"client": label, "code": code, "seconds": round(time.monotonic() - begin, 3)}

        with ThreadPoolExecutor(max_workers=len(jobs)) as executor:
            runs = [executor.submit(run, *job) for job in jobs]
            while True:
                rss = call(["ps", "-o", "rss=", "-p", str(self.server.pid)])
                peak = max(peak, int(rss))
                if all(run.done() for run in runs):
                    break
                if pg and time.monotonic() >= pg_next:
                    pg.append(self.postgres_activity())
                    pg_next = time.monotonic() + 1
                time.sleep(.2)
        elapsed = round(time.monotonic() - started, 3)
        if pg:
            pg.append(self.postgres_activity())
        after = self.metrics(fmt)
        delta = {key: value - before.get(key, 0) for key, value in after.items()}
        lookups = sum(delta.get(outcome, 0) for outcome in
                      ("hit", "miss", "miss_not_found", "negative_hit", "revalidated", "stale", "error"))
        row = {"phase": name, "seconds": elapsed,
               "peak_rss_kib": peak, "clients": [run.result() for run in runs], "metrics": delta,
               "client_egress_attempts": len(self.attempts) - denied_before,
               "cache_hit_rate": delta.get("hit", 0) / lookups if lookups else None}
        if pg:
            row["postgres"] = {
                "samples": len(pg), "deadlocks": pg[-1]["deadlocks"] - pg[0]["deadlocks"],
                "max_connections": pg[-1]["max_connections"],
                "peak_backends": max(sample["backends"] for sample in pg),
                "peak_lock_waiters": max(sample["lock_waiters"] for sample in pg),
                "ending_lock_waiters": pg[-1]["lock_waiters"],
            }
        self.rows.append(row)
        with (self.output / "phases.jsonl").open("a") as stream:
            stream.write(json.dumps(row) + "\n")
        print(json.dumps(row), flush=True)
        problems = [client["client"] for client in row["clients"] if client["code"]]
        if delta.get("http_5xx", 0):
            problems.append("Arka HTTP 5xx")
        if fmt == "npm" and delta.get("http_4xx", 0):
            problems.append("Unexpected npm HTTP 4xx")
        if offline and delta.get("upstream", 0):
            problems.append("Arka contacted the upstream during cache-only operation")
        if row["client_egress_attempts"]:
            problems.append("A client attempted to bypass Arka")
        if pg and (row["postgres"]["deadlocks"] or row["postgres"]["ending_lock_waiters"]
                   or row["postgres"]["peak_backends"] >= row["postgres"]["max_connections"]):
            problems.append("PostgreSQL deadlock, lingering lock wait or connection exhaustion")
        if problems:
            self.failures.append(f"{name}: {', '.join(problems)}")
        return not problems

    def workspace(self, name, source=None):
        folder = self.output / "clients" / name
        if source:
            shutil.copytree(source, folder)
        else:
            folder.mkdir(parents=True)
        return folder

    def client_env(self, folder, **kwargs):
        configs = folder / ".matrix"
        configs.mkdir(exist_ok=True)
        blocked = f"http://127.0.0.1:{self.blocker.server_port}"
        env = {key: value for key, value in os.environ.items() if not key.lower().startswith(
            ("npm_config_", "pnpm_", "yarn_", "pip_", "goenv", "goproxy", "gosumdb", "goflags", "goauth",
             "maven_args", "maven_opts", "java_tool_options", "_java_options"))}
        env.update(CI="true", no_proxy="127.0.0.1,localhost", NO_PROXY="127.0.0.1,localhost",
                   XDG_CONFIG_HOME=str(configs / "config"), XDG_CACHE_HOME=str(configs / "cache"),
                   npm_config_userconfig=str(configs / "npmrc"), npm_config_globalconfig=str(configs / "npm-global"),
                   npm_config_cache=str(configs / "npm-cache"))
        for key in ("http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"):
            env[key] = blocked
        if self.corepack_home:
            env.update(COREPACK_HOME=str(self.corepack_home), COREPACK_ENABLE_NETWORK="0")
        env.update(kwargs)
        return env

    def validate(self, condition, detail):
        if not condition:
            self.failures.append(detail)

    def console(self):
        endpoint = self.pair("npm", "npm", hosted=True)
        hosted = self.repos["npm-hosted"]["endpointUrl"].rstrip("/") + "/"
        producer = self.workspace("npm-private-producer")
        producer_env = self.client_env(producer)
        token = self.api("POST", "/tokens", {"name": "matrix-npm-publish", "expiresInDays": 1})["plaintext"]
        Path(producer_env["npm_config_userconfig"]).write_text(
            hosted.split(":", 1)[1] + ":_authToken=${MATRIX_NPM_TOKEN}\n")
        producer_env["MATRIX_NPM_TOKEN"] = token
        (producer / "package.json").write_text(json.dumps({
            "name": "@arka-internal/ui-kit", "version": "1.0.0", "main": "index.js",
        }) + "\n")
        (producer / "index.js").write_text('module.exports = "arka-hosted";\n')
        check(logged(["npm", "publish", "--registry", hosted, "--access", "public"],
                     self.output / "npm-private-publish.log", cwd=producer, env=producer_env) == 0,
              "Private scoped publish failed")
        before = self.metrics("npm").get("upstream", 0)
        status, _, body = status_request(endpoint + "@arka-internal%2fmissing-pkg")
        upstream = self.metrics("npm").get("upstream", 0) - before
        (self.output / "npm-routing.json").write_text(json.dumps(
            {"http_status": status, "upstream": upstream, "body": body.decode(errors="replace")}, indent=2) + "\n")
        self.validate(status == 404 and upstream == 0, "Private scope routing did not return a local 404")
        source = self.source / "console"
        lock_hash = file_hash(source / "pnpm-lock.yaml")
        lock_text = (source / "pnpm-lock.yaml").read_text().split("\npackages:\n")[1].split("\nsnapshots:\n")[0]
        total = len(re.findall(r"^  \S.*:$", lock_text, re.M))
        print(f"Arka console lock contains {total} packages, SHA-256 {lock_hash}", flush=True)
        (self.output / "console-lock.json").write_text(json.dumps({"count": total, "sha256": lock_hash}) + "\n")
        for phase, copies in (("cold", 1), ("hot-single", 1), ("hot", 3), ("offline", 1)):
            if phase == "offline":
                self.block("npm")
            jobs = []
            for index in range(copies):
                folder = self.workspace(f"console-{phase}-{index}", source)
                env = self.client_env(folder)
                command = ["pnpm", "install", "--frozen-lockfile", "--registry", endpoint,
                           "--store-dir", str(folder / ".matrix" / "pnpm-store"),
                           "--reporter", "append-only"]
                jobs.append((str(index), command, folder, env))
            passed = self.phase("npm", f"console-{phase}", jobs, offline=phase == "offline")
            for _, _, folder, _ in jobs:
                self.validate(file_hash(folder / "pnpm-lock.yaml") == lock_hash, f"{folder.name}: lockfile changed")
            if passed and phase in {"cold", "offline"}:
                _, _, folder, env = jobs[0]
                for target in ("build", "test"):
                    code = logged(["pnpm", "run", target], self.output / f"console-{phase}-{target}.log",
                                  cwd=folder, env=env)
                    self.validate(code == 0, f"console {phase} {target} exited {code}")

        consumer = self.workspace("npm-private-consumer")
        (consumer / "package.json").write_text(json.dumps({
            "name": "private-consumer", "version": "1.0.0", "dependencies": {"@arka-internal/ui-kit": "1.0.0"},
        }) + "\n")
        env = self.client_env(consumer)
        self.phase("npm", "npm-private-offline", [("install", [
            "pnpm", "install", "--registry", endpoint, "--store-dir", str(consumer / ".matrix" / "pnpm-store"),
        ], consumer, env)], offline=True)
        code = logged(["node", "-e", 'if (require("@arka-internal/ui-kit") !== "arka-hosted") process.exit(1)'],
                      self.output / "npm-private-import.log", cwd=consumer, env=env)
        self.validate(code == 0, "Could not import the offline private scoped package")

    def npm_metadata(self, endpoint):
        evidence = []
        for package, version in {"typescript": "5.8.3", "react": "19.1.0", "react-dom": "19.1.0",
                                 "eslint": "9.26.0", "lodash": "4.17.21", "@babel/core": "7.27.1"}.items():
            for path in dict.fromkeys((package, package.replace("/", "%2f"))):
                forms = {}
                for accept in ("application/json", "application/vnd.npm.install-v1+json"):
                    status, headers, body = status_request(endpoint + path, headers={"Accept": accept})
                    dist = json.loads(body).get("versions", {}).get(version, {}).get("dist", {})
                    tarball = dist.get("tarball", "")
                    integrity = dist.get("integrity", "")
                    expected_tarball = endpoint + package + "/-/" + package.split("/")[-1] + "-" + version + ".tgz"
                    passed = (status == 200 and tarball == expected_tarball and integrity.startswith("sha512-")
                              and headers.get("Content-Type") == accept and "Accept" in headers.get("Vary", "")
                              and headers.get("Cache-Control") == "private, no-cache")
                    self.validate(passed, f"npm metadata {path} {accept}: HTTP {status}, dist={dist}")
                    etag = headers.get("ETag")
                    conditional, _, content = status_request(endpoint + path, method="HEAD",
                                                              headers={"Accept": accept, "If-None-Match": etag or ""})
                    self.validate(conditional == 304 and not content, f"npm metadata {path} {accept}: invalid ETag")
                    forms[accept] = (tarball, integrity, len(body), etag)
                    evidence.append({"path": path, "accept": accept, "version": version, "status": status,
                                     "type": headers.get("Content-Type"), "bytes": len(body), "tarball": tarball,
                                     "integrity": integrity, "cache_control": headers.get("Cache-Control"),
                                     "etag": etag, "conditional_status": conditional})
                full = forms["application/json"]
                short = forms["application/vnd.npm.install-v1+json"]
                self.validate(full[:2] == short[:2] and short[2] < full[2] and short[3] != full[3],
                              f"npm metadata representations disagree for {path}")
                if path == package and full[0]:
                    status, _, tarball = status_request(full[0])
                    digest = "sha512-" + base64.b64encode(hashlib.sha512(tarball).digest()).decode()
                    self.validate(status == 200 and digest == full[1], f"npm tarball integrity failed for {path}")
        (self.output / "npm-metadata.json").write_text(json.dumps(evidence, indent=2) + "\n")

    def npm_clients(self):
        dependencies = {
            "@babel/core": "7.27.1", "@babel/preset-env": "7.27.2", "@rollup/plugin-commonjs": "28.0.3",
            "@types/node": "22.15.3", "@types/react": "19.1.2", "@types/react-dom": "19.1.3",
            "@vitejs/plugin-react": "4.4.1", "eslint": "9.26.0", "eslint-plugin-react": "7.37.5",
            "jest": "29.7.0", "jsdom": "26.1.0", "lodash": "4.17.21", "react": "19.1.0",
            "react-dom": "19.1.0", "typescript": "5.8.3", "vite": "6.3.5", "webpack": "5.99.8",
        }
        fixture = self.workspace("npm-lock-source")
        (fixture / "package.json").write_text(json.dumps({
            "name": "arka-frontend-ecosystem", "version": "1.0.0", "private": True, "dependencies": dependencies,
        }, indent=2) + "\n")
        seed_endpoint = self.pair("npm", "npm-seed", cooldown=1440)
        npm_endpoint = self.pair("npm", "npm-ci", cooldown=1440)
        yarn_endpoint = self.pair("npm", "npm-yarn", cooldown=1440)
        yarn = ["corepack", "yarn@1.22.22"] if shutil.which("corepack") else ["yarn"]
        if yarn[0] == "corepack":
            self.corepack_home = self.output / "corepack"
            env = os.environ | {"COREPACK_HOME": str(self.corepack_home), "COREPACK_ENABLE_NETWORK": "1"}
            check(logged([*yarn, "--version"], self.output / "yarn-client-prepare.log", env=env) == 0,
                  "Corepack could not provision Yarn Classic")
        else:
            check(call([*yarn, "--version"]).startswith("1."), "Yarn Classic 1.x is required")
        seed_env = self.client_env(fixture)
        check(logged(["npm", "install", "--package-lock-only", "--no-audit", "--no-fund", "--registry", seed_endpoint],
                     self.output / "npm-lock-generate.log", cwd=fixture, env=seed_env) == 0, "npm lock generation failed")
        npm_lock = fixture / "package-lock.json"
        npm_packages = json.loads(npm_lock.read_text())["packages"]
        for key, package in npm_packages.items():
            if not key:
                continue
            check(package["resolved"].startswith(seed_endpoint), f"npm lock leaks registry for {key}")
            package["resolved"] = package["resolved"].replace(seed_endpoint, npm_endpoint, 1)
        npm_lock.write_text(json.dumps(json.loads(npm_lock.read_text()) | {"packages": npm_packages}, indent=2) + "\n")
        self.npm_lock_matrix("npm-ci", npm_endpoint, fixture, "package-lock.json", len(npm_packages) - 1,
                             ["npm", "ci", "--no-audit", "--no-fund", "--loglevel", "http"])
        self.npm_metadata(seed_endpoint)

        # Yarn Classic will otherwise use npm's lockfile to pin the dependency graph.
        npm_lock.unlink()
        check(logged([*yarn, "install", "--registry", seed_endpoint, "--non-interactive", "--ignore-scripts",
                      "--cache-folder", str(fixture / ".matrix" / "yarn-seed-cache")],
                     self.output / "yarn-lock-generate.log", cwd=fixture, env=seed_env) == 0, "Yarn lock generation failed")
        yarn_lock = fixture / "yarn.lock"
        lock_text = yarn_lock.read_text()
        resolved = set(re.findall(r'^  resolved "([^"]+)"', lock_text, re.M))
        check(resolved and all(url.startswith(seed_endpoint) for url in resolved), "Yarn lock leaks a registry")
        yarn_lock.write_text(lock_text.replace(seed_endpoint, yarn_endpoint))
        self.npm_lock_matrix("npm-yarn", yarn_endpoint, fixture, "yarn.lock", len(resolved),
                             [*yarn, "install", "--frozen-lockfile", "--non-interactive"])

    def npm_lock_matrix(self, prefix, endpoint, fixture, lock, count, install):
        lock_hash = file_hash(fixture / lock)
        check(count >= 300, f"{prefix}: only {count} locked packages")
        (self.output / f"{prefix}-lock.json").write_text(json.dumps({"count": count, "sha256": lock_hash}) + "\n")
        baseline = None
        smoke = """
const req = require('node:module').createRequire(require.resolve('vite/package.json'));
if (!req('esbuild').transformSync('let x: number = 1', {loader: 'ts'}).code ||
    !req('rollup').VERSION || require('react').version !== require('react-dom').version ||
    !require('@babel/core').version || !require('typescript').version || !require('eslint').ESLint ||
    require('lodash').sum([1, 2]) !== 3) process.exit(1);
"""
        for phase, copies in (("cold", 1), ("hot", 2), ("offline", 1)):
            if phase == "offline":
                self.block(prefix)
            jobs = []
            for index in range(copies):
                folder = self.workspace(f"{prefix}-{phase}-{index}")
                for file in ("package.json", lock):
                    shutil.copy2(fixture / file, folder)
                command = [*install, "--registry", endpoint]
                if lock == "yarn.lock":
                    command.extend(["--cache-folder", str(folder / ".matrix" / "yarn-cache")])
                jobs.append((str(index), command, folder, self.client_env(folder)))
            passed = self.phase("npm", f"{prefix}-{phase}", jobs, offline=phase == "offline")
            for label, _, folder, env in jobs:
                self.validate(file_hash(folder / lock) == lock_hash, f"{folder.name}: {lock} changed")
                if passed:
                    installed = list(self.installed_npm(folder / "node_modules"))
                    (self.output / f"{folder.name}-installed.json").write_text(
                        json.dumps({"count": len(installed), "packages": sorted(installed)}, indent=2) + "\n")
                    if baseline is None:
                        baseline = sorted(installed)
                    self.validate(len(installed) >= 300 and sorted(installed) == baseline,
                                  f"{folder.name}: installed npm graph differs from cold baseline")
                    name = f"{prefix}-{phase}-{label}-smoke.log"
                    self.validate(logged(["node", "-e", smoke], self.output / name, cwd=folder, env=env) == 0,
                                  f"{folder.name}: npm platform binary or JS smoke test failed")

    def installed_npm(self, directory):
        if not directory.is_dir():
            return
        for child in directory.iterdir():
            if child.name.startswith("@"):
                yield from self.installed_npm(child)
            elif (child / "package.json").is_file():
                manifest = json.loads((child / "package.json").read_text())
                yield manifest["name"] + "@" + manifest["version"]
                yield from self.installed_npm(child / "node_modules")

    def go(self):
        endpoint = self.pair("go", "go")
        # Some Go launchers auto-select the correct release using the host module cache.
        # Invoke that toolchain directly so this step cannot use the fresh test module cache.
        go_root = Path(call(["go", "env", "GOROOT"], cwd=ROOT))
        go = str(go_root / "bin" / "go")
        go_mod_hash = file_hash(self.source / "go.mod")
        original_sums = set((self.source / "go.sum").read_text().splitlines())
        final_sums = None
        for phase in ("cold", "hot", "offline"):
            if phase == "offline":
                self.block("go")
            folder = self.workspace(f"go-{phase}", self.source)
            env = self.client_env(folder, GOPROXY=endpoint, GOTOOLCHAIN="local", GOROOT=str(go_root),
                                  GOSUMDB="sum.golang.org", GOPATH=str(folder / ".matrix" / "gopath"),
                                  GOMODCACHE=str(folder / ".matrix" / "modules"),
                                  GOENV="off", GOWORK="off", GOPRIVATE="", GONOPROXY="", GONOSUMDB="")
            name = f"go-{phase}"
            passed = self.phase("go", name, [("download", [go, "mod", "download", "-json", "all"], folder, env)],
                                offline=phase == "offline")
            downloads = (self.output / f"{name}-download.log").read_text()
            count = len(re.findall(r'^\s+"Zip": ', downloads, re.M))
            if passed:
                self.validate(count > 0, f"{name}: no downloaded modules")
                self.phase("go", f"{name}-build",
                           [("build", [go, "build", "-mod=readonly", "-o", str(folder / "arka"), "./cmd/arka"],
                             folder, env)], offline=phase == "offline")
            sums = set((folder / "go.sum").read_text().splitlines())
            (self.output / f"{name}-count.json").write_text(json.dumps({
                "downloaded_modules": count, "added_checksums": len(sums - original_sums),
                "go_sum_sha256": file_hash(folder / "go.sum"),
            }) + "\n")
            self.validate(file_hash(folder / "go.mod") == go_mod_hash, f"{name}: go.mod changed")
            self.validate(original_sums <= sums, f"{name}: a checked-in checksum was changed or removed")
            if passed:
                if final_sums is None:
                    final_sums = sums
                self.validate(sums == final_sums, f"{name}: verified checksum set differs from cold baseline")
        self.go_offline_tile(endpoint)

    def go_offline_tile(self, endpoint):
        # Select a hash tile from the Go client's authenticated on-disk cache,
        # then request a shorter prefix the measured clients did not cache.
        base = Path(".matrix/modules/cache/download/sumdb")
        caches = [self.output / "clients" / f"go-{phase}" / base for phase in ("cold", "hot", "offline")]
        pattern = re.compile(r"^(sum\.golang\.org/tile/(\d+)/\d+/(?:x\d{3}/)*\d{3})(?:\.p/(\d+))?$")
        for folder in caches[:2]:
            for tile in sorted(folder.rglob("*"), key=lambda p: (not p.parent.name.endswith(".p"), p)):
                match = pattern.match(tile.relative_to(folder).as_posix())
                if not match or not tile.is_file():
                    continue
                path, height, width = match.groups()
                count = int(width) if width else 1 << int(height)
                data = tile.read_bytes()
                if count < 2 or len(data) != count * 32:
                    continue
                shorter = f"{path}.p/{count - 1}"
                if any((cache / shorter).is_file() for cache in caches):
                    continue
                before = self.metrics("go").get("upstream", 0)
                status, _, body = status_request(endpoint + "sumdb/" + shorter)
                upstream = self.metrics("go").get("upstream", 0) - before
                matches = body == data[:-32]
                (self.output / "go-offline-hash-tile.json").write_text(json.dumps({
                    "source": tile.relative_to(folder).as_posix(), "request": shorter, "status": status,
                    "bytes": len(body), "matches_cached_prefix": matches, "upstream": upstream,
                }, indent=2) + "\n")
                self.validate(status == 200 and matches and upstream == 0, "Go offline hash tile prefix failed")
                return
        self.failures.append("Go offline hash tile probe could not select a cached wider tile")

    def pypi(self):
        endpoint = self.pair("pypi", "pypi") + "simple/"
        interpreter = os.environ.get("ARKA_REAL_PYTHON") or shutil.which("python3.12") or "python3"
        requirements = (
            "fastapi==0.115.12", "pydantic==2.11.4", "uvicorn[standard]==0.34.2", "httpx==0.28.1",
            "pytest==8.3.5", "pytest-cov==6.1.1", "requests==2.32.3", "rich==14.0.0", "SQLAlchemy==2.0.40",
            "alembic==1.15.2", "boto3==1.38.12", "beautifulsoup4==4.13.4", "Jinja2==3.1.6", "docopt==0.6.2",
        )
        baseline = None
        for phase in ("cold", "hot", "offline"):
            if phase == "offline":
                self.block("pypi")
            folder = self.workspace(f"pypi-{phase}")
            env = self.client_env(folder, PIP_CONFIG_FILE=os.devnull)
            check(logged([interpreter, "-m", "venv", "venv"],
                         self.output / f"pypi-{phase}-venv.log", cwd=folder, env=env) == 0, "Python venv setup failed")
            python = str(folder / "venv" / "bin" / "python")
            (folder / "requirements.txt").write_text("\n".join(requirements) + "\n")
            manifest = self.output / f"pypi-{phase}-install.json"
            passed = self.phase("pypi", f"pypi-{phase}", [("install", [
                python, "-m", "pip", "install", "--index-url", endpoint, "--no-cache-dir",
                "--disable-pip-version-check", "--report", str(manifest), "-r", "requirements.txt",
            ], folder, env)], offline=phase == "offline")
            if passed:
                entries = json.loads(manifest.read_text())["install"]
                installed = {p["metadata"]["name"]: p["metadata"]["version"] for p in entries}
                self.validate(len(installed) >= 30, f"PyPI {phase}: only {len(installed)} packages installed")
                origins = [p["download_info"]["url"] for p in entries]
                self.validate(all(url.startswith(endpoint.removesuffix("simple/")) for url in origins),
                              f"PyPI {phase}: a client URL bypassed the registry")
                self.validate(any(url.split("?", 1)[0].endswith((".tar.gz", ".zip")) for url in origins),
                              f"PyPI {phase}: no sdist was downloaded")
                if baseline is None:
                    baseline = installed
                self.validate(baseline == installed, f"PyPI {phase}: installed versions differ from cold baseline")
                self.validate(logged([python, "-m", "pip", "check", "--disable-pip-version-check"],
                                     self.output / f"pypi-{phase}-check.log", cwd=folder, env=env) == 0,
                              f"PyPI {phase}: pip check failed")
                (self.output / f"pypi-{phase}-count.json").write_text(json.dumps({"installed": len(installed)}) + "\n")

    def maven(self):
        endpoint = self.pair("maven", "maven")
        fixture = self.workspace("maven-source")
        (fixture / "pom.xml").write_text("""<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent>
    <groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-parent</artifactId>
    <version>3.4.5</version><relativePath/>
  </parent>
  <groupId>org.arka.matrix</groupId><artifactId>spring-registry-check</artifactId><version>1.0.0</version>
  <dependencies>
    <dependency><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-web</artifactId></dependency>
    <dependency><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-test</artifactId><scope>test</scope></dependency>
    <dependency><groupId>com.fasterxml.jackson.datatype</groupId><artifactId>jackson-datatype-jsr310</artifactId></dependency>
  </dependencies>
</project>
""")
        tests = fixture / "src" / "test" / "java" / "org" / "arka" / "matrix"
        tests.mkdir(parents=True)
        (tests / "RegistryTest.java").write_text("""package org.arka.matrix;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule;
import java.time.LocalDate;
import org.junit.jupiter.api.Test;
import org.springframework.boot.SpringBootVersion;
import static org.junit.jupiter.api.Assertions.assertEquals;

class RegistryTest {
    @Test void resolvesSpringAndJackson() throws Exception {
        assertEquals("3.4.5", SpringBootVersion.getVersion());
        var mapper = new ObjectMapper().registerModule(new JavaTimeModule());
        assertEquals(LocalDate.of(2025, 5, 1), mapper.readValue("\\"2025-05-01\\"", LocalDate.class));
    }
}
""")
        settings = self.output / "maven-settings.xml"
        settings.write_text(f'<settings><mirrors><mirror><id>arka</id><mirrorOf>*</mirrorOf>'
                            f'<url>{endpoint}</url></mirror></mirrors></settings>\n')
        baseline = None
        for phase in ("cold", "hot", "offline"):
            if phase == "offline":
                self.block("maven")
            folder = self.workspace(f"maven-{phase}", fixture)
            local = folder / ".matrix" / "repository"
            env = self.client_env(folder)
            port = self.blocker.server_port
            command = ["mvn", "-B", "-ntp", "-s", str(settings), "-gs", str(settings),
                       "-Dhttp.proxyHost=127.0.0.1", f"-Dhttp.proxyPort={port}",
                       "-Dhttps.proxyHost=127.0.0.1", f"-Dhttps.proxyPort={port}",
                       "-Dhttp.nonProxyHosts=127.0.0.1|localhost",
                       f"-Dmaven.repo.local={local}"]
            offline = phase == "offline"
            for target in ("dependency:go-offline", "test"):
                label = "prefetch" if target == "dependency:go-offline" else target
                self.phase("maven", f"maven-{phase}-{label}", [(label, [*command, target], folder, env)],
                           offline=offline)
            artifacts = {str(file.relative_to(local)) for ext in (".pom", ".jar") for file in local.rglob(f"*{ext}")}
            if baseline is None:
                baseline = artifacts
            self.validate(len(artifacts) >= 30 and artifacts == baseline, f"Maven {phase}: incomplete artifact set")
            self.validate((folder / "target" / "surefire-reports" / "TEST-org.arka.matrix.RegistryTest.xml").exists(),
                          f"Maven {phase}: JUnit test report absent")
            counts = {ext: sum(p.endswith(ext) for p in artifacts) for ext in (".pom", ".jar")}
            (self.output / f"maven-{phase}-count.json").write_text(json.dumps(counts) + "\n")


def main():
    parser = argparse.ArgumentParser(prog="verify-real-projects.sh", description=__doc__)
    parser.add_argument("--ecosystems", default="npm,go,pypi,maven", help="comma-separated ecosystem names")
    parser.add_argument("--output", type=Path, help="directory for retained evidence, defaults to a new temp directory")
    parser.add_argument("--arka-bin", type=Path, help="test a precompiled binary instead of compiling the checkout")
    parser.epilog = ("Override origins with ARKA_REAL_{NPM,GO,PYPI,MAVEN}_UPSTREAM, configure an optional "
                     "ARKA_REAL_UPSTREAM_PROXY for Arka, or select pip's Python with ARKA_REAL_PYTHON (3.12 preferred).")
    args = parser.parse_args()
    ecosystems = list(dict.fromkeys(args.ecosystems.split(",")))
    if any(fmt not in UPSTREAMS for fmt in ecosystems):
        parser.error("--ecosystems must contain npm, go, pypi or maven")
    output = args.output.resolve() if args.output else Path(tempfile.mkdtemp(prefix="arka-real-projects."))
    if output.exists() and any(output.iterdir()):
        parser.error("--output must be a new or empty directory")
    matrix = Matrix(output, args.arka_bin.resolve() if args.arka_bin else None, {
        fmt: os.environ.get(f"ARKA_REAL_{fmt.upper()}_UPSTREAM", upstream) for fmt, upstream in UPSTREAMS.items()
    })
    print(f"Evidence: {output}", flush=True)
    try:
        matrix.start()
        cases = {"npm": ("console", "npm_clients"), "go": ("go",), "pypi": ("pypi",), "maven": ("maven",)}
        for case in (case for ecosystem in ecosystems for case in cases[ecosystem]):
            try:
                getattr(matrix, case)()
            except Exception as exc:
                matrix.failures.append(f"{case}: {exc}")
    except Exception as exc:
        matrix.failures.append(str(exc))
    finally:
        try:
            matrix.cleanup()
        except Exception as exc:
            matrix.failures.append(f"cleanup: {exc}")
        if matrix.attempts:
            matrix.failures.append(f"Clients attempted {len(matrix.attempts)} direct upstream connections")
        (output / "result.json").write_text(json.dumps({"failures": matrix.failures}, indent=2) + "\n")
    for failure in matrix.failures:
        print(f"FAIL {failure}", flush=True)
    return int(bool(matrix.failures))


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, lambda *_: signal.raise_signal(signal.SIGINT))
    raise SystemExit(main())
