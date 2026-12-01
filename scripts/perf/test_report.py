"""Regression tests for the million-asset A/B report contract."""
import json
from pathlib import Path
from shutil import copytree
import tempfile
import unittest

from bench import HERE, workload_hash
from report import compare


OLD_BASELINE_HASH = "3618687d4231a38d40456c246a885d9af2dc05a1238bf4cfe504e6ea323bf691"


class SuiteHashTest(unittest.TestCase):
    def test_legacy_baseline_compares_to_unchanged_workloads(self):
        self.compare(OLD_BASELINE_HASH, workload_hash())

    def test_changed_pgbench_mode_invalidates_comparison(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "perf"
            copytree(HERE, root)
            measurement = root / "measurement.py"
            src = measurement.read_text()
            self.assertIn('"-M", "prepared"', src)
            measurement.write_text(src.replace('"-M", "prepared"', '"-M", "simple"'))
            new_hash = workload_hash(root)
        self.assertNotEqual(new_hash, workload_hash())
        with self.assertRaisesRegex(ValueError, "incompatible A/B suite_hash"):
            self.compare(OLD_BASELINE_HASH, new_hash)

    def test_hash_that_omitted_measurement_commands_is_incompatible(self):
        incomplete_hash = "4ea262adeea40843870105bd00ea6d96d833db3ef6991192946ecd519ce457be"
        with self.assertRaisesRegex(ValueError, "incompatible A/B suite_hash"):
            self.compare(incomplete_hash, workload_hash())

    def test_report_and_provenance_edits_keep_baseline_compatible(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "perf"
            copytree(HERE, root)
            for name in ("bench.py", "report.py", "provenance.py"):
                path = root / name
                path.write_text(path.read_text() + "\n# More report metadata.\n")
            self.compare(OLD_BASELINE_HASH, workload_hash(root))

    def compare(self, left_hash, right_hash):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            baseline, candidate = out / "a.json", out / "b.json"
            common = dict(fixture_hash="fixture", config={}, environment={}, results={
                "select": dict(samples=1, p50_ms=3, p95_ms=3, p99_ms=3, ops_s=1),
            })
            baseline.write_text(json.dumps(dict(common, mode="baseline", sha="a", suite_hash=left_hash)))
            candidate.write_text(json.dumps(dict(common, mode="candidate", sha="b", suite_hash=right_hash)))
            compare(baseline, candidate, out)
            result = json.loads((out / "arka-perf-comparison.json").read_text())
            self.assertEqual(result["results"]["select"]["p95_speedup"], 1)


if __name__ == "__main__":
    unittest.main()
