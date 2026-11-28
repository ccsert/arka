"""Black-box fixtures, fault-forwarder and assertions for a live Nexus cutover."""

import base64
from collections import Counter
import concurrent.futures
import gzip
import hashlib
import http.client
import io
import json
import os
from pathlib import Path
import random
import re
import subprocess
import sys
import tarfile
import threading
import time
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, quote, unquote, urlencode, urlsplit
import uuid
import xml.etree.ElementTree as ET
import zipfile


REST = "/service/rest/v1"
API = "/api/v1"
ADMIN = "admin"
NEXUS_PASSWORD = "live-nexus-password"
ARKA_PASSWORD = "live-arka-password"
USER_PASSWORD = "live-account-password"
MIGRATION_ORIGIN = "http://forwarder:8082"
PAYLOAD_REPOS = ("maven-releases", "maven-snapshots", "npm-hosted", "pypi-hosted", "raw-hosted")
PROXY_REPOS = ("live-allow-proxy", "live-block-proxy")
POLICIES = {"maven-releases": "ALLOW_ONCE", "maven-snapshots": "ALLOW",
            "npm-hosted": "ALLOW", "pypi-hosted": "DENY", "raw-hosted": "ALLOW"}
USERS = {"dev-alice": "live-public-parent", "release-bot": "live-raw-writers",
         "readonly-bob": "live-manual-role"}
FAULT_PATHS = tuple(f"bulk/shard-00/nested/asset-{i:04d}.bin" for i in (0, 50, 100))
RAW_ASSETS = 1700
WORKERS = 12


def ensure(condition, message):
    if not condition:
        raise AssertionError(message)


def dump(path, value):
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n")


def trace(message):
    print(message, flush=True)


def compose(evidence, *args):
    return ["docker", "compose", "-p", os.environ["LIVE_COMPOSE_PROJECT"],
            "-f", str(evidence / "compose.yaml"), *args]


class Forwarder(BaseHTTPRequestHandler):
    """Pass through real responses and count exactly which download bodies move."""

    protocol_version = "HTTP/1.1"
    evidence = Path("/evidence")
    control = Path("/tmp/live-forwarder-control.json")
    lock = threading.Lock()
    unroutable_headers = {
        "connection", "transfer-encoding", "keep-alive", "upgrade", "proxy-connection",
        "te", "trailer", "proxy-authenticate", "proxy-authorization",
    }

    def do_GET(self):
        self.forward()

    def do_HEAD(self):
        self.forward()

    def log_message(self, *_args):
        pass

    def forward(self):
        config = json.loads(self.control.read_text()) if self.control.exists() else {"phase": "setup", "faults": []}
        phase = config["phase"]
        path = urlsplit(self.path).path
        upstream = http.client.HTTPConnection("nexus", 8081, timeout=120)
        status, sent = 502, 0
        try:
            if unquote(path) in config["faults"]:
                self.send_response_only(502)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            headers = {k: v for k, v in self.headers.items() if k.lower() not in self.unroutable_headers}
            upstream.request(self.command, self.path, headers=headers)
            response = upstream.getresponse()
            status = response.status
            self.send_response_only(status)
            for key, value in response.getheaders():
                if key.lower() not in self.unroutable_headers:
                    self.send_header(key, value)
            length = response.getheader("Content-Length")
            if length is None and self.command != "HEAD" and status not in (204, 304):
                self.send_header("Connection", "close")
                self.close_connection = True
            self.end_headers()
            if self.command != "HEAD":
                while chunk := response.read(65536):
                    self.wfile.write(chunk)
                    sent += len(chunk)
        except (OSError, http.client.HTTPException) as error:
            self.close_connection = True
            trace(f"forward {self.path}: {error}")
        finally:
            upstream.close()
            with self.lock, self.evidence.joinpath("forward.jsonl").open("a") as logfile:
                logfile.write(json.dumps([phase, self.command, self.path, status, sent]) + "\n")


class HTTP:
    def __init__(self, base, username=ADMIN, password=NEXUS_PASSWORD, token=None):
        self.base = base
        self.headers = {}
        if token:
            self.headers["Authorization"] = f"Bearer {token}"
        elif username is not None:
            self.headers["Authorization"] = "Basic " + base64.b64encode(f"{username}:{password}".encode()).decode()

    def request(self, method, path, *, data=None, content_type=None, expect=(200,), headers=None):
        endpoint = urlsplit(path if path.startswith("http") else self.base + path)
        ensure(endpoint.netloc == urlsplit(self.base).netloc, f"unexpected destination: {endpoint.netloc}")
        connection = http.client.HTTPConnection(endpoint.netloc, timeout=120)
        request_headers = {**self.headers, **(headers or {})}
        if isinstance(data, (dict, list)):
            data, content_type = json.dumps(data).encode(), "application/json"
        if content_type:
            request_headers["Content-Type"] = content_type
        request_path = endpoint.path + ("?" + endpoint.query if endpoint.query else "")
        try:
            connection.request(method, request_path, body=data, headers=request_headers)
            response = connection.getresponse()
            body = response.read()
            ensure(expect is None or response.status in expect,
                   f"{method} {request_path}: expected {expect}, got {response.status}: {body[:2500]!r}")
            return response.status, dict(response.getheaders()), body
        finally:
            connection.close()

    def json(self, method, path, **options):
        return json.loads(self.request(method, path, **options)[2])

    def put(self, path, data, content_type="application/octet-stream"):
        return self.request("PUT", path, data=data, content_type=content_type, expect=(200, 201, 204))

    def multipart(self, path, fields, expect=(204,), headers=None):
        boundary = "nexus-live-" + uuid.uuid4().hex
        data = io.BytesIO()
        for name, field in fields.items():
            data.write(f"--{boundary}\r\nContent-Disposition: form-data; name=\"{name}\"".encode())
            if isinstance(field, tuple):
                filename, contents = field
                data.write(f"; filename=\"{filename}\"\r\nContent-Type: application/octet-stream\r\n\r\n".encode())
                data.write(contents)
            else:
                data.write(b"\r\n\r\n" + str(field).encode())
            data.write(b"\r\n")
        data.write(f"--{boundary}--\r\n".encode())
        return self.request("POST", path, data=data.getvalue(),
                            content_type=f"multipart/form-data; boundary={boundary}", expect=expect, headers=headers)


def wait_until(description, function, timeout=420):
    end = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < end:
        try:
            if value := function():
                return value
        except (OSError, http.client.HTTPException) as error:
            last_error = error
        time.sleep(0.5)
    raise RuntimeError(f"timed out waiting for {description}: {last_error}")


def parallel(fn, values):
    with concurrent.futures.ThreadPoolExecutor(max_workers=WORKERS) as executor:
        return list(executor.map(fn, values))


def archive_zip(entries):
    body = io.BytesIO()
    with zipfile.ZipFile(body, "w", zipfile.ZIP_DEFLATED) as archive:
        for path, data in entries.items():
            archive.writestr(zipfile.ZipInfo(path, (2025, 1, 1, 0, 0, 0)), data,
                             compress_type=zipfile.ZIP_DEFLATED)
    return body.getvalue()


def archive_tar(entries):
    body = io.BytesIO()
    with gzip.GzipFile(fileobj=body, mode="wb", mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for path, data in entries.items():
                info = tarfile.TarInfo(path)
                info.size = len(data)
                archive.addfile(info, io.BytesIO(data))
    return body.getvalue()


def maven_fixture(group, name, version):
    pom = (f'<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>'
           f"<groupId>{group}</groupId><artifactId>{name}</artifactId><version>{version}</version>"
           "<packaging>jar</packaging></project>\n").encode()
    jar = archive_zip({"META-INF/MANIFEST.MF": b"Manifest-Version: 1.0\r\n\r\n",
                       f"META-INF/maven/{group}/{name}/pom.xml": pom,
                       "artifact.properties": f"group={group}\nname={name}\nversion={version}\n".encode()})
    return pom, jar


def upload_maven_artifact_metadata(nexus, repo, group, name, version):
    timestamp = "20250123010103"
    release = f"<release>{version}</release>" if not version.endswith("-SNAPSHOT") else ""
    xml = (f"<metadata><groupId>{group}</groupId><artifactId>{name}</artifactId>"
           f"<versioning><latest>{version}</latest>{release}<versions><version>{version}</version>"
           f"</versions><lastUpdated>{timestamp}</lastUpdated></versioning></metadata>").encode()
    metadata = repository_path(repo, f"{group.replace('.', '/')}/{name}/maven-metadata.xml")
    nexus.put(metadata, xml, "application/xml")
    for checksum in ("md5", "sha1", "sha256"):
        nexus.put(f"{metadata}.{checksum}", hashlib.new(checksum, xml).hexdigest().encode(), "text/plain")


def python_fixture(name, version):
    dist = name.replace("-", "_")
    root = f"{dist}-{version}"
    dist_info = f"{root}.dist-info"
    metadata = f"Metadata-Version: 2.1\nName: {name}\nVersion: {version}\n".encode()
    module = f'__version__ = "{version}"\n'.encode()
    entries = {f"{dist}/__init__.py": module, f"{dist_info}/METADATA": metadata,
               f"{dist_info}/WHEEL": b"Wheel-Version: 1.0\nGenerator: arka-live\nRoot-Is-Purelib: true\nTag: py3-none-any\n"}
    record = []
    for path, data in entries.items():
        digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).rstrip(b"=").decode()
        record.append(f"{path},sha256={digest},{len(data)}\n")
    entries[f"{dist_info}/RECORD"] = ("".join(record) + f"{dist_info}/RECORD,,\n").encode()
    yield f"{root}-py3-none-any.whl", archive_zip(entries)
    yield f"{name}-{version}.tar.gz", archive_tar({
        f"{name}-{version}/PKG-INFO": metadata,
        f"{name}-{version}/{dist}/__init__.py": module,
        f"{name}-{version}/pyproject.toml": (
            f'[build-system]\nrequires = ["setuptools"]\nbuild-backend = "setuptools.build_meta"\n'
            f'[project]\nname = "{name}"\nversion = "{version}"\n'
        ).encode(),
    })


def repository_path(repo, path=""):
    return f"/repository/{repo}/" + quote(path, safe="/@")


def init_nexus(nexus, evidence):
    anonymous = HTTP(nexus.base, username=None)
    _, headers, _ = wait_until("Nexus status", lambda: (
        reply if (reply := anonymous.request("GET", REST + "/status", expect=None))[0] == 200 else None))
    trace(f"Nexus ready: {headers.get('Server')}")
    ensure("3.76.1-01" in headers.get("Server", ""), f"wrong running Nexus: {headers}")
    dump(evidence / "nexus-status-headers.json", headers)
    cmd = compose(evidence, "exec", "-T", "nexus", "cat", "/nexus-data/admin.password")
    initial = subprocess.check_output(cmd, text=True).strip()
    HTTP(nexus.base, password=initial).request("PUT", REST + "/security/users/admin/change-password",
                                             data=NEXUS_PASSWORD.encode(), content_type="text/plain", expect=(204,))
    nexus.request("PUT", REST + "/security/anonymous", expect=(200, 204), data={
        "enabled": False, "userId": "anonymous", "realmName": "NexusAuthorizingRealm",
    })
    for repo in nexus.json("GET", REST + "/repositories"):
        if repo["name"] not in PAYLOAD_REPOS:
            nexus.request("DELETE", REST + "/repositories/" + repo["name"], expect=(204,))
    for fmt, repo in (("npm", "npm-hosted"), ("pypi", "pypi-hosted"), ("raw", "raw-hosted")):
        nexus.request("POST", f"{REST}/repositories/{fmt}/hosted", expect=(201,), data={
            "name": repo, "online": True,
            "storage": {"blobStoreName": "default", "strictContentTypeValidation": fmt != "raw", "writePolicy": "ALLOW"},
        })
    status, _, swagger = nexus.request("GET", "/service/rest/swagger.json", expect=None)
    if status == 200:
        (evidence / "nexus-swagger.json").write_bytes(swagger)


def set_policy(nexus, repo, policy):
    fmt = repo.split("-")[0]
    path = f"{REST}/repositories/{fmt}/hosted/{repo}"
    settings = nexus.json("GET", path)
    config = {k: settings[k] for k in ("name", "online", "storage", "cleanup", "maven", "component")
              if k in settings and settings[k] is not None}
    config["storage"]["writePolicy"] = policy
    nexus.request("PUT", path, data=config, expect=(204,))
    ensured = nexus.json("GET", path)
    ensure(ensured["storage"]["writePolicy"] == policy, f"Nexus did not set {policy} on {repo}")
    return ensured


def setup_governance(nexus, evidence):
    manual_expression = 'format == "maven2" and path =~ "/com/acme/(private|internal)/.*"'
    for name, expression in (
        ("live-public", 'format == "maven2" and path =^ "/com/acme/public/"'),
        ("live-manual", manual_expression),
    ):
        nexus.request("POST", REST + "/security/content-selectors", expect=(204,),
                      data={"name": name, "description": name, "expression": expression})
    for name in ("live-public", "live-manual"):
        nexus.request("POST", REST + "/security/privileges/repository-content-selector", expect=(201, 204),
                      data={"name": name + "-read", "description": name, "format": "maven2",
                            "repository": "maven-releases", "contentSelector": name, "actions": ["BROWSE", "READ"]})
    nexus.request("POST", REST + "/security/privileges/repository-view", expect=(201, 204),
                  data={"name": "live-raw-write", "description": "Raw CI writer", "format": "raw",
                        "repository": "raw-hosted", "actions": ["BROWSE", "READ", "ADD", "EDIT", "DELETE"]})
    for role, privileges, roles in (
        ("live-public-leaf", ["live-public-read"], []),
        ("live-public-parent", [], ["live-public-leaf"]),
        ("live-manual-role", ["live-manual-read"], []),
        ("live-raw-writers", ["live-raw-write"], []),
    ):
        nexus.request("POST", REST + "/security/roles", expect=(200, 201), data={
            "id": role, "name": role, "description": role, "privileges": privileges, "roles": roles,
        })
    for username, role in USERS.items():
        nexus.request("POST", REST + "/security/users", expect=(200, 201), data={
            "userId": username, "firstName": username, "lastName": "Fixture",
            "emailAddress": f"{username}@example.test", "password": USER_PASSWORD, "status": "active",
            "roles": [role],
        })
    for repo, mode, pattern in zip(PROXY_REPOS, ("ALLOW", "BLOCK"), ("/public/.*", "/restricted/.*")):
        rule = repo.removesuffix("-proxy") + "-rule"
        nexus.request("POST", REST + "/routing-rules", expect=(204,), data={
            "name": rule, "description": rule, "mode": mode, "matchers": [pattern],
        })
        nexus.request("POST", REST + "/repositories/raw/proxy", expect=(201,), data={
            "name": repo, "online": True, "routingRule": rule,
            "storage": {"blobStoreName": "default", "strictContentTypeValidation": True},
            "proxy": {"remoteUrl": "http://nexus:8081/repository/raw-hosted/", "contentMaxAge": 1440,
                      "metadataMaxAge": 1440},
            "negativeCache": {"enabled": True, "timeToLive": 1440},
            "httpClient": {"blocked": False, "autoBlock": False},
        })
    source_governance = {}
    for path in ("repositories", "repositorySettings", "repositories/maven-releases",
                 "repositories/raw/proxy/live-allow-proxy", "repositories/raw/proxy/live-block-proxy",
                 "security/privileges", "security/roles", "security/users?source=default",
                 "security/user-sources", "security/realms/active", "security/anonymous",
                 "security/content-selectors", "routing-rules"):
        code, _, body = nexus.request("GET", f"{REST}/{path}", expect=None)
        source_governance[path] = {"status": code, "body": json.loads(body) if code == 200 else body.decode()}
    dump(evidence / "nexus-governance.json", source_governance)


def upload_raw(nexus, i):
    path = f"bulk/shard-{i % 50:02d}/nested/asset-{i:04d}.bin"
    nexus.put(repository_path("raw-hosted", path), random.Random(i).randbytes(49152 + i % 1024))
    return path


def seed(nexus):
    def release(i):
        group = f"com.acme.{'public' if i % 2 == 0 else 'private'}.group{i % 10}"
        name, version = f"live-{i // 10:02d}", f"1.0.{i % 7}"
        pom, jar = maven_fixture(group, name, version)
        directory = f"{group.replace('.', '/')}/{name}/{version}/{name}-{version}"
        for extension, data in (("pom", pom), ("jar", jar)):
            path = repository_path("maven-releases", f"{directory}.{extension}")
            nexus.put(path, data)
            nexus.put(path + ".sha1", hashlib.sha1(data).hexdigest().encode(), "text/plain")
        upload_maven_artifact_metadata(nexus, "maven-releases", group, name, version)
        return f"{directory}.jar"

    release_paths = parallel(release, range(160))
    trace("Maven releases uploaded")

    def snapshot(i):
        group, name, version = f"com.acme.snap{i % 4}", f"snapshot-{i:02d}", "1.0.0-SNAPSHOT"
        directory = f"{group.replace('.', '/')}/{name}/{version}"
        metadata = ""
        for build in range(1, 4):
            timestamp = f"20250123.01010{build}"
            resolved = f"1.0.0-{timestamp}-{build}"
            stamp = timestamp.replace(".", "")
            pom, jar = maven_fixture(group, name, version)
            for extension, data in (("pom", pom), ("jar", jar)):
                path = repository_path("maven-snapshots", f"{directory}/{name}-{resolved}.{extension}")
                nexus.put(path, data)
            versions = "".join(
                f"<snapshotVersion><extension>{ext}</extension><value>{resolved}</value><updated>{stamp}</updated></snapshotVersion>"
                for ext in ("jar", "pom")
            )
            metadata = (f"<metadata><groupId>{group}</groupId><artifactId>{name}</artifactId>"
                        f"<version>{version}</version><versioning><snapshot><timestamp>{timestamp}</timestamp>"
                        f"<buildNumber>{build}</buildNumber></snapshot><lastUpdated>{stamp}</lastUpdated>"
                        f"<snapshotVersions>{versions}</snapshotVersions></versioning></metadata>")
            nexus.put(repository_path("maven-snapshots", f"{directory}/maven-metadata.xml"), metadata.encode(),
                      "application/xml")
        upload_maven_artifact_metadata(nexus, "maven-snapshots", group, name, version)
        return f"{directory}/{name}-{resolved}.jar"

    snapshot_paths = parallel(snapshot, range(8))
    trace("Maven snapshots uploaded")

    def npm_package(i):
        leaf = f"live-package-{i:02d}" if i % 2 == 0 else f"scoped-{i:02d}"
        name = leaf if i % 2 == 0 else f"@acme/{leaf}"
        for patch in range(10):
            version = f"1.0.{patch}"
            package = {"name": name, "version": version, "main": "index.js"}
            filename = f"{leaf}-{version}.tgz"
            tarball = archive_tar({"package/package.json": json.dumps(package).encode(),
                                   "package/index.js": f"module.exports = '{name}@{version}';\n".encode()})
            nexus.multipart(REST + "/components?repository=npm-hosted",
                            {"npm.asset": (filename, tarball)},
                            headers={"Host": urlsplit(MIGRATION_ORIGIN).netloc})
        return name

    package_names = parallel(npm_package, range(16))
    trace("npm packages uploaded")

    def python_package(i):
        name = f"arka-live-pkg-{i:02d}"
        for patch in range(7):
            for filename, data in python_fixture(name, f"1.0.{patch}"):
                nexus.multipart(REST + "/components?repository=pypi-hosted", {"pypi.asset": (filename, data)})
        return name

    python_names = parallel(python_package, range(8))
    trace("PyPI wheels and sdists uploaded")
    parallel(lambda i: upload_raw(nexus, i), range(RAW_ASSETS))
    trace("Raw assets uploaded")
    return release_paths, snapshot_paths, package_names, python_names


def paged_assets(server, repo, route="/assets", **query):
    token = None
    pages, items, tokens, paths = [], [], set(), set()
    while True:
        params = {"repository": repo, **query}
        if token:
            params["continuationToken"] = token
        payload = server.json("GET", REST + route + "?" + urlencode(params))
        for item in payload["items"]:
            path = item["path"].lstrip("/")
            ensure(path not in paths, f"duplicate path in {repo}: {path}")
            items.append(item)
            paths.add(path)
        token = payload["continuationToken"]
        pages.append(len(payload["items"]))
        if not token:
            return items, pages
        ensure(token not in tokens, f"duplicate cursor in {repo}: {token}")
        tokens.add(token)


def job_path(id_, extension=""):
    return f"{API}/migrations/jobs/{id_}" + extension


def wait_jobs(arka, jobs):
    pending, done = dict(jobs), {}
    start = time.monotonic()

    def poll():
        for repo, job in list(pending.items()):
            status = arka.json("GET", job_path(job))
            if status["status"] in {"completed", "failed", "canceled"}:
                done[repo] = {**status, "wallSeconds": time.monotonic() - start}
                del pending[repo]
        return done if not pending else None

    return wait_until(f"jobs {jobs}", poll, timeout=900)


def start_job(arka, source, repo, target):
    return arka.json("POST", API + "/migrations/jobs", expect=(202,), data={
        "sourceId": source, "sourceRepoName": repo, "targetRepoId": target, "cutover": True,
    })["id"]


def source_id(arka, name):
    return arka.json("POST", API + "/migrations/sources", expect=(201,), data={
        "name": name, "driver": "nexus3", "baseUrl": MIGRATION_ORIGIN,
        "username": ADMIN, "password": NEXUS_PASSWORD,
    })["id"]


def provision(arka, evidence):
    id_ = source_id(arka, "live-nexus")
    resource = f"{API}/migrations/sources/{id_}"
    check = arka.json("POST", resource + "/test")
    preflight = arka.json("POST", resource + "/preflight")
    topology = arka.json("GET", resource + "/repositories")
    dump(evidence / "preflight.json", {"test": check, "preflight": preflight, "topology": topology})
    ensure(check["ok"], f"Arka source connectivity failed: {check}")
    ensure(preflight["version"] == "3.76.1-01" and preflight["securityApiReadable"]
           and preflight["repositorySettingsReadable"], f"Arka source preflight failed: {preflight}")
    names = set(PAYLOAD_REPOS + PROXY_REPOS)
    ensure({row["name"] for row in topology["items"]} == names, f"unexpected topology: {topology}")
    result = arka.json("POST", resource + "/provision", data={"mode": "preserve_topology"})
    dump(evidence / "provision.json", result)
    ensure(result["created"] == len(names), f"topology provisioning failed: {result}")
    return id_, {row["sourceRepoName"]: row["repoId"] for row in result["items"]}


def reconciliation(arka, id_, **filters):
    return arka.json("GET", job_path(id_, "/reconciliation?") + urlencode({"limit": 200, **filters}))


def readiness(arka, id_, source_wide=False):
    return arka.json("GET", job_path(id_, "/cutover-readiness?") +
                     urlencode({"sourceWide": str(source_wide).lower(), "limit": 200}))


def compare_cli(arka, evidence, id_, expected, label):
    token = arka.headers["Authorization"].removeprefix("Bearer ")
    result = subprocess.run([str(evidence / "arkactl"), "--url", arka.base, "migration", "cutover-check",
                             id_, "--source-wide", "--json"], env={**os.environ, "ARKA_TOKEN": token},
                            text=True, capture_output=True, timeout=25)
    dump(evidence / f"{label}-cli.json", {"exit": result.returncode, "output": result.stdout,
                                         "error": result.stderr})
    ensure(result.returncode == expected, f"{label}: cutover-check returned {result.returncode}: {result.stderr}")
    cli = json.loads(result.stdout)
    api = readiness(arka, id_, True)
    for key in ("total", "verified", "manualRequired", "blocked", "failedTotal"):
        ensure(cli[key] == api[key], f"{label}: CLI and API differ on {key}")
    return api


def configure_phase(evidence, phase, faults=()):
    config = json.dumps({"phase": phase, "faults": [unquote(repository_path("raw-hosted", path)) for path in faults]})
    update = ("from pathlib import Path; import sys; "
              "temporary = Path('/tmp/live-forwarder-control.tmp'); temporary.write_text(sys.argv[1]); "
              "temporary.replace('/tmp/live-forwarder-control.json')")
    subprocess.run(compose(evidence, "exec", "-T", "forwarder", "python", "-c", update, config), check=True)
    evidence.joinpath("phase").write_text(phase)


def transfers(evidence, phase):
    records = [json.loads(row) for row in (evidence / "forward.jsonl").read_text().splitlines()]
    downloads, successful, errors, scans, byte_count = Counter(), Counter(), Counter(), Counter(), Counter()
    for label, method, path, status, size in records:
        if label != phase or method != "GET":
            continue
        if path.startswith("/repository/"):
            path = unquote(urlsplit(path).path)
            repo = path.split("/", 3)[2]
            downloads[path] += 1
            if status == 200:
                successful[path] += 1
                byte_count[repo] += size
            else:
                errors[path] += 1
        if path.startswith(REST + "/assets?"):
            repo = parse_qs(urlsplit(path).query)["repository"][0]
            scans[repo] += 1
    return {"requests": downloads, "successful": successful, "errors": errors,
            "bytes": byte_count, "pages": scans}


class ResourceProbe:
    def __init__(self, evidence):
        self.evidence = evidence
        self.stop = threading.Event()
        self.samples = []
        self.thread = threading.Thread(target=self.collect)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *_exception):
        self.stop.set()
        self.thread.join()
        dump(self.evidence / "resource-samples.json", self.samples)

    def collect(self):
        while not self.stop.is_set():
            arka = subprocess.run(compose(self.evidence, "exec", "-T", "arka", "cat", "/proc/1/status"),
                                  capture_output=True, text=True, timeout=15)
            pg = subprocess.run(compose(
                self.evidence, "exec", "-T", "postgres", "psql", "-XAt", "-U", "arka_live", "-d", "arka_live",
                "-c", "SELECT count(*) FILTER (WHERE state='active'), count(*) FROM pg_stat_activity "
                      "WHERE datname=current_database() AND pid<>pg_backend_pid()"),
                capture_output=True, text=True, timeout=15)
            rss = re.search(r"^VmHWM:\s+(\d+)", arka.stdout, re.MULTILINE)
            self.samples.append({"unixTime": time.time(), "phase": (self.evidence / "phase").read_text(),
                                 "rssHighWaterKiB": int(rss[1]) if rss else None,
                                 "pgConnectionsActiveTotal": pg.stdout.strip(),
                                 "probeErrors": [arka.stderr.strip(), pg.stderr.strip()]})
            self.stop.wait(0.25)


def run_initial(nexus, arka, evidence):
    inventory = {}
    for repo in PAYLOAD_REPOS:
        items, page_sizes = paged_assets(nexus, repo)
        inventory[repo] = {"items": items, "pages": page_sizes}
    dump(evidence / "nexus-initial-inventory.json", inventory)
    minimum = dict(zip(PAYLOAD_REPOS, (300, 40, 150, 100, 500)))
    for repo, cutoff in minimum.items():
        ensure(len(inventory[repo]["items"]) >= cutoff, f"too few live {repo} assets")
    ensure(sum(len(data["pages"]) for data in inventory.values()) >= 30, "must walk dozens of real Nexus pages")
    source, targets = provision(arka, evidence)
    configure_phase(evidence, "full")
    started = time.monotonic()
    jobs = {repo: start_job(arka, source, repo, targets[repo]) for repo in targets}
    results = wait_jobs(arka, jobs)
    summary = {"wallSeconds": time.monotonic() - started, "jobs": results, "sourceHTTP": transfers(evidence, "full")}
    dump(evidence / "full.json", summary)
    return inventory, targets, jobs, summary


def assert_initial(inventory, summary):
    results = summary["jobs"]
    ensure(summary["sourceHTTP"]["errors"] == {}, "unexpected first-pass download errors")
    for repo in PAYLOAD_REPOS:
        result = results[repo]
        ensure(result["totalDiscovered"] == len(inventory[repo]["items"]) and
               result["failedCount"] == 0 and result["status"] == "completed",
               f"incomplete first pass for {repo}: {result}")
        ensure(summary["sourceHTTP"]["pages"][repo] == 2 * len(inventory[repo]["pages"]),
               f"import and parity verification did not each traverse the real Nexus cursor chain for {repo}")
    ensure(all(n == 1 for n in summary["sourceHTTP"]["requests"].values()), "duplicate initial body requests")


def managed_users(arka):
    users = {user["username"]: user for user in arka.json("GET", API + "/users")["items"]}
    ensure(set(USERS) <= users.keys(), f"source users not projected: {sorted(users)}")
    for name in USERS:
        arka.json("PATCH", f"{API}/users/{users[name]['id']}", data={"password": USER_PASSWORD})


def assert_selector(nexus, arka, evidence, maven_target, fixtures):
    releases = fixtures[0]
    allowed = next(path for path in releases if "/public/" in path)
    denied = next(path for path in releases if "/private/" in path)
    results = {}
    for server in (nexus, arka):
        alice = HTTP(server.base, "dev-alice", USER_PASSWORD)
        results[server.base] = [
            alice.request("GET", repository_path("maven-releases", allowed))[0],
            alice.request("GET", repository_path("maven-releases", denied), expect=(403, 404))[0],
        ]
    bob = HTTP(arka.base, "readonly-bob", USER_PASSWORD)
    results["unmapped"] = bob.request("GET", repository_path("maven-releases", denied), expect=(403, 404))[0]
    alice = HTTP(arka.base, "dev-alice", USER_PASSWORD)
    query = API + "/search?" + urlencode({"repo": "maven-releases", "limit": 200})
    rows = alice.json("GET", query)
    ensure(rows["total"] > 0 and all("/public/" in row["path"] for row in rows["items"]),
           "scoped search omitted readable paths or leaked restricted paths")
    tree = alice.json("GET", f"{API}/repositories/{maven_target}/assets/tree?prefix=com/acme")
    ensure({row["name"] for row in tree["directories"]} == {"public"}, f"selector did not scope tree: {tree}")
    auth = alice.json("POST", API + "/auth/login", data={"username": "dev-alice", "password": USER_PASSWORD})
    compat_client = HTTP(arka.base, token=auth["token"])
    compat, pages = paged_assets(compat_client, "maven-releases", route="/search/assets")
    ensure(compat and all("/public/" in row["path"] for row in compat), "legacy search leaked selector scope")
    hidden_sha1 = hashlib.sha1(nexus.request("GET", repository_path("maven-releases", denied))[2]).hexdigest()
    forbidden_query = urlencode({"repository": "maven-releases", "sha1": hidden_sha1})
    results["compatHiddenDownload"] = compat_client.request(
        "GET", REST + "/search/assets/download?" + forbidden_query, expect=(403, 404))[0]
    dump(evidence / "selector-behaviour.json", {"downloads": results, "search": rows, "tree": tree,
                                                "compatSearchPages": pages})


def assert_repository_settings(arka, evidence, targets):
    state = {name: arka.json("GET", f"{API}/repositories/{id_}") for name, id_ in targets.items()}
    rules = {}
    cases = {"live-allow-proxy": {"mode": "allow", "probes": [("/public/a.txt", True), ("/x/a.txt", False)]},
             "live-block-proxy": {"mode": "block", "probes": [("/restricted/a.txt", False), ("/x/a.txt", True)]}}
    for repo, spec in cases.items():
        id_ = state[repo].get("routingRuleId")
        ensure(id_, f"missing Arka routing binding for {repo}")
        rule = arka.json("GET", f"{API}/routing-rules/{id_}")
        ensure(rule["mode"] == spec["mode"], f"Arka routing mode differs: {rule}")
        for path, allowed in spec["probes"]:
            outcome = arka.json("POST", API + "/routing-rules/test", data={"ruleId": id_, "path": path})
            ensure(outcome["allowed"] == allowed, f"Arka routing semantics differ: {path}: {outcome}")
        rules[repo] = rule
    for repo, policy in POLICIES.items():
        ensure(state[repo]["writePolicy"] == policy.lower(), f"Arka write policy differs for {repo}")
    dump(evidence / "arka-policies.json", {"repositories": state, "routingRules": rules})


def run_governance(nexus, arka, evidence, targets, jobs, fixtures):
    report = compare_cli(arka, evidence, jobs["maven-releases"], 1, "initial")
    dump(evidence / "initial-readiness.json", report)
    recon = {}
    for kind in ("content_selector", "privilege", "role", "user", "routing_rule", "repository_config"):
        recon[kind] = reconciliation(arka, jobs["maven-releases"], kind=kind)
    dump(evidence / "initial-reconciliation.json", recon)
    statuses = {(kind, row["itemId"]): row["status"] for kind, group in recon.items() for row in group["items"]}
    ensure(statuses[("content_selector", "live-public")] == "succeeded", "portable selector was not converted")
    ensure(statuses[("content_selector", "live-manual")] == "manual_required", "nonportable selector was mapped")
    ensure(statuses[("privilege", "live-manual-read")] == "manual_required", "nonportable privilege was mapped")
    ensure(statuses[("privilege", "live-public-read")] == "succeeded", "inheritable portable privilege was not mapped")
    ensure(not next(item for item in report["items"] if item["sourceRepository"] == "maven-releases")["status"] ==
           "verified", "unclear Maven selector did not block cutover")
    managed_users(arka)
    assert_selector(nexus, arka, evidence, targets["maven-releases"], fixtures)
    assert_repository_settings(arka, evidence, targets)


def run_faults(nexus, arka, evidence):
    source = source_id(arka, "live-nexus-faults")
    dest = arka.json("POST", API + "/repositories", expect=(201,), data={
        "name": "raw-retry-track", "format": "raw", "type": "hosted",
    })
    configure_phase(evidence, "fault", FAULT_PATHS)
    started = time.monotonic()
    job = start_job(arka, source, "raw-hosted", dest["id"])
    initial = wait_jobs(arka, {"raw-hosted": job})["raw-hosted"]
    failed = reconciliation(arka, job, kind="asset", status="failed")
    gate = compare_cli(arka, evidence, job, 1, "fault")
    flow = transfers(evidence, "fault")
    dump(evidence / "fault.json", {"wallSeconds": time.monotonic() - started, "job": initial,
                                   "reconciliation": failed, "gate": gate, "sourceHTTP": flow})
    failures = {row["itemId"] for row in failed["items"] if "HTTP 502" in row["reason"]}
    paths = {repository_path("raw-hosted", path) for path in FAULT_PATHS}
    ensure(initial["status"] == "completed" and initial["failedCount"] == len(paths) and
           gate["blocked"] == 1 and failed["failedTotal"] == len(paths) and failures == set(FAULT_PATHS)
           and set(flow["errors"]) == paths, f"unexpected per-item failure evidence: {failed}")

    configure_phase(evidence, "retry")
    started = time.monotonic()
    arka.json("POST", job_path(job, "/retry-failed"), expect=(202,), data={
        "kind": "asset", "repository": "raw-hosted", "itemIds": list(FAULT_PATHS),
    })
    retried = wait_jobs(arka, {"raw-hosted": job})["raw-hosted"]
    retry_recon = reconciliation(arka, job, kind="asset", status="failed")
    retry_flow = transfers(evidence, "retry")
    retry_elapsed = time.monotonic() - started
    dump(evidence / "retry.json", {"wallSeconds": retry_elapsed, "job": retried,
                                   "reconciliation": retry_recon, "sourceHTTP": retry_flow})
    ensure(retried["status"] == "completed" and retried["importedCount"] == len(paths) and
           retried["totalDiscovered"] == len(paths) and retry_recon["failedTotal"] == 0 and
           retry_recon["watermark"] == failed["watermark"], f"unexpected retry: {retried}")
    ensure(retry_flow["requests"] == dict.fromkeys(paths, 1) and retry_flow["errors"] == {},
           "retry made requests outside exact failed set")
    for path in FAULT_PATHS:
        n = nexus.request("GET", repository_path("raw-hosted", path))[2]
        a = arka.request("GET", repository_path(dest["name"], path))[2]
        ensure(len(n) > 0 and hashlib.sha256(n).digest() == hashlib.sha256(a).digest(),
               f"checksum mismatch after retry: {path}")


def run_incremental(nexus, arka, evidence, jobs):
    before = {repo: reconciliation(arka, id_, kind="asset")["watermark"] for repo, id_ in jobs.items()}
    ensure(all(before.values()), f"initial pass did not persist watermarks: {before}")
    added = parallel(lambda i: upload_raw(nexus, i), range(RAW_ASSETS, RAW_ASSETS + 20))
    nexus.request("PUT", REST + "/security/content-selectors/live-manual", expect=(204,), data={
        "description": "portable path verified", "expression": 'format == "maven2" and path =^ "/com/acme/private/"',
    })
    configure_phase(evidence, "incremental")
    started = time.monotonic()
    for repo, job in jobs.items():
        arka.json("POST", job_path(job, "/sync"), expect=(202,), data={"since": before[repo]})
    results = wait_jobs(arka, jobs)
    elapsed = time.monotonic() - started
    after = {repo: reconciliation(arka, id_, kind="asset")["watermark"] for repo, id_ in jobs.items()}
    gate = readiness(arka, jobs["maven-releases"], True)
    flow = transfers(evidence, "incremental")
    dump(evidence / "incremental.json", {"wallSeconds": elapsed, "before": before, "after": after, "gate": gate,
                                         "jobs": results, "sourceHTTP": flow})
    for repo, result in results.items():
        count = len(added) if repo == "raw-hosted" else 0
        ensure(result["status"] == "completed" and result["importedCount"] == count and result["failedCount"] == 0
               and after[repo] > before[repo], f"unexpected incremental result for {repo}: {result}")
    ensure(flow["requests"] == dict.fromkeys((repository_path("raw-hosted", path) for path in added), 1)
           and flow["errors"] == {}, "incremental pass requested old content")
    compare_cli(arka, evidence, jobs["maven-releases"], 0, "incremental")


def compare_content(nexus, arka, evidence):
    parity = {}
    for repo in PAYLOAD_REPOS:
        actual, nexus_pages = paged_assets(nexus, repo)
        mapped, arka_pages = paged_assets(arka, repo)
        source_paths = {entry["path"].lstrip("/"): entry for entry in actual}
        target_paths = {}
        for entry in mapped:
            path = entry["path"].lstrip("/")
            if repo == "npm-hosted" and path.endswith("/packument.json"):
                path = path.removesuffix("/packument.json")
            ensure(path not in target_paths, f"duplicate published {repo} path {path}")
            target_paths[path] = entry

        def compare(item):
            source_path = item["path"].lstrip("/")
            if repo == "npm-hosted" and "/-/" not in source_path:
                return compare_packument(nexus, arka, repo, item, target_paths.get(source_path))
            if repo.startswith("maven-") and "/maven-metadata.xml" in source_path:
                return compare_maven_metadata(nexus, arka, repo, item, target_paths.get(source_path))
            n = nexus.request("GET", repository_path(repo, source_path), expect=None)
            a = arka.request("GET", repository_path(repo, source_path), expect=None)
            n_hash, a_hash = (hashlib.sha256(response[2]).hexdigest() for response in (n, a))
            expected = item["checksum"].get("sha256")
            reasons = []
            if n[0] != 200 or a[0] != 200 or n_hash != a_hash:
                reasons.append({"sourceStatus": n[0], "targetStatus": a[0], "sourceSHA256": n_hash, "targetSHA256": a_hash})
            if expected and n_hash != expected:
                reasons.append({"sourceInventorySHA256": expected, "sourceDownloadSHA256": n_hash})
            return source_path, len(n[2]), reasons

        checks = parallel(compare, actual)
        parity[repo] = {
            "nexus": len(actual), "arka": len(mapped), "nexusPages": nexus_pages, "arkaPages": arka_pages,
            "sha256Matches": sum(not reasons for _, _, reasons in checks),
            "bytesFromNexus": sum(size for _, size, _ in checks),
            "onlyInNexus": sorted(source_paths.keys() - target_paths.keys()),
            "onlyInArka": sorted(target_paths.keys() - source_paths.keys()),
            "mismatches": {path: reasons for path, _, reasons in checks if reasons},
        }
    dump(evidence / "parity.json", parity)
    return parity


def compare_maven_metadata(nexus, arka, repo, item, target):
    path = item["path"].lstrip("/")
    endpoint = repository_path(repo, path)
    source_status, _, source_body = nexus.request("GET", endpoint, expect=None)
    target_status, _, target_body = arka.request("GET", endpoint, expect=None)
    if source_status != 200 or target_status != 200 or not target:
        return path, len(source_body), [{"sourceStatus": source_status, "targetStatus": target_status}]
    source_sha = hashlib.sha256(source_body).hexdigest()
    reasons = []
    target_sha = target["checksum"]["sha256"]
    if source_sha != item["checksum"]["sha256"] or source_sha != target_sha:
        reasons.append({"sourceSHA256": source_sha, "sourceInventorySHA256": item["checksum"]["sha256"],
                        "targetInventorySHA256": target_sha})
    if path.endswith("/maven-metadata.xml"):
        n, a = (ET.fromstring(body) for body in (source_body, target_body))
        for field in ("groupId", "artifactId", "version", "versioning/latest", "versioning/release",
                      "versioning/snapshot/timestamp", "versioning/snapshot/buildNumber",
                      "versioning/versions/version", "versioning/snapshotVersions/snapshotVersion/value"):
            if {node.text for node in n.findall(field)} != {node.text for node in a.findall(field)}:
                reasons.append({"differentMavenMetadataField": field})
    else:
        algo = path.rsplit(".", 1)[1]
        rendered = arka.request("GET", endpoint.rsplit(".", 1)[0])[2]
        if target_body.strip().decode() != hashlib.new(algo, rendered).hexdigest():
            reasons.append({"incorrectRenderedMavenDigest": algo})
    return path, len(source_body), reasons


def compare_packument(nexus, arka, repo, item, target):
    path = item["path"].lstrip("/")
    endpoint = repository_path(repo, path)
    status, _, served = nexus.request("GET", endpoint, expect=None,
                                      headers={"Host": urlsplit(MIGRATION_ORIGIN).netloc})
    target_status, _, response = arka.request("GET", endpoint, expect=None)
    if status != 200 or target_status != 200 or not target:
        return path, len(served), [{"sourceStatus": status, "targetStatus": target_status}]
    served_json = json.loads(served)
    marker = json.dumps({"_id": path}, separators=(",", ":")).encode()[:-1] + b","
    if served.startswith(marker):
        stored = b"{" + served[len(marker):]
    else:
        stored = served
    sha1 = hashlib.sha1(stored).hexdigest()
    sha256 = hashlib.sha256(stored).hexdigest()
    reasons = []
    if sha1 != item["checksum"]["sha1"] or sha256 != target["checksum"]["sha256"]:
        reasons.append({"sourceServedToStoredSHA1": sha1, "sourceInventorySHA1": item["checksum"]["sha1"],
                        "sourceStoredSHA256": sha256, "targetInventorySHA256": target["checksum"]["sha256"]})
    target_json = json.loads(response)
    served_json.pop("_id", None)
    target_json.pop("_id", None)
    for version in served_json["versions"].keys() & target_json["versions"].keys():
        source_dist = served_json["versions"][version]["dist"]
        target_dist = target_json["versions"][version]["dist"]
        source_url, target_url = urlsplit(source_dist["tarball"]), urlsplit(target_dist["tarball"])
        if target_url.netloc != urlsplit(arka.base).netloc:
            reasons.append({"version": version, "unexpectedTargetTarballOrigin": target_url.netloc})
        source_dist["tarball"] = unquote(source_url.path)
        target_dist["tarball"] = unquote(target_url.path)
    if served_json != target_json:
        reasons.append("npm packument contents differ after normalizing their published URLs")
    return path, len(stored), reasons


def native_downloads(arka, evidence, fixtures):
    releases, snapshots, npm_names, python_names = fixtures
    release = releases[0]
    snapshot = snapshots[0]
    sample = {}
    for repo, path in (("maven-releases", release), ("maven-snapshots", snapshot),
                       ("raw-hosted", FAULT_PATHS[0])):
        _, _, body = arka.request("GET", repository_path(repo, path))
        sample[repo] = {"path": path, "sha256": hashlib.sha256(body).hexdigest(), "bytes": len(body)}
        if repo.startswith("maven-"):
            with zipfile.ZipFile(io.BytesIO(body)) as jar:
                ensure("META-INF/MANIFEST.MF" in jar.namelist(), f"invalid Maven JAR: {path}")
            pom = path.removesuffix(".jar") + ".pom"
            arka.request("GET", repository_path(repo, pom))
    arka.request("GET", repository_path("maven-snapshots", str(Path(snapshot).parent / "maven-metadata.xml")))

    tools_dir = evidence / "native"
    tools_dir.mkdir()
    npm_repo = arka.base + repository_path("npm-hosted")
    npm_auth = base64.b64encode(f"{ADMIN}:{ARKA_PASSWORD}".encode()).decode()
    npm_config = tools_dir / ".npmrc"
    npm_config.write_text(f"@acme:registry={npm_repo}\n{npm_repo.split(':', 1)[1]}:_auth={npm_auth}\n")
    npm_config.chmod(0o600)
    npm_package = next(name for name in npm_names if name.startswith("@acme/"))
    npm = subprocess.run(["npm", "pack", f"{npm_package}@1.0.9", "--registry", npm_repo,
                          "--userconfig", str(npm_config), "--cache", str(tools_dir / "npm-cache"), "--json"],
                         cwd=tools_dir, text=True, capture_output=True, timeout=90)
    sample["npm"] = {"returncode": npm.returncode, "stdout": npm.stdout, "stderr": npm.stderr}
    npm_config.unlink()

    pypi = arka.base.replace("http://", f"http://{ADMIN}:{ARKA_PASSWORD}@", 1) + repository_path("pypi-hosted", "simple/")
    pip = subprocess.run([sys.executable, "-m", "pip", "--isolated", "--disable-pip-version-check", "install",
                          "--no-cache-dir", "--no-deps", "--only-binary", ":all:", "--trusted-host",
                          "127.0.0.1", "--index-url", pypi, "--target", str(tools_dir / "python"),
                          f"{python_names[0]}==1.0.6"], text=True, capture_output=True, timeout=90)
    sample["pip"] = {"returncode": pip.returncode, "stdout": pip.stdout.replace(ARKA_PASSWORD, "****"),
                     "stderr": pip.stderr.replace(ARKA_PASSWORD, "****")}
    dump(evidence / "native-clients.json", sample)
    ensure(npm.returncode == 0 and pip.returncode == 0, "official client failed, see native-clients.json")


def legacy_ci(base):
    """The old CI sequence uses Nexus API paths and one unchanged client."""
    writer = HTTP(base, "release-bot", USER_PASSWORD)
    reads = HTTP(base, "dev-alice", USER_PASSWORD)
    result = {"status": writer.request("GET", REST + "/status")[0]}
    listing = writer.json("GET", REST + "/repositories")
    ensure(any(row["name"] == "raw-hosted" for row in listing), "legacy CI cannot discover repository")
    body = b"successful legacy CI publish, consume and retire\n"
    url = REST + "/components?repository=raw-hosted"
    upload = {"raw.directory": "legacy-ci", "raw.asset1": ("sample.txt", body), "raw.asset1.filename": "sample.txt"}
    result["RBAC"] = reads.multipart(url, upload, expect=(403, 404))[0]
    result["publish"] = writer.multipart(url, upload)[0]
    query = urlencode({"repository": "raw-hosted", "sha1": hashlib.sha1(body).hexdigest()})
    def find():
        rows = writer.json("GET", REST + "/search/assets?" + query)["items"]
        return rows or None
    rows = wait_until("legacy search index", find, timeout=45)
    ensure(len(rows) == 1 and rows[0]["path"].lstrip("/") == "legacy-ci/sample.txt", f"unexpected search hit {rows}")
    result["search"] = [row["path"].lstrip("/") for row in rows]
    redirect = writer.request("GET", REST + "/search/assets/download?" + query, expect=(302,))
    result["download"] = redirect[0]
    ensure(writer.request("GET", redirect[1]["Location"])[2] == body, "legacy downloaded different bytes")
    result["delete"] = writer.request("DELETE", REST + "/assets/" + quote(rows[0]["id"], safe=""), expect=(204,))[0]
    result["removed"] = writer.request("GET", repository_path("raw-hosted", "legacy-ci/sample.txt"), expect=(404,))[0]
    return result


def assert_write_behavior(nexus, arka, evidence, release):
    statuses = {}
    for server in (nexus, arka):
        release_path = repository_path("maven-releases", release)
        before = server.request("GET", release_path)[2]
        other_jar = archive_zip({"META-INF/MANIFEST.MF": b"Manifest-Version: 1.0\r\n\r\n", "other": b"no"})
        overwrite = server.request("PUT", release_path, data=other_jar, content_type="application/java-archive",
                                   expect=(400, 403, 409, 422))[0]
        ensure(server.request("GET", release_path)[2] == before, "ALLOW_ONCE allowed overwrite")
        filename, wheel = next(python_fixture("arka-live-denied", "1.0.0"))
        forbidden = server.multipart(REST + "/components?repository=pypi-hosted", {
            "pypi.asset": (filename, wheel),
        }, expect=(400, 403, 405, 409, 422))[0]
        statuses[server.base] = {"allowOnceOverwrite": overwrite, "denyPublish": forbidden}
    dump(evidence / "write-behaviour.json", statuses)


def assert_parity(nexus, arka, evidence):
    parity = compare_content(nexus, arka, evidence)
    ensure(all(row["nexus"] == row["arka"] == row["sha256Matches"] and
               not row["onlyInNexus"] and not row["onlyInArka"] for row in parity.values()),
           "inventory or byte parity failed, see parity.json")


def assert_legacy_ci(nexus, arka, evidence, fixtures):
    results = {"nexus": legacy_ci(nexus.base), "arka": legacy_ci(arka.base)}
    dump(evidence / "legacy-ci.json", results)
    ensure(results["nexus"] == results["arka"], f"legacy CI returned different results: {results}")
    assert_write_behavior(nexus, arka, evidence, fixtures[0][0])


if __name__ == "__main__":
    if sys.argv[1:] == ["forward"]:
        ThreadingHTTPServer(("0.0.0.0", 8082), Forwarder).serve_forever()
    else:
        evidence = Path(os.environ["LIVE_DIR"])
        evidence.joinpath("phase").write_text("setup")
        source = HTTP(os.environ["LIVE_NEXUS_URL"])
        init_nexus(source, evidence)
        setup_governance(source, evidence)
        fixtures = seed(source)
        dump(evidence / "nexus-policies.json", {repo: set_policy(source, repo, policy)
                                              for repo, policy in POLICIES.items()})
        target = HTTP(os.environ["LIVE_ARKA_URL"], password=ARKA_PASSWORD)
        wait_until("Arka ready", lambda: target.request("GET", API + "/ready", expect=None)[0] == 200)
        auth = target.json("POST", API + "/auth/login", data={"username": ADMIN, "password": ARKA_PASSWORD})
        target = HTTP(target.base, token=auth["token"])
        with ResourceProbe(evidence):
            inventory, targets, jobs, summary = run_initial(source, target, evidence)
            failures = {}
            stages = (
                ("full", lambda: assert_initial(inventory, summary)),
                ("governance", lambda: run_governance(source, target, evidence, targets, jobs, fixtures)),
                ("fault-retry", lambda: run_faults(source, target, evidence)),
                ("incremental", lambda: run_incremental(source, target, evidence, jobs)),
                ("parity", lambda: assert_parity(source, target, evidence)),
                ("native-clients", lambda: native_downloads(target, evidence, fixtures)),
                ("legacy-ci", lambda: assert_legacy_ci(source, target, evidence, fixtures)),
            )
            for name, stage in stages:
                try:
                    stage()
                    trace(f"PASS {name}")
                except Exception as error:
                    trace(f"FAIL {name}: {error}")
                    failures[name] = str(error)
                    (evidence / f"{name}-failure.txt").write_text(traceback.format_exc())
            dump(evidence / "stage-failures.json", failures)
            persisted = HTTP(target.base, password=ARKA_PASSWORD).json("GET", API + "/auth/me")
            ensure(persisted["username"] == ADMIN and persisted["role"] == "admin" and
                   persisted["userId"] == auth["user"]["id"], "migration changed the preexisting Arka admin")
            ensure(not failures, f"live migration stages failed: {list(failures)}")
