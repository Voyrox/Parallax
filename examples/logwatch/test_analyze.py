import json
import unittest

from analyze import step

LINE = '10.0.0.1 - - [29/Dec/2026:00:00:00 +0000] "GET {} HTTP/1.1" {} 512 {}'


def run(lines):
    state, steps = None, 0
    while True:
        # Each step starts from serialised state, as it does after a migration.
        out = json.loads(json.dumps(step(state, {"lines": lines})))
        state, steps = out["state"], steps + 1
        if out["done"]:
            return out["result"], steps


class AnalyzeTest(unittest.TestCase):
    def test_report(self):
        lines = [LINE.format("/a?q=1", 200, 5)] * 570 + [LINE.format("/b", 503, 9000)] * 30 + ["garbage"]
        report, steps = run(lines)
        self.assertEqual(steps, 3)
        self.assertEqual((report["requests"], report["malformed"]), (600, 1))
        self.assertAlmostEqual(report["error_rate"], 0.05)
        self.assertEqual(report["p95_ms"], 10)
        self.assertEqual(report["busiest"][0], {"path": "/a", "hits": 570, "errors": 0})
        self.assertEqual(report["failing"], [{"path": "/b", "hits": 30, "errors": 30}])

    def test_slow_and_empty_logs(self):
        self.assertIsNone(run([LINE.format("/a", 200, 9000)])[0]["p95_ms"])
        self.assertEqual(run([])[0]["requests"], 0)


if __name__ == "__main__":
    unittest.main()
