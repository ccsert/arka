"""Regression tests for the million-asset A/B report contract."""
import json
from pathlib import Path
import tempfile
import unittest

from bench import workload_hash
from report import compare


class SuiteHashTest(unittest.TestCase):
    def test_legacy_baseline_compares_to_unchanged_workloads(self):
        old_hash = "3618687d4231a38d40456c246a885d9af2dc05a1238bf4cfe504e6ea323bf691"
        self.compare(old_hash, workload_hash())

    def test_legacy_baseline_rejects_changed_workloads(self):
        old_hash = "3618687d4231a38d40456c246a885d9af2dc05a1238bf4cfe504e6ea323bf691"
        with self.assertRaisesRegex(ValueError, "incompatible A/B suite_hash"):
            self.compare(old_hash, "0" * 64)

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
