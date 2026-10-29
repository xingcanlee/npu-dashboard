#!/usr/bin/env python3
"""Import IP/account/password tables into the local NPU dashboard.

Passwords are used only to install an existing SSH public key. They are never
written to devices.json. Use --dry-run to validate, or --skip-key-install when
the accounts already accept the dashboard's SSH key.
"""

from __future__ import annotations

import argparse
import copy
import csv
import io
from dataclasses import dataclass, field
from datetime import datetime
import ipaddress
import json
import logging
import math
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import zipfile
from typing import Optional


class ImportErrorSafe(Exception):
    """A user-facing error which never contains a cell value or SSH output."""


@dataclass(frozen=True)
class DeviceRow:
    ip: str
    ssh_user: str
    password: str = field(repr=False)
    label: Optional[str] = None
    enabled: Optional[bool] = None
    source: str = ""


ALIASES = {
    "ip": {"ip", "ip地址", "主机ip", "主机地址", "主机", "host", "hostname", "address"},
    "ssh_user": {"账号", "帐号", "账户", "帐户", "用户名", "用户", "ssh用户", "ssh账号", "user", "username", "account", "sshuser"},
    "password": {"密码", "登录密码", "ssh密码", "password", "passwd", "pwd"},
    "label": {"备注", "环境", "环境名称", "名称", "说明", "label", "name", "remark", "description"},
    "enabled": {"启用", "是否启用", "enabled", "enable"},
}
USERNAME_RE = re.compile(r"[A-Za-z_][A-Za-z0-9_.-]{0,62}\$?\Z")
HOST_LABEL_RE = re.compile(r"[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\Z")
SUPPORTED = {".xlsx", ".xlsm", ".xls", ".csv", ".tsv"}


def _header(value):
    return re.sub(r"[\s_\-]+", "", str(value or "")).casefold().lstrip("\ufeff")


def _columns(values):
    columns = {}
    for index, value in enumerate(values):
        name = _header(value)
        for canonical, aliases in ALIASES.items():
            if name in aliases:
                if canonical in columns:
                    raise ImportErrorSafe("表头有重复的同义列，请每种字段只保留一列。")
                columns[canonical] = index
    missing = [name for name in ("ip", "ssh_user", "password") if name not in columns]
    if missing:
        raise ImportErrorSafe("缺少必需表头：IP、账号、密码（支持常见中英文列名）。")
    return columns


def _host(value, source):
    if not isinstance(value, str) or not value.strip():
        raise ImportErrorSafe(source + "：IP/主机名必须为非空文本。")
    host = value.strip()
    if len(host) > 64 or host.startswith("-"):
        raise ImportErrorSafe(source + "：IP/主机名格式不合法。")
    try:
        parsed = ipaddress.ip_address(host)
    except ValueError:
        if re.fullmatch(r"[0-9.]+", host) or not all(HOST_LABEL_RE.fullmatch(part) for part in host.split(".")):
            raise ImportErrorSafe(source + "：IP/主机名格式不合法。") from None
        return host.lower()
    if parsed.version != 4:
        raise ImportErrorSafe(source + "：当前巡检面板只支持 IPv4 地址或主机名。")
    return str(parsed)


def _enabled(value, source):
    if value is None or value == "":
        return None
    if isinstance(value, bool):
        return value
    if isinstance(value, (int, float)) and value in (0, 1):
        return bool(value)
    text = str(value).strip().casefold()
    if not text:
        return None
    if text in {"1", "true", "yes", "y", "on", "是", "启用"}:
        return True
    if text in {"0", "false", "no", "n", "off", "否", "禁用", "停用", "屏蔽"}:
        return False
    raise ImportErrorSafe(source + "：启用列请使用 是/否、true/false 或 1/0。")


def _parse_row(values, columns, number, formulas=()):
    source = "第 %d 行" % number
    if all(value is None or value == "" for value in values):
        return None
    if any(index in formulas for index in columns.values()):
        raise ImportErrorSafe(source + "：导入列包含公式或错误值，请先粘贴为文本/值。")

    def cell(name):
        index = columns.get(name)
        return values[index] if index is not None and index < len(values) else None

    ip = _host(cell("ip"), source)
    user = cell("ssh_user")
    if not isinstance(user, str) or not USERNAME_RE.fullmatch(user.strip()):
        raise ImportErrorSafe(source + "：账号格式不合法，请使用 Linux SSH 用户名。")
    password = cell("password")
    if not isinstance(password, str) or not password:
        raise ImportErrorSafe(source + "：密码必须为非空文本；Excel 中请先将密码列设为文本格式。")
    if any(character in password for character in ("\x00", "\r", "\n")):
        raise ImportErrorSafe(source + "：密码不能含 NUL 或换行符。")
    label = cell("label")
    if label is not None:
        label = str(label).strip()
    return DeviceRow(ip, user.strip(), password, label, _enabled(cell("enabled"), source), source)


def _select_sheet(names, sheet):
    if sheet is None:
        return names[0]
    if sheet not in names:
        raise ImportErrorSafe("找不到指定工作表，请使用工作表的完整名称。")
    return sheet


def _table_rows(path, sheet, header_row, content=None):
    """Yield (row_number, values, formula_column_indexes)."""
    suffix = path.suffix.lower()
    if suffix in {".csv", ".tsv"}:
        if sheet is not None:
            raise ImportErrorSafe("CSV/TSV 不支持 --sheet。")
        try:
            raw = path.read_bytes() if content is None else content
            try:
                content = raw.decode("utf-8-sig")
            except UnicodeDecodeError:
                content = raw.decode("gb18030")
            delimiter = "\t" if suffix == ".tsv" else ","
            if suffix == ".csv":
                try:
                    delimiter = csv.Sniffer().sniff(content[:8192], delimiters=",;\t").delimiter
                except csv.Error:
                    pass
            for number, row in enumerate(csv.reader(io.StringIO(content, newline=""), delimiter=delimiter, strict=True), 1):
                if number >= header_row:
                    yield number, row, ()
        except (UnicodeError, csv.Error, OSError):
            raise ImportErrorSafe("无法读取 CSV/TSV，请检查编码和分隔符。") from None
    elif suffix in {".xlsx", ".xlsm"}:
        try:
            from openpyxl import load_workbook
        except ImportError:
            raise ImportErrorSafe("读取 xlsx/xlsm 需要 openpyxl，请安装 requirements-import.txt。") from None
        workbook = None
        try:
            source = path if content is None else io.BytesIO(content)
            workbook = load_workbook(source, read_only=True, data_only=False, keep_links=False)
            worksheet = workbook[_select_sheet(workbook.sheetnames, sheet)]
            for number, cells in enumerate(worksheet.iter_rows(min_row=header_row), header_row):
                yield number, [cell.value for cell in cells], {index for index, cell in enumerate(cells) if cell.data_type in {"f", "e"}}
        except ImportErrorSafe:
            raise
        except Exception:
            raise ImportErrorSafe("无法读取 Excel，请检查文件是否损坏、被加密或格式与扩展名不符。") from None
        finally:
            if workbook is not None:
                workbook.close()
    elif suffix == ".xls":
        try:
            import xlrd
        except ImportError:
            raise ImportErrorSafe("读取 xls 需要 xlrd，请安装 requirements-import.txt。") from None
        workbook = None
        try:
            workbook = (xlrd.open_workbook(str(path), on_demand=True) if content is None
                        else xlrd.open_workbook(file_contents=content, on_demand=True))
            worksheet = workbook.sheet_by_name(_select_sheet(workbook.sheet_names(), sheet))
            for number in range(header_row, worksheet.nrows + 1):
                values = []
                for cell in worksheet.row(number - 1):
                    # BIFF formula expressions are not exposed by xlrd. Numeric,
                    # date and error password cells are rejected by _parse_row.
                    value = cell.value
                    if cell.ctype in (xlrd.XL_CELL_EMPTY, xlrd.XL_CELL_BLANK):
                        value = None
                    elif cell.ctype == xlrd.XL_CELL_BOOLEAN:
                        value = bool(value)
                    values.append(value)
                yield number, values, ()
        except ImportErrorSafe:
            raise
        except Exception:
            raise ImportErrorSafe("无法读取 xls，请检查文件是否损坏、被加密或实际为 HTML 表格。") from None
        finally:
            if workbook is not None:
                workbook.release_resources()


def read_rows(path: Path, sheet: Optional[str] = None, header_row: int = 1) -> list[DeviceRow]:
    """Read and validate the whole input before performing any side effects."""
    path = Path(path)
    if header_row < 1:
        raise ImportErrorSafe("--header-row 必须是从 1 开始的正整数。")
    if path.suffix.lower() not in SUPPORTED:
        raise ImportErrorSafe("支持的格式：.xlsx、.xlsm、.xls、.csv、.tsv。")
    if not path.is_file():
        raise ImportErrorSafe("输入表格不存在或不是文件。")
    return _collect_rows(iter(_table_rows(path, sheet, header_row)))


def read_upload(content: bytes, filename: str, sheet: Optional[str] = None,
                header_row: int = 1, *, max_devices: Optional[int] = None) -> list[DeviceRow]:
    """Parse an uploaded table entirely in memory, without creating temp files."""
    if not isinstance(content, bytes) or not content:
        raise ImportErrorSafe("上传文件为空。")
    if not isinstance(filename, str) or Path(filename).suffix.lower() not in SUPPORTED:
        raise ImportErrorSafe("支持的格式：.xlsx、.xlsm、.xls、.csv、.tsv。")
    if type(header_row) is not int or header_row < 1:
        raise ImportErrorSafe("表头行号必须是从 1 开始的正整数。")
    # Only the suffix is used. A client filename can never select a server path.
    path = Path("upload" + Path(filename).suffix.lower())
    if path.suffix in {".xlsx", ".xlsm"}:
        try:
            with zipfile.ZipFile(io.BytesIO(content)) as archive:
                if sum(entry.file_size for entry in archive.infolist()) > 64 * 1024 * 1024:
                    raise ImportErrorSafe("Excel 解压后过大，请拆分表格后导入。")
        except (zipfile.BadZipFile, OSError):
            raise ImportErrorSafe("无法读取 Excel，请检查文件格式。") from None
    return _collect_rows(iter(_table_rows(path, sheet, header_row, content)), max_devices)


def _collect_rows(iterator, max_devices=None):
    try:
        _, header, _ = next(iterator)
        columns = _columns(header)
        result = []
        by_ip = {}
        for scanned, (number, values, formulas) in enumerate(iterator, 1):
            if max_devices is not None and scanned > max_devices * 20:
                raise ImportErrorSafe("表格行数过多，请删除空行或拆分后导入。")
            row = _parse_row(values, columns, number, formulas)
            if row is None:
                continue
            previous = by_ip.get(row.ip)
            if previous:
                old = (previous.ssh_user, previous.password, previous.label, previous.enabled)
                new = (row.ssh_user, row.password, row.label, row.enabled)
                if old != new:
                    raise ImportErrorSafe("第 %d 行：同一 IP 出现冲突账号、密码或配置，请先合并。" % number)
                continue
            result.append(row)
            by_ip[row.ip] = row
            if max_devices is not None and len(result) > max_devices:
                raise ImportErrorSafe("单次最多导入 %d 台设备，请拆分表格。" % max_devices)
        if not result:
            raise ImportErrorSafe("表格没有可导入的设备行。")
        return result
    except StopIteration:
        raise ImportErrorSafe("表格为空或指定的表头行不存在。") from None
    finally:
        iterator.close()


def load_config(path: Path) -> dict:
    """Load the original store strictly; never replace a malformed config."""
    path = Path(path)
    if not path.exists():
        return {"devices": []}
    try:
        store = json.loads(path.read_text(encoding="utf-8-sig"))
    except (OSError, UnicodeError, ValueError):
        raise ImportErrorSafe("现有配置无法读取或不是合法 JSON；未修改配置。") from None
    if not isinstance(store, dict) or not isinstance(store.get("devices", []), list):
        raise ImportErrorSafe("现有配置结构不正确；未修改配置。")
    if "settings" in store and not isinstance(store["settings"], dict):
        raise ImportErrorSafe("现有配置的 settings 不是对象；未修改配置。")
    seen = set()
    for device in store.get("devices", []):
        if not isinstance(device, dict) or not isinstance(device.get("ip"), str) or not device["ip"]:
            raise ImportErrorSafe("现有配置包含无效设备；未修改配置。")
        if device["ip"] in seen:
            raise ImportErrorSafe("现有配置有重复 IP；请先在设备管理中整理。")
        seen.add(device["ip"])
    return store


def merge_config(store: dict, rows: list[DeviceRow], ssh_key: Optional[str] = None) -> dict:
    """Merge by IP, preserving order, settings and all unrelated device fields."""
    merged = copy.deepcopy(store)
    devices = merged.setdefault("devices", [])
    by_ip = {device["ip"]: device for device in devices}
    for row in rows:
        device = by_ip.get(row.ip)
        if device is None:
            device = {"ip": row.ip, "label": "", "enabled": True}
            devices.append(device)
            by_ip[row.ip] = device
        device["ssh_user"] = row.ssh_user
        if row.label is not None:
            device["label"] = row.label
        if row.enabled is not None:
            device["enabled"] = row.enabled
        if ssh_key is not None:
            device["ssh_key"] = ssh_key
    return merged


def _snapshot(path):
    try:
        return path.read_bytes() if path.exists() else None
    except OSError:
        raise ImportErrorSafe("无法读取配置快照；未修改配置。") from None


def save_import(path: Path, rows: list[DeviceRow], ssh_key: Optional[str] = None, validated_keys=None):
    """Re-read before merging, back up, and replace with a complete UTF-8 JSON."""
    path = Path(path)
    if not path.parent.is_dir():
        raise ImportErrorSafe("配置所在目录不存在；未修改配置。")
    for attempt in range(3):
        before = _snapshot(path)
        store = load_config(path)
        if before != _snapshot(path):
            continue
        if validated_keys is not None:
            for row in rows:
                if str(resolve_key(store, row, ssh_key)) != validated_keys[row.ip]:
                    raise ImportErrorSafe("导入期间 SSH 密钥配置已改变，请重试；未修改配置。")
        merged = merge_config(store, rows, ssh_key)
        content = (json.dumps(merged, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
        if before == content:
            return None
        temporary = None
        backup = None
        try:
            with tempfile.NamedTemporaryFile(mode="wb", dir=path.parent, prefix=path.name + ".", suffix=".tmp", delete=False) as stream:
                temporary = Path(stream.name)
                stream.write(content)
                stream.flush()
                os.fsync(stream.fileno())
            if before != _snapshot(path):
                continue
            if before is not None:
                stamp = datetime.now().strftime("%Y%m%d-%H%M%S-%f")
                backup = path.with_name(path.name + "." + stamp + ".bak")
                with backup.open("xb") as stream:
                    stream.write(before)
                if os.name != "nt":
                    backup.chmod(0o600)
            if before != _snapshot(path):
                continue
            os.replace(temporary, path)
            temporary = None
            return backup
        except OSError:
            raise ImportErrorSafe("备份或写入配置失败；请检查文件权限和磁盘空间。") from None
        finally:
            if temporary is not None:
                try:
                    temporary.unlink(missing_ok=True)
                except OSError:
                    pass
    raise ImportErrorSafe("配置正被其他操作修改，请稍后重试；本次未覆盖配置。")


def resolve_key(store: dict, row: DeviceRow, override: Optional[str] = None) -> Path:
    devices = {device["ip"]: device for device in store.get("devices", [])}
    configured = override or devices.get(row.ip, {}).get("ssh_key") or store.get("settings", {}).get("ssh_key")
    if configured:
        if not isinstance(configured, str):
            raise ImportErrorSafe("SSH 密钥路径配置不合法。")
        key = Path(configured).expanduser().resolve()
        if not key.is_file():
            raise ImportErrorSafe("配置的 SSH 私钥不存在，请指定 --ssh-key。")
        return key
    directory = Path(os.environ.get("USERPROFILE") or Path.home()) / ".ssh"
    names = [directory / name for name in ("id_ed25519", "id_rsa", "id_ecdsa")]
    if directory.is_dir():
        names.extend(sorted(directory.glob("id_*")))
    for key in names:
        if key.is_file() and not key.name.endswith(".pub"):
            return key.resolve()
    raise ImportErrorSafe("未找到已有 SSH 私钥，请先生成密钥或使用 --ssh-key 指定。")


def _run(command, timeout):
    try:
        return subprocess.run(command, stdin=subprocess.DEVNULL, capture_output=True, timeout=timeout, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
    except (OSError, subprocess.TimeoutExpired):
        raise ImportErrorSafe("OpenSSH/ssh-keygen 不可用或执行超时，请检查安装和连接。") from None


def _public_key(key):
    public = Path(str(key) + ".pub")
    try:
        if public.is_file():
            text = public.read_text(encoding="utf-8").strip()
        else:
            result = _run(["ssh-keygen", "-y", "-P", "", "-f", str(key)], 10)
            if result.returncode:
                raise ImportErrorSafe("无法读取公钥；加密私钥请提供对应 .pub 文件并预先加载到 SSH agent。")
            text = result.stdout.decode("utf-8").strip()
    except (OSError, UnicodeError):
        raise ImportErrorSafe("无法读取 SSH 公钥文件。") from None
    if "\n" in text or "\r" in text or not re.fullmatch(r"(?:ssh-(?:rsa|ed25519)|ecdsa-sha2-[A-Za-z0-9-]+) [A-Za-z0-9+/=]+(?: [^\r\n]*)?", text):
        raise ImportErrorSafe("SSH 公钥格式不受支持，请使用单行 OpenSSH RSA/ED25519/ECDSA 公钥。")
    return text


def verify_key(row, key, timeout):
    result = _run([
        "ssh", "-i", str(key), "-o", "User=" + row.ssh_user,
        "-o", "HostName=" + row.ip,
        "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
        "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=" + os.devnull,
        "-o", "LogLevel=ERROR", "-o", "ConnectTimeout=" + str(max(1, math.ceil(timeout))),
        "-n", row.ip, "true",
    ], timeout + 5)
    if result.returncode:
        raise ImportErrorSafe("公钥认证验证失败；请检查账号、密钥及 SSH agent。")


def provision_device(row: DeviceRow, key: Path, timeout: float) -> None:
    """Use the password once, install the public key, verify with dashboard SSH."""
    try:
        import paramiko
    except ImportError:
        raise ImportErrorSafe("安装公钥需要 paramiko，请安装 requirements-import.txt。") from None
    public = _public_key(key)
    client = paramiko.SSHClient()
    # Match the dashboard's private-network trust policy. No known_hosts file
    # is written, and an existing known-host mismatch still causes an error.
    client.load_system_host_keys()
    client.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    # Paramiko can log peer-supplied diagnostics on authentication errors.
    # Keep them off console: only our fixed, credential-free errors are shown.
    logger = logging.getLogger("npu_dashboard_import.ssh")
    logger.addHandler(logging.NullHandler())
    logger.propagate = False
    client.set_log_channel(logger.name)
    try:
        client.connect(row.ip, username=row.ssh_user, password=row.password,
                       timeout=timeout, banner_timeout=timeout, auth_timeout=timeout,
                       channel_timeout=timeout, allow_agent=False, look_for_keys=False)
        command = (
            "umask 077; mkdir -p ~/.ssh && chmod 700 ~/.ssh && "
            "touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys && "
            "IFS= read -r key && "
            "{ grep -qxF -- \"$key\" ~/.ssh/authorized_keys || "
            "printf '\\n%s\\n' \"$key\" >> ~/.ssh/authorized_keys; }"
        )
        stdin, stdout, stderr = client.exec_command(command, timeout=timeout)
        stdin.write(public + "\n")
        stdin.flush()
        stdin.channel.shutdown_write()
        channel = stdout.channel
        deadline = time.monotonic() + timeout
        while not channel.exit_status_ready():
            if time.monotonic() >= deadline:
                raise ImportErrorSafe("远端公钥安装超时。")
            # Drain bounded output while waiting; never disclose it.
            if channel.recv_ready():
                channel.recv(32768)
            if channel.recv_stderr_ready():
                channel.recv_stderr(32768)
            time.sleep(0.05)
        if channel.recv_exit_status() != 0:
            raise ImportErrorSafe("远端公钥安装失败，请检查 .ssh 目录权限。")
    except ImportErrorSafe:
        raise
    except paramiko.AuthenticationException:
        raise ImportErrorSafe("SSH 账号或密码认证失败。") from None
    except paramiko.BadHostKeyException:
        raise ImportErrorSafe("SSH 主机密钥与已知记录不一致。") from None
    except (paramiko.SSHException, OSError, socket.timeout):
        raise ImportErrorSafe("SSH 连接失败或超时，请检查网络和 SSH 服务。") from None
    except Exception:
        raise ImportErrorSafe("公钥安装失败；未记录该设备。") from None
    finally:
        client.close()
    verify_key(row, key, timeout)


def _parser():
    parser = argparse.ArgumentParser(description="将 Excel/CSV 中的 IP、账号、密码导入 NPU 巡检面板；密码只用于一次性安装 SSH 公钥，不落盘。")
    parser.add_argument("file", type=Path, help="xlsx/xlsm/xls/csv/tsv 文件")
    parser.add_argument("--config", type=Path, default=Path(__file__).resolve().with_name("devices.json"), help="目标配置（默认脚本目录 devices.json）")
    parser.add_argument("--sheet", help="Excel 工作表完整名称，默认首个工作表")
    parser.add_argument("--header-row", type=int, default=1, help="表头行号，从 1 开始（默认 1）")
    parser.add_argument("--dry-run", action="store_true", help="仅完整校验及预览，不连接机器、不写文件")
    parser.add_argument("--skip-key-install", action="store_true", help="已有免密登录时，仅导入设备配置，不安装或验证公钥")
    parser.add_argument("--ssh-key", type=Path, help="已有 SSH 私钥路径；写入各导入设备的 ssh_key")
    parser.add_argument("--timeout", type=float, default=15, help="每阶段 SSH 超时秒数（默认 15）")
    return parser


def main(argv=None) -> int:
    args = _parser().parse_args(argv)
    try:
        if not math.isfinite(args.timeout) or args.timeout <= 0:
            raise ImportErrorSafe("--timeout 必须是正数。")
        config = args.config.expanduser().resolve()
        if config == args.file.expanduser().resolve():
            raise ImportErrorSafe("输入表格与目标配置不能是同一个文件。")
        rows = read_rows(args.file, args.sheet, args.header_row)
        store = load_config(config)
        override = str(args.ssh_key.expanduser().resolve()) if args.ssh_key else None
        # Validate merge without touching the original config or exposing rows.
        merge_config(store, rows, override)
        existing = {device["ip"] for device in store.get("devices", [])}
        added = sum(row.ip not in existing for row in rows)
        print("校验通过：%d 台设备，新增 %d 台，更新 %d 台。" % (len(rows), added, len(rows) - added))
        if args.dry_run:
            preview = {device["ip"]: device for device in merge_config(store, rows, override)["devices"]}
            for row in rows:
                print("%s：账号 %s，%s。" % (row.ip, row.ssh_user, "启用" if preview[row.ip].get("enabled", True) else "已屏蔽"))
            print("预览完成：未连接机器，未写入配置，密码未输出。")
            return 0
        if not config.parent.is_dir():
            raise ImportErrorSafe("配置所在目录不存在。")
        keys = None
        if args.skip_key_install:
            if override and not Path(override).is_file():
                raise ImportErrorSafe("--ssh-key 指定的私钥不存在。")
            successful = rows
        else:
            try:
                import paramiko  # noqa: F401 - check once before any side effect
            except ImportError:
                raise ImportErrorSafe("安装公钥需要 paramiko，请先运行 python -m pip install -r requirements-import.txt。") from None
            if not shutil.which("ssh"):
                raise ImportErrorSafe("未找到 OpenSSH 客户端 ssh，请先安装。")
            keys = {row.ip: str(resolve_key(store, row, override)) for row in rows}
            # Catch malformed or unreadable public keys before touching any host.
            for key in set(keys.values()):
                _public_key(Path(key))
            successful = []
            for row in rows:
                try:
                    provision_device(row, Path(keys[row.ip]), args.timeout)
                    successful.append(row)
                    print("%s %s：公钥认证通过。" % (row.source, row.ip))
                except ImportErrorSafe as error:
                    print("%s %s：%s 未导入该行。" % (row.source, row.ip, error), file=sys.stderr)
        if successful:
            backup = save_import(config, successful, override, keys)
            print("已写入 %d 台设备配置；原有其他设备和面板设置已保留。" % len(successful))
            if backup:
                print("已在配置同目录生成原配置 .bak 备份。")
            print("首次使用设备级账号/密钥功能请重启巡检服务；之后导入刷新网页即可。")
        failed = len(rows) - len(successful)
        if failed:
            print("%d 台失败，未修改这些设备的配置；排查后可重新导入。" % failed, file=sys.stderr)
            return 1
        return 0
    except ImportErrorSafe as error:
        print("错误：" + str(error), file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("已中断；当前批次未提交的设备不会写入配置。", file=sys.stderr)
        return 130
    except Exception:
        # Do not print tracebacks or arbitrary exception text: libraries can
        # include credential-bearing input in their exceptions.
        print("导入失败；请检查文件、依赖和配置权限。未输出凭据信息。", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
