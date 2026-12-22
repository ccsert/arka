#!/usr/bin/env python3
"""Fail when a current install entry point drifts from the current public stable release."""
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
SEMVER = r"\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?"
CHART = (ROOT / "deploy/helm/arka/Chart.yaml").read_text()
versions = dict(re.findall(rf'^([\w]+):\s*"?({SEMVER})"?\s*$', CHART, re.M))
version = (ROOT / "docs" / "stable-version.txt").read_text().strip()
if not re.fullmatch(r"\d+\.\d+\.\d+",version):
    sys.exit("stable-version.txt must contain a stable semantic version")
chart_version = versions.get("appVersion")
if not chart_version or versions.get("version") != chart_version:
    sys.exit("Chart version and appVersion must match for the documented install")

checks = {
    "README.md": (r"ghcr\.io/ccsert/arka:VERSION", r"--version VERSION"),
    "README.zh-CN.md": (r"ghcr\.io/ccsert/arka:VERSION", r"--version VERSION"),
    "docs/quickstart.md": (r"releases/(?:tag|download)/vVERSION", r"raw\.githubusercontent\.com/ccsert/arka/vVERSION/docker-compose", r"--version VERSION"),
    "docs/zh-CN/quickstart.md": (r"releases/(?:tag|download)/vVERSION", r"raw\.githubusercontent\.com/ccsert/arka/vVERSION/docker-compose", r"--version VERSION"),
    "deploy/README.md": (r"--version VERSION", r"ghcr\.io/ccsert/arka:VERSION"),
    "docs/zh-CN/deployment.md": (r"--version VERSION", r"ghcr\.io/ccsert/arka:VERSION"),
    "docs/release-verification.md": (r'TAG="vVERSION"', r'VER="VERSION"'),
    "docs/zh-CN/release-verification.md": (r'TAG="vVERSION"', r'VER="VERSION"'),
    "docker-compose.quickstart.yml": (r"ghcr\.io/ccsert/arka:VERSION(?=})",),
}
errors = []
for name, rules in checks.items():
    contents = (ROOT / name).read_text()
    for rule in rules:
        found = set(re.findall(rule.replace("VERSION", f"({SEMVER})"), contents))
        if found != {version}:
            errors.append(f"{name}: expected {version}, found {sorted(found)} for {rule}")
kustomize = (ROOT / "deploy" / "kustomize" / "base" / "deployment.yaml").read_text()
if set(re.findall(rf"ghcr\.io/ccsert/arka:({SEMVER})",kustomize)) != {chart_version}:
    errors.append(f"Kustomize server image must match the source chart version {chart_version}")
if errors:
    sys.exit("\n".join(errors))
print(f"Install entry points match Arka {version}.")
