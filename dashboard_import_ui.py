"""Optional web import adapter; the original dashboard needs only a handler wrapper.

Uploaded files and passwords stay in memory. Configuration persistence and SSH
provisioning are shared with the command-line importer.
"""

from __future__ import annotations

import base64
import binascii
import copy
import importlib.util
import json
from pathlib import Path
import re
import secrets
import shutil
import threading
import time
import weakref
from urllib.parse import urlsplit

import import_devices as importer


MAX_FILE_BYTES = 10 * 1024 * 1024
MAX_REQUEST_BYTES = ((MAX_FILE_BYTES + 2) // 3) * 4 + 8192
MAX_DEVICES = 1000
PREVIEW_TTL = 10 * 60
JOB_TTL = 30 * 60
MAX_RETAINED = 16
SSH_TIMEOUT = 15
_LOCAL_HOST = re.compile(r"(?:127\.0\.0\.1|localhost)(?::([0-9]{1,5}))?\Z", re.I)
_ASSETS = {"/import-ui.js": ("dashboard_import.js", "application/javascript; charset=utf-8"),
           "/import-ui.css": ("dashboard_import.css", "text/css; charset=utf-8")}
_INJECTION = (b'<link rel="stylesheet" href="/import-ui.css">'
              b'<script src="/import-ui.js" defer></script>')


class RequestError(Exception):
    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


class ImportManager:
    """Small in-memory, process-local queue. Only one import can run at once."""

    def __init__(self, config_path_callback):
        self.config_path_callback = config_path_callback
        self.lock = threading.RLock()
        self.previews = {}
        self.jobs = {}
        self.active_job = None
        # Lazy expiry enforces token validity; the reaper also releases idle
        # uploads' credentials even if no further browser request is made.
        threading.Thread(target=self._reap, args=(weakref.ref(self),), daemon=True,
                         name="npu-import-expiry").start()

    @staticmethod
    def _reap(reference):
        while True:
            time.sleep(30)
            manager = reference()
            if manager is None:
                return
            with manager.lock:
                manager._clean()
            del manager

    def _clean(self):
        now = time.monotonic()
        self.previews = {key: item for key, item in self.previews.items()
                         if now - item["at"] < PREVIEW_TTL}
        self.jobs = {key: job for key, job in self.jobs.items()
                     if job["state"] == "running" or now - job["at"] < JOB_TTL}

    def _config_path(self):
        return Path(self.config_path_callback()).expanduser().resolve()

    def preview(self, payload):
        if not isinstance(payload, dict):
            raise RequestError(400, "请求内容必须是 JSON 对象。")
        filename = payload.get("filename")
        encoded = payload.get("file_base64")
        if not isinstance(filename, str) or len(filename) > 255:
            raise RequestError(400, "请选择有效的表格文件。")
        if not isinstance(encoded, str) or len(encoded) > ((MAX_FILE_BYTES + 2) // 3) * 4:
            raise RequestError(413, "单个文件最多 10 MiB。")
        try:
            content = base64.b64decode(encoded, validate=True)
        except (binascii.Error, ValueError):
            raise RequestError(400, "上传文件编码不正确，请重新选择文件。") from None
        if len(content) > MAX_FILE_BYTES:
            raise RequestError(413, "单个文件最多 10 MiB。")
        sheet = payload.get("sheet")
        if sheet is not None and (not isinstance(sheet, str) or len(sheet) > 256):
            raise RequestError(400, "工作表名称不正确。")
        sheet = sheet or None
        header = payload.get("header_row", 1)
        if type(header) is not int or not 1 <= header <= 100000:
            raise RequestError(400, "表头行号必须为 1 到 100000 之间的整数。")
        skip = payload.get("skip_key_install", False)
        if type(skip) is not bool:
            raise RequestError(400, "导入方式不正确。")
        key = payload.get("ssh_key")
        if key is not None:
            if not isinstance(key, str) or len(key) > 512 or any(c in key for c in "\x00\r\n"):
                raise RequestError(400, "SSH 私钥路径不正确。")
            key = str(Path(key).expanduser().resolve()) if key.strip() else None
        rows = importer.read_upload(content, filename, sheet, header, max_devices=MAX_DEVICES)
        store = importer.load_config(self._config_path())
        merged = importer.merge_config(store, rows, key)
        existing = {device["ip"] for device in store.get("devices", [])}
        by_ip = {device["ip"]: device for device in merged["devices"]}
        public = [{"ip": row.ip, "ssh_user": row.ssh_user,
                   "label": by_ip[row.ip].get("label", ""),
                   "enabled": bool(by_ip[row.ip].get("enabled", True)),
                   "action": "update" if row.ip in existing else "add"} for row in rows]
        token = secrets.token_urlsafe(32)
        job_id = secrets.token_urlsafe(24)
        with self.lock:
            self._clean()
            # Bounded storage; evict the oldest unused preview if necessary.
            while len(self.previews) >= MAX_RETAINED:
                self.previews.pop(next(iter(self.previews)))
            self.previews[token] = {"at": time.monotonic(), "rows": rows,
                                    "skip": skip, "key": key, "job_id": job_id}
        added = sum(row.ip not in existing for row in rows)
        return {"ok": True, "token": token, "job_id": job_id, "rows": public,
                "added": added, "updated": len(rows) - added, "total": len(rows)}

    def start(self, payload):
        if not isinstance(payload, dict) or not isinstance(payload.get("token"), str):
            raise RequestError(400, "请先选择文件并预览。")
        with self.lock:
            self._clean()
            if self.active_job is not None:
                raise RequestError(409, "已有导入任务正在运行，请完成后再导入。")
            preview = self.previews.get(payload["token"])
            if preview is None:
                raise RequestError(410, "预览已过期或已使用，请重新预览。")
            job_id = preview["job_id"]
            # Resolve exactly the running dashboard's config, never a client path.
            config = self._config_path()
            job = {"ok": True, "state": "running", "total": len(preview["rows"]),
                   "completed": 0, "successful": 0, "failed": 0, "results": [],
                   "message": "正在准备导入。", "backup": False,
                   "at": time.monotonic()}
            self.jobs[job_id] = job
            self.active_job = job_id
            # Keep completed records bounded without discarding the active task.
            while len(self.jobs) > MAX_RETAINED:
                oldest = next(key for key in self.jobs if key != job_id)
                self.jobs.pop(oldest)
            worker = threading.Thread(target=self._run, args=(job_id, preview, config), daemon=True,
                                      name="npu-dashboard-import")
            try:
                worker.start()
            except Exception:
                self.jobs.pop(job_id, None)
                self.active_job = None
                raise RequestError(503, "暂时无法启动导入任务，请稍后重试。") from None
            self.previews.pop(payload["token"])
        return {"ok": True, "job_id": job_id}

    def status(self, job_id):
        with self.lock:
            self._clean()
            job = self.jobs.get(job_id)
            if job is None:
                raise RequestError(404, "找不到该导入任务，任务可能尚未启动或已过期。")
            return {key: copy.deepcopy(value) for key, value in job.items() if key != "at"}

    def _update(self, job_id, **changes):
        with self.lock:
            self.jobs[job_id].update(changes)

    def _run(self, job_id, preview, config):
        rows = preview.pop("rows")
        skip, override = preview["skip"], preview["key"]
        successful, results = [], []
        attempted = False
        try:
            store = importer.load_config(config)
            if not config.parent.is_dir():
                raise importer.ImportErrorSafe("配置目录不存在，未登记设备。")
            keys = None
            if skip:
                if override is not None and not Path(override).is_file():
                    raise importer.ImportErrorSafe("指定的 SSH 私钥不存在，未登记设备。")
            else:
                if importlib.util.find_spec("paramiko") is None:
                    raise importer.ImportErrorSafe("缺少 SSH 导入依赖，请在运行面板的 Python 中安装 requirements-import.txt 后重启面板。")
                if not shutil.which("ssh"):
                    raise importer.ImportErrorSafe("未找到 OpenSSH 客户端，未登记设备。")
                keys = {row.ip: str(importer.resolve_key(store, row, override)) for row in rows}
                for key in set(keys.values()):
                    importer._public_key(Path(key))
            self._update(job_id, message="正在登记设备。" if skip else "正在配置并验证公钥认证。")
            for row in rows:
                try:
                    if not skip:
                        attempted = True
                        importer.provision_device(row, Path(keys[row.ip]), SSH_TIMEOUT)
                    successful.append(row)
                    result = {"ip": row.ip, "ssh_user": row.ssh_user, "ok": True,
                              "message": "已准备登记。" if skip else "公钥验证通过，等待保存。"}
                except importer.ImportErrorSafe as error:
                    result = {"ip": row.ip, "ssh_user": row.ssh_user, "ok": False,
                              "message": str(error)}
                except Exception:
                    result = {"ip": row.ip, "ssh_user": row.ssh_user, "ok": False,
                              "message": "该设备认证或公钥配置失败，未登记。"}
                results.append(result)
                self._update(job_id, completed=len(results), results=copy.deepcopy(results),
                             failed=len(results) - len(successful))
            backup = None
            if successful:
                self._update(job_id, message="正在保存设备配置。")
                backup = importer.save_import(config, successful, override, keys)
            for result in results:
                if result["ok"]:
                    result["message"] = "已登记。" if skip else "公钥验证通过，已登记。"
            failed = len(rows) - len(successful)
            message = "导入完成：已登记 %d 台，失败 %d 台。" % (len(successful), failed)
            self._update(job_id, state="done", completed=len(rows), successful=len(successful),
                         failed=failed, results=results, message=message, backup=backup is not None,
                         at=time.monotonic())
        except importer.ImportErrorSafe as error:
            self._fail(job_id, len(rows), results, str(error), attempted)
        except Exception:
            self._fail(job_id, len(rows), results, "导入发生错误，请检查依赖、网络和配置权限。", attempted)
        finally:
            # Neither jobs nor results retain the rows/passwords after completion.
            rows.clear()
            successful.clear()
            with self.lock:
                self.active_job = None

    def _fail(self, job_id, total, results, message, attempted):
        for result in results:
            if result["ok"]:
                result["ok"] = False
                result["message"] = "配置未保存，未登记。"
        if attempted:
            message += " 本次未登记设备；部分远端可能已安装公钥。"
        else:
            message += " 本次未登记设备。"
        self._update(job_id, state="failed", completed=total, successful=0, failed=total,
                     results=results, message=message, at=time.monotonic())


def _check_origin(handler):
    host = handler.headers.get("Host", "")
    match = _LOCAL_HOST.fullmatch(host)
    if match is None or (match.group(1) and not 1 <= int(match.group(1)) <= 65535):
        raise RequestError(403, "导入功能仅允许通过本机面板地址访问。")
    origin = handler.headers.get("Origin")
    if (origin is not None and origin.lower() != ("http://" + host).lower()
            or handler.headers.get("Sec-Fetch-Site", "").lower() == "cross-site"):
        raise RequestError(403, "导入请求必须来自当前面板。")


def _read_json(handler, maximum):
    _check_origin(handler)
    if handler.headers.get("Content-Type", "").split(";", 1)[0].strip().lower() != "application/json":
        raise RequestError(415, "请使用 JSON 格式提交导入请求。")
    if handler.headers.get("Transfer-Encoding"):
        raise RequestError(400, "不支持分块上传，请重新选择文件。")
    try:
        length = int(handler.headers.get("Content-Length", ""))
    except ValueError:
        raise RequestError(411, "上传请求缺少有效长度。") from None
    if length < 1 or length > maximum:
        raise RequestError(413, "上传文件过大或请求为空。")
    connection = getattr(handler, "connection", None)
    previous_timeout = connection.gettimeout() if connection is not None else None
    try:
        if connection is not None:
            connection.settimeout(30)
        body = handler.rfile.read(length)
        if len(body) != length:
            raise RequestError(400, "上传未完成，请重试。")
    except OSError:
        raise RequestError(408, "上传超时或连接中断，请重试。") from None
    finally:
        if connection is not None:
            connection.settimeout(previous_timeout)
    try:
        payload = json.loads(body.decode("utf-8"))
    except (ValueError, UnicodeError):
        raise RequestError(400, "无法读取导入请求，请重试。") from None
    if not isinstance(payload, dict):
        raise RequestError(400, "请求内容必须是 JSON 对象。")
    return payload


def with_import(base_handler, config_path_callback):
    """Add import assets/endpoints to a dashboard handler without editing its UI."""
    manager = ImportManager(config_path_callback)

    class ImportHandler(base_handler):
        import_manager = manager

        def _send(self, code, ctype, body):
            if code == 200 and ctype.split(";", 1)[0] == "text/html" and b"/import-ui.js" not in body:
                if b"</body>" in body:
                    body = body.replace(b"</body>", _INJECTION + b"</body>", 1)
                else:
                    body += _INJECTION
            super()._send(code, ctype, body)

        def _import_json(self, code, payload):
            self._send(code, "application/json; charset=utf-8",
                       json.dumps(payload, ensure_ascii=False).encode("utf-8"))

        def do_GET(self):
            path = urlsplit(self.path).path
            if path in _ASSETS:
                try:
                    _check_origin(self)
                    filename, ctype = _ASSETS[path]
                    self._send(200, ctype, Path(__file__).with_name(filename).read_bytes())
                except RequestError as error:
                    self._import_json(error.status, {"ok": False, "message": str(error)})
                except OSError:
                    self._import_json(503, {"ok": False, "message": "导入界面文件不可用，请检查安装。"})
            elif path.startswith("/api/import/jobs/"):
                try:
                    _check_origin(self)
                    self._import_json(200, manager.status(path.rsplit("/", 1)[-1]))
                except RequestError as error:
                    self._import_json(error.status, {"ok": False, "message": str(error)})
                except Exception:
                    self._import_json(500, {"ok": False, "message": "无法获取导入进度。"})
            else:
                super().do_GET()

        def do_POST(self):
            path = urlsplit(self.path).path
            if path not in {"/api/import/preview", "/api/import/start"}:
                return super().do_POST()
            try:
                payload = _read_json(self, MAX_REQUEST_BYTES if path.endswith("/preview") else 4096)
                result = manager.preview(payload) if path.endswith("/preview") else manager.start(payload)
                self._import_json(200 if path.endswith("/preview") else 202, result)
            except RequestError as error:
                self._import_json(error.status, {"ok": False, "message": str(error)})
            except importer.ImportErrorSafe as error:
                self._import_json(400, {"ok": False, "message": str(error)})
            except Exception:
                self._import_json(500, {"ok": False, "message": "导入请求失败，请检查表格和配置。"})

    return ImportHandler
