#!/usr/bin/env python3
"""Fail when a current install entry point drifts from the chart version."""
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
SEMVER = r"\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?"
CHART = (ROOT / "deploy/helm/arka/Chart.yaml").read_text()
versions = dict(re.findall(rf'^([\w]+):\s*"?({SEMVER})"?\s*$', CHART, re.M))
version = versions["appVersion"]
if versions.get("version") != version:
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
    "deploy/kustomize/base/deployment.yaml": (r"ghcr\.io/ccsert/arka:VERSION",),
}
errors = []
for name, rules in checks.items():
    contents = (ROOT / name).read_text()
    for rule in rules:
        found = set(re.findall(rule.replace("VERSION", f"({SEMVER})"), contents))
        if found != {version}:
            errors.append(f"{name}: expected {version}, found {sorted(found)} for {rule}")
if errors:
    sys.exit("\n".join(errors))
print(f"Install entry points match Arka {version}.")
