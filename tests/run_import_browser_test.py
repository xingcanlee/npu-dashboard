"""Run the optional Playwright test against an isolated dashboard/config.

Requires Node + playwright (NODE_PATH may point to its installation) and Edge,
or set PLAYWRIGHT_CHANNEL to another installed Chromium channel.
"""
from __future__ import annotations

from http.server import ThreadingHTTPServer
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

import npu_dashboard as dashboard
from dashboard_import_ui import with_import


def main():
    node = os.environ.get("NODE_EXECUTABLE") or shutil.which("node")
    if not node:
        raise SystemExit("Node.js is required for the optional browser test.")
    with tempfile.TemporaryDirectory() as folder:
        config = Path(folder) / "devices.json"
        config.write_text(json.dumps({
            "devices": [{"ip": "192.0.2.99", "label": "Original device", "enabled": False}],
            "settings": {"auto_refresh": 0, "ssh_user": "root", "ssh_key": ""},
        }), encoding="utf-8")
        dashboard.DEVICES_FILE = str(config)
        dashboard._devices_fallback = lambda: str(Path(folder) / "fallback.json")
        # Any background page refresh remains local, with no SSH subprocess.
        dashboard.check_server = lambda ip, label: {
            "ip": ip, "label": label, "ok": True, "chips": [], "npu_procs": [],
            "containers_running": [], "containers_exited": [], "disks": [],
            "card_total": 0, "card_idle": 0, "card_busy": 0,
        }
        server = ThreadingHTTPServer(("127.0.0.1", 0),
                                     with_import(dashboard.Handler, lambda: str(config)))
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            url = "http://127.0.0.1:%d" % server.server_port
            result = subprocess.run([node, str(Path(__file__).with_name("import_ui_browser.cjs")), url],
                                    cwd=ROOT, check=False)
            if result.returncode:
                return result.returncode
            saved = json.loads(config.read_text(encoding="utf-8"))
            assert any(d["ip"] == "192.0.2.10" and d["ssh_user"] == "operator"
                       for d in saved["devices"]), "Browser import did not persist the account"
            assert "fixture-browser-password" not in config.read_text(encoding="utf-8")
            print("Browser import persisted only to the temporary configuration.")
            return 0
        finally:
            server.shutdown()
            server.server_close()
            thread.join(timeout=3)


if __name__ == "__main__":
    sys.exit(main())
