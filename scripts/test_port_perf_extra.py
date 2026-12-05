import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))

import port_perf_extra as p

HOST = {"model": "Mac", "os_build": "1"}
MACHINE = {"distro": "ubuntu", "cpus": 4, "memory_mib": 4096, "disk_gib": 20}


def report(ready, push, pull, idle=None):
    r = {"benchmark_host": HOST, "benchmark_machine": dict(MACHINE),
         "boot": {"median_ready_ms": ready},
         "transfer": {"median_push_mib_per_s": push, "median_pull_mib_per_s": pull}}
    if idle:
        r["idle"] = {"total_cumulative_cpu_percent": idle[0], "total_median_rss_mib": idle[1]}
    return r


class PerfExtraTest(unittest.TestCase):
    def test_parse_cpu_time(self):
        self.assertEqual(p.parse_cpu_time("0:01.50"), 1.5)
        self.assertEqual(p.parse_cpu_time("1:02:03.00"), 3723)
        self.assertEqual(p.parse_cpu_time("2-00:00:01"), 172801)

    def test_idle_summary(self):
        row = lambda cpu, t: {1: {"cpu_percent": cpu, "rss_kib": 10240, "cpu_seconds": t}}
        s = p.summarize_idle([row(0.0, 1.0), row(0.2, 1.05), row(0.0, 1.1)], 10)
        self.assertAlmostEqual(s["total_cumulative_cpu_percent"], 1.0)
        self.assertEqual(s["total_median_rss_mib"], 10)

    def test_compare_pass(self):
        g = p.compare_reports(report(10000, 100, 100), report(10400, 96, 120, (0.05, 20)))
        self.assertTrue(g["boot_ready"]["pass"])
        self.assertTrue(all(x["pass"] for x in g.values()))

    def test_compare_fail(self):
        g = p.compare_reports(report(10000, 100, 100), report(10600, 90, 100, (0.2, 60)))
        self.assertFalse(g["boot_ready"]["pass"])
        self.assertFalse(g["transfer_push"]["pass"])
        self.assertTrue(g["transfer_pull"]["pass"])
        self.assertFalse(g["idle_cpu_percent"]["pass"])
        self.assertFalse(g["idle_rss_mib"]["pass"])

    def test_missing_idle_fails(self):
        g = p.compare_reports(report(1, 1, 1), report(1, 1, 1))
        self.assertFalse(g["idle"]["pass"])

    def test_machine_mismatch(self):
        other = report(1, 1, 1)
        other["benchmark_machine"]["cpus"] = 8
        with self.assertRaises(ValueError):
            p.compare_reports(report(1, 1, 1), other)


if __name__ == "__main__":
    unittest.main()
