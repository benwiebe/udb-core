import importlib.util
import io
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = pathlib.Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("measure", HERE / "measure.py")
measure = importlib.util.module_from_spec(spec)
spec.loader.exec_module(measure)


class MeasureTest(unittest.TestCase):
    def test_linux_sample_handles_spaces_and_parentheses_in_process_name(self):
        stat = "42 (some ) process) " + " ".join(["S"] + ["0"] * 18 + ["1234"])
        status = "Name:\tprocess\nVmRSS:\t456 kB\nVmHWM:\t789 kB\n"
        def fake_open(path, *args, **kwargs):
            return io.StringIO(stat if path.endswith("/stat") else status)
        with patch("builtins.open", fake_open):
            self.assertEqual(measure.sample(42), {"pid": 42, "start_ticks": 1234,
                                                  "rss_kb": 456, "peak_rss_kb": 789})

    def test_report_pairs_marks_and_warns_on_missing_samples(self):
        rows = [
            {"type": "mark", "label": "goal-trigger", "monotonic": 10},
            {"type": "mark", "label": "goal-visible", "monotonic": 11.5},
            {"type": "sample", "core": {"pid": 1, "start_ticks": 9, "rss_kb": 12, "peak_rss_kb": 15},
             "display": {"pid": 2, "unavailable": True}},
        ]
        with tempfile.TemporaryDirectory() as tmp:
            path = pathlib.Path(tmp) / "run.jsonl"
            path.write_text("".join(json.dumps(r) + "\n" for r in rows), encoding="utf-8")
            result = subprocess.check_output([sys.executable, str(HERE / "report.py"), str(path)], text=True)
        self.assertIn("goal-trigger -> goal-visible #1: 1.500 s", result)
        self.assertIn("peak VmHWM=15 KiB", result)
        self.assertIn("display: no process samples", result)


if __name__ == "__main__":
    unittest.main()
