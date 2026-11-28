#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 1 ]]; then
  printf '用法：%s SITE_DIR（新目录或空目录）\n' "$0" >&2
  exit 2
fi
root=$(cd "$(dirname "$0")/../.." && pwd)
mkdir -p "$1"
out=$(cd "$1" && pwd)
if [[ $(ls -A "$out") ]]; then echo "请选择空目录：$out" >&2; exit 2; fi
if command -v mkdocs >/dev/null; then
  mkdocs=(mkdocs)
elif command -v uvx >/dev/null; then
  mkdocs=(uvx --from mkdocs==1.6.1 mkdocs)
else
  echo '需要 MkDocs 1.6 或 uvx。' >&2
  exit 2
fi
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp -R "$root/docs" "$stage/docs"
cp "$root/mkdocs.yml" "$stage/mkdocs.yml"
cp "$root/deploy/README.md" "$stage/docs/deployment.md"
mkdir "$stage/docs/reference"
cp "$root/api/openapi.json" "$stage/docs/reference/openapi.json"

python3 - "$root" "$stage/docs" <<'PY'
import json
import os
from pathlib import Path
import re
import sys

root, docs = map(Path, sys.argv[1:])
repo = "https://github.com/ccsert/arka"
copied = {
    "api/openapi.json": "reference/openapi.json",
    "deploy/README.md": "deployment.md",
}
links = re.compile(r"(?<=\]\()\.\./[^\s)]+")

for page in docs.rglob("*.md"):
    if page == docs / "deployment.md":
        text = page.read_text().replace("](kustomize/", f"]({repo}/blob/main/deploy/kustomize/")
        page.write_text(text)

    def convert(match):
        href = match[0]
        name, sep, fragment = href.partition("#")
        source_page = root / "docs" / page.relative_to(docs)
        target = (source_page.parent / name).resolve()
        label = target.relative_to(root).as_posix()
        if label in copied:
            return os.path.relpath(docs / copied[label], page.parent) + sep + fragment
        if (docs / page.parent.relative_to(docs) / name).is_file():
            return href
        kind = "tree" if target.is_dir() else "blob"
        return f"{repo}/{kind}/main/{label}{sep}{fragment}"
    page.write_text(links.sub(convert, page.read_text()))

spec = json.loads((docs / "reference/openapi.json").read_text())
rows = ["# Management API", "", f"OpenAPI {spec['openapi']} · Arka {spec['info']['version']}", "",
        "[Download the complete OpenAPI contract](reference/openapi.json)", "",
        "| Method | Path | Operation | Summary |", "|---|---|---|---|"]
methods = {"get", "post", "put", "patch", "delete", "head", "options"}
for path, operations in sorted(spec["paths"].items()):
    for method, op in sorted(operations.items()):
        if method in methods:
            summary = op.get("summary", "").replace("|", "\\|")
            rows.append(f"| {method.upper()} | `{path}` | `{op['operationId']}` | {summary} |")
(docs / "api-reference.md").write_text("\n".join(rows) + "\n")
PY
"${mkdocs[@]}" build --strict --config-file "$stage/mkdocs.yml" --site-dir "$out"
printf '文档站构建完成 %s\n' "$out"
