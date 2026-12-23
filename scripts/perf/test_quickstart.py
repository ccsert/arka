"""Check that an incomplete or inconsistent readback cannot produce a load report."""
import unittest
from unittest.mock import Mock, patch

import quickstart


class RecreateTest(unittest.TestCase):
    def setUp(self):
        self.report = {
            "object_prefix": "bench-1",
            "parameters": {"requests_per_phase": 1, "small_bytes": 10, "large_bytes": 200},
            "results": [{"requests": 1}, {"requests": 1}],
        }
        self.rows = ["2|210|bench-1/large-1.bin|200|aa", "2|210|bench-1/small-0.bin|10|bb"]

    def verify(self, rows):
        with patch.object(quickstart, "request", side_effect=[(200, "aa"), (10, "bb")]):
            return quickstart.readback(Mock(return_value="\n".join(rows)), 1234, "fixture", self.report)

    def test_complete(self):
        self.assertEqual(self.verify(self.rows), {"objects": 2, "bytes": 210})

    def test_missing_duplicate_bad_usage_wrong_path_size_and_digest(self):
        large, small = self.rows
        for rows in ([large], [large, large], [large, small.replace("210", "209")],
                     [large, small.replace("small-0", "small-1")], [large, small.replace("|10|", "|9|")],
                     [large, small.replace("bb", "cc")]):
            with self.subTest(rows=rows), self.assertRaises(RuntimeError):
                self.verify(rows)

    def test_short_foreground_phase(self):
        self.report["parameters"]["requests_per_phase"] = 2
        with self.assertRaisesRegex(RuntimeError, "incomplete foreground"):
            self.verify(self.rows)


if __name__ == "__main__":
    unittest.main()
