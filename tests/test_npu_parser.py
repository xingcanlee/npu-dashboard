import unittest
from unittest.mock import patch
import npu_dashboard as d

class NpuParserTests(unittest.TestCase):
    def test_a2_card_count_and_idle(self):
        rows = ["| npu-smi 25.5.6 Version: 25.5.6 |"]
        for n in range(8):
            rows += [f"| {n} 910B2 | OK | 100 55 0 / 0 |", f"| 0 | 0000:{n:02X}:00.0 | 0 0 / 0 3427 / 65536 |"]
        rows += ["| 0 0 | 352691 | VLLMEngineCor | 51428 |"]
        text = "\n".join(rows)
        _, chips, _ = d.parse_npu(text)
        self.assertEqual([c["npu"] for c in chips], list(range(8)))
        self.assertTrue(all(c["health"] == "OK" and c["hbm_tot"] == 65536 for c in chips))
        with patch.object(d, "ssh_run", return_value=(True, "@@H\nnode134\n@@N\n" + text + "\n@@E\n", "")):
            result = d.check_server("192.0.2.1", "test")
        self.assertEqual((result["card_total"], result["card_busy"], result["card_idle"]), (8, 1, 7))
        self.assertEqual(result["problem"], "")

    def test_a3_phy_mapping(self):
        text = "| 3 Ascend910 | OK | 100 55 0 / 0 |\n| 0 6 | 0000:01:00.0 | 0 0 / 0 1 / 65536 |\n| 1 7 | 0000:02:00.0 | 0 0 / 0 2 / 65536 |"
        _, chips, _ = d.parse_npu(text)
        self.assertEqual([(c["npu"], c["die"], c["phy"]) for c in chips], [(3, 0, 6), (3, 1, 7)])
        self.assertTrue(all(c["health"] == "OK" for c in chips))

    def test_orphan_chip_is_ignored(self):
        self.assertEqual(d.parse_npu("| 0 | 0000:01:00.0 | 0 0 / 0 1 / 65536 |")[1], [])
