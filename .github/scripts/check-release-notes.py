#!/usr/bin/env python3
"""Require substantive, version-specific notes before creating public artifacts."""
from pathlib import Path
import re
import sys

HEADINGS = (
    "Highlights", "Changes by area", "Upgrade and rollback",
    "Compatibility and known limitations", "Verification",
)
ROOT = Path(__file__).resolve().parents[2]


def validate(tag: str, body: str) -> None:
    if body.splitlines()[0:1] != [f"# Arka {tag}"]:
        raise ValueError(f"expected first heading '# Arka {tag}'")
    if re.search(r"\b(?:TODO|TBD)\b|\{\{[^\n]+\}\}|待补充", body):
        raise ValueError("complete all release-note placeholders")
    sections = {}
    for heading, content in re.findall(r"^## ([^\n]+)\n([\s\S]*?)(?=^## |\Z)", body, re.M):
        if heading in sections:
            raise ValueError(f"duplicate section: {heading}")
        sections[heading] = content
    for heading in HEADINGS:
        content = sections.get(heading, "").strip()
        if len(re.findall(r"\w", content)) < 30:
            raise ValueError(f"missing or incomplete release-note section: {heading}")
    if "Downloads and verification" in sections:
        raise ValueError("downloads and verification appendix is rendered from release-manifest.json")


if __name__ == "__main__":
    tag = sys.argv[1]
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?", tag):
        sys.exit(f"invalid release tag: {tag}")
    path = ROOT / "docs" / "releases" / f"{tag}.md"
    try:
        validate(tag, path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as exc:
        sys.exit(f"{path.relative_to(ROOT)}: {exc}")
    print(f"Validated {path.relative_to(ROOT)}")
