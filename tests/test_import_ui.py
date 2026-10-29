"""Isolated HTTP tests for the optional spreadsheet-import dashboard adapter.

Only ephemeral localhost servers and temporary configuration files are used.
Every SSH provisioning operation is mocked; uploaded tables stay in memory.
"""
import base64
import csv
from http.client import HTTPConnection
from http.server import ThreadingHTTPServer
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import threading
import time
import unittest
from unittest.mock import patch

import dashboard_import_ui as web_import
import import_devices as importer
import npu_dashboard as dashboard


class ImportHTTPTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.config = self.root / "devices.json"
        self.active_config = self.config
        self.secret = "  Test-password-$'&-do-not-expose  "
        self.original = {
            "devices": [{"ip": "192.0.2.99", "label": "existing", "enabled": False,
                         "ssh_user": "old_user"}],
            "settings": {"auto_refresh": 300, "ssh_user": "root", "mine_key": "example"},
        }
        self.config.write_text(json.dumps(self.original), encoding="utf-8")
        self.original_bytes = self.config.read_bytes()
        self.key = self.root / "test_key"
        self.key.write_text("synthetic test key", encoding="utf-8")
        Path(str(self.key) + ".pub").write_text("ssh-ed25519 AAAAB3NzaC1 fixture\n", encoding="utf-8")
        self.patch("DEVICES_FILE", str(self.config))
        self.patch("_devices_fallback", lambda: str(self.root / "fallback.json"))
        handler = web_import.with_import(dashboard.Handler, lambda: self.active_config)
        self.handler = handler
        self.manager = handler.import_manager
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.port = self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever,
                                       kwargs={"poll_interval": 0.01}, daemon=True)
        self.thread.start()
        self.releases = []
        self.addCleanup(self.stop_server)

    def patch(self, name, value):
        replacement = patch.object(dashboard, name, value)
        replacement.start()
        self.addCleanup(replacement.stop)

    def stop_server(self):
        for release in self.releases:
            release.set()
        deadline = time.monotonic() + 5
        while self.manager.active_job is not None and time.monotonic() < deadline:
            time.sleep(0.01)
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=2)

    def request(self, method, path, payload=None, *, headers=None, body=None):
        request_headers = {"Host": "127.0.0.1:%d" % self.port}
        if payload is not None:
            body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
            request_headers["Content-Type"] = "application/json"
        if headers:
            request_headers.update(headers)
        connection = HTTPConnection("127.0.0.1", self.port, timeout=5)
        try:
            connection.request(method, path, body=body, headers=request_headers)
            response = connection.getresponse()
            content = response.read()
            self.assertNotIn(self.secret.encode(), content)
            content_type = response.getheader("Content-Type", "")
            decoded = json.loads(content) if "application/json" in content_type else content
            return response.status, decoded, content_type
        finally:
            connection.close()

    def csv_bytes(self, rows=None, delimiter=","):
        buffer = io.StringIO(newline="")
        writer = csv.writer(buffer, delimiter=delimiter)
        writer.writerows(rows or [["IP", "账号", "密码", "备注"],
                                  ["192.0.2.1", "operator", self.secret, "lab"]])
        return buffer.getvalue().encode("utf-8-sig")

    def payload(self, rows=None, **changes):
        payload = {"filename": "environments.csv",
                   "file_base64": base64.b64encode(self.csv_bytes(rows)).decode("ascii"),
                   "sheet": None, "header_row": 1, "skip_key_install": True,
                   "ssh_key": None}
        payload.update(changes)
        return payload

    def preview(self, payload=None):
        status, response, _ = self.request("POST", "/api/import/preview", payload or self.payload())
        self.assertEqual(status, 200, response)
        self.assertTrue(response["ok"])
        return response

    def start(self, preview):
        status, response, _ = self.request("POST", "/api/import/start", {"token": preview["token"]})
        self.assertEqual(status, 202, response)
        self.assertTrue(response["ok"])
        return response["job_id"]

    def wait_job(self, job_id):
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            status, response, _ = self.request("GET", "/api/import/jobs/" + job_id)
            self.assertEqual(status, 200, response)
            if response["state"] != "running":
                return response
            time.sleep(0.01)
        self.fail("isolated import task did not complete")

    def assert_failed_request(self, payload, expected=None, headers=None):
        status, response, _ = self.request("POST", "/api/import/preview", payload, headers=headers)
        if expected is None:
            self.assertTrue(400 <= status < 500, response)
        else:
            self.assertEqual(status, expected, response)
        self.assertFalse(response["ok"])
        self.assertEqual(self.config.read_bytes(), self.original_bytes)
        return response

    def test_preview_only_uses_memory_and_never_exposes_password(self):
        before = {path.name: path.read_bytes() for path in self.root.iterdir()}
        with patch.object(importer, "provision_device") as provision, \
                patch.object(importer.tempfile, "NamedTemporaryFile",
                             side_effect=AssertionError("preview must not create temp files")):
            preview = self.preview()
        provision.assert_not_called()
        self.assertEqual(preview["total"], 1)
        self.assertEqual(preview["added"], 1)
        self.assertEqual(preview["updated"], 0)
        self.assertEqual(preview["rows"][0]["ssh_user"], "operator")
        self.assertNotIn("password", preview["rows"][0])
        self.assertEqual(before, {path.name: path.read_bytes() for path in self.root.iterdir()})

    def test_skip_import_merges_backs_up_and_token_cannot_be_reused(self):
        preview = self.preview()
        with patch.object(importer, "provision_device") as provision:
            job = self.wait_job(self.start(preview))
        provision.assert_not_called()
        self.assertEqual(job["state"], "done")
        self.assertEqual((job["total"], job["completed"], job["successful"], job["failed"]),
                         (1, 1, 1, 0))
        self.assertTrue(job["backup"])
        self.assertTrue(job["results"][0]["ok"])
        self.assertNotIn("password", job["results"][0])
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(saved["devices"][0], self.original["devices"][0])
        self.assertEqual(saved["devices"][1]["ssh_user"], "operator")
        self.assertEqual(saved["settings"], self.original["settings"])
        backups = list(self.root.glob("devices.json.*.bak"))
        self.assertEqual(len(backups), 1)
        self.assertEqual(backups[0].read_bytes(), self.original_bytes)
        self.assertNotIn(self.secret, self.config.read_text(encoding="utf-8"))
        status, response, _ = self.request("POST", "/api/import/start", {"token": preview["token"]})
        self.assertEqual(status, 410, response)

    def test_start_resolves_current_callback_and_ignores_client_config_path(self):
        requested = self.root / "client-selected.json"
        preview = self.preview(self.payload(config=str(requested)))
        active = self.root / "new-active.json"
        active.write_text(json.dumps(self.original), encoding="utf-8")
        self.active_config = active
        job = self.wait_job(self.start(preview))
        self.assertEqual(job["successful"], 1)
        self.assertEqual(self.config.read_bytes(), self.original_bytes)
        self.assertFalse(requested.exists())
        self.assertEqual(len(json.loads(active.read_text(encoding="utf-8"))["devices"]), 2)

    def test_preview_uses_existing_optional_settings_for_update(self):
        rows = [["IP", "账号", "密码"], ["192.0.2.99", "operator", self.secret]]
        preview = self.preview(self.payload(rows))
        self.assertEqual((preview["added"], preview["updated"]), (0, 1))
        row = preview["rows"][0]
        self.assertEqual(row["label"], "existing")
        self.assertFalse(row["enabled"])
        self.assertEqual(row["action"], "update")

    def test_default_provisioning_only_registers_successful_devices(self):
        rows = [["IP", "账号", "密码"], ["192.0.2.1", "operator", self.secret],
                ["192.0.2.99", "new_user", self.secret]]
        preview = self.preview(self.payload(rows, skip_key_install=False, ssh_key=str(self.key)))
        with patch.object(importer, "provision_device",
                          side_effect=[None, importer.ImportErrorSafe("SSH 账号或密码认证失败。")]) as provision:
            job = self.wait_job(self.start(preview))
        self.assertEqual(job["state"], "done")
        self.assertEqual((job["successful"], job["failed"]), (1, 1))
        self.assertEqual(provision.call_count, 2)
        self.assertEqual(provision.call_args_list[0].args[0].password, self.secret)
        saved = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(saved["devices"][0], self.original["devices"][0])
        self.assertEqual(saved["devices"][1]["ip"], "192.0.2.1")
        self.assertNotIn("password", saved["devices"][1])

    def test_unknown_provisioning_exception_does_not_echo_credentials(self):
        preview = self.preview(self.payload(skip_key_install=False, ssh_key=str(self.key)))
        with patch.object(importer, "provision_device", side_effect=RuntimeError(self.secret)):
            job = self.wait_job(self.start(preview))
        self.assertEqual(job["successful"], 0)
        self.assertEqual(job["failed"], 1)
        self.assertFalse(job["results"][0]["ok"])
        self.assertEqual(self.config.read_bytes(), self.original_bytes)

    def test_missing_dependency_fails_safely_without_registering_devices(self):
        preview = self.preview(self.payload(skip_key_install=False, ssh_key=str(self.key)))
        with patch.object(web_import.importlib.util, "find_spec", return_value=None), \
                patch.object(importer, "provision_device") as provision:
            job = self.wait_job(self.start(preview))
        self.assertEqual(job["state"], "failed")
        self.assertEqual((job["successful"], job["failed"]), (0, 1))
        provision.assert_not_called()
        self.assertEqual(self.config.read_bytes(), self.original_bytes)

    def test_save_failure_marks_prepared_devices_unregistered(self):
        preview = self.preview()
        with patch.object(importer, "save_import", side_effect=OSError(self.secret)):
            job = self.wait_job(self.start(preview))
        self.assertEqual(job["state"], "failed")
        self.assertEqual((job["successful"], job["failed"]), (0, 1))
        self.assertFalse(job["results"][0]["ok"])
        self.assertEqual(self.config.read_bytes(), self.original_bytes)

    def test_running_job_rejects_second_start_without_consuming_its_token(self):
        first = self.preview(self.payload(skip_key_install=False, ssh_key=str(self.key)))
        second = self.preview()
        entered, release = threading.Event(), threading.Event()
        self.releases.append(release)

        def blocked_provision(*args):
            entered.set()
            if not release.wait(5):
                raise importer.ImportErrorSafe("fixture timed out")

        with patch.object(importer, "provision_device", side_effect=blocked_provision):
            job_id = self.start(first)
            self.assertTrue(entered.wait(3))
            status, response, _ = self.request("POST", "/api/import/start", {"token": second["token"]})
            self.assertEqual(status, 409, response)
            release.set()
            self.wait_job(job_id)
        self.assertEqual(self.wait_job(self.start(second))["state"], "done")

    def test_expired_or_evicted_token_cannot_start(self):
        preview = self.preview()
        with patch.object(web_import, "PREVIEW_TTL", 0):
            status, response, _ = self.request("POST", "/api/import/start", {"token": preview["token"]})
        self.assertEqual(status, 410, response)
        with patch.object(web_import, "MAX_RETAINED", 2):
            oldest = self.preview()
            self.preview()
            self.preview()
            status, response, _ = self.request("POST", "/api/import/start", {"token": oldest["token"]})
        self.assertEqual(status, 410, response)
        self.assertEqual(self.config.read_bytes(), self.original_bytes)

    def test_cross_site_and_nonlocal_hosts_are_rejected(self):
        for headers in ({"Origin": "http://outside.invalid"}, {"Origin": "null"},
                        {"Sec-Fetch-Site": "cross-site"}, {"Host": "outside.invalid"},
                        {"Host": "127.0.0.1:65536"}, {"Host": "127.0.0.1.attacker.invalid"}):
            with self.subTest(headers=headers):
                # Rejected headers must not require consuming an upload body.
                # Sending no body also avoids a Windows localhost RST race when
                # the server has already closed the rejected HTTP/1.0 request.
                status, response, _ = self.request("POST", "/api/import/preview", body=b"",
                                                   headers={"Content-Type": "application/json", **headers})
                self.assertEqual(status, 403, response)
                self.assertFalse(response["ok"])
        preview = self.preview()
        status, response, _ = self.request("POST", "/api/import/start", body=b"",
                                           headers={"Content-Type": "application/json",
                                                    "Origin": "http://localhost:%d" % self.port})
        self.assertEqual(status, 403, response)
        status, response, _ = self.request("GET", "/api/import/jobs/not-a-job",
                                           headers={"Origin": "http://outside.invalid"})
        self.assertEqual(status, 403, response)

    def test_same_origin_and_localhost_are_allowed(self):
        status, response, _ = self.request("POST", "/api/import/preview", self.payload(),
                                           headers={"Host": "localhost:%d" % self.port,
                                                    "Origin": "http://localhost:%d" % self.port})
        self.assertEqual(status, 200, response)

    def test_wrong_field_types_are_rejected_instead_of_silently_defaulted(self):
        for changes in ({"filename": 1}, {"file_base64": []}, {"sheet": []},
                        {"sheet": False}, {"header_row": True}, {"header_row": "1"},
                        {"skip_key_install": "false"}, {"ssh_key": []}, {"ssh_key": False}):
            with self.subTest(fields=changes):
                self.assert_failed_request(self.payload(**changes))

    def test_invalid_json_base64_and_content_type_are_rejected(self):
        self.assert_failed_request(self.payload(file_base64="%%%"), 400)
        status, response, _ = self.request("POST", "/api/import/preview", body=b"{bad",
                                           headers={"Content-Type": "application/json"})
        self.assertEqual(status, 400, response)
        status, response, _ = self.request("POST", "/api/import/preview", body=b"",
                                           headers={"Content-Type": "text/plain"})
        self.assertEqual(status, 415, response)

    def test_oversize_request_file_and_device_count_are_rejected(self):
        status, response, _ = self.request("POST", "/api/import/preview", body=b"",
                                           headers={"Content-Type": "application/json",
                                                    "Content-Length": str(web_import.MAX_REQUEST_BYTES + 1)})
        self.assertEqual(status, 413, response)
        with patch.object(web_import, "MAX_FILE_BYTES", 32):
            self.assert_failed_request(self.payload(file_base64=base64.b64encode(b"x" * 33).decode()), 413)
        rows = [["IP", "账号", "密码"], ["192.0.2.1", "operator", self.secret],
                ["192.0.2.2", "operator", self.secret]]
        with patch.object(web_import, "MAX_DEVICES", 1):
            self.assert_failed_request(self.payload(rows), 400)

    def test_legacy_routes_work_and_original_page_gets_one_asset_injection(self):
        status, page, _ = self.request("GET", "/")
        self.assertEqual(status, 200)
        self.assertEqual(page.count(b'src="/import-ui.js"'), 1)
        self.assertEqual(page.count(b'href="/import-ui.css"'), 1)
        for asset in ("/import-ui.js", "/import-ui.css"):
            status, content, _ = self.request("GET", asset)
            self.assertEqual(status, 200)
            self.assertGreater(len(content), 100)
        status, devices, _ = self.request("GET", "/api/devices")
        self.assertEqual(status, 200)
        self.assertEqual(devices["devices"][0]["ip"], "192.0.2.99")
        status, response, _ = self.request("POST", "/api/devices",
                                           {"action": "update", "ip": "192.0.2.99", "label": "renamed"})
        self.assertEqual(status, 200)
        self.assertTrue(response["ok"])
        self.assertEqual(json.loads(self.config.read_text(encoding="utf-8"))["devices"][0]["label"], "renamed")
        status, response, _ = self.request("GET", "/api/import/jobs/nonexistent")
        self.assertEqual(status, 404, response)

    def test_wrapper_does_not_duplicate_assets_if_applied_twice(self):
        captured = []

        class Base:
            def _send(self, code, ctype, body):
                captured.append(body)

        handler = web_import.with_import(web_import.with_import(Base, lambda: self.config),
                                         lambda: self.config)
        instance = handler()
        instance._send(200, "text/html; charset=utf-8", b"<html><body>fixture</body></html>")
        self.assertEqual(captured[0].count(b'src="/import-ui.js"'), 1)
        self.assertEqual(captured[0].count(b'href="/import-ui.css"'), 1)


class UploadReaderTests(unittest.TestCase):
    """File and memory readers must have identical parsing and validation rules."""

    def test_csv_and_tsv_upload_match_cli_without_accessing_disk(self):
        secret = "  000123 special-'$  "
        with tempfile.TemporaryDirectory() as directory:
            for suffix, delimiter in ((".csv", ","), (".tsv", "\t")):
                with self.subTest(suffix=suffix):
                    output = io.StringIO(newline="")
                    csv.writer(output, delimiter=delimiter).writerows(
                        [["IP", "账号", "密码"], ["192.0.2.1", "operator", secret]])
                    content = output.getvalue().encode("utf-8-sig")
                    path = Path(directory) / ("environments" + suffix)
                    path.write_bytes(content)
                    expected = importer.read_rows(path)
                    with patch.object(Path, "read_bytes", side_effect=AssertionError("upload must not read file paths")):
                        actual = importer.read_upload(content, "../../not-a-server-path" + suffix)
                    self.assertEqual(actual, expected)
                    self.assertEqual(actual[0].password, secret)

    @unittest.skipUnless(importlib.util.find_spec("openpyxl"), "openpyxl not installed")
    def test_xlsx_and_xlsm_upload_match_file_reader(self):
        from openpyxl import Workbook
        with tempfile.TemporaryDirectory() as directory:
            for suffix in (".xlsx", ".xlsm"):
                with self.subTest(suffix=suffix):
                    book = Workbook()
                    book.active.title = "ignored"
                    sheet = book.create_sheet("环境表")
                    sheet.append(["Exported inventory"])
                    sheet.append(["IP", "账号", "密码"])
                    sheet.append(["192.0.2.1", "operator", "000123"])
                    buffer = io.BytesIO()
                    book.save(buffer)
                    book.close()
                    content = buffer.getvalue()
                    path = Path(directory) / ("environments" + suffix)
                    path.write_bytes(content)
                    expected = importer.read_rows(path, sheet="环境表", header_row=2)
                    with patch.object(Path, "read_bytes", side_effect=AssertionError("upload must stay in memory")), \
                            patch.object(tempfile, "NamedTemporaryFile", side_effect=AssertionError("no upload temp file")):
                        actual = importer.read_upload(content, path.name, sheet="环境表", header_row=2)
                    self.assertEqual(actual, expected)

    @unittest.skipUnless(importlib.util.find_spec("xlwt") and importlib.util.find_spec("xlrd"),
                         "optional legacy Excel fixture generator not installed")
    def test_xls_upload_matches_file_reader(self):
        import xlwt
        book = xlwt.Workbook()
        sheet = book.add_sheet("环境表")
        for row_number, row in enumerate([["IP", "账号", "密码"], ["192.0.2.1", "operator", "000123"]]):
            for column, value in enumerate(row):
                sheet.write(row_number, column, value)
        buffer = io.BytesIO()
        book.save(buffer)
        content = buffer.getvalue()
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "environments.xls"
            path.write_bytes(content)
            expected = importer.read_rows(path, sheet="环境表")
            with patch.object(Path, "read_bytes", side_effect=AssertionError("upload must stay in memory")):
                actual = importer.read_upload(content, path.name, sheet="环境表")
        self.assertEqual(actual, expected)


if __name__ == "__main__":
    unittest.main()
