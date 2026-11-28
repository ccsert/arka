"""Populate the isolated demo using the same API and package paths as other clients."""

import base64
import io
import hashlib
import json
import os
import tarfile
import urllib.error
import urllib.request
import zipfile

BASE = "http://arka:8080"
API = "/api/v1"
viewer = "demo-viewer"
viewer_password = "arka-demo-viewer"


def basic(user, password):
    return "Basic " + base64.b64encode(f"{user}:{password}".encode()).decode()


admin = basic(os.environ["ARKA_BOOTSTRAP_ADMIN_USER"], os.environ["ARKA_BOOTSTRAP_ADMIN_PASSWORD"])


def request(method, path, data=None, auth=admin, expected=(200, 201, 204), content_type="application/octet-stream"):
    headers = {}
    if auth:
        headers["Authorization"] = auth
    if isinstance(data, dict):
        headers["Content-Type"] = "application/json"
        data = json.dumps(data).encode()
    elif data is not None:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(BASE + path, data, headers, method=method)
    try:
        response = urllib.request.urlopen(req, timeout=20)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        body = response.read()
        if response.status not in expected:
            raise RuntimeError(f"{method} {path}: HTTP {response.status}: {body[:700].decode(errors='replace')}")
        return response.status, body


def get(path):
    return json.loads(request("GET", API + path)[1])


def create(collection, key, draft):
    existing = next((item for item in get(collection)["items"] if item.get(key) == draft[key]), None)
    if existing:
        return existing
    _, body = request("POST", API + collection, draft)
    return json.loads(body)


def repository(name, package_format, repo_type="hosted", **settings):
    repo = create("/repositories", "name", {
        "name": name, "format": package_format, "type": repo_type,
        "anonymousRead": True, **settings,
    })
    if (repo["format"], repo["type"]) != (package_format, repo_type):
        raise RuntimeError(f"{name} already exists with a different format or type")
    return repo


def put(repo, path, content):
    target = f"/repository/{repo['name']}/{path}"
    status, body = request("GET", target, expected=(200, 404))
    if status == 200:
        if body != content:
            raise RuntimeError(f"{target} exists with different fixture bytes")
        return
    request("PUT", target, content)


def publish_sdist(content):
    filename = "arka_demo-1.0.0.tar.gz"
    path = f"/repository/demo-pypi/packages/arka-demo/1.0.0/{filename}"
    status, previous = request("GET", path, expected=(200, 404))
    if status == 200:
        if previous != content:
            raise RuntimeError(f"{path} exists with different fixture bytes")
        return
    boundary = "arka-demo-" + os.urandom(12).hex()
    fields = {"name": "arka-demo", "version": "1.0.0", "filetype": "sdist",
              "sha256_digest": hashlib.sha256(content).hexdigest()}
    data = b""
    for name, value in fields.items():
        data += f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'.encode()
    data += (f'--{boundary}\r\nContent-Disposition: form-data; name="content"; filename="{filename}"\r\n'
             'Content-Type: application/octet-stream\r\n\r\n').encode()
    data += content + f"\r\n--{boundary}--\r\n".encode()
    request("POST", "/repository/demo-pypi/", data, content_type=f"multipart/form-data; boundary={boundary}")


def seal(repo):
    if repo.get("writePolicy") != "deny":
        request("PATCH", API + f"/repositories/{repo['id']}", {"writePolicy": "deny"})


def archive(files):
    # A fixed gzip timestamp makes repeat seeds byte-identical.
    import gzip
    output = io.BytesIO()
    with gzip.GzipFile(fileobj=output, mode="wb", mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w") as package:
            for name, data in files.items():
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                package.addfile(entry, io.BytesIO(data))
    return output.getvalue()


def main():
    pool = create("/storage-pools", "name", {
        "name": "demo-quota", "driver": "fs", "rootDir": "/data/demo-pool"
    })
    raw = repository("demo-raw", "raw", poolId=pool["id"], quotaBytes=256, quotaWarnPercent=50,
                     description="Raw sample and storage quota warning")
    raw_bytes = b"Welcome to the Arka demo.\n" + b"Sample artifact bytes.\n" * 6
    put(raw, "samples/welcome.txt", raw_bytes)
    seal(raw)
    quota = get(f"/repositories/{raw['id']}")
    assert quota["quotaStatus"] == "warning" and quota["totalBytes"] == len(raw_bytes)
    measured = get(f"/storage-pools/{pool['id']}/usage")
    assert any(item["id"] == raw["id"] and item["usedBytes"] == len(raw_bytes) for item in measured["items"])

    mvn = repository("demo-maven", "maven", description="Maven release with POM and JAR")
    gav = "org/example/arka-demo/1.0.0/arka-demo-1.0.0"
    put(mvn, gav + ".pom", b'<project><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>arka-demo</artifactId><version>1.0.0</version></project>')
    jar = io.BytesIO()
    with zipfile.ZipFile(jar, "w") as output:
        output.writestr(zipfile.ZipInfo("META-INF/MANIFEST.MF"), b"Manifest-Version: 1.0\n\n")
        output.writestr(zipfile.ZipInfo("demo.txt"), b"Arka demo release\n")
    put(mvn, gav + ".jar", jar.getvalue())
    seal(mvn)

    pypi = repository("demo-pypi", "pypi", description="Python source distribution")
    sdist = archive({
        "arka_demo-1.0.0/PKG-INFO": b"Metadata-Version: 2.1\nName: arka-demo\nVersion: 1.0.0\n",
        "arka_demo-1.0.0/setup.py": b"from setuptools import setup\nsetup(name='arka-demo', version='1.0.0', py_modules=['arka_demo'])\n",
        "arka_demo-1.0.0/arka_demo.py": b'MESSAGE = "Arka demo"\n',
    })
    publish_sdist(sdist)
    seal(pypi)

    helm = repository("demo-helm", "helm", description="Helm v2 chart with a ConfigMap template")
    chart = archive({
        "arka-demo/Chart.yaml": b"apiVersion: v2\nname: arka-demo\nversion: 1.0.0\ndescription: Arka demo chart\n",
        "arka-demo/templates/example.yaml": b"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: arka-demo\ndata:\n  message: Arka demo\n",
    })
    put(helm, "charts/arka-demo-1.0.0.tgz", chart)
    seal(helm)

    rule = create("/routing-rules", "name", {
        "name": "demo-block-internal", "mode": "block", "matchers": ["^/?blocked/.*$"],
        "description": "Block an internal prefix on the isolated demo proxy",
    })
    proxy = repository("demo-proxy", "raw", "proxy", routingRuleId=rule["id"],
                       upstream={"url": BASE + "/repository/demo-raw", "pullThroughPersist": True},
                       description="Raw proxy with a blocked prefix")
    repository("demo-group", "raw", "group", memberIds=[raw["id"], proxy["id"]],
               description="Hosted-first Raw group")
    rule_test = request("POST", API + "/routing-rules/test", {"ruleId": rule["id"], "path": "blocked/demo.txt"})[1]
    assert json.loads(rule_test)["allowed"] is False
    assert request("GET", "/repository/demo-proxy/samples/welcome.txt", auth=None)[1] == raw_bytes
    request("GET", "/repository/demo-proxy/blocked/demo.txt", auth=None, expected=(403,))

    scoped = repository("demo-selector", "raw", anonymousRead=False,
                        description="Viewer grant scoped to the samples prefix")
    put(scoped, "samples/visible.txt", b"Visible to the read-only demo viewer.\n")
    put(scoped, "internal/hidden.txt", b"Reserved for the demo operator.\n")
    seal(scoped)
    user = create("/users", "username", {"username": viewer, "displayName": "Demo Viewer",
                                        "password": viewer_password, "role": "member"})
    if user["role"] != "member":
        raise RuntimeError("the demo viewer account must have the member role")
    selector = create("/security/content-selectors", "name", {
        "name": "demo-samples", "description": "Portable CSEL expression for demo assets",
        "expression": "format == 'raw' && path =^ '/samples/'",
    })
    request("PUT", API + f"/repositories/{scoped['id']}/grants",
            {"userId": user["id"], "selectorId": selector["id"], "permission": "read"})
    allowed = "/repository/demo-selector/samples/visible.txt"
    denied = "/repository/demo-selector/internal/hidden.txt"
    credential = basic(viewer, viewer_password)
    request("GET", allowed, auth=credential)
    request("GET", allowed, auth=None, expected=(401, 403))
    request("GET", denied, auth=credential, expected=(403, 404))
    print(f"Seed verified: Raw, Maven, PyPI, Helm, Routing Rule, Portable CSEL and {quota['quotaUsagePercent']:.1f}% quota usage.")


if __name__ == "__main__":
    main()
