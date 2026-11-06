"""持续空闲统计：区间重建、别人占用才算打断、自己占用不影响。"""
import json
import os
import tempfile
import time
import unittest
from unittest.mock import patch

import npu_dashboard as d


class IdleStatsTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.path = os.path.join(self.tmp.name, "history.jsonl")
        with open(self.path, "w", encoding="utf-8"):
            pass
        self.now = 1_800_000_000.0

    def tearDown(self):
        self.tmp.cleanup()

    def _write(self, events):
        with open(self.path, "w", encoding="utf-8") as f:
            for ev in events:
                f.write(json.dumps(ev) + "\n")

    def _stats(self, hours=24):
        with patch.object(d, "HISTORY_FILE", self.path), \
             patch.object(d, "load_devices", return_value=[]):
            return d.idle_stats(hours, now=self.now)

    def test_intervals_and_ratio(self):
        h = 3600.0
        self._write([
            {"t": self.now - 10 * h, "ip": "10.0.0.1", "st": "idle"},
            {"t": self.now - 8 * h, "ip": "10.0.0.1", "st": "busy"},
            {"t": self.now - 6 * h, "ip": "10.0.0.1", "st": "idle"},
            {"t": self.now - 1 * h, "ip": "10.0.0.1", "st": "busy"},
        ])
        m = {x["ip"]: x for x in self._stats()["machines"]}["10.0.0.1"]
        self.assertEqual(m["state"], "busy")
        self.assertEqual(m["max_idle_seconds"], 5 * 3600)      # -6h → -1h
        self.assertEqual(m["idle_seconds"], 7 * 3600)          # 2h + 5h
        self.assertEqual(m["observed_seconds"], 10 * 3600)
        self.assertAlmostEqual(m["idle_ratio"], 0.7, places=3)
        self.assertEqual(m["last_busy_at"], self.now - 3600)
        self.assertIsNone(m["current_idle"])

    def test_current_idle_still_running(self):
        h = 3600.0
        self._write([{"t": self.now - 3 * h, "ip": "10.0.0.2", "st": "idle"}])
        m = {x["ip"]: x for x in self._stats()["machines"]}["10.0.0.2"]
        self.assertEqual(m["state"], "idle")
        self.assertAlmostEqual(m["current_idle"], 3 * h, places=3)
        self.assertEqual(m["max_idle_seconds"], 3 * 3600)
        self.assertIsNone(m["last_busy_at"])

    def test_event_before_window_sets_start_state(self):
        h = 3600.0
        self._write([
            {"t": self.now - 30 * h, "ip": "10.0.0.3", "st": "idle"},
            {"t": self.now - 2 * h, "ip": "10.0.0.3", "st": "busy"},
        ])
        m = {x["ip"]: x for x in self._stats()["machines"]}["10.0.0.3"]
        # 窗口前是空闲 → 窗口起点算起，到 busy 为止共 22h；窗口 24h
        self.assertEqual(m["max_idle_seconds"], 22 * 3600)
        self.assertEqual(m["observed_seconds"], 24 * 3600)
        self.assertEqual(m["state"], "busy")

    def test_sorted_by_longest_idle_then_total(self):
        h = 3600.0
        self._write([
            {"t": self.now - 5 * h, "ip": "10.0.0.9", "st": "idle"},
            {"t": self.now - 1 * h, "ip": "10.0.0.9", "st": "busy"},
            {"t": self.now - 9 * h, "ip": "10.0.0.8", "st": "idle"},
        ])
        ips = [x["ip"] for x in self._stats()["machines"]]
        self.assertEqual(ips[0], "10.0.0.8")

    def test_missing_file_is_empty(self):
        os.remove(self.path)
        self.assertEqual(self._stats()["machines"], [])

class SelfUsageTests(unittest.TestCase):
    """只有「别人」占卡才打断空闲；自己的进程不算。"""

    TEXT = "\n".join(
        ["| npu-smi 25.5.6 Version: 25.5.6 |"]
        + [row for n in range(8) for row in (
            f"| {n} 910B2 | OK | 100 55 0 / 0 |",
            f"| 0 | 0000:{n:02X}:00.0 | 0 0 / 0 3427 / 65536 |")]
        + ["| 0 0 | 352691 | l00800873_train | 51428 |"]
    )

    def _check(self, mine_key):
        out = "@@H\nnodeX\n@@N\n" + self.TEXT + "\n@@E\n"
        with patch.object(d, "ssh_run", return_value=(True, out, "")), \
             patch.object(d, "load_settings", return_value={"mine_key": mine_key}), \
             patch.object(d, "note_idle", return_value=(None, None)):
            return d.check_server("192.0.2.9", "t")

    def test_own_process_does_not_break_idle(self):
        res = self._check("l00800873")
        self.assertEqual(res["card_busy"], 1)          # 展示口径：有进程就是忙
        self.assertEqual(res["self_cards"], 1)
        self.assertEqual(res["other_busy"], 0)         # 统计口径：别人没占

    def test_other_process_breaks_idle(self):
        res = self._check("someoneelse")
        self.assertEqual(res["self_cards"], 0)
        self.assertEqual(res["other_busy"], 1)


if __name__ == "__main__":
    unittest.main()
