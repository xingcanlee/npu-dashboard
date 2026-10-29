"""Account selection tests use temporary configuration and never contact a device."""
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch

import npu_dashboard as dashboard


class DashboardAccountTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.config = self.root / "devices.json"
        self.global_key = self.root / "global_key"
        self.device_key = self.root / "device_key"
        self.global_key.touch()
        self.device_key.touch()
        self.store = {
            "devices": [
                {"ip": "192.0.2.1", "label": "imported", "enabled": True,
                 "ssh_user": "operator", "ssh_key": str(self.device_key)},
                {"ip": "192.0.2.2", "label": "legacy", "enabled": True},
                {"ip": "192.0.2.3", "label": "disabled", "enabled": False,
                 "ssh_user": "disabled_user"},
            ],
            "settings": {"ssh_user": "global_user", "ssh_key": str(self.global_key),
                         "auto_refresh": 300, "mine_key": "example"},
        }
        self.write_config()
        for name, value in (("DEVICES_FILE", str(self.config)),
                            ("_devices_fallback", lambda: str(self.root / "fallback.json"))):
            replacement = patch.object(dashboard, name, value)
            replacement.start()
            self.addCleanup(replacement.stop)

    def write_config(self):
        self.config.write_text(json.dumps(self.store), encoding="utf-8")

    def test_legacy_devices_keep_global_defaults_and_imported_overrides_win(self):
        self.assertEqual(dashboard.ssh_user("192.0.2.1"), "operator")
        self.assertEqual(dashboard.ssh_user("192.0.2.2"), "global_user")
        self.assertEqual(dashboard.ssh_user("192.0.2.99"), "global_user")
        self.assertEqual(dashboard.ssh_user(), "global_user")
        self.assertEqual(dashboard.resolve_ssh_key("192.0.2.1"), str(self.device_key))
        self.assertEqual(dashboard.resolve_ssh_key("192.0.2.2"), str(self.global_key))

    def test_config_save_does_not_drop_per_device_credentials(self):
        devices = dashboard.load_devices()
        devices[0]["label"] = "renamed"
        dashboard.save_devices(devices)
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(saved["devices"][0]["ssh_user"], "operator")
        self.assertEqual(saved["devices"][0]["ssh_key"], str(self.device_key))
        self.assertEqual(saved["devices"][0]["label"], "renamed")
        self.assertEqual(saved["settings"], self.store["settings"])

    def test_explicit_device_key_is_not_silently_replaced_if_missing(self):
        self.device_key.unlink()
        with patch.object(dashboard, "detect_ssh_key") as detect:
            self.assertEqual(dashboard.resolve_ssh_key("192.0.2.1"), str(self.device_key))
        detect.assert_not_called()

    def test_pubkey_lookup_uses_selected_device(self):
        public = Path(str(self.device_key) + ".pub")
        public.write_text("ssh-ed25519 TEST_KEY fixture\n", encoding="utf-8")
        self.assertEqual(dashboard.pubkey_path("192.0.2.1"), str(public))
        self.assertEqual(dashboard.read_pubkey("192.0.2.1"),
                         ("ssh-ed25519 TEST_KEY fixture", ""))

    def test_ssh_execution_uses_device_user_and_key(self):
        completed = Mock(returncode=0, stdout="fixture", stderr="")
        with patch.object(dashboard.subprocess, "run", return_value=completed) as run:
            self.assertEqual(dashboard.ssh_run("192.0.2.1", "hostname"),
                             (True, "fixture", ""))
        argv = run.call_args.args[0]
        self.assertIn("User=operator", argv)
        self.assertEqual(argv[argv.index("-i") + 1], str(self.device_key))
        self.assertIn("BatchMode=yes", argv)
        self.assertEqual(argv[-2:], ["192.0.2.1", "hostname"])
        self.assertEqual(run.call_args.kwargs["stdin"], dashboard.subprocess.DEVNULL)

    def test_reauthentication_uses_device_account_and_public_key(self):
        with patch.object(dashboard, "read_pubkey", return_value=("ssh-ed25519 FIXTURE", "")) as read, \
                patch.object(dashboard.tempfile, "gettempdir", return_value=str(self.root)), \
                patch.object(dashboard.subprocess, "Popen") as popen:
            ok, _, bat = dashboard.spawn_key_install("192.0.2.1")
        self.assertTrue(ok)
        read.assert_called_once_with("192.0.2.1")
        self.assertIn("operator@192.0.2.1", Path(bat).read_text(encoding="gbk"))
        popen.assert_called_once()

    def test_agent_status_has_correct_account_for_each_machine(self):
        def fake_check(ip, label):
            return {"ip": ip, "label": label, "ok": True, "card_total": 8,
                    "card_idle": 8, "npu_procs": []}

        with patch.object(dashboard, "_AGENT_CACHE", {"at": 0.0, "payload": None}), \
                patch.object(dashboard, "check_server", side_effect=fake_check):
            status = dashboard.agent_status_payload()
        machines = {row["ip"]: row for row in status["machines"]}
        self.assertEqual(set(machines), {"192.0.2.1", "192.0.2.2"})
        self.assertEqual(machines["192.0.2.1"]["ssh_user"], "operator")
        self.assertIn("operator@192.0.2.1", machines["192.0.2.1"]["ssh_cmd"])
        self.assertIn(str(self.device_key), machines["192.0.2.1"]["ssh_cmd"])
        self.assertEqual(machines["192.0.2.2"]["ssh_user"], "global_user")
        self.assertIn("global_user@192.0.2.2", machines["192.0.2.2"]["ssh_cmd"])
        self.assertEqual(status["ssh_user"], "global_user")

    def test_device_management_update_preserves_imported_account(self):
        handler = dashboard.Handler.__new__(dashboard.Handler)
        body = json.dumps({"action": "update", "ip": "192.0.2.1", "label": "changed"}).encode()
        handler.path = "/api/devices"
        handler.headers = {"Content-Length": str(len(body))}
        handler.rfile = io.BytesIO(body)
        handler._send = Mock()
        handler.do_POST()
        response = json.loads(handler._send.call_args.args[2])
        self.assertTrue(response["ok"])
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(saved["devices"][0]["label"], "changed")
        self.assertEqual(saved["devices"][0]["ssh_user"], "operator")
        self.assertEqual(saved["devices"][0]["ssh_key"], str(self.device_key))


if __name__ == "__main__":
    unittest.main()
