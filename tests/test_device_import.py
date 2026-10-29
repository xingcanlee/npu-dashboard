"""Importer regression tests: all fixtures and writes are isolated in a temp directory."""
from contextlib import redirect_stderr, redirect_stdout
import copy
import csv
import importlib.util
import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

import import_devices as importer


class DeviceImportTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.config = self.root / "devices.json"
        self.table = self.root / "environments.csv"
        self.secret = "  fixture-password-'$&  "

    def write_csv(self, rows, path=None, delimiter=","):
        path = path or self.table
        with path.open("w", encoding="utf-8-sig", newline="") as output:
            csv.writer(output, delimiter=delimiter).writerows(rows)
        return path

    def run_main(self, *arguments):
        output = io.StringIO()
        with redirect_stdout(output), redirect_stderr(output):
            result = importer.main([str(self.table), "--config", str(self.config), *arguments])
        self.assertNotIn(self.secret, output.getvalue())
        return result, output.getvalue()

    def test_chinese_csv_headers_preserve_literal_password(self):
        self.write_csv([["IP", "账号", "密码", "环境名称", "启用"],
                        ["192.0.2.1", "operator", self.secret, "实验环境", "否"]])
        rows = importer.read_rows(self.table)
        self.assertEqual(len(rows), 1)
        row = rows[0]
        self.assertEqual((row.ip, row.ssh_user, row.password),
                         ("192.0.2.1", "operator", self.secret))
        self.assertEqual(row.label, "实验环境")
        self.assertIs(row.enabled, False)

    def test_english_tsv_headers_and_header_row(self):
        table = self.root / "environments.tsv"
        self.write_csv([["exported inventory"], ["ip", "username", "password"],
                        ["192.0.2.1", "operator", self.secret]], table, delimiter="\t")
        rows = importer.read_rows(table, header_row=2)
        self.assertEqual(rows[0].ssh_user, "operator")
        self.assertIsNone(rows[0].label)
        self.assertIsNone(rows[0].enabled)

    def test_required_columns_and_empty_inventory_are_rejected(self):
        for contents in ([["IP", "账号"], ["192.0.2.1", "operator"]],
                         [["IP", "账号", "密码"]]):
            with self.subTest(contents=contents):
                self.write_csv(contents)
                with self.assertRaises(importer.ImportErrorSafe):
                    importer.read_rows(self.table)

    def test_missing_values_and_injected_user_are_rejected_without_echo(self):
        for row in (["192.0.2.1", "operator", ""],
                    ["192.0.2.1", "operator;touch /tmp/example", self.secret],
                    ["192.0.2.1 -oProxyCommand=bad", "operator", self.secret]):
            with self.subTest(row=row[:2]):
                self.write_csv([["IP", "账号", "密码"], row])
                with self.assertRaises(importer.ImportErrorSafe) as error:
                    importer.read_rows(self.table)
                self.assertNotIn(self.secret, str(error.exception))

    def test_identical_duplicates_collapse_and_conflicts_are_rejected(self):
        row = ["192.0.2.1", "operator", self.secret]
        self.write_csv([["IP", "账号", "密码"], row, row])
        self.assertEqual(len(importer.read_rows(self.table)), 1)
        self.write_csv([["IP", "账号", "密码"], row,
                        ["192.0.2.1", "other_user", self.secret]])
        with self.assertRaises(importer.ImportErrorSafe):
            importer.read_rows(self.table)

    def test_merge_preserves_settings_unknown_fields_and_omitted_options(self):
        original = {
            "devices": [{"ip": "192.0.2.1", "label": "old label", "enabled": False,
                         "ssh_user": "old_user", "ssh_key": "old_key", "custom": "retained"},
                        {"ip": "192.0.2.99", "label": "unrelated", "enabled": True}],
            "settings": {"ssh_user": "global_user", "auto_refresh": 300, "custom": 1},
            "custom_root": {"retained": True},
        }
        snapshot = copy.deepcopy(original)
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret)
        merged = importer.merge_config(original, [row])
        self.assertEqual(original, snapshot)
        self.assertEqual(merged["settings"], original["settings"])
        self.assertEqual(merged["custom_root"], original["custom_root"])
        self.assertEqual(merged["devices"][1], original["devices"][1])
        self.assertEqual(merged["devices"][0], {**original["devices"][0], "ssh_user": "operator"})
        self.assertNotIn(self.secret, json.dumps(merged))
        self.assertNotIn("password", merged["devices"][0])

    def test_merge_new_device_and_explicit_options(self):
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret,
                                 label="lab", enabled=False)
        merged = importer.merge_config({"devices": [], "settings": {}}, [row], ssh_key="my_key")
        self.assertEqual(merged["devices"], [{"ip": "192.0.2.1", "label": "lab",
                                              "enabled": False, "ssh_user": "operator",
                                              "ssh_key": "my_key"}])

    def test_corrupt_or_wrong_shape_config_is_not_silently_discarded(self):
        for contents in ("{broken", "[]", '{"devices": "bad"}'):
            with self.subTest(contents=contents):
                self.config.write_text(contents, encoding="utf-8")
                with self.assertRaises(importer.ImportErrorSafe):
                    importer.load_config(self.config)
                self.assertEqual(self.config.read_text(encoding="utf-8"), contents)

    def test_dry_run_does_not_provision_or_write_even_without_key(self):
        self.write_csv([["IP", "账号", "密码"], ["192.0.2.1", "operator", self.secret]])
        with patch.object(importer, "provision_device") as provision:
            result, _ = self.run_main("--dry-run")
        self.assertEqual(result, 0)
        provision.assert_not_called()
        self.assertFalse(self.config.exists())
        self.assertEqual(sorted(path.name for path in self.root.iterdir()), [self.table.name])

    def test_skip_key_install_imports_preserves_other_devices_and_backs_up(self):
        store = {"devices": [{"ip": "192.0.2.99", "label": "existing", "enabled": False}],
                 "settings": {"auto_refresh": 300, "mine_key": "mine", "ssh_user": "root"}}
        original = json.dumps(store, ensure_ascii=False)
        self.config.write_text(original, encoding="utf-8")
        self.write_csv([["IP", "账号", "密码", "备注"],
                        ["192.0.2.1", "operator", self.secret, "new environment"]])
        with patch.object(importer, "provision_device") as provision:
            result, _ = self.run_main("--skip-key-install")
        self.assertEqual(result, 0)
        provision.assert_not_called()
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(saved["settings"], store["settings"])
        self.assertEqual(saved["devices"][0], store["devices"][0])
        self.assertEqual(saved["devices"][1]["ssh_user"], "operator")
        backups = list(self.root.glob("devices.json.*.bak"))
        self.assertEqual(len(backups), 1)
        self.assertEqual(backups[0].read_text(encoding="utf-8"), original)
        for path in self.root.iterdir():
            if path != self.table:
                self.assertNotIn(self.secret, path.read_text(encoding="utf-8"))

    def test_invalid_later_row_prevents_all_side_effects(self):
        self.write_csv([["IP", "账号", "密码"], ["192.0.2.1", "operator", self.secret],
                        ["bad ip", "operator", self.secret]])
        with patch.object(importer, "provision_device") as provision:
            result, _ = self.run_main()
        self.assertNotEqual(result, 0)
        provision.assert_not_called()
        self.assertFalse(self.config.exists())

    def make_key_fixture(self):
        key = self.root / "fixture_key"
        key.write_text("synthetic private key placeholder", encoding="utf-8")
        Path(str(key) + ".pub").write_text("ssh-ed25519 AAAAB3NzaC1 fixture\n", encoding="utf-8")
        return key

    @unittest.skipUnless(importlib.util.find_spec("paramiko"), "paramiko not installed")
    def test_default_import_persists_only_successful_devices(self):
        key = self.make_key_fixture()
        original = {"devices": [{"ip": "192.0.2.2", "label": "old", "enabled": True,
                                 "ssh_user": "old_user"}],
                    "settings": {"auto_refresh": 300, "ssh_user": "root"}}
        self.config.write_text(json.dumps(original), encoding="utf-8")
        self.write_csv([["IP", "账号", "密码"], ["192.0.2.1", "operator", self.secret],
                        ["192.0.2.2", "other_user", self.secret]])
        with patch.object(importer, "provision_device",
                          side_effect=[None, importer.ImportErrorSafe("公钥认证验证失败")]) as provision:
            result, output = self.run_main("--ssh-key", str(key))
        self.assertNotEqual(result, 0)
        self.assertEqual(provision.call_count, 2)
        self.assertEqual(provision.call_args_list[0].args[0].password, self.secret)
        self.assertEqual(provision.call_args_list[0].args[1], key)
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        by_ip = {device["ip"]: device for device in saved["devices"]}
        self.assertEqual(by_ip["192.0.2.2"], original["devices"][0])
        self.assertEqual(by_ip["192.0.2.1"]["ssh_user"], "operator")
        self.assertEqual(by_ip["192.0.2.1"]["ssh_key"], str(key))
        self.assertEqual(saved["settings"], original["settings"])
        self.assertNotIn(self.secret, json.dumps(saved))
        self.assertIn("192.0.2.2", output)

    @unittest.skipUnless(importlib.util.find_spec("paramiko"), "paramiko not installed")
    def test_all_provisioning_failures_leave_original_config_untouched(self):
        key = self.make_key_fixture()
        original = '{"devices":[],"settings":{"auto_refresh":300}}'
        self.config.write_text(original, encoding="utf-8")
        self.write_csv([["IP", "账号", "密码"], ["192.0.2.1", "operator", self.secret]])
        with patch.object(importer, "provision_device",
                          side_effect=importer.ImportErrorSafe("公钥认证验证失败")):
            result, _ = self.run_main("--ssh-key", str(key))
        self.assertNotEqual(result, 0)
        self.assertEqual(self.config.read_text(encoding="utf-8"), original)
        self.assertEqual(list(self.root.glob("*.bak")), [])

    @unittest.skipUnless(importlib.util.find_spec("paramiko"), "paramiko not installed")
    def test_provision_passes_password_only_via_api_and_public_key_via_stdin(self):
        import paramiko
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret)
        key = self.make_key_fixture()
        public = "ssh-ed25519 AAAAB3NzaC1 fixture"
        client = Mock()
        stdin, stdout, stderr = Mock(), Mock(), Mock()
        stdout.channel.exit_status_ready.return_value = True
        stdout.channel.recv_exit_status.return_value = 0
        client.exec_command.return_value = (stdin, stdout, stderr)
        with patch.object(paramiko, "SSHClient", return_value=client), \
                patch.object(importer, "verify_key") as verify:
            importer.provision_device(row, key, 3)
        client.connect.assert_called_once()
        self.assertEqual(client.connect.call_args.kwargs["password"], self.secret)
        self.assertEqual(client.connect.call_args.kwargs["username"], "operator")
        self.assertFalse(client.connect.call_args.kwargs["look_for_keys"])
        command = client.exec_command.call_args.args[0]
        self.assertNotIn(self.secret, command)
        self.assertNotIn(public, command)
        stdin.write.assert_called_once_with(public + "\n")
        stdin.channel.shutdown_write.assert_called_once()
        verify.assert_called_once_with(row, key, 3)
        client.close.assert_called_once()

    @unittest.skipUnless(importlib.util.find_spec("paramiko"), "paramiko not installed")
    def test_ssh_authentication_errors_do_not_expose_server_message_or_password(self):
        import paramiko
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret)
        key = self.make_key_fixture()
        client = Mock()
        client.connect.side_effect = paramiko.AuthenticationException("server echoed " + self.secret)
        with patch.object(paramiko, "SSHClient", return_value=client), \
                patch.object(importer, "verify_key") as verify:
            with self.assertRaises(importer.ImportErrorSafe) as error:
                importer.provision_device(row, key, 3)
        self.assertNotIn(self.secret, str(error.exception))
        client.exec_command.assert_not_called()
        client.close.assert_called_once()
        verify.assert_not_called()

    def test_openssh_verification_failure_is_safe_and_fixes_destination(self):
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret)
        key = self.root / "fixture_key"
        completed = Mock(returncode=1, stdout=b"", stderr=self.secret.encode())
        with patch.object(importer.subprocess, "run", return_value=completed) as run:
            with self.assertRaises(importer.ImportErrorSafe) as error:
                importer.verify_key(row, key, 3)
        self.assertNotIn(self.secret, str(error.exception))
        argv = run.call_args.args[0]
        self.assertIn("HostName=192.0.2.1", argv)
        self.assertIn("User=operator", argv)
        self.assertIn("BatchMode=yes", argv)
        self.assertIn("IdentitiesOnly=yes", argv)
        self.assertNotIn(self.secret, argv)

    def test_save_reloads_external_updates_instead_of_overwriting_them(self):
        self.config.write_text('{"devices":[],"settings":{"auto_refresh":300}}', encoding="utf-8")
        external = {"devices": [{"ip": "192.0.2.99", "label": "added in UI", "enabled": True}],
                    "settings": {"auto_refresh": 60, "mine_key": "new value"}}
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret)
        snapshot = importer._snapshot
        calls = 0

        def concurrent_snapshot(path):
            nonlocal calls
            calls += 1
            # The input changes after the importer has loaded its first snapshot.
            if calls == 2:
                self.config.write_text(json.dumps(external), encoding="utf-8")
            return snapshot(path)

        with patch.object(importer, "_snapshot", side_effect=concurrent_snapshot):
            importer.save_import(self.config, [row])
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(saved["devices"][0], external["devices"][0])
        self.assertEqual(saved["devices"][1]["ip"], row.ip)
        self.assertEqual(saved["settings"], external["settings"])

    def test_continuously_changing_configuration_is_not_overwritten(self):
        self.config.write_text('{"devices":[]}', encoding="utf-8")
        row = importer.DeviceRow("192.0.2.1", "operator", self.secret)
        with patch.object(importer, "_snapshot", side_effect=[b"a", b"b"] * 3):
            with self.assertRaises(importer.ImportErrorSafe):
                importer.save_import(self.config, [row])
        self.assertEqual(self.config.read_text(encoding="utf-8"), '{"devices":[]}')

    @unittest.skipUnless(importlib.util.find_spec("openpyxl"), "openpyxl not installed")
    def test_xlsx_sheet_selection_and_text_password(self):
        from openpyxl import Workbook
        book = Workbook()
        book.active.title = "Other"
        sheet = book.create_sheet("环境表")
        sheet.append(["IP", "账号", "密码"])
        sheet.append(["192.0.2.1", "operator", "000123"])
        table = self.root / "environments.xlsx"
        book.save(table)
        book.close()
        rows = importer.read_rows(table, sheet="环境表")
        self.assertEqual(rows[0].password, "000123")
        with self.assertRaises(importer.ImportErrorSafe):
            importer.read_rows(table, sheet="missing")

    @unittest.skipUnless(importlib.util.find_spec("openpyxl"), "openpyxl not installed")
    def test_excel_formula_and_numeric_passwords_are_rejected(self):
        from openpyxl import Workbook
        for password in ('="secret"', 123456):
            with self.subTest(kind=type(password).__name__):
                book = Workbook()
                book.active.append(["IP", "账号", "密码"])
                book.active.append(["192.0.2.1", "operator", password])
                table = self.root / "environments.xlsx"
                book.save(table)
                book.close()
                with self.assertRaises(importer.ImportErrorSafe):
                    importer.read_rows(table)

    @unittest.skipUnless(importlib.util.find_spec("openpyxl"), "openpyxl not installed")
    def test_xlsm_extension_uses_excel_reader(self):
        from openpyxl import Workbook
        book = Workbook()
        book.active.append(["IP", "账号", "密码"])
        book.active.append(["192.0.2.1", "operator", self.secret])
        table = self.root / "environments.xlsm"
        book.save(table)
        book.close()
        self.assertEqual(importer.read_rows(table)[0].password, self.secret)

    @unittest.skipUnless(importlib.util.find_spec("xlwt") and importlib.util.find_spec("xlrd"),
                         "optional legacy Excel fixture generator not installed")
    def test_xls_text_password_preserved_and_numeric_password_rejected(self):
        import xlwt
        for password in ("000123", 123456):
            with self.subTest(kind=type(password).__name__):
                book = xlwt.Workbook()
                sheet = book.add_sheet("环境表")
                for column, value in enumerate(("IP", "账号", "密码")):
                    sheet.write(0, column, value)
                for column, value in enumerate(("192.0.2.1", "operator", password)):
                    sheet.write(1, column, value)
                table = self.root / "environments.xls"
                book.save(str(table))
                if isinstance(password, str):
                    self.assertEqual(importer.read_rows(table, sheet="环境表")[0].password, password)
                else:
                    with self.assertRaises(importer.ImportErrorSafe):
                        importer.read_rows(table)

    def test_cli_subprocess_dry_run_reports_nonzero_for_missing_column(self):
        self.write_csv([["IP", "账号"], ["192.0.2.1", "operator"]])
        completed = subprocess.run([sys.executable, str(Path(importer.__file__)), str(self.table),
                                    "--config", str(self.config), "--dry-run"],
                                   capture_output=True, text=True, encoding="utf-8", errors="replace")
        self.assertNotEqual(completed.returncode, 0)
        self.assertFalse(self.config.exists())
        self.assertNotIn("Traceback", completed.stdout + completed.stderr)


if __name__ == "__main__":
    unittest.main()
