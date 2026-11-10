# -*- coding: utf-8 -*-
"""空闲时长的持久化：重启不丢、连不上不清零。"""
import json
import os
import tempfile
import time
import unittest
from unittest.mock import patch

import npu_dashboard as d


class IdlePersistTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.path = os.path.join(self.tmp.name, "idle_state.json")
        self.now = time.time() - 7200.0     # 用真实时钟附近的过去时间，load 时会校验 since <= now
        d.IDLE_STATE.clear()

    def tearDown(self):
        d.IDLE_STATE.clear()
        self.tmp.cleanup()

    def _patch(self):
        return (patch.object(d, "IDLE_FILE", self.path),
                patch.object(d, "_append_history", lambda *a, **k: None))

    def test_first_idle_records_start(self):
        p1, p2 = self._patch()
        with p1, p2:
            sec, since = d.note_idle("1.1.1.1", True, now=self.now, cards=8)
            self.assertEqual(sec, 0.0)
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["since"], self.now)
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["last_ok"], self.now)
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["miss"], 0)

    def test_unreachable_keeps_since(self):
        """连不上不能清掉起点，否则机器抖一下空闲时长就从头开始。"""
        p1, p2 = self._patch()
        with p1, p2:
            d.note_idle("1.1.1.1", True, now=self.now, cards=8)
            d.note_unreachable("1.1.1.1", now=self.now + 600)
            self.assertIn("1.1.1.1", d.IDLE_STATE)
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["since"], self.now)
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["miss"], 1)
            sec, since = d._idle_view("1.1.1.1", now=self.now + 600)
            self.assertEqual(sec, 600)
            self.assertEqual(since, self.now)

    def test_recover_after_unreachable_continues(self):
        p1, p2 = self._patch()
        with p1, p2:
            d.note_idle("1.1.1.1", True, now=self.now, cards=8)
            d.note_unreachable("1.1.1.1", now=self.now + 300)
            sec, since = d.note_idle("1.1.1.1", True, now=self.now + 900, cards=8)
            self.assertEqual(since, self.now)          # 起点没挪
            self.assertEqual(sec, 900)                 # 累计时长连续
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["miss"], 0)
            self.assertEqual(d.IDLE_STATE["1.1.1.1"]["last_ok"], self.now + 900)

    def test_busy_clears_state(self):
        p1, p2 = self._patch()
        with p1, p2:
            d.note_idle("1.1.1.1", True, now=self.now, cards=8)
            d.note_idle("1.1.1.1", False, now=self.now + 60, cards=8, busy=8)
            self.assertNotIn("1.1.1.1", d.IDLE_STATE)

    def test_survives_reload(self):
        """模拟服务重启：写盘后重新加载，起点和失联标记都还在。"""
        p1, p2 = self._patch()
        with p1, p2:
            d.note_idle("2.2.2.2", True, now=self.now, cards=8)
            d.note_unreachable("2.2.2.2", now=self.now + 120)
            saved = json.loads(json.dumps(d.IDLE_STATE))["2.2.2.2"]
        d.IDLE_STATE.clear()
        with patch.object(d, "IDLE_FILE", self.path):
            d._load_idle_state()
            self.assertIn("2.2.2.2", d.IDLE_STATE)
            self.assertEqual(d.IDLE_STATE["2.2.2.2"]["since"], saved["since"])
            self.assertEqual(d.IDLE_STATE["2.2.2.2"]["miss"], saved["miss"])
            self.assertEqual(d.IDLE_STATE["2.2.2.2"]["last_ok"], saved["last_ok"])

    def test_old_flat_format_still_loads(self):
        """兼容老文件：{"ip": 1794...} 这种只有 since 的值。"""
        with open(self.path, "w", encoding="utf-8") as f:
            json.dump({"3.3.3.3": self.now}, f)
        with patch.object(d, "IDLE_FILE", self.path):
            d._load_idle_state()
        self.assertEqual(d.IDLE_STATE["3.3.3.3"]["since"], self.now)

    def test_unreachable_unknown_host_is_noop(self):
        p1, p2 = self._patch()
        with p1, p2:
            self.assertFalse(d.note_unreachable("9.9.9.9", now=self.now))
            self.assertNotIn("9.9.9.9", d.IDLE_STATE)


if __name__ == "__main__":
    unittest.main()
