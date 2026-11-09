# -*- coding: utf-8 -*-
"""容器归属：快路径解析 + 慢路径（私有 dockerd / k8s）回退的判定逻辑。"""
import json
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import npu_dashboard as dash  # noqa: E402

CID_A = "a" * 64
CID_B = "b" * 64


class ParseDockerTest(unittest.TestCase):
    def test_src_column_and_running_split(self):
        text = ("%s#web#Up 2 hours#nginx:1.25#\n"
                "%s#old#Exited (0) 3 days ago#redis:7#") % (CID_A, CID_B)
        running, exited = dash.parse_docker(text)
        self.assertEqual([c["name"] for c in running], ["web"])
        self.assertEqual([c["name"] for c in exited], ["old"])
        self.assertEqual(running[0]["src"], "")

    def test_private_dockerd_source_is_kept(self):
        text = "%s#q7m-rc82-1109-d#Up 6 minutes#vllm:r82#/tmp/q7m-rc82-1109/docker.sock" % CID_A
        running, _ = dash.parse_docker(text)
        self.assertEqual(running[0]["src"], "/tmp/q7m-rc82-1109/docker.sock")

    def test_k8s_json(self):
        payload = json.dumps({"containers": [{
            "id": CID_A,
            "metadata": {"name": "vllm-0"},
            "image": {"image": "docker.io/vllm:latest"},
            "state": "CONTAINER_RUNNING",
        }]})
        items = dash.parse_k8s_containers(payload)
        self.assertEqual(items[0]["name"], "vllm-0")
        self.assertEqual(items[0]["short"], "a" * 12)
        self.assertEqual(items[0]["status"], "Up")
        self.assertEqual(items[0]["src"], "k8s")

    def test_k8s_garbage_is_empty(self):
        self.assertEqual(dash.parse_k8s_containers("crictl: cannot connect"), [])


class MissingIdsTest(unittest.TestCase):
    def test_only_unknown_ids_reported(self):
        text = ("PIDREC|100|python3|12:cpuset:/docker/%s 11:perf_event:/docker/%s\n"
                "PIDREC|200|python3|12:cpuset:/docker/%s\n"
                "PIDREC|300|bash|12:cpuset:/\n") % (CID_A, CID_A, CID_B)
        known = {CID_A: {"name": "known"}}
        self.assertEqual(dash.missing_container_ids(text, known), [CID_B])

    def test_all_known_means_no_fallback(self):
        text = "PIDREC|100|python3|12:cpuset:/docker/%s\n" % CID_A
        self.assertEqual(dash.missing_container_ids(text, {CID_A: {}}), [])

    def test_host_process_means_no_fallback(self):
        text = "PIDREC|300|bash|12:cpuset:/\n"
        self.assertEqual(dash.missing_container_ids(text, {}), [])


class ProcMapTest(unittest.TestCase):
    def test_known_container_wins(self):
        text = "PIDREC|100|python3|12:cpuset:/docker/%s\n" % CID_A
        m = dash.parse_proc_map(text, {CID_A: {"name": "q7m-rc82-1109-d"}})
        self.assertEqual(m["100"]["owner"], "q7m-rc82-1109-d")
        self.assertEqual(m["100"]["kind"], "container")

    def test_unknown_container_falls_back_to_placeholder(self):
        text = "PIDREC|100|python3|12:cpuset:/docker/%s\n" % CID_A
        m = dash.parse_proc_map(text, {})
        self.assertEqual(m["100"]["owner"], "容器(未在列表中)")

    def test_host_and_k8s_pod(self):
        text = ("PIDREC|100|bash|12:cpuset:/\n"
                "PIDREC|200|python3|12:cpuset:/kubepods.slice/kubepods-burstable.slice\n")
        m = dash.parse_proc_map(text, {})
        self.assertEqual(m["100"]["kind"], "host")
        self.assertEqual(m["200"]["kind"], "k8s")


if __name__ == "__main__":
    unittest.main()
