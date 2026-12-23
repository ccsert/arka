#!/usr/bin/env python3
"""Render the expected matrix cases and their TSV results."""
import argparse
import json
import os
from pathlib import Path
from string import punctuation

STATUSES = ("passed", "failed", "skipped", "missing_tool")
TSV_STATUS = dict(zip(("PASS", "FAIL", "SKIPPED", "MISSING_TOOL"), STATUSES))
# CommonMark renders these entities as text after parsing the surrounding syntax.
MARKDOWN_TEXT = {ord(char): f"&#{ord(char)};" for char in punctuation}


def collect(directory, waves):
    results = []
    for wave in waves:
        name, formats = wave.split("=", 1)
        path = directory / f"{name}.tsv"
        rows = {}
        if path.exists():
            for line in path.read_text(errors="replace").splitlines():
                fields = line.split("\t", 2)
                if len(fields) == 3 and fields[1] in TSV_STATUS:
                    rows[fields[0]] = (TSV_STATUS[fields[1]], fields[2])
        for format_name in formats.split(","):
            status, reason = rows.get(format_name, ("failed", "Matrix exited before reporting this case"))
            results.append(dict(wave=name, format=format_name, status=status, reason=reason))
    return results


def markdown(report):
    counts = report["counts"]
    lines = [f"## {report['matrix']}", ""]
    if report.get("failedWaves"):
        names = ", ".join(report["failedWaves"])
        lines += [f"**Matrix failed.** Check the execution logs for {names}. Counts below cover client cases only.", ""]
    lines += [
        "| passed | failed | skipped | missing_tool |",
        "| ---: | ---: | ---: | ---: |",
        "| " + " | ".join(str(counts[status]) for status in STATUSES) + " |", "",
        "| Wave | Format | Status | Detail |", "| --- | --- | --- | --- |",
    ]
    for row in report["results"]:
        detail = row["reason"].translate(MARKDOWN_TEXT)
        lines.append(f"| {row['wave']} | {row['format']} | {row['status']} | {detail} |")
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--name", required=True)
    parser.add_argument("--rows-dir", type=Path, required=True)
    parser.add_argument("--wave", action="append", required=True, metavar="NAME=FORMATS")
    parser.add_argument("--failed-wave", action="append", default=[], choices=("core", "wave2", "wave3"))
    parser.add_argument("--report-json", type=Path)
    parser.add_argument("--report-md", type=Path)
    parser.add_argument("--require-complete", action="store_true")
    args = parser.parse_args()
    results = collect(args.rows_dir, args.wave)
    counts = dict.fromkeys(STATUSES, 0)
    for row in results:
        counts[row["status"]] += 1
    report = dict(matrix=args.name, counts=counts, results=results)
    if args.failed_wave:
        report["failedWaves"] = args.failed_wave
    rendered = markdown(report)
    print(rendered, end="")
    if args.report_json:
        args.report_json.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    if args.report_md:
        args.report_md.write_text(rendered)
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with Path(summary).open("a") as out:
            out.write(rendered + "\n")
    incomplete = args.require_complete and counts["passed"] != len(results)
    return int(bool(args.failed_wave) or counts["failed"] > 0 or incomplete)


if __name__ == "__main__":
    raise SystemExit(main())
