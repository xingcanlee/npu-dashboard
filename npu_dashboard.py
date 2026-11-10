# -*- coding: utf-8 -*-
"""
NPU 巡检面板（只读）
------------------------------------------------------------
每次浏览器刷新即触发一轮针对全部服务器的只读检查：
  - npu-smi info   : 每张卡每个 die 的健康 / AICore / HBM 占用
  - docker ps -a   : 容器清单
  - /proc/<pid>/cgroup : 把占用 NPU 的进程映射回容器名称
绝对只读：不 stop / 不 rm / 不 exec 进任何容器，不做任何变更。
设备清单可在页面「设备管理」里增删 / 临时屏蔽，支持逐台指定 SSH 账号 / 私钥；
新增设备时弹本地 cmd 让用户输入一次临时密码写入公钥，程序不保存任何密码。
本地监听 127.0.0.1:8765
"""
import atexit
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import webbrowser
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse, parse_qs

# pythonw（无窗口）下派生控制台程序（ssh / ssh-keygen / powershell）时，
# Windows 会为每个子进程新建一个控制台窗口——自动刷新时表现为疯狂弹窗。
# 统一压掉；只有「安装公钥」那个有意弹窗的 cmd 例外（见 spawn_key_install）。
CREATE_NO_WINDOW = 0x08000000 if os.name == "nt" else 0

# pythonw（无窗口）模式下 stdout/stderr 是 None：把日志接到本地文件，避免 print 崩溃
if sys.stdout is None or sys.stderr is None:
    try:
        _log_dir = os.path.join(os.environ.get("LOCALAPPDATA", os.path.expanduser("~")),
                                "npu-dashboard")
        os.makedirs(_log_dir, exist_ok=True)
        _logf = open(os.path.join(_log_dir, "log.txt"), "a", encoding="utf-8", buffering=1)
        sys.stdout = sys.stderr = _logf
    except Exception:  # noqa: BLE001
        pass

# ----------------------------------------------------------------------------
# SSH 连接参数（全部自动探测 / 可在「设备管理」里覆盖，便于打包分发）
#   - 私钥：~/.ssh 下自动探测 id_ed25519 / id_rsa / id_ecdsa，找不到再扫描 id_*
#   - 用户名：默认 root，可在页面里改
# 不依赖任何本机绝对路径，也不依赖 ~/.ssh/config 里的别名。
# ----------------------------------------------------------------------------
HOME_DIR = (os.environ.get("USERPROFILE") or os.environ.get("HOME")
            or os.path.expanduser("~") or "").strip()
SSH_DIR = os.path.join(HOME_DIR, ".ssh") if HOME_DIR else ""
# UserKnownHostsFile 指向黑洞设备，避免写本机 known_hosts 失败而打断连接
NULL_FILE = "NUL" if os.name == "nt" else "/dev/null"
DEFAULT_SSH_USER = "root"
# 自动探测私钥的优先顺序
SSH_KEY_NAMES = ("id_ed25519", "id_rsa", "id_ecdsa")

# 设备清单落盘位置（设备信息及可选 SSH 账号 / 私钥路径，绝不保存任何密码）
BASE_DIR = os.path.dirname(os.path.abspath(__file__))
DEVICES_FILE = os.path.join(BASE_DIR, "devices.json")

# 持续空闲时间：记录每台机器「从什么时候开始一直全空闲」，落盘以便重启后不丢
IDLE_FILE = os.path.join(BASE_DIR, "idle_state.json")
HISTORY_FILE = os.path.join(BASE_DIR, "history.jsonl")
IDLE_STATE = {}          # ip -> {"since": epoch 秒}
LAST_STATE = {}          # ip -> 最近一次检查到的占用快照（含「我的」卡数）
_IDLE_LOCK = threading.Lock()

# 首次运行时的默认设备（仅一个示例，请在页面「设备管理」里改成你自己的机器）
DEFAULT_DEVICES = [
    {"ip": "192.168.1.10", "label": "示例设备（请改成你的 NPU 服务器）", "enabled": True},
]

SSH_TIMEOUT = 160


def _devices_fallback():
    return os.path.join(tempfile.gettempdir(), "npu_dashboard_devices.json")


def _read_store():
    """读取持久化 JSON（设备清单 + 面板设置）；任何异常都回落到空。"""
    seen = []
    for path in (DEVICES_FILE, _devices_fallback()):
        if path in seen:
            continue
        seen.append(path)
        if not os.path.exists(path):
            continue
        try:
            with open(path, encoding="utf-8") as f:
                return json.load(f)
        except Exception:  # noqa: BLE001
            continue
    return {}


def mine_keywords():
    """「我的关键词」列表（逗号/空格/分号/顿号分隔），用于区分自己和他人的占用。"""
    raw = str(load_settings().get("mine_key", "") or "")
    return [k for k in re.split(r"[\s,，;；、]+", raw) if k]


def _is_mine_proc(proc, keys):
    """进程的容器名或进程名里包含任一关键词，就算「我的」。"""
    if not keys:
        return False
    text = "%s %s" % (proc.get("container", ""), proc.get("name", ""))
    return any(k in text for k in keys)


def _read_history(max_lines=200000):
    """读状态变化流水；文件不存在或行损坏就跳过。"""
    recs = []
    try:
        with open(HISTORY_FILE, encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                try:
                    r = json.loads(line)
                except Exception:  # noqa: BLE001
                    continue
                if isinstance(r, dict) and "t" in r and "ip" in r:
                    recs.append(r)
                if len(recs) >= max_lines:
                    break
    except Exception:  # noqa: BLE001
        return []
    recs.sort(key=lambda r: r["t"])
    return recs


def idle_stats(hours=168, now=None):
    """按 history.jsonl 汇总每台机器的空闲情况。

    统计窗口内：累计空闲时长、最长连续空闲、空闲率、最近一次被占用时间。
    空闲率 = 窗口内被观测到空闲的时间 / 窗口内被观测到的时间（必须在窗口内有过记录）。
    """
    now = now or time.time()
    start = now - hours * 3600.0
    recs = _read_history()
    per = {}
    for r in recs:
        if r["t"] < start:
            # 窗口之前的最后一条状态决定窗口起点时的状态
            per.setdefault(r["ip"], {})["before"] = r.get("st")
            continue
        d = per.setdefault(r["ip"], {})
        d.setdefault("events", []).append(r)

    labels = {d["ip"]: d.get("label", "") for d in load_devices()}
    chips = {d["ip"]: d.get("group", "") for d in load_devices()}
    with _IDLE_LOCK:
        live = {ip: dict(v) for ip, v in LAST_STATE.items()}
    out = []
    for ip, d in per.items():
        events = d.get("events", [])
        cur_state, cur_since = d.get("before"), None
        # 起点：窗口开始（沿用窗口前状态）或第一条事件
        seg_start = start if d.get("before") else (events[0]["t"] if events else None)
        idle_total = 0.0
        max_idle = 0.0
        last_busy = None
        last_who = None
        observed = 0.0
        for ev in events:
            t = ev["t"]
            if seg_start is not None and t > seg_start:
                span = t - seg_start
                observed += span
                if cur_state == "idle":
                    idle_total += span
                    max_idle = max(max_idle, span)
            if ev.get("st") == "busy":
                last_busy = t
                if ev.get("who"):
                    last_who = {"t": t, "names": ev["who"]}
            cur_state, cur_since, seg_start = ev.get("st"), t, t
        # 收尾：当前状态延续到 now
        if seg_start is not None and now > seg_start:
            span = now - seg_start
            observed += span
            if cur_state == "idle":
                idle_total += span
                max_idle = max(max_idle, span)
        elif cur_state is None:
            continue
        last = live.get(ip, {})
        # 上次占卡的容器：优先用最近一次巡检观测到的（重启后也有），否则用流水里的记录兜底
        hist_who = last.get("last_who") or last_who
        out.append({
            "ip": ip,
            "label": labels.get(ip, ""),
            "group": chips.get(ip, ""),
            "state": cur_state or "unknown",
            "current_idle": (now - seg_start) if (cur_state == "idle" and seg_start) else None,
            "idle_seconds": round(idle_total),
            "max_idle_seconds": round(max_idle),
            "observed_seconds": round(observed),
            "idle_ratio": round(idle_total / observed, 4) if observed > 0 else None,
            "last_busy_at": last_busy,
            "last_containers": (hist_who or {}).get("names", []),
            "last_containers_at": (hist_who or {}).get("t"),
            "now_containers": last.get("containers", []),
            "self_cards": last.get("self", 0),
            "others_cards": last.get("others", 0),
            "self_at": last.get("t"),
            "card_total": last.get("cards", 0),
        })
    out.sort(key=lambda x: (-(x["max_idle_seconds"] or 0), -(x["idle_seconds"] or 0)))
    return {"generated_at": now, "window_hours": hours,
            "events": len(recs), "machines": out}


def load_devices():
    """读取设备清单；文件不存在时用默认清单初始化。"""
    if not os.path.exists(DEVICES_FILE) and not os.path.exists(_devices_fallback()):
        save_devices(DEFAULT_DEVICES)
        return [dict(d) for d in DEFAULT_DEVICES]
    devs = []
    for d in _read_store().get("devices", []):
        ip = str(d.get("ip", "")).strip()
        if not ip:
            continue
        device = {
            "ip": ip,
            "label": str(d.get("label", "")).strip(),
            "group": str(d.get("group", "")).strip()[:GROUP_NAME_MAX],
            "enabled": bool(d.get("enabled", True)),
        }
        # 导入工具写入逐台登录配置；保留这些字段，避免页面修改备注等操作丢失。
        for field in ("ssh_user", "ssh_key"):
            value = str(d.get(field, "") or "").strip()
            if value:
                device[field] = value
        devs.append(device)
    return devs if devs else [dict(d) for d in DEFAULT_DEVICES]


# 自动刷新可选间隔（秒）；默认 20s
AUTO_CHOICES = (0, 15, 20, 30, 60, 300)
# mine_key：我的关键词（可多个，逗号/空格分隔），标记「我的」容器/进程；ssh_user / ssh_key 可在页面「设备管理」里覆盖
SETTINGS_DEFAULT = {"auto_refresh": 20, "mine_key": "",
                    "ssh_user": DEFAULT_SSH_USER, "ssh_key": "",
                    "group_intervals": {}}
# 我的关键词（用于标记「我的」容器/进程，可填多个，用逗号/空格分隔）最大长度
MINE_KEY_MAX = 256
SSH_USER_MAX = 64
SSH_KEY_MAX = 512
# 分组名最大长度；分组独立刷新间隔最多保存这么多组
GROUP_NAME_MAX = 32
GROUP_MAX = 40
# 内置分组名（存储上默认组就是空字符串）
GROUP_DEFAULT_NAME = "默认"
# 页面版本（= 服务启动时间），显示在页头，方便确认浏览器里是不是最新页面
BUILD_STAMP = time.strftime("%m-%d %H:%M")


def clean_group_intervals(raw):
    """校验「分组 -> 刷新间隔（秒）」映射；非法项丢弃。"""
    out = {}
    if not isinstance(raw, dict):
        return out
    for k, v in list(raw.items())[:GROUP_MAX]:
        name = str(k).strip()[:GROUP_NAME_MAX]
        if not name:
            continue
        try:
            iv = int(v)
        except (TypeError, ValueError):
            continue
        if iv in AUTO_CHOICES:
            out[name] = iv
    return out


def clean_groups(raw):
    """校验分组名列表（顺序即页面 tab 顺序）；去空、去重。"""
    out = []
    if not isinstance(raw, (list, tuple)):
        return out
    for item in list(raw)[:GROUP_MAX]:
        name = str(item).strip()[:GROUP_NAME_MAX]
        if name and name not in out:
            out.append(name)
    return out


def load_settings():
    """读取面板设置（持久化），非法值回落默认。"""
    out = dict(SETTINGS_DEFAULT)
    raw = _read_store().get("settings") or {}
    try:
        v = int(raw.get("auto_refresh", out["auto_refresh"]))
        if v in AUTO_CHOICES:
            out["auto_refresh"] = v
    except (TypeError, ValueError):
        pass
    mk = str(raw.get("mine_key", out["mine_key"]) or "").strip()
    if len(mk) <= MINE_KEY_MAX:
        out["mine_key"] = mk
    su = str(raw.get("ssh_user", out["ssh_user"]) or "").strip() or DEFAULT_SSH_USER
    if len(su) <= SSH_USER_MAX:
        out["ssh_user"] = su
    sk = str(raw.get("ssh_key", out["ssh_key"]) or "").strip()
    if len(sk) <= SSH_KEY_MAX:
        out["ssh_key"] = sk
    # 分组刷新间隔：没配置时不出现在 settings 里（保持旧清单文件的形状）
    gi = clean_group_intervals(raw.get("group_intervals"))
    if gi:
        out["group_intervals"] = gi
    else:
        out.pop("group_intervals", None)
    # 分组列表（允许有空组）：同样只在有内容时出现
    gl = clean_groups(raw.get("groups"))
    if gl:
        out["groups"] = gl
    else:
        out.pop("groups", None)
    return out


def device_ssh_setting(ip, field):
    """设备级 SSH 设置；未覆盖时由调用方使用全局设置。"""
    if ip:
        for device in load_devices():
            if device["ip"] == ip:
                return device.get(field, "")
    return ""


def ssh_user(ip=None):
    """SSH 登录用户名：设备设置 > 全局设置 > root。"""
    override = device_ssh_setting(ip, "ssh_user")
    if override:
        return override
    return load_settings().get("ssh_user") or DEFAULT_SSH_USER


def detect_ssh_key():
    """在 ~/.ssh 下自动探测可用私钥，返回路径；找不到返回空串。"""
    if not SSH_DIR or not os.path.isdir(SSH_DIR):
        return ""
    for name in SSH_KEY_NAMES:
        p = os.path.join(SSH_DIR, name)
        if os.path.isfile(p):
            return p
    try:  # 兜底：扫描任意 id_* 私钥（排除 .pub）
        for name in sorted(os.listdir(SSH_DIR)):
            if name.startswith("id_") and not name.endswith(".pub"):
                p = os.path.join(SSH_DIR, name)
                if os.path.isfile(p):
                    return p
    except OSError:
        pass
    return ""


def resolve_ssh_key(ip=None):
    """最终使用的私钥：设备设置 > 全局设置 > 自动探测。"""
    override = device_ssh_setting(ip, "ssh_key")
    if override:
        # 显式的设备私钥不可用时让 SSH 报错，避免悄悄换用其它凭据。
        return override
    k = load_settings().get("ssh_key") or ""
    if k and os.path.isfile(k):
        return k
    return detect_ssh_key()


def group_names():
    """页面 tab 上的分组顺序：默认 -> settings.groups -> 清单里实际用到的组。"""
    out = [GROUP_DEFAULT_NAME]
    for name in (load_settings().get("groups") or []):
        name = str(name).strip()
        if name and name not in out:
            out.append(name)
    for d in load_devices():
        g = str(d.get("group") or "").strip()
        if g and g not in out:
            out.append(g)
    return out[:GROUP_MAX + 1]


def save_devices(devs, settings=None):
    """写盘（设备清单 + 面板设置）；脚本目录若无写权限（如沙箱），退回用户临时目录。"""
    global DEVICES_FILE
    if settings is None:
        settings = load_settings()
    payload = json.dumps({"devices": devs, "settings": settings},
                         ensure_ascii=False, indent=2)
    try:
        with open(DEVICES_FILE, "w", encoding="utf-8") as f:
            f.write(payload)
        return
    except OSError:
        DEVICES_FILE = _devices_fallback()
    with open(DEVICES_FILE, "w", encoding="utf-8") as f:
        f.write(payload)


def enabled_devices():
    return [d for d in load_devices() if d["enabled"]]


def pubkey_path(ip=None):
    """返回当前使用的公钥路径（<私钥>.pub）；未探测到私钥则返回 None。"""
    key = resolve_ssh_key(ip)
    if not key:
        return None
    pub = key + ".pub"
    return pub if os.path.exists(pub) else key


def read_pubkey(ip=None):
    """读取公钥文本；无 .pub 时用 ssh-keygen -y 从私钥派生（不落盘）。"""
    key = resolve_ssh_key(ip)
    if not key:
        return "", "未找到 SSH 私钥（请确认 ~/.ssh 下存在 id_ed25519 / id_rsa 等）"
    pub = key + ".pub"
    if os.path.exists(pub):
        try:
            with open(pub, "r", encoding="utf-8", errors="replace") as f:
                return f.read().strip(), ""
        except OSError as e:  # noqa: BLE001
            return "", "读取公钥失败：%s" % e
    try:
        p = subprocess.run(["ssh-keygen", "-y", "-f", key], capture_output=True,
                           stdin=subprocess.DEVNULL, encoding="utf-8",
                           errors="replace", timeout=10,
                           creationflags=CREATE_NO_WINDOW)
    except Exception as e:  # noqa: BLE001
        return "", "无法派生公钥：%s" % e
    if p.returncode == 0 and (p.stdout or "").strip():
        return p.stdout.strip(), ""
    return "", "无法派生公钥：%s" % (p.stderr or "").strip()


IP_RE = re.compile(r"^[A-Za-z0-9_.\-]{1,64}$")


def spawn_key_install(ip):
    """弹出 cmd 窗口，交互式输入登录密码把公钥写入目标机（不保存密码）。"""
    pubkey, err = read_pubkey(ip)
    if err:
        return False, err, ""
    if not pubkey:
        return False, "公钥为空，无法安装", ""
    user = ssh_user(ip)
    bat = os.path.join(tempfile.gettempdir(), "npu_add_%s.bat" % ip.replace(".", "_"))
    # 公钥直接内联进远端命令（不经过 ssh 的 stdin）。
    # 用 type 管道喂 stdin 时，ssh 可能把 stdin 当作密码来源消耗掉，
    # 导致远端 cat 读到空内容，却仍打印成功标记（假成功）。
    remote = (
        "mkdir -p ~/.ssh && chmod 700 ~/.ssh && "
        "grep -qxF '{k}' ~/.ssh/authorized_keys 2>/dev/null || echo '{k}' >> ~/.ssh/authorized_keys; "
        "chmod 600 ~/.ssh/authorized_keys && "
        "grep -qxF '{k}' ~/.ssh/authorized_keys && echo KEY_INSTALLED_OK"
    ).format(k=pubkey)
    # 关键：不让 ssh 读写本地 known_hosts。
    # 本机（沙箱环境）HOME 为空且 .ssh 目录不可写，accept-new 写 known_hosts 会
    # 报 mkstemp: Permission denied 并打断连接，导致公钥写不进去。
    cmd = (
        'ssh -o User={u} -o PubkeyAuthentication=no '
        "-o PreferredAuthentications=password,keyboard-interactive "
        "-o StrictHostKeyChecking=no -o UserKnownHostsFile=" + NULL_FILE + " "
        "-o LogLevel=ERROR -o ConnectTimeout=15 "
        "{u}@{ip} \"{remote}\""
    ).format(u=user, ip=ip, remote=remote)
    lines = [
        "@echo off",
        "set \"HOME=%USERPROFILE%\"",
        "echo ============================================================",
        "echo  为新设备 %s 安装公钥（用户名 %s）" % (ip, user),
        "echo  提示 password: 时请输入该机器的登录密码（仅在本窗口输入）",
        "echo  本面板/程序不会保存任何密码。",
        "echo ============================================================",
        "echo.",
        cmd,
        "echo.",
        "echo 出现 KEY_INSTALLED_OK 表示公钥已写入该机器（可关闭本窗口）。",
        "pause",
    ]
    with open(bat, "w", encoding="gbk", errors="replace") as f:
        f.write("\r\n".join(lines) + "\r\n")
    try:
        # start 会新开一个独立控制台窗口给用户输入密码
        subprocess.Popen(["cmd", "/c", "start", "", "cmd", "/k", bat])
    except Exception as e:  # noqa: BLE001
        return False, "无法弹出 cmd：%s" % e, bat
    return True, "", bat


PHASE1_CMD = (
    "echo @@H; hostname; uptime -p 2>/dev/null || uptime; "
    "echo @@L; cat /proc/loadavg; "
    "echo @@S; cat /etc/vaws/host-info.json 2>/dev/null; "
    "grep -hE 'VAWS_NPU_SOC|SOC_VERSION' /etc/profile.d/vaws-ascend-env.sh 2>/dev/null; "
    "echo @@P; cat /sys/class/dmi/id/product_name 2>/dev/null; "
    "cat /sys/class/dmi/id/board_name 2>/dev/null; "
    "echo @@N; _t0=$(date +%s%N); "
    "_nsmi=$(command -v npu-smi 2>/dev/null); "
    "[ -x \"$_nsmi\" ] || _nsmi=/usr/local/bin/npu-smi; "
    "[ -x \"$_nsmi\" ] || _nsmi=/usr/local/sbin/npu-smi; "
    "\"$_nsmi\" info 2>&1; _t1=$(date +%s%N); "
    # @@C：芯片级 board 信息，NPU Name 就是芯片 SKU（9382/9392/9362…），Board ID 0xB0~0xB3
    "echo @@C; \"$_nsmi\" info -t board -i 0 -c 0 2>/dev/null | head -12; "
    "echo @@T; echo $(( (_t1-_t0)/1000000 )); "
    # @@D：容器清单（快路径：默认 socket 一次拿全）。
    #      私有 dockerd / k8s 里的容器属于慢路径，只有归属查不到时才额外去问，
    #      见 resolve_extra_containers()：先补私有 socket，再补 crictl。
    "echo @@D; "
    "docker ps -a --no-trunc --format '{{.ID}}#{{.Names}}#{{.Status}}#{{.Image}}#' 2>/dev/null; "
    "echo @@F; df -hP 2>&1; "
    "echo @@E"
)

# npu-smi 超过该毫秒数即判定该机器存在问题
NPU_SLOW_MS = 20000

BUS_RE = re.compile(r"^\d{4}:[0-9A-Fa-f]{2}:\d{2}\.\d$")
HBM_RE = re.compile(r"^(\S+)\s+(\d+)\s*/\s*(\d+)\s+(\d+)\s*/\s*(\d+)$")
CGROUP_CID_RE = re.compile(r"([0-9a-f]{64})")
# df -hP 里 NFS 等网络盘源形如 host:/path，本地盘源以 /dev/ 开头
DF_NFS_RE = re.compile(r"^[^/\s]+:/")


def ssh_run(ip, remote_cmd, timeout=SSH_TIMEOUT):
    """执行一条只读远程命令，返回 (ok, stdout, stderr)。"""
    key = resolve_ssh_key(ip)
    argv = [
        "ssh",
        # -n / stdin=DEVNULL：让 ssh 不从当前控制台读取标准输入。
        # 面板实例由桌面窗口启动时，ssh 若继承窗口 stdin，在会话收尾阶段会
        # 间歇性阻塞（Windows OpenSSH 已知问题），表现为偶发 85~160s 长尾超时。
        "-n",
        "-o", "HostName=" + ip,
        "-o", "User=" + ssh_user(ip),
    ]
    if key:
        # 显式指定私钥并只用该私钥，避免误用其它 key / ssh-agent
        argv += ["-i", key, "-o", "IdentitiesOnly=yes"]
    argv += [
        "-o", "BatchMode=yes",
        "-o", "ConnectTimeout=10",
        "-o", "StrictHostKeyChecking=no",
        "-o", "UserKnownHostsFile=" + NULL_FILE,
        "-o", "ServerAliveInterval=30",
        "-o", "ServerAliveCountMax=3",
        ip,
        remote_cmd,
    ]
    env = os.environ.copy()
    if not env.get("HOME"):
        env["HOME"] = env.get("USERPROFILE", "")
    try:
        p = subprocess.run(
            argv,
            capture_output=True,
            stdin=subprocess.DEVNULL,
            encoding="utf-8",
            errors="replace",
            timeout=timeout,
            env=env,
            creationflags=CREATE_NO_WINDOW,
        )
    except subprocess.TimeoutExpired:
        return False, "", "SSH 超时（%ds）" % timeout
    except Exception as e:  # noqa: BLE001
        return False, "", "SSH 调用失败：%s" % e
    # 远端登录 shell 噪音（如 /root/.gitconfig）不影响结果，只看 stdout
    return p.returncode == 0, p.stdout or "", p.stderr or ""


def split_sections(text):
    """按 @@X 标记切分 Phase1 输出。"""
    sec = {"H": "", "L": "", "S": "", "P": "", "N": "", "C": "", "T": "", "D": "",
           "F": ""}
    cur = None
    buf = []
    for line in text.splitlines():
        m = re.match(r"^@@([HLSNCPTFDE])\s*$", line.strip())
        if m:
            if cur is not None:
                sec[cur] = "\n".join(buf).strip("\n")
            tag = m.group(1)
            if tag == "E":
                cur = None
                buf = []
                continue
            cur = tag
            buf = []
        elif cur is not None:
            buf.append(line)
    if cur is not None:
        sec[cur] = "\n".join(buf).strip("\n")
    return sec


def friendly_ssh_error(stderr):
    """把底层 SSH 报错归类为面向用户的「访问不通」说明。"""
    s = (stderr or "").strip()
    low = s.lower()
    if "permission denied" in low:
        return "访问不通：认证失败（该机未配置本机公钥，或 root 禁止密钥登录）"
    if "connection refused" in low:
        return "访问不通：SSH 端口拒绝连接（服务未启动或端口不对）"
    if "no route to host" in low:
        return "访问不通：网络不可达（无路由）"
    if "connection timed out" in low:
        return "访问不通：连接超时（网络不通或被防火墙拦截）"
    if "host key verification failed" in low:
        return "访问不通：主机密钥校验失败"
    if "could not resolve hostname" in low:
        return "访问不通：主机名无法解析"
    if "connection reset" in low:
        return "访问不通：连接被重置"
    if "超时" in s:  # ssh_run 自身的超时文案
        return "访问不通：" + s.splitlines()[0][:80]
    if not s:
        return "访问不通：未收到任何响应"
    return "访问不通：" + s.splitlines()[0][:120]


def parse_soc(text):
    """从 host-info.json / 环境文件提取芯片 SOC 型号（如 ascend910_9382）。"""
    m = re.search(r'"soc"\s*:\s*"([^"]+)"', text or "")
    if m:
        return m.group(1).strip()
    m = re.search(r'(?:VAWS_NPU_SOC|SOC_VERSION)\s*=\s*"?([A-Za-z0-9_]+)"?', text or "")
    if m:
        return m.group(1).strip()
    return ""


def soc_sku(soc):
    """ascend910_9382 -> 9382（芯片型号 SKU）。"""
    m = re.search(r"_(\d{3,4})$", soc or "")
    return m.group(1) if m else ""


# 芯片 SKU -> (芯片型号, 单卡 FP16 算力 T)。
# 以 npu-smi info -t board -i 0 -c 0 的 NPU Name 为准（同时给出 Board ID）：
#   9392  800T  Board 0xB0
#   9382  752T  Board 0xB1
#   9372  626T  Board 0xB2
#   9362  562T  Board 0xB3
# 以上都是 Atlas A3（910C 系列，双 die 合封，HBM 128GB/卡、带宽 1.6T*2）。
# 910Bx 为 A2 平台，按公开规格；host-info.json 的 soc 字段可能写错或写成
# "560t" 之类，所以只作为兜底，不再作为首选。
SOC_CHIP = {
    "9392": ("910C", 800),
    "9382": ("910C", 752),
    "9372": ("910C", 626),
    "9362": ("910C", 562),
    "910b1": ("910B1", 400),
    "910b2": ("910B2", 376),
    "910b3": ("910B3", 313),
    "910b4": ("910B4", 280),
}

# 芯片级 Board ID -> SKU（NPU Name 取不到时的硬信号）
BOARD_CHIP = {"b0": "9392", "b1": "9382", "b2": "9372", "b3": "9362"}


def soc_chip_key(soc):
    """ascend910_9382 -> 9382；ascend910b1 -> 910b1。"""
    low = (soc or "").strip().lower()
    m = re.search(r"_(9\d{3})$", low) or re.search(r"^(9\d{3})$", low)
    if m:
        return m.group(1)
    m = re.search(r"910(b\d)$", low)
    if m:
        return "910" + m.group(1)
    return ""


def chip_info(soc, product, chips, npu_name="", board_id=""):
    """推断芯片型号 + 单卡算力。

    优先级：npu-smi 的 NPU Name（最准）→ 芯片 Board ID → host-info 的 soc
    → 整机产品名（A3/A2）→ 单 die HBM 容量。返回 (SKU/型号, 算力T, 依据)。
    """
    name = (npu_name or "").strip()
    if name.lower() in SOC_CHIP:
        sku = name.lower()
        chip, t = SOC_CHIP[sku]
        return sku.upper(), t, "npu-smi NPU Name " + name
    bid = (board_id or "").strip().lower().replace("0x", "")
    if bid in BOARD_CHIP:
        sku = BOARD_CHIP[bid]
        chip, t = SOC_CHIP[sku]
        return sku, t, "Board ID 0x" + bid
    key = soc_chip_key(soc)
    if key in SOC_CHIP:
        chip, t = SOC_CHIP[key]
        return key.upper(), t, "host-info soc " + key
    p = (product or "").upper()
    if "A3" in p:
        return "910C", 800, "整机 " + (product or "").strip()
    if "A2" in p:
        return "910B", 280, "整机 " + (product or "").strip()
    # 910C 单 die 64GB HBM（整卡 128GB），910B 单 die 32GB（整卡 64GB）
    hbm = max([c.get("hbm_tot") or 0 for c in chips] or [0])
    if hbm >= 65536:
        return "910C", 800, "单 die HBM %dGB" % (hbm // 1024)
    if hbm >= 32768:
        return "910B", 280, "单 die HBM %dGB" % (hbm // 1024)
    return "", 0, ""


def detect_series(npu_model, npu_soc, label):
    """推断平台系列（A2/A3/A5）。

    优先按芯片型号：910B*→A2，950*→A5，910C / Ascend910 / 9382→A3；
    型号取不到（机器不可达 / 未返回芯片数据）时按备注前缀 A2/A3/A5 兜底。
    识别不了返回空串（面板归入「全部」）。
    """
    model = (npu_model or "").strip().upper()
    soc = (npu_soc or "").strip().upper()
    skus = ("9362", "9372", "9382", "9391", "9392")
    # 1) 芯片 SKU（npu-smi 的 NPU Name）最可靠；host-info 的 soc 可能写错，放在后面
    if model in skus or "910C" in model:
        return "A3"
    if model.startswith("910B"):
        return "A2"
    if "950" in model:
        return "A5"
    # 2) 型号没给出来时再看 soc
    if any(k in soc for k in skus) or "910C" in soc or "ASCEND910" in soc:
        return "A3"
    if "910B" in soc:
        return "A2"
    if "950" in soc:
        return "A5"
    # 3) 都没命中就按备注前缀兜底
    m = re.match(r"^A([235])(?![0-9A-Za-z])", str(label or "").strip(), re.I)
    return ("A" + m.group(1)) if m else ""


def parse_npu(text):
    """解析 npu-smi info：返回 (version, chips[], procs[])。

    兼容三种昇腾平台的 npu-smi 表格：
      - 910C（A3，双 die）：Row A/B 均 3 列，Row B 首格 "Chip Phy-ID" 双数字
      - 910B（A2，单 die）：Row A/B 均 3 列，Row B 首格仅 Chip 单数字
      - 950DT（A5，单 die）：Row A/B 均 4 列（NPU ID / Name 独立成列），Row B
        首两格为空、Bus-Id 位置为 NA 或真实值，其 NPU ID 取上方最近的 Row A

    chips: {npu, die, phy, health, power, temp, aicore, mem_use, mem_tot,
            hbm_use, hbm_tot}
    procs: {npu, die, pid, name, mem}
    """
    version = ""
    chips = {}
    procs = []
    rowa = {}  # npu -> {health, power, temp, name}，Row A 可能先于 Row B 出现
    last_rowa_npu = None  # 最近一条 Row A 的 NPU 号（910B/950DT 的 Row B 不含 NPU 号，靠它关联）
    m = re.search(r"npu-smi\s+(\S+)\s+Version", text)
    if m:
        version = m.group(1)

    def apply_rowa(npu, die):
        info2 = rowa.get(npu)
        if info2 and (npu, die) in chips:
            chips[(npu, die)].update(info2)

    def add_chip(npu, die, phy, stat):
        aicore = mem_use = mem_tot = hbm_use = hbm_tot = 0
        m2 = HBM_RE.match(stat)
        if m2:
            aicore = _num(m2.group(1))
            mem_use, mem_tot = int(m2.group(2)), int(m2.group(3))
            hbm_use, hbm_tot = int(m2.group(4)), int(m2.group(5))
        chips[(npu, die)] = {
            "npu": npu, "die": die, "phy": phy, "name": "",
            "health": "", "power": None, "temp": None,
            "aicore": aicore,
            "mem_use": mem_use, "mem_tot": mem_tot,
            "hbm_use": hbm_use, "hbm_tot": hbm_tot,
        }
        apply_rowa(npu, die)

    for raw in text.splitlines():
        if "|" not in raw:
            continue
        parts = [c.strip() for c in raw.split("|")]
        # 首尾为空串的规整行
        cells = [c for c in parts if c != ""]
        if raw.strip().startswith("|") and raw.strip().endswith("|"):
            cells = parts[1:-1]

        # -------- 芯片第二行：Row B（含 Bus-Id）--------
        # 910C：首格 "Chip Phy-ID" 双数字；910B（A2）：首格仅 Chip 单数字
        if len(cells) == 3 and BUS_RE.match(cells[1]):
            toks = cells[0].split()
            if len(toks) >= 2 and toks[0].isdigit() and toks[1].isdigit():
                # 表头为 "Chip  Phy-ID"：首 token = Chip(0/1)，次 token = Phy-ID(0-15)
                # 卡号 npu = Phy-ID // 2，die = Chip
                chip, phy = int(toks[0]), int(toks[1])
                add_chip(phy // 2, chip, phy, cells[2])
            elif (len(toks) == 1 and toks[0].isdigit()
                  and last_rowa_npu is not None):
                # 910B（A2）：首格是 Chip 号（单 die 恒 0），NPU 号取最近 Row A
                add_chip(last_rowa_npu, 0, None, cells[2])
            continue

        # -------- 950DT（A5）Row B：4 列，首格空、Bus-Id 位为 NA/真实值 --------
        if (len(cells) == 4 and cells[0] == "" and last_rowa_npu is not None
                and (cells[2] == "NA" or BUS_RE.match(cells[2]))):
            add_chip(last_rowa_npu, 0, None, cells[3])
            continue

        # -------- 芯片第一行：Row A（含 Health）--------
        if len(cells) == 3 and cells[1] in ("OK", "Warning", "Critical", "Health"):
            toks = cells[0].split()
            if toks and toks[0].isdigit():
                npu = int(toks[0])
                health = cells[1]
                # Row A 首格形如 "0  Ascend910"：第二 token 起为 NPU 型号
                model = " ".join(toks[1:]).strip()
                rest = cells[2].split()
                power = _num(rest[0]) if len(rest) >= 1 else None
                temp = _num(rest[1]) if len(rest) >= 2 else None
                if health == "Health":  # 表头行
                    continue
                rowa[npu] = {"health": health, "power": power,
                             "temp": temp, "name": model}
                last_rowa_npu = npu
                apply_rowa(npu, 0)
                apply_rowa(npu, 1)
            continue

        # -------- 950DT（A5）Row A：4 列（NPU ID / Name / Health / 功耗温度）--------
        if len(cells) == 4 and cells[2] in ("OK", "Warning", "Critical", "Health"):
            if cells[0].isdigit() and cells[2] != "Health":  # 表头行跳过
                npu = int(cells[0])
                rest = cells[3].split()
                power = _num(rest[0]) if len(rest) >= 1 else None
                temp = _num(rest[1]) if len(rest) >= 2 else None
                rowa[npu] = {"health": cells[2], "power": power,
                             "temp": temp, "name": cells[1]}
                last_rowa_npu = npu
                apply_rowa(npu, 0)
            continue

        # -------- 进程行 --------
        # npu-smi 25.x 进程表为 4 列（无 "Process id in container"），26.x 为 5 列；
        # 910C/910B 首格为 "NPU Die" 双数字，950DT 首格为 "NPU ID" 单数字
        if len(cells) in (4, 5):
            a, b = cells[0].split(), cells[1]
            if len(a) >= 2 and a[0].isdigit() and a[1].isdigit() and b.isdigit():
                npu, die, pid = int(a[0]), int(a[1]), int(b)
                procs.append({
                    "npu": npu, "die": die, "pid": pid,
                    "name": cells[2],
                    "mem": _num(cells[3]),
                })
            elif len(a) == 1 and a[0].isdigit() and b.isdigit():
                # 950DT（A5）：单 die，首格即 NPU 号
                procs.append({
                    "npu": int(a[0]), "die": 0, "pid": int(b),
                    "name": cells[2],
                    "mem": _num(cells[3]),
                })
    chip_list = [chips[k] for k in sorted(chips.keys())]
    return version, chip_list, procs


def _num(s):
    try:
        f = float(s)
        return int(f) if f == int(f) else f
    except (TypeError, ValueError):
        return 0


def parse_docker(text):
    """解析 docker ps -a，返回 (running[], exited[])

    第 5 列是来源：默认 socket 为空，私有 dockerd 则是 socket 路径，
    这类容器默认 `docker ps` 看不到，标注出来免得跟本机容器混淆。
    """
    running, exited = [], []
    for line in text.splitlines():
        line = line.strip()
        if not line or "#" not in line:
            continue
        cols = line.split("#")
        if len(cols) < 4:
            continue
        cid, name, status, image = cols[0], cols[1], cols[2], cols[3]
        src = cols[4].strip() if len(cols) > 4 else ""
        item = {
            "id": cid, "short": cid[:12], "name": name,
            "status": status, "image": image, "src": src,
        }
        if status.startswith("Up"):
            running.append(item)
        else:
            exited.append(item)
    return running, exited


def parse_k8s_containers(text):
    """解析 crictl ps -o json，返回 (running[], ) 形状与 docker 一致。"""
    out = []
    text = (text or "").strip()
    if not text:
        return out
    try:
        data = json.loads(text)
    except Exception:  # noqa: BLE001
        return out
    for c in (data.get("containers") or []):
        cid = str(c.get("id") or "")
        meta = c.get("metadata") or {}
        name = str(meta.get("name") or "")
        image = str((c.get("image") or {}).get("image") or c.get("imageRef") or "")
        image = image.split("://")[-1]
        state = str(c.get("state") or "")
        item = {"id": cid, "short": cid[:12], "name": name or cid[:12],
                "status": "Up" if "RUNNING" in state else state,
                "image": image, "src": "k8s"}
        out.append(item)
    return out


def parse_disks(text):
    """解析 df -hP，返回本地块设备与网络盘（NFS）挂载列表。

    列固定为：Filesystem Size Used Avail Use% Mounted on（-P 保证不折行）。
    过滤掉 tmpfs / overlay / devtmpfs 等噪声，只保留真实存储。
    """
    disks = []
    for line in (text or "").splitlines():
        line = line.strip()
        if not line:
            continue
        cols = line.split()
        if len(cols) < 6:
            continue
        fs = cols[0]
        if not (fs.startswith("/dev/") or DF_NFS_RE.match(fs)):
            continue
        usep = cols[4]
        if not usep.endswith("%"):
            continue
        try:
            pct = int(usep.rstrip("%"))
        except ValueError:
            continue
        disks.append({
            "fs": fs, "size": cols[1], "used": cols[2],
            "avail": cols[3], "pct": pct, "mount": " ".join(cols[5:]),
        })
    return disks


def missing_container_ids(phase2_text, known):
    """Phase2 输出里出现、但 docker 列表里查不到的容器 ID（去重、保持顺序）。

    返回空列表说明默认 socket 已经能全解释清楚，后面那两步慢查询就不用做了。
    """
    miss = []
    for line in phase2_text.splitlines():
        if not line.startswith("PIDREC|"):
            continue
        m = CGROUP_CID_RE.search(line)
        if m and m.group(1) not in known and m.group(1) not in miss:
            miss.append(m.group(1))
    return miss


# 慢路径 1：私有 dockerd（有人用 --host 起独立 daemon，容器挂在 /tmp/xxx/docker.sock 下）
EXTRA_DOCKER_CMD = (
    "for _s in /tmp/*/docker.sock /run/*/docker.sock; do "
    "[ -S \"$_s\" ] || continue; "
    "[ \"$_s\" = /run/docker.sock ] && continue; "
    "DOCKER_HOST=unix://$_s docker ps -a --no-trunc "
    "--format '{{.ID}}#{{.Names}}#{{.Status}}#{{.Image}}#'\"$_s\" 2>/dev/null; "
    "done"
)

# 慢路径 2：k8s（containerd CRI），docker 看不到，用 crictl 查
K8S_CMD = "crictl ps --no-trunc -o json 2>/dev/null | head -c 600000"


def resolve_extra_containers(ip, missing, known):
    """归属查不到时的回退：先问私有 dockerd，再问 k8s，都只针对没解析出来的那批 ID。

    只把「确实占了卡」的那几个容器补进列表，避免把整机上几十个无关容器都列出来。
    返回 (containers_by_id, 新增的运行中容器列表)。全程只在这台机器上多跑 1~2 条命令，
    正常机器（默认 socket 能查全）完全不进这里。
    """
    added = []
    if not missing:
        return known, added
    want = set(missing)

    def _absorb(items):
        for c in items:
            if c["id"] in known or c["id"] not in want:
                continue
            known[c["id"]] = c
            if c["status"].startswith("Up"):
                added.append(c)

    ok, out, _ = ssh_run(ip, EXTRA_DOCKER_CMD)
    if ok and out.strip():
        run2, _exit2 = parse_docker(out)
        _absorb(run2)
    if any(c not in known for c in missing):
        ok, out, _ = ssh_run(ip, K8S_CMD)
        if ok and out.strip():
            _absorb(parse_k8s_containers(out))
    return known, added


def parse_proc_map(text, containers_by_id):
    """把 Phase2 输出映射到容器。返回 {pid: {...}}"""
    result = {}
    for line in text.splitlines():
        if not line.startswith("PIDREC|"):
            continue
        cols = line.split("|", 3)
        if len(cols) < 4:
            continue
        pid = cols[1].strip()
        comm = cols[2].strip()
        cgroup = cols[3]
        owner = ""
        kind = ""
        m = CGROUP_CID_RE.search(cgroup)
        if m:
            cid = m.group(1)
            c = containers_by_id.get(cid)
            if c:
                owner = c["name"]
                kind = "container"
            else:
                owner = "容器(未在列表中)"  # docker 已删但 cgroup 残留
                kind = "container"
        elif "kubepods" in cgroup:
            owner = "K8s Pod"
            kind = "k8s"
        else:
            owner = "宿主机进程"
            kind = "host"
        result[pid] = {"pid": pid, "comm": comm, "owner": owner, "kind": kind}
    return result


def _idle_log(msg):
    """空闲状态落盘出问题时留个痕，别静默吞掉（面板是 pythonw，没控制台可看）。"""
    try:
        with open(IDLE_FILE + ".log", "a", encoding="utf-8") as f:
            f.write("%s %s\n" % (time.strftime("%Y-%m-%d %H:%M:%S"), msg))
    except Exception:  # noqa: BLE001
        pass


def _idle_candidates():
    """主文件 → 上一次快照 → 老 .tmp，依次尝试，谁先读出来用谁。"""
    return [IDLE_FILE, IDLE_FILE + ".prev", IDLE_FILE + ".tmp"]


def _load_idle_state():
    """启动时恢复「持续空闲起点」。

    兼容两种写法：老文件 {"ip": 1794...}，新文件 {"ip": {"since":…, "last_ok":…, "miss":…}}。
    主文件读不出来时回退到 .prev / .tmp，避免一次坏写把历史空闲时长全丢了。
    """
    raw = None
    for path in _idle_candidates():
        try:
            with open(path, encoding="utf-8") as f:
                raw = json.load(f)
        except FileNotFoundError:
            continue
        except Exception as e:  # noqa: BLE001
            _idle_log("读取 %s 失败：%r" % (os.path.basename(path), e))
            continue
        if isinstance(raw, dict):
            if path != IDLE_FILE:
                _idle_log("主文件不可用，已回退到 %s（%d 台）" % (os.path.basename(path), len(raw)))
            break
        raw = None
    if not isinstance(raw, dict):
        _idle_log("没有可用的 idle_state，按空表启动")
        return
    now = time.time()
    for ip, rec in raw.items():
        try:
            if isinstance(rec, dict):
                since = float(rec.get("since"))
                last_ok = float(rec.get("last_ok") or since)
                miss = int(rec.get("miss") or 0)
            else:
                since = float(rec)
                last_ok = since
                miss = 0
        except Exception:  # noqa: BLE001
            continue
        if 0 < since <= now:
            IDLE_STATE[ip] = {"since": since, "last_ok": last_ok, "miss": miss}


def _save_idle_state():
    """把当前空闲起点写盘（调用方已持锁）。

    写之前先留一份 .prev，tmp 文件名带 pid（多实例或杀进程时不会互相踩），
    这样任何一次坏写都还能从上一版恢复。
    """
    tmp = "%s.%d.tmp" % (IDLE_FILE, os.getpid())
    try:
        if os.path.exists(IDLE_FILE):
            try:
                shutil.copyfile(IDLE_FILE, IDLE_FILE + ".prev")
            except Exception:  # noqa: BLE001
                pass
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(IDLE_STATE, f, ensure_ascii=False)
        os.replace(tmp, IDLE_FILE)
    except Exception as e:  # noqa: BLE001
        _idle_log("写盘失败：%r" % (e,))
        try:
            os.remove(tmp)
        except Exception:  # noqa: BLE001
            pass


def _flush_idle_state():
    """退出前再落一次盘，防止最后一次状态变化没写进去。"""
    try:
        with _IDLE_LOCK:
            _save_idle_state()
    except Exception:  # noqa: BLE001
        pass


atexit.register(_flush_idle_state)


def _reconcile_idle_from_history():
    """拿 history.jsonl 兜底：状态文件丢了也能把空闲起点找回来。

    history 是只追加的流水，每台机器最后一次状态变化都在里面。若这里记的空闲起点
    比流水里的晚（说明 idle_state.json 被重置过），就用流水里更早的那个，
    绝不把已经空闲很久的机器改成「刚刚空闲」。人手动 busy 过的机器流水最后一条是
    busy，不会被动到。
    """
    last = {}
    try:
        with open(HISTORY_FILE, encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                try:
                    rec = json.loads(line)
                except Exception:  # noqa: BLE001
                    continue
                last[rec.get("ip")] = rec
    except FileNotFoundError:
        return 0
    except Exception as e:  # noqa: BLE001
        _idle_log("读 history 失败：%r" % (e,))
        return 0
    now = time.time()
    fixed = 0
    with _IDLE_LOCK:
        for ip, rec in last.items():
            if not ip or rec.get("st") != "idle":
                continue
            try:
                t = float(rec.get("t"))
            except Exception:  # noqa: BLE001
                continue
            if not (0 < t <= now):
                continue
            cur = IDLE_STATE.get(ip)
            if cur is None:
                IDLE_STATE[ip] = {"since": t, "last_ok": t, "miss": 0}
                fixed += 1
            elif cur.get("since", now) > t + 1:
                cur["since"] = t
                fixed += 1
        if fixed:
            _save_idle_state()
            _idle_log("按 history 补回 %d 台的空闲起点" % fixed)
    return fixed


def _append_history(rec):
    """追加一条状态变化记录（时间序列，供后续统计最长/累计空闲用）。"""
    try:
        with open(HISTORY_FILE, "a", encoding="utf-8") as f:
            f.write(json.dumps(rec, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001
        pass


def note_idle(ip, idle, now=None, cards=0, busy=0, self_cards=0, who=None):
    """记录一台机器是否处于全空闲，返回 (已空闲秒数, 起点 epoch)。

    空闲：本次观测到没有「别人」的进程占卡；自己的进程不算（self_cards 只做展示）。
    起点落盘在 idle_state.json（重启继续累加），状态变化追加到 history.jsonl；
    who = 这次把卡占住的容器名，排行里用来回答「上次是谁在用」。
    """
    now = now or time.time()
    with _IDLE_LOCK:
        cur = IDLE_STATE.get(ip)
        if not idle:
            if cur is not None:
                IDLE_STATE.pop(ip, None)
                _save_idle_state()
                _append_history({"t": round(now, 1), "ip": ip, "st": "busy",
                                 "cards": cards, "busy": busy, "self": self_cards,
                                 "who": (who or [])[:6]})
            return None, None
        if cur is None:
            IDLE_STATE[ip] = {"since": now, "last_ok": now, "miss": 0}
            _save_idle_state()
            _append_history({"t": round(now, 1), "ip": ip, "st": "idle",
                             "cards": cards, "busy": busy, "self": self_cards})
            return 0.0, now
        if cur.get("miss") or not cur.get("last_ok"):
            # 从「失联」恢复：起点保留，只是把最近一次确认时间刷新
            cur["miss"] = 0
            cur["last_ok"] = now
            _save_idle_state()
        since = cur.get("since", now)
        return max(0.0, now - since), since


def note_unreachable(ip, now=None):
    """这台机器这次没连上：**不动**已记录的空闲起点。

    以前这里直接 note_idle(False) 把起点清掉，结果是机器抖一下（SSH 超时、网络闪断）
    空闲时长就从头开始，看起来像「重启后被重置」。连不上只是没观测到，
    按「没有新观测」处理：保留起点，记一笔失联次数和最后一次确认时间，
    页面据此把徽标标成「未确认」。
    """
    now = now or time.time()
    with _IDLE_LOCK:
        cur = IDLE_STATE.get(ip)
        if cur is None:
            return False
        cur["miss"] = int(cur.get("miss", 0)) + 1
        _save_idle_state()
        return True


def idle_flags(ip):
    """返回 (失联次数, 最后一次确认空闲的 epoch)，供页面提示用。"""
    with _IDLE_LOCK:
        cur = IDLE_STATE.get(ip) or {}
        return int(cur.get("miss", 0)), cur.get("last_ok")


def _idle_view(ip, now=None):
    """只读地算「当前空闲了多久」，不写盘、不改状态（连不上时也要能显示原来的时长）。"""
    now = now or time.time()
    with _IDLE_LOCK:
        cur = IDLE_STATE.get(ip)
        if not cur:
            return None, None
        return max(0.0, now - cur.get("since", now)), cur.get("since")


def record_state(ip, card_total, card_busy, self_cards, other_busy,
                 containers=None, now=None):
    """记住最近一次检查到的占用快照，供空闲排行显示「我的占用」「上次容器」等实时信息。

    containers 只传「别人」的容器名：非空就更新 last_who（这台的卡正在被谁用），
    空了也不清，这样机器空下来以后还能看到上次是谁在跑。
    """
    now = now or time.time()
    with _IDLE_LOCK:
        prev = LAST_STATE.get(ip, {})
        last_who = prev.get("last_who")
        if containers:
            last_who = {"t": now, "names": list(containers)[:6]}
        LAST_STATE[ip] = {"t": now, "cards": card_total,
                          "busy": card_busy, "self": self_cards,
                          "others": other_busy,
                          "containers": (containers or [])[:8],
                          "last_who": last_who}


def check_server(ip, label):
    t0 = time.time()
    out = {
        "ip": ip, "label": label, "ok": False, "error": "",
        "hostname": "", "uptime": "", "loads": "",
        "npu_version": "", "npu_ms": None, "problem": "", "npu_model": "",
        "npu_soc": "", "hw_product": "", "hw_board": "",
        "npu_chip": "", "npu_tflops": 0, "npu_chip_src": "",
        "npu_name": "", "npu_board_id": "",
        "series": detect_series("", "", label),
        "card_total": 0, "card_idle": 0, "card_busy": 0,
        "idle_seconds": None, "idle_since": None,
        "self_cards": 0, "other_busy": 0, "other_containers": [],
        "chips": [], "npu_procs": [],
        "containers_running": [], "containers_exited": [],
        "docker_error": "", "duration_ms": 0,
        "disks": [],
    }
    ok, stdout, stderr = ssh_run(ip, PHASE1_CMD)
    if not ok or "@@H" not in stdout:
        out["error"] = friendly_ssh_error(stderr)
        out["duration_ms"] = int((time.time() - t0) * 1000)
        # 连不上不代表空闲被打断：保留已记录的起点，只标成「这次没确认」
        note_unreachable(ip)
        out["idle_seconds"], out["idle_since"] = _idle_view(ip)
        out["idle_missed"], out["idle_last_ok"] = idle_flags(ip)
        return out

    sec = split_sections(stdout)
    hl = sec["H"].splitlines()
    out["hostname"] = hl[0].strip() if hl else ""
    out["uptime"] = hl[1].strip() if len(hl) > 1 else ""
    out["loads"] = sec["L"].splitlines()[0].strip() if sec["L"] else ""

    ver, chips, procs = parse_npu(sec["N"])
    out["npu_version"] = ver
    out["chips"] = chips

    # 芯片型号：以 npu-smi 的 NPU Name（芯片 SKU）为准，Board ID 做硬信号兜底，
    # 再退 host-info 的 soc、整机产品名、单 die HBM；最后才用 Name 列（Ascend910）。
    out["npu_soc"] = parse_soc(sec.get("S", ""))
    pline = [l.strip() for l in sec.get("P", "").splitlines() if l.strip()]
    out["hw_product"] = pline[0] if pline else ""
    out["hw_board"] = pline[1] if len(pline) > 1 else ""
    chip_sec = sec.get("C", "")
    m_name = re.search(r"NPU Name\s*:\s*([A-Za-z0-9_]+)", chip_sec)
    m_bid = re.search(r"Board ID\s*:\s*(0x[0-9A-Fa-f]+)", chip_sec)
    out["npu_name"] = m_name.group(1) if m_name else ""
    out["npu_board_id"] = m_bid.group(1) if m_bid else ""
    out["npu_chip"], out["npu_tflops"], out["npu_chip_src"] = chip_info(
        out["npu_soc"], out["hw_product"], chips,
        npu_name=out["npu_name"], board_id=out["npu_board_id"])
    if out["npu_name"]:
        out["npu_model"] = out["npu_name"]
    elif out["npu_chip"]:
        out["npu_model"] = out["npu_chip"]
    else:
        sku = soc_sku(out["npu_soc"])
        if sku:
            out["npu_model"] = sku
        else:
            names = [c.get("name", "") for c in chips if c.get("name")]
            if names:
                out["npu_model"] = max(set(names), key=names.count)
    # 平台系列：芯片型号比 label 前缀可靠，拿到型号后精化
    out["series"] = detect_series(out["npu_model"], out["npu_soc"], label)

    # npu-smi 耗时（远端 date 差值，毫秒）
    npu_ms = None
    if sec["T"].strip():
        try:
            npu_ms = int(float(sec["T"].splitlines()[0].strip()))
        except (ValueError, IndexError):
            npu_ms = None
    out["npu_ms"] = npu_ms

    if "command not found" in sec["D"] or "docker" in sec["D"] and "#" not in sec["D"]:
        if not any("#" in l for l in sec["D"].splitlines()):
            out["docker_error"] = sec["D"].strip()[:200]
    running, exited = parse_docker(sec["D"])
    out["containers_running"] = running
    out["containers_exited"] = exited

    # 磁盘空间（本地块设备 + NFS 网络盘）
    out["disks"] = parse_disks(sec["F"])

    containers_by_id = {c["id"]: c for c in running + exited}

    # Phase 2：解析 NPU 进程的 cgroup -> 容器
    if procs:
        pids = [str(p["pid"]) for p in procs]
        cmd2 = (
            "for p in " + " ".join(pids) + "; do "
            "echo \"PIDREC|$p|$(cat /proc/$p/comm 2>/dev/null)|"
            "$(xargs < /proc/$p/cgroup 2>/dev/null)\"; done"
        )
        ok2, stdout2, _ = ssh_run(ip, cmd2)
        if ok2:
            # 快路径解析不出来（私有 dockerd / k8s 容器）才回退追问，正常机器不产生额外 SSH
            missing = missing_container_ids(stdout2, containers_by_id)
            if missing:
                containers_by_id, extra = resolve_extra_containers(
                    ip, missing, containers_by_id)
                if extra:
                    out["containers_running"] = running + extra
            proc_map = parse_proc_map(stdout2, containers_by_id)
        else:
            proc_map = {}
        for p in procs:
            info = proc_map.get(str(p["pid"]), {})
            p["container"] = info.get("owner", "未解析")
            p["kind"] = info.get("kind", "")
    out["npu_procs"] = procs

    # 卡（NPU 0-7）空闲统计：某张卡上两个 die 都没有进程即视为空闲
    npu_ids = sorted({c["npu"] for c in chips})
    busy_ids = {p["npu"] for p in procs}
    out["card_total"] = len(npu_ids)
    out["card_busy"] = len([n for n in npu_ids if n in busy_ids])
    out["card_idle"] = out["card_total"] - out["card_busy"]

    # 统计「持续空闲」时只算别人的占用：自己关键词命中的进程不算把卡占住
    mine_keys = mine_keywords()
    my_procs = [p for p in procs if _is_mine_proc(p, mine_keys)]
    other_procs = [p for p in procs if not _is_mine_proc(p, mine_keys)]
    other_ids = {p["npu"] for p in other_procs}
    out["self_cards"] = len([n for n in npu_ids if n in {p["npu"] for p in my_procs}])
    out["other_busy"] = len([n for n in npu_ids if n in other_ids])

    # 别人在跑的容器名（去重）：打断空闲时记进流水，排行里可以回溯「上次跑的是什么」
    other_names = []
    for p in other_procs:
        nm = (p.get("container") or p.get("name") or "").strip()
        if nm and nm not in other_names:
            other_names.append(nm)

    # 持续空闲时间：没被「别人」占住就算空闲（自己在跑不影响），起点落盘、重启不丢
    free_for_others = out["card_total"] > 0 and out["other_busy"] == 0
    record_state(ip, out["card_total"], out["card_busy"],
                 out["self_cards"], out["other_busy"], containers=other_names)
    out["idle_seconds"], out["idle_since"] = note_idle(
        ip, free_for_others, cards=out["card_total"], busy=out["other_busy"],
        self_cards=out["self_cards"], who=other_names)
    out["idle_missed"], out["idle_last_ok"] = idle_flags(ip)
    out["other_containers"] = other_names

    # 机器异常判定：npu-smi 超 20s 或压根没输出
    if npu_ms is not None and npu_ms > NPU_SLOW_MS:
        out["problem"] = "npu-smi 响应 %.0fs，超过 20s" % (npu_ms / 1000.0)
    elif not chips:
        out["problem"] = "npu-smi 无有效输出"

    out["ok"] = True
    out["duration_ms"] = int((time.time() - t0) * 1000)
    return out


# ----------------------------------------------------------------------------
# 设备互通检查（只读）：各设备互相 ping（管理网层）
#   仅执行 ping -c 2（查询/探测，不做任何变更）
# ----------------------------------------------------------------------------
# ping -q 汇总行：N packets transmitted, M received, P% packet loss
PING_RE = re.compile(r"(\d+)\s+packets transmitted,\s*(\d+)\s+received,\s*([\d.]+)%\s*packet loss")
# rtt min/avg/max/mdev = a/b/c/d
RTT_RE = re.compile(r"rtt [^=]*=\s*[\d.]+/([\d.]+)/")
# 单台机器互通检查的整体超时（含对多台对端的逐个 ping）
MESH_TIMEOUT = 90


def mesh_cmd(peers):
    """构造一条只读远程命令：对各 peer 依次 ping。"""
    parts = ["echo @@M"]
    for p in peers:
        parts.append("echo 'PING<<%s>>'" % p)
        # -c 2：2 个包；-W 2：每个包最多等 2s；-q：只输出汇总
        parts.append("ping -c 2 -W 2 -q %s 2>&1 | tail -n 3" % p)
    parts.append("echo @@E")
    return "; ".join(parts)


def parse_mesh(text):
    """解析 mesh_cmd 输出 -> targets。"""
    if "@@E" in text:
        text = text.split("@@E", 1)[0]

    targets = []
    for m in re.finditer(r"^PING<<(.+?)>>\s*$([\s\S]*?)(?=^PING<<|\Z)",
                         text, re.M):
        ip = m.group(1).strip()
        blob = m.group(2).strip()
        rec = {"ip": ip, "sent": None, "recv": None, "loss": None,
               "rtt": "", "ok": False, "note": "", "raw": blob[:200]}
        pm = PING_RE.search(blob)
        if pm:
            rec["sent"] = int(pm.group(1))
            rec["recv"] = int(pm.group(2))
            rec["loss"] = float(pm.group(3))
            rec["ok"] = rec["recv"] > 0
            rm = RTT_RE.search(blob)
            if rm:
                rec["rtt"] = rm.group(1)
        elif "not found" in blob:
            rec["note"] = "no-ping"
        targets.append(rec)
    return targets


def check_mesh(ip, peers):
    """从 ip 这台机器去 ping 其它设备（只读），返回该机的一行结果。"""
    t0 = time.time()
    out = {"ip": ip, "ok": False, "error": "", "targets": [], "duration_ms": 0}
    peers = [p for p in peers if p != ip and IP_RE.match(p or "")]
    ok, stdout, stderr = ssh_run(ip, mesh_cmd(peers), timeout=MESH_TIMEOUT)
    if not ok or "@@M" not in stdout:
        out["error"] = friendly_ssh_error(stderr)
        out["duration_ms"] = int((time.time() - t0) * 1000)
        return out
    out["targets"] = parse_mesh(stdout)
    out["ok"] = True
    out["duration_ms"] = int((time.time() - t0) * 1000)
    return out


# ----------------------------------------------------------------------------
# 内嵌前端
# ----------------------------------------------------------------------------
PAGE = r"""<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>NPU 巡检面板</title>
<style>
  :root{
    --bg:#0d1117; --panel:#161b22; --panel2:#1c2230; --line:#2a3140;
    --fg:#e6edf3; --dim:#8b949e; --acc:#58a6ff;
    --ok:#3fb950; --warn:#d29922; --crit:#f85149; --busy:#a371f7;
  }
  *{box-sizing:border-box}
  body{margin:0;background:var(--bg);color:var(--fg);
       font:13px/1.5 "Segoe UI","Microsoft YaHei",system-ui,sans-serif}
  header{position:sticky;top:0;z-index:10;background:rgba(13,17,23,.94);
         backdrop-filter:blur(6px);border-bottom:1px solid var(--line);
         padding:12px 20px;display:flex;align-items:center;gap:16px;flex-wrap:wrap}
  header h1{font-size:16px;margin:0;font-weight:600}
  .stat{display:flex;gap:6px;align-items:baseline;color:var(--dim);font-size:12px}
  .stat b{color:var(--fg);font-size:15px}
  .spacer{flex:1}
  button{background:var(--acc);color:#04121f;border:0;border-radius:6px;
         padding:7px 14px;font-weight:600;cursor:pointer;font-size:12px}
  button:disabled{opacity:.5;cursor:progress}
  .wrap{padding:16px 20px 48px;max-width:1600px;margin:0 auto}
  .card{background:var(--panel);border:1px solid var(--line);border-radius:10px;
        margin-bottom:16px;overflow:hidden}
  .chead{display:flex;align-items:center;gap:10px;padding:10px 14px;
         background:var(--panel2);border-bottom:1px solid var(--line);flex-wrap:wrap}
  .dot{width:9px;height:9px;border-radius:50%;flex:0 0 auto}
  .dot.on{background:var(--ok)} .dot.off{background:var(--crit)}
  .dot.warn{background:var(--warn)} .dot.full{background:var(--busy)}
  .dot.partial{background:#2dd4bf}
  .ip{font-weight:700;font-size:14px}
  .lbl{color:var(--dim)}
  .tag{font-size:11px;padding:1px 7px;border-radius:10px;border:1px solid var(--line);
       color:var(--dim)}
  /* 少卡的机器：橙色标签 + 卡片左侧橙边 */
  .tag.fewtag{color:#f0883e;border-color:rgba(240,136,62,.6);background:rgba(240,136,62,.10)}
  .card.few{border-left:3px solid #f0883e}
  .cbody{padding:12px 14px}
  .grid{display:grid;grid-template-columns:repeat(8,1fr);gap:8px}
  @media(max-width:1200px){.grid{grid-template-columns:repeat(4,1fr)}}
  .chip{background:#0f141c;border:1px solid var(--line);border-radius:8px;
        padding:7px 8px;position:relative}
  .chip.busy{border-color:var(--busy);box-shadow:0 0 0 1px rgba(163,113,247,.35) inset}
  .chip.crit{border-color:var(--crit)}
  .chip.warn{border-color:var(--warn)}
  .chip .top{display:flex;justify-content:space-between;font-size:11px;color:var(--dim)}
  .chip .phy{font-weight:700;color:var(--fg)}
  .bar{height:6px;background:#232a36;border-radius:4px;margin-top:6px;overflow:hidden}
  .bar > i{display:block;height:100%;background:var(--acc)}
  .chip.busy .bar > i{background:var(--busy)}
  .chip .meta{font-size:11px;color:var(--dim);margin-top:4px;
              display:flex;justify-content:space-between}
  table{width:100%;border-collapse:collapse;font-size:12px}
  th,td{text-align:left;padding:6px 8px;border-bottom:1px solid var(--line);vertical-align:top}
  th{color:var(--dim);font-weight:600;background:#12171f}
  tr:last-child td{border-bottom:0}
  .sec-title{margin:16px 0 6px;font-size:13px;color:var(--acc);font-weight:600}
  .sec-title:first-child{margin-top:2px}
  .badge{font-size:11px;padding:1px 7px;border-radius:10px;white-space:nowrap;
         display:inline-block;max-width:100%;overflow:hidden;text-overflow:ellipsis;
         vertical-align:middle}
  .b-cont{background:rgba(163,113,247,.16);color:#c9a8ff;border:1px solid rgba(163,113,247,.4)}
  .b-host{background:rgba(139,148,158,.15);color:#adbac7;border:1px solid var(--line)}
  .b-k8s{background:rgba(88,166,255,.15);color:#8cc5ff;border:1px solid rgba(88,166,255,.4)}
  .b-mine{background:rgba(63,185,80,.15);color:#6ee787;border:1px solid rgba(63,185,80,.4)}
  .b-other{background:rgba(139,148,158,.12);color:#adbac7;border:1px solid var(--line)}
  /* 容器名过长时截断，避免撑破表格 / 分组框 */
  .cname{max-width:360px}
  .cname-wrap{display:flex;align-items:center;gap:6px;min-width:0}
  .cname-wrap .badge{min-width:0}
  .grp-left .badge{min-width:0}
  .hl{background:rgba(163,113,247,.10)}
  .row-mine{background:rgba(63,185,80,.10)}
  select{background:var(--panel2);color:var(--fg);border:1px solid var(--line);
         border-radius:6px;padding:5px 8px;font-size:12px;cursor:pointer}
  .muted{color:var(--dim)}
  .hide{display:none!important}
  details summary{cursor:pointer;color:var(--dim);padding:4px 0}
  .err{color:var(--crit);padding:6px 0}
  .loading{color:var(--dim);padding:40px;text-align:center}
  .foot{color:var(--dim);font-size:11px;text-align:center;padding:8px}
  .mono{font-family:Consolas,"Cascadia Mono",monospace}
  .board{display:grid;grid-template-columns:repeat(6,1fr);gap:10px;margin-bottom:18px}
  @media(max-width:1200px){.board{grid-template-columns:repeat(3,1fr)}}
  @media(max-width:640px){.board{grid-template-columns:repeat(2,1fr)}}
  /* 顶部横向分组 tab：默认组 / 探测组 … 切换，右侧是本组刷新间隔 */
  .tabs{display:flex;align-items:flex-end;gap:10px;margin:0 0 12px;flex-wrap:wrap;
        border-bottom:1px solid var(--line)}
  .tabs-list{display:flex;gap:6px;flex-wrap:wrap;margin-bottom:-1px}
  .tab{display:flex;align-items:center;gap:8px;padding:8px 14px;cursor:pointer;
       border:1px solid var(--line);border-bottom:none;border-radius:9px 9px 0 0;
       background:rgba(255,255,255,.02);color:var(--dim);font-size:13px;
       user-select:none;white-space:nowrap;transition:background .12s,color .12s}
  .tab:hover{color:var(--fg);background:rgba(255,255,255,.06)}
  .tab.on{color:var(--fg);background:var(--panel2);border-color:var(--acc);
          box-shadow:inset 0 2px 0 var(--acc)}
  .tab .tname{font-weight:700;font-size:14px}
  .tab .tnum{font-size:11px;color:var(--dim)}
  .tab .tnum b{color:var(--ok);font-size:12px}
  .tab .tbad{font-size:11px;color:var(--crit)}
  .tab-r{display:flex;align-items:center;gap:6px;padding-bottom:8px;margin-left:auto;
         font-size:11.5px;color:var(--dim)}
  .tab-r > b{color:var(--fg);font-weight:600}
  /* 设备管理里的分组条 */
  .grpbar{display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin:0 0 10px;
          padding:8px 10px;border:1px solid var(--line);border-radius:9px;background:rgba(255,255,255,.02)}
  .grp-chips{display:flex;gap:6px;flex-wrap:wrap}
  .grp-chip{display:inline-flex;align-items:center;gap:6px;padding:3px 8px;border-radius:999px;
            border:1px solid var(--line);background:var(--panel2);font-size:12px;color:var(--fg)}
  .grp-chip b{color:var(--ok);font-weight:600}
  .grp-chip .act{cursor:pointer;color:var(--dim);text-decoration:none;font-size:12px}
  .grp-chip .act:hover{color:var(--acc)}
  .grp-chip .act.del:hover{color:var(--crit)}
  .tile{background:var(--panel);border:1px solid var(--line);border-radius:10px;
        padding:10px 12px;border-left:3px solid var(--line);min-width:0;
        cursor:grab;user-select:none;position:relative}
  .tile:hover{border-color:var(--acc)}
  /* 磁贴右上角：单机重新检查按钮 */
  .tile-refresh{position:absolute;top:6px;right:6px;width:20px;height:20px;
                display:flex;align-items:center;justify-content:center;
                background:transparent;color:var(--dim);border:1px solid var(--line);
                border-radius:50%;cursor:pointer;font-size:11px;line-height:1;
                font-weight:400;padding:0;opacity:.55}
  .tile-refresh:hover{opacity:1;color:var(--acc);border-color:var(--acc)}
  .tile-refresh.spinning{animation:tileSpin 1s linear infinite;opacity:1;
                         color:var(--acc);pointer-events:none}
  @keyframes tileSpin{to{transform:rotate(360deg)}}
  .tile:active{cursor:grabbing}
  .tile.dragging{opacity:.35}
  .tile.drag-over{outline:2px dashed var(--acc);outline-offset:2px}
  .tile.ok{border-left-color:var(--ok)}
  .tile.full{border-left-color:var(--busy)}
  .tile.partial{border-left-color:#2dd4bf}
  .tile.bad{border-left-color:var(--crit);background:rgba(248,81,73,.07)}
  .tile.pend{border-left-color:var(--acc);opacity:.7}
  .tile .t-ip{font-weight:700;font-size:13px}
  .tile .t-host{color:var(--dim);font-size:11px;margin-top:1px;
                white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
  .tile .t-top{margin-top:4px;font-size:11px;color:var(--dim);
               white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
  .tile .t-num{font-size:26px;font-weight:700;line-height:1.15;margin-top:6px;color:var(--ok)}
  .tile .t-tot{font-size:14px;color:var(--dim);font-weight:400}
  .tile.full .t-num{color:var(--busy)} .tile.partial .t-num{color:#2dd4bf}
  .tile.bad .t-num{color:var(--crit)}
  /* 少卡（<8 张）的机器：数字变橙 + 角标，一眼和正常机区分 */
  .tile .t-num.few{color:#f0883e}
  .tile .t-num .t-few{font-size:10px;font-weight:600;color:#f0883e;border:1px solid rgba(240,136,62,.55);
                      border-radius:5px;padding:1px 4px;margin-left:6px;vertical-align:middle;line-height:1.4}
  .tile.few{box-shadow:inset 0 0 0 1px rgba(240,136,62,.35)}
  .tile .t-lb{font-size:11px;color:var(--dim)}
  .tile .t-prob{font-size:11px;color:var(--crit);margin-top:5px}
  /* 右下角：持续空闲时长（颜色随时长加深：灰→绿→青→蓝→金） */
  .tile.has-idle{padding-bottom:24px}
  .tile .t-idle{position:absolute;right:10px;bottom:6px;font-size:10.5px;
                font-family:var(--mono);letter-spacing:.2px;white-space:nowrap;
                opacity:.9;cursor:help}
  .tile .t-idle.i1{color:#6e7681}
  .tile .t-idle.i2{color:#3fb950}
  .tile .t-idle.i3{color:#2dd4bf}
  .tile .t-idle.i4{color:#58a6ff}
  .tile .t-idle.i5{color:#e3b341;font-weight:600}
  /* 这次没连上：时长沿用上次记录，画成虚线提示「未确认」 */
  .tile .t-idle.stale{opacity:.62;border-bottom:1px dashed currentColor}
  /* 详情卡片里的同一指标（沿用磁贴配色） */
  .t-idle-detail.i1{color:#6e7681}
  .t-idle-detail.i2{color:#3fb950}
  .t-idle-detail.i3{color:#2dd4bf}
  .t-idle-detail.i4{color:#58a6ff}
  .t-idle-detail.i5{color:#e3b341;font-weight:600}
  /* 空闲排行里的「我的占用」 */
  .hist-mine{color:#6ee787;font-size:11px;white-space:nowrap;cursor:help}
  /* 可排序表头 */
  th.sortable{cursor:pointer;user-select:none;white-space:nowrap}
  th.sortable:hover{color:var(--acc)}
  th.sortable.active{color:var(--acc)}
  th .sort-ind{font-size:9px;margin-left:2px;opacity:.85}
  /* 当前占卡容器名 */
  .hist-cont{font-family:var(--mono);font-size:11px;color:#8b949e;cursor:help;
             display:inline-block;max-width:230px;overflow:hidden;
             text-overflow:ellipsis;white-space:nowrap;vertical-align:bottom}
  .hist-cont.live{color:#e3b341}
  /* 顶上小卡片：本机跑着「我的」容器时高亮并标出容器名 */
  .tile.mine{box-shadow:0 0 0 1px rgba(63,185,80,.55),0 0 14px rgba(63,185,80,.16)}
  .tile .t-mine{margin-top:6px;font-size:10px;color:#6ee787;
                background:rgba(63,185,80,.12);border:1px solid rgba(63,185,80,.35);
                border-radius:6px;padding:2px 6px;
                white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
  /* 详情卡片：磁盘进度条 */
  .dbar{height:6px;background:#232a36;border-radius:4px;overflow:hidden;min-width:90px}
  .dbar > i{display:block;height:100%;background:var(--acc)}
  /* 右侧设备目录：点击快速滚动到对应机器的详情卡片 */
  #toc{position:fixed;right:10px;top:110px;bottom:60px;width:184px;z-index:40;
       background:var(--panel);border:1px solid var(--line);border-radius:10px;
       display:flex;flex-direction:column;overflow:hidden}
  #toc .toc-title{font-size:11px;color:var(--dim);padding:7px 9px 5px;
                  border-bottom:1px solid var(--line);flex:none}
  .toc-legend{display:flex;flex-wrap:wrap;gap:3px 9px;padding:5px 9px 7px;
              font-size:10px;color:var(--dim);border-bottom:1px solid var(--line);flex:none}
  .toc-legend span{display:inline-flex;align-items:center;gap:3px;white-space:nowrap}
  .toc-legend i{width:8px;height:8px;border-radius:50%;display:inline-block}
  #toc .toc-list{overflow-y:auto;padding:4px 5px 4px 4px;flex:1;min-height:0;
                 scrollbar-width:thin;scrollbar-color:#39424f transparent;
                 scrollbar-gutter:stable}
  /* 目录滚动条：细、无箭头、圆角，hover 才提亮 */
  #toc .toc-list::-webkit-scrollbar{width:9px}
  #toc .toc-list::-webkit-scrollbar-track{background:transparent;margin:2px 0}
  #toc .toc-list::-webkit-scrollbar-thumb{
    background:#333c49;border-radius:9px;
    border:2px solid transparent;background-clip:padding-box}
  #toc .toc-list::-webkit-scrollbar-thumb:hover{
    background:#4d5a6d;background-clip:padding-box}
  #toc .toc-list::-webkit-scrollbar-corner{background:transparent}
  /* 目录里的分组小标题 */
  .toc-grp{display:flex;align-items:center;gap:5px;margin:7px 2px 3px;padding:3px 5px;
           font-size:10px;font-weight:700;color:var(--dim);letter-spacing:.3px;
           border-radius:5px;background:rgba(255,255,255,.045);cursor:pointer}
  .toc-grp:first-child{margin-top:1px}
  .toc-grp:hover{color:var(--fg);background:rgba(255,255,255,.08)}
  .toc-grp b{color:var(--fg);font-weight:600}
  .toc-grp .cnt{margin-left:auto;color:var(--dim);font-weight:500}
  /* 目录底部：回到顶部 */
  #toc .toc-top{flex:none;padding:8px 9px;border-top:1px solid var(--line);
                text-align:center;color:var(--dim);font-size:11.5px;cursor:pointer;
                user-select:none;white-space:nowrap}
  #toc .toc-top:hover{background:var(--panel2);color:var(--fg)}
  .toc-item{display:flex;align-items:center;gap:6px;padding:4px 7px;border-radius:6px;
            cursor:pointer;font-size:11.5px;color:var(--fg);min-width:0}
  .toc-item:hover{background:var(--panel2)}
  .toc-item.active{background:rgba(88,166,255,.16)}
  .toc-item .dot{flex:none}
  .toc-item .mono{flex:none}
  .toc-item .mono{flex:none}
  .toc-item .ti-label{flex:1;min-width:0;white-space:nowrap;overflow:hidden;
                      text-overflow:ellipsis;color:var(--dim)}
  #wrap .card{scroll-margin-top:112px}
  @media(max-width:1360px){#toc{display:none}}
  button.ghost{background:transparent;color:var(--fg);border:1px solid var(--line)}
  button.mini{padding:4px 9px;font-size:11px;font-weight:500}
  .overlay{position:fixed;inset:0;background:rgba(1,4,9,.72);display:none;
           align-items:flex-start;justify-content:center;z-index:50;
           padding:40px 16px;overflow:auto}
  .overlay.show{display:flex}
  .modal{background:var(--panel);border:1px solid var(--line);border-radius:12px;
         width:100%;max-width:820px;box-shadow:0 16px 48px rgba(0,0,0,.5)}
  .modal .mhead{display:flex;align-items:center;gap:10px;padding:14px 16px;
                border-bottom:1px solid var(--line)}
  .modal .mhead h2{margin:0;font-size:15px}
  .modal .mbody{padding:14px 16px}
  .modal .mfoot{padding:12px 16px;border-top:1px solid var(--line);
                color:var(--dim);font-size:11px;line-height:1.7}
  .addrow{display:flex;gap:8px;flex-wrap:wrap;align-items:center;margin-bottom:10px}
  input[type=text]{background:var(--panel2);color:var(--fg);border:1px solid var(--line);
                   border-radius:6px;padding:6px 9px;font-size:12px;min-width:0}
  td.ops{white-space:nowrap}
  td.ops button+button{margin-left:6px}
  .sw{display:inline-flex;align-items:center;gap:6px;cursor:pointer;font-size:12px}
  .sw input{accent-color:var(--ok);width:15px;height:15px;cursor:pointer}
  tr.dim-row{opacity:.45}
  /* 设备互通检查：N×N 可达性矩阵 */
  .mesh-wrap{overflow-x:auto;padding-bottom:4px}
  table.mesh{border-collapse:separate;border-spacing:3px;font-size:12px;width:auto}
  table.mesh th,table.mesh td{padding:5px 8px;border-radius:5px;text-align:center;
                              white-space:nowrap;border:1px solid transparent;vertical-align:middle}
  table.mesh th{background:var(--panel2);border-color:var(--line);color:var(--dim);
                font-weight:600;text-align:center}
  table.mesh th.mesh-rowh{text-align:left;min-width:150px}
  .mesh-ok{background:rgba(63,185,80,.18);color:var(--ok);border-color:rgba(63,185,80,.45)!important;
           font-weight:700}
  .mesh-warn{background:rgba(210,153,34,.18);color:var(--warn);border-color:rgba(210,153,34,.45)!important}
  .mesh-bad{background:rgba(248,81,73,.16);color:var(--crit);border-color:rgba(248,81,73,.45)!important}
  .mesh-na{background:var(--panel2);color:var(--dim);border-color:var(--line)!important}
  .mesh-pend{background:var(--panel2);color:var(--dim);border-style:dashed!important;
             border-color:var(--line)!important}
  .mesh-diag{background:transparent;color:#30363d}
  .mesh-legend{font-size:11px;color:var(--dim);line-height:1.9;margin-top:10px}
  .mesh-legend b{color:var(--fg)}
  .mesh-sum{margin-bottom:10px;font-size:12px}
  .mesh-sum b.ok{color:var(--ok)} .mesh-sum b.bad{color:var(--crit)}
  /* 卡占用 → 容器归属：大括号分组 */
  .grp{display:flex;align-items:center;gap:8px;margin-bottom:8px;padding:8px 10px;
       background:#0f141c;border:1px solid var(--line);border-radius:8px}
  .grp-mine{border-color:rgba(63,185,80,.45);background:rgba(63,185,80,.07)}
  .grp-left{flex:0 0 auto;width:196px;display:flex;flex-direction:column;gap:6px}
  .g-cards{font-size:11px;color:var(--dim);line-height:1.65}
  .brace{flex:0 0 16px;color:var(--acc)}
  .grp-right{flex:1;min-width:0;display:flex;flex-direction:column;gap:4px}
  .gi{display:flex;align-items:baseline;gap:10px;font-size:12px;line-height:20px;padding:2px 0}
  .gi-card{flex:0 0 96px;font-weight:600}
  .gi-pid{flex:0 0 86px;color:var(--dim)}
  .gi-name{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
  .gi-mem{flex:0 0 84px;text-align:right;color:var(--dim)}
  details.sec{margin-top:14px}
  details.sec > summary{cursor:pointer;color:var(--acc);font-weight:600;font-size:13px;
                        padding:4px 0;list-style:none}
  details.sec > summary::-webkit-details-marker{display:none}
  details.sec > summary::before{content:"\25B8";color:var(--dim);margin-right:4px}
  details.sec[open] > summary::before{content:"\25BE"}
  /* 设备备注：可编辑输入框（需置于 input[type=text] 之后以覆盖宽度） */
  input.lbl-in{width:100%;box-sizing:border-box;font-size:12px;padding:5px 8px}
  /* 顶部轻提示 */
  .toast{position:fixed;left:50%;bottom:28px;transform:translateX(-50%) translateY(16px);
         background:#1b2432;color:var(--fg);border:1px solid var(--acc);border-radius:8px;
         padding:9px 16px;font-size:13px;box-shadow:0 8px 24px rgba(0,0,0,.45);
         opacity:0;pointer-events:none;transition:opacity .22s ease,transform .22s ease;z-index:99}
  .toast.show{opacity:1;transform:translateX(-50%) translateY(0)}
  /* 卡片右键菜单 */
  .ctx{position:fixed;z-index:200;min-width:186px;max-height:calc(100vh - 20px);overflow:auto;
       background:#161b22;border:1px solid #30363d;border-radius:8px;padding:4px;
       box-shadow:0 10px 28px rgba(0,0,0,.55);font-size:12.5px}
  .ctx-head{padding:6px 10px 5px;color:#8b949e;font-size:11px;border-bottom:1px solid #21262d;
            margin-bottom:4px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:260px}
  .ctx-item{display:flex;align-items:center;justify-content:space-between;gap:14px;
            padding:5px 10px;border-radius:5px;cursor:pointer;color:#c9d1d9;white-space:nowrap}
  .ctx-item:hover{background:#1f6feb33;color:#fff}
  .ctx-item .k{color:#6e7681;font-size:11px;font-family:var(--mono)}
  .ctx-item.dis{color:#484f58;cursor:default}
  .ctx-item.dis:hover{background:transparent;color:#484f58}
  .ctx-item.danger{color:#f85149}
  .ctx-item.danger:hover{background:#f8514922;color:#ff7b72}
  .ctx-sep{height:1px;background:#21262d;margin:4px 2px}
</style>
</head>
<body>
<header>
  <h1>NPU 巡检面板</h1>
  <div class="stat"><span>在线</span><b id="s-on">-</b></div>
  <div class="stat"><span>空闲卡</span><b id="s-idle" style="color:var(--ok)">-</b></div>
  <div class="stat"><span>被占用卡</span><b id="s-busy">-</b></div>
  <div class="stat"><span>异常机器</span><b id="s-bad" style="color:var(--crit)">-</b></div>
  <div class="stat"><span>Critical</span><b id="s-crit">-</b></div>
  <div class="stat"><span>运行容器</span><b id="s-cont">-</b></div>
  <div class="stat"><span>NPU 进程</span><b id="s-proc">-</b></div>
  <div class="stat"><span>我的进程</span><b id="s-mine" style="color:var(--ok)">-</b></div>
  <div class="spacer"></div>
  <div class="stat"><span>检查于</span><b id="s-time" class="mono">-</b></div>
  <span class="muted mono" id="build" style="font-size:10.5px;opacity:.75"
        title="页面版本（= 面板服务启动时间）；看到的和代码不一致就 Ctrl+F5">v__BUILD__</span>
  <div class="stat"><span>筛选</span>
    <select id="series" title="按平台系列筛选机器（A2=910B，A3=910C，A5=950）">
      <option value="">全部</option>
      <option value="A2">A2</option>
      <option value="A3">A3</option>
      <option value="A5">A5</option>
    </select>
  </div>
  <div class="stat"><span>自动刷新</span>
    <select id="auto" title="自动刷新间隔">
      <option value="0">关闭</option>
      <option value="15">15s</option>
      <option value="20">20s</option>
      <option value="30">30s</option>
      <option value="60">60s</option>
      <option value="300">5min</option>
    </select>
  </div>
  <button id="btn" onclick="check(true)" title="重新检查（有平台筛选时只检查筛选出的机器；无筛选与自动刷新则检查全部机器）">刷新 / 重新检查</button>
  <button id="ipbtn" class="ghost" onclick="sortByIp()" title="按 IP 段数字顺序重新排列全部机器（同网段自动聚拢），顺序会保存">按 IP 整理</button>
  <button id="devbtn" class="ghost" onclick="openDevices()">设备管理</button>
  <button id="meshbtn" class="ghost" onclick="openMesh()">设备互通检查</button>
  <button id="histbtn" class="ghost" onclick="openHistory()" title="按持续空闲时长给机器排序（只统计别人的占用）">空闲排行</button>
</header>
<nav id="toc" title="设备目录：点击快速跳转到对应机器">
  <div class="toc-title">设备目录</div>
  <div class="toc-legend">
    <span><i style="background:#3fb950"></i>全空</span>
    <span><i style="background:#2dd4bf"></i>部分空</span>
    <span><i style="background:#a371f7"></i>全占</span>
    <span><i style="background:#d29922"></i>异常</span>
    <span><i style="background:#f85149"></i>不通</span>
  </div>
  <div class="toc-list" id="toc-list"></div>
  <div class="toc-top" onclick="scrollToTop()" title="回到页面顶部">↑ 回到顶部</div>
</nav>
<div class="wrap" id="wrap">
  <div class="loading">正在检查全部服务器…（逐台返回，最快的会先显示）</div>
</div>
<div class="foot">只读巡检：仅执行 hostname / uptime / npu-smi info / docker ps -a / cat /proc/&lt;pid&gt;/cgroup …，不做任何变更、不触碰任何容器。npu-smi 响应超过 20s 判定该机器存在问题。</div>

<div class="toast" id="toast"></div>
<div id="ctx" class="ctx" hidden></div>

<div class="overlay" id="dev-overlay">
  <div class="modal">
    <div class="mhead">
      <h2>设备管理</h2>
      <span class="spacer"></span>
      <button class="mini ghost" onclick="closeDevices()">关闭</button>
    </div>
    <div class="mbody">
      <div class="addrow">
        <span class="muted" style="font-size:12px">SSH 用户</span>
        <input type="text" id="ssh-user" placeholder="root" style="width:120px"
          title="登录远端使用的用户名（默认 root）"
          onchange="saveSshSetting()"
          onkeydown="if(event.key==='Enter'){event.preventDefault();this.blur();}">
        <span class="muted" style="font-size:12px">私钥</span>
        <input type="text" id="ssh-key" placeholder="留空则自动探测 ~/.ssh/id_ed25519 等"
          style="flex:1;min-width:220px"
          title="本机 SSH 私钥路径；留空则自动探测"
          onchange="saveSshSetting()"
          onkeydown="if(event.key==='Enter'){event.preventDefault();this.blur();}">
      </div>
      <div class="addrow" style="margin-bottom:4px">
        <span class="muted" style="font-size:12px">我的关键词</span>
        <input type="text" id="mine" placeholder="如 工号，可填多个" style="flex:1;min-width:220px"
          title="容器名 / NPU 进程名里包含任一关键词即标记为「我的」；多个关键词用 逗号 / 空格 / 分号 / 顿号 分隔（回车或失焦自动保存）"
          onchange="saveMineKey(this.value)"
          onkeydown="if(event.key==='Enter'){event.preventDefault();this.blur();}">
      </div>
      <div class="muted" style="font-size:11px;margin:0 0 10px 6px">
        用于把容器 / NPU 进程标记为「我的」（命中任一关键词即可）。多个关键词请用 <b>逗号</b>（, 或 ，）、<b>空格</b>、<b>分号</b>（; 或 ；）或 <b>顿号</b>（、）分隔。
      </div>
      <div class="addrow">
        <input type="text" id="dev-ip" placeholder="IP 或主机名，如 192.0.2.10" style="flex:1.2;min-width:180px">
        <input type="text" id="dev-label" placeholder="备注（可选）" style="flex:1;min-width:140px">
        <input type="text" id="dev-group" list="grp-names" placeholder="分组（可选，默认“默认”）" style="width:170px">
        <button id="dev-addbtn" onclick="addDevice()">添加并配置公钥</button>
      </div>
      <div id="dev-msg" class="muted" style="margin-bottom:10px"></div>
      <div class="grpbar">
        <span class="muted">分组</span>
        <span id="grp-chips" class="grp-chips"></span>
        <input id="grp-new" type="text" placeholder="新分组名" style="width:132px"
               onkeydown="if(event.key==='Enter'){event.preventDefault();addGroup();}">
        <button class="mini ghost" onclick="addGroup()">+ 新增</button>
      </div>
      <table><thead><tr>
        <th style="width:110px">状态</th><th>IP</th><th>备注</th><th style="width:130px">分组</th><th style="width:150px">操作</th>
      </tr></thead><tbody id="dev-list"></tbody></table>
      <datalist id="grp-names"></datalist>
    </div>
    <div class="mfoot">
      连接使用公钥认证，导入的逐台账号 / 私钥优先于这里的全局设置（留空默认 root / 自动探测本机 ~/.ssh）。<br>
      新增设备时仅弹出本地 cmd 窗口让您输入一次临时密码以写入公钥，<b>本面板不保存任何密码</b>。<br>
      「修改密码」＝重新弹出 cmd 窗口输入该机登录密码，用于重新认证并重装公钥（同样不保存密码）。<br>
      公钥：<span class="mono" id="dev-pub">-</span><br>
      清单文件：<span class="mono" id="dev-file">-</span>
    </div>
  </div>
</div>

<div class="overlay" id="mesh-overlay">
  <div class="modal" style="max-width:1100px">
    <div class="mhead">
      <h2>设备互通检查</h2>
      <span class="spacer"></span>
      <button id="mesh-runbtn" class="mini ghost" onclick="runMesh()">重新检查</button>
      <button class="mini ghost" onclick="closeMesh()">关闭</button>
    </div>
    <div class="mbody">
      <div class="muted" style="margin-bottom:10px;font-size:12px">
        从每台设备只读地去 ping 其它设备的 IP（管理网层，各 2 个包）。
        行 = 发起方，列 = 目标方。<span id="mesh-time"></span>
      </div>
      <div id="mesh-body"><div class="loading">正在检查…</div></div>
    </div>
    <div class="mfoot">
      只读探测：仅执行 <span class="mono">ping -c 2 -W 2</span>，不做任何变更。<br>
      ping 反映设备间的<b>网络可达性</b>（需目标允许 ICMP）。
    </div>
  </div>
</div>

<div class="overlay" id="hist-overlay">
  <div class="modal" style="max-width:1000px">
    <div class="mhead">
      <h2>空闲排行</h2>
      <span class="spacer"></span>
      <select id="hist-hours" onchange="loadHistory()" title="统计窗口">
        <option value="6">近 6 小时</option>
        <option value="24">近 24 小时</option>
        <option value="72">近 3 天</option>
        <option value="168" selected>近 7 天</option>
      </select>
      <button id="hist-runbtn" class="mini ghost" onclick="loadHistory()">刷新</button>
      <button class="mini ghost" onclick="closeHistory()">关闭</button>
    </div>
    <div class="mbody">
      <div class="muted" style="margin-bottom:10px;font-size:12px">
        按「<b>没有别人的进程</b>占卡」判定空闲，自己的占用不算；<span class="hist-mine">★ N 卡</span> 表示你自己正在用几张。
        数据来自面板自己的巡检流水（<span class="mono">history.jsonl</span>）。<span id="hist-time"></span>
      </div>
      <div id="hist-body"><div class="loading">加载中…</div></div>
    </div>
    <div class="mfoot">
      最长连续空闲 = 窗口内连续不被打断的空闲时长；空闲率 = 窗口内空闲时间 / 该机被观测到的时间。<br>
      ★ 我的占用来自最近一次检查（只在你打开页面巡检过该机时才有），钥匙图标旁的卡数不影响空闲计时。<br>
      面板启动后才开始积累，刚开始看数字会偏小。
    </div>
  </div>
</div>

<script>
function esc(s){return (s==null?"":String(s)).replace(/[&<>"]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]));}

// 轻提示：底部弹出「保存成功」等，短暂停留后自动消失
let toastTimer = null;
function showToast(msg){
  const el = document.getElementById("toast");
  if(!el) return;
  el.textContent = msg;
  el.classList.add("show");
  if(toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(()=>el.classList.remove("show"), 1800);
}

// ===== 卡片右键菜单：把各种信息复制走，外加单机操作 =====
function deviceOf(ip){
  const list = (typeof DEVICES !== "undefined" && DEVICES) || [];
  return list.find(d=>d && d.ip===ip) || {ip};
}
function uniqList(a){
  const out=[];
  (a||[]).forEach(x=>{ if(x && x!=="未解析" && out.indexOf(x)<0) out.push(x); });
  return out;
}
function clip(s, n){
  s = String(s==null?"":s);
  return s.length>n ? s.slice(0,n-1)+"…" : s;
}
async function copyText(text, what){
  const t = String(text==null?"":text);
  if(!t){ showToast("没有可复制的内容"); return; }
  try{
    if(navigator.clipboard && window.isSecureContext !== false){
      await navigator.clipboard.writeText(t);
    }else{
      const ta = document.createElement("textarea");
      ta.value = t; ta.style.position = "fixed"; ta.style.opacity = "0";
      document.body.appendChild(ta); ta.select();
      document.execCommand("copy");
      ta.remove();
    }
    showToast("已复制" + (what ? ("：" + clip(what, 40)) : ""));
  }catch(e){ showToast("复制失败，请手动选中"); }
}

function ctxFacts(ip){
  const s = (typeof STATE !== "undefined" && STATE[ip]) || {};
  const d = deviceOf(ip);
  const lbl = (d.label && d.label !== ip) ? d.label : "";
  const user = d.ssh_user || "root";
  const chip = s.npu_chip ? (s.npu_chip + (s.npu_tflops ? (" · " + s.npu_tflops + "T/卡") : ""))
                          : (s.npu_model || "");
  const cards = (s.card_total > 0) ? (s.card_idle + "/" + s.card_total + " 空闲") : "";
  const idle = (s.idle_seconds != null) ? fmtIdle(s.idle_seconds) : "";
  const procs = uniqList((s.npu_procs||[]).map(p=>p.container));
  const running = uniqList((s.containers_running||[]).map(c=>c.name));
  const mine = uniqList((s.npu_procs||[]).filter(p=>isMine(p.container)||isMine(p.name)).map(p=>p.container));
  const line = [ip, lbl, s.hostname||"", chip, cards, idle?("空闲 "+idle):"", procs.join("|")]
                 .filter(Boolean).join("\t");
  return {s, d, lbl, user, chip, cards, idle, procs, running, mine, line};
}

function closeCtx(){
  const el = document.getElementById("ctx");
  if(el){ el.hidden = true; el.innerHTML = ""; }
}

function openCtx(ip, x, y){
  const f = ctxFacts(ip);
  const items = [
    {label:"复制 IP", hint:ip, copy:ip},
    {label:"复制备注", hint:f.lbl, copy:f.lbl, dis:!f.lbl},
    {label:"复制主机名", hint:f.s.hostname||"", copy:f.s.hostname||"", dis:!f.s.hostname},
    {label:"复制芯片型号", hint:f.chip, copy:f.chip, dis:!f.chip},
    {label:"复制卡状态", hint:f.cards, copy:f.cards, dis:!f.cards},
    {label:"复制空闲时长", hint:f.idle, copy:f.idle, dis:!f.idle},
    {label:"复制占卡容器", hint:f.procs.join(", "), copy:f.procs.join(", "), dis:!f.procs.length},
    {label:"复制我的容器", hint:f.mine.join(", "), copy:f.mine.join(", "), dis:!f.mine.length},
    {label:"复制运行中容器", hint:f.running.join(", "), copy:f.running.join(", "), dis:!f.running.length},
    {label:"复制整行（制表符）", hint:"IP\t备注\t主机名\t芯片\t卡\t空闲\t容器", copy:f.line},
    {label:"复制 ssh 命令", hint:"ssh "+f.user+"@"+ip, copy:"ssh "+f.user+"@"+ip},
    {sep:true},
    {label:"只重新检查这台", act:()=>checkOne(ip)},
    {label:"从列表中移除", danger:true, act:()=>removeDevice(ip)},
  ];
  const box = document.getElementById("ctx");
  if(!box) return;
  box.innerHTML = `<div class="ctx-head">${esc(ip + (f.lbl ? " · " + f.lbl : ""))}</div>` +
    items.map(it=>{
      if(it.sep) return `<div class="ctx-sep"></div>`;
      const cls = "ctx-item" + (it.dis?" dis":"") + (it.danger?" danger":"");
      const hint = it.hint ? `<span class="k">${esc(clip(it.hint, 22))}</span>` : "";
      return `<div class="${cls}" data-label="${esc(it.label)}">${esc(it.label)}${hint}</div>`;
    }).join("");
  const pick = label => items.find(it=>it.label===label);
  box.querySelectorAll(".ctx-item").forEach(el=>{
    const it = pick(el.dataset.label);
    if(!it || it.dis) return;
    el.addEventListener("click", ev=>{
      ev.stopPropagation();
      closeCtx();
      if(it.copy) copyText(it.copy, it.hint || it.label);
      else if(it.act) it.act();
    });
  });
  box.hidden = false;
  // 贴边时往里收，别出屏幕
  const w = box.offsetWidth, h = box.offsetHeight;
  const left = Math.min(x, window.innerWidth - w - 8);
  const top = Math.min(y, window.innerHeight - h - 8);
  box.style.left = Math.max(6, left) + "px";
  box.style.top = Math.max(6, top) + "px";
}

// 判断是否为自己的（容器名或进程名里带我的关键词，支持多个关键词）
// 关键词可在「设备管理」面板里修改，持久化在服务端；为空时不标记。
let MINE_KEYS = [];
function parseMineKeys(s){
  return String(s==null?"":s).split(/[\s,，;；、]+/).map(x=>x.trim()).filter(Boolean);
}
function isMine(s){
  if(!MINE_KEYS.length) return false;
  const t = String(s==null?"":s);
  return MINE_KEYS.some(k=>t.indexOf(k) >= 0);
}
function mineTag(txt){ return `<span class="badge b-mine">★ ${esc(txt||"我的")}</span>`; }

function serverProblem(s){
  if(!s.ok) return s.error || "连接失败";
  return s.problem || "";
}

// 统一状态判定：磁贴左边框 / 目录点位 / 卡片圆点共用同一套语义
// pend=检查中(蓝) bad=不通(红) prob=有异常(黄) full=全占(紫) partial=部分空(青) ok=全空(绿)
function serverState(s){
  if(!s) return "pend";
  if(!s.ok) return "bad";
  if(serverProblem(s)) return "prob";
  if(s.card_total>0 && s.card_idle===0) return "full";
  if(s.card_total>0 && s.card_idle<s.card_total) return "partial";
  return "ok";   // 全部空闲
}
const STATE_COLOR = { pend:"#58a6ff", bad:"#f85149", prob:"#d29922",
                      full:"#a371f7", partial:"#2dd4bf", ok:"#3fb950" };
// 这批机器的标准卡数：少一张就标橙，提示"卡少了"
const CARD_STD = 8;

// 持续空闲时长：紧凑格式（3d5h / 7h12m / 25m / 40s）+ 颜色随时长加深
function fmtIdle(sec){
  if(sec==null) return "";
  const s = Math.max(0, Math.floor(sec));
  const d = Math.floor(s/86400), h = Math.floor((s%86400)/3600), m = Math.floor((s%3600)/60);
  if(d > 0) return d + "d" + h + "h";
  if(h > 0) return h + "h" + m + "m";
  if(m > 0) return m + "m";
  return s + "s";
}
// 越久越"值得用"：10分钟灰 → 1小时绿 → 6小时青 → 24小时蓝 → 更久金
function idleCls(sec){
  if(sec < 600) return "i1";
  if(sec < 3600) return "i2";
  if(sec < 21600) return "i3";
  if(sec < 86400) return "i4";
  return "i5";
}
function idleBadgeHtml(s){
  if(!s || s.idle_seconds == null) return "";
  const since = s.idle_since ? new Date(s.idle_since*1000).toLocaleString() : "";
  const mineBit = s.self_cards ? `；你自己在用 ${s.self_cards} 张卡，不计入` : "";
  // 这次没连上：时长接着上次记录算，标成「未确认」，别让人误以为是刚空闲
  const stale = !s.ok;
  const lastOk = s.idle_last_ok ? new Date(s.idle_last_ok*1000).toLocaleString() : "";
  const tip = (stale
      ? `已连续空闲 ${fmtIdle(s.idle_seconds)}（上次确认：${lastOk||since||"未知"}，这次没连上，按记录继续累加）`
      : `已连续空闲 ${fmtIdle(s.idle_seconds)}` + (since ? `（自 ${since} 起）` : "")) +
    `：这段时间没有别人的进程占卡（共 ${s.card_total||0} 张）${mineBit}`;
  const txt = stale ? `空闲 ${fmtIdle(s.idle_seconds)}?` : `空闲 ${fmtIdle(s.idle_seconds)}`;
  return `<div class="t-idle ${idleCls(s.idle_seconds)}${stale?" stale":""}" title="${esc(tip)}">${txt}</div>`;
}

function tileHtml(m){
    const s = STATE[m.ip];
    if(!s){
      const lb0 = m.label && m.label !== m.ip ? `<div class="t-lbl">${esc(m.label)}</div>` : "";
      return `<div class="tile pend" draggable="true" data-ip="${esc(m.ip)}" title="点击跳到该机详情；按住拖动可调整顺序">
        <button class="tile-refresh${REFRESHING.has(m.ip)?" spinning":""}" onclick="event.stopPropagation();checkOne('${esc(m.ip)}')" title="只重新检查这台机器">⟳</button>
        <div class="t-ip mono">${esc(m.ip)}</div>
        ${lb0}
        <div class="t-lb">检查中…</div></div>`;
    }
    const prob = serverProblem(s);
    const probShort = prob ? prob.split(/[：，]/)[0] : "";
    const lbl = m.label && m.label !== m.ip ? m.label : "";
    // 备注与 NPU 型号同一行、同一（mono）字体：小巧灵 · NPU 910C · 800T
    const infoBits = [];
    if (lbl) infoBits.push(esc(lbl));
    if (s.npu_chip) {
      infoBits.push("NPU " + esc(s.npu_chip) + (s.npu_tflops ? ` · ${s.npu_tflops}T` : ""));
    } else if (s.npu_model) {
      infoBits.push("NPU " + esc(s.npu_model));
    }
    const chipTitle = s.npu_chip
      ? `Ascend910 ${esc(s.npu_chip)}：单卡 FP16 ${s.npu_tflops}T` + (s.npu_chip_src ? `（依据${s.npu_chip_src}）` : "")
      : "";
    const infoTitle = [
      chipTitle,
      s.npu_soc ? "soc " + s.npu_soc : "",
      s.hw_product || "",
      lbl
    ].filter(Boolean).join(" · ");
    const infoLine = infoBits.length
      ? `<div class="t-host mono"${infoTitle?` title="${esc(infoTitle)}"`:""}>${infoBits.join(" · ")}</div>` : "";
    // 占卡最多的容器：按容器聚合、数被占的不同 NPU 卡号，取最多者（并列取先出现者）
    let topLine = "";
    if(s.ok && (s.npu_procs||[]).length){
      const agg = {};
      s.npu_procs.forEach(p=>{
        const k = p.container || p.name || "?";
        (agg[k] = agg[k] || {name:k, npus:{}}).npus[p.npu] = 1;
      });
      const tops = Object.values(agg).sort((a,b)=>
        Object.keys(b.npus).length - Object.keys(a.npus).length);
      const n = Object.keys(tops[0].npus).length;
      topLine = `<div class="t-top" title="占卡最多的容器：${esc(tops[0].name)}（${n} 张卡）">📦 ${esc(tops[0].name)} · ${n} 卡</div>`;
    }
    let num;
    // 卡数比标准（8）少的机器：数字用橙色 + 角标提示，别当成正常机器
    const fewCards = s.ok && s.card_total > 0 && s.card_total < CARD_STD;
    if(s.ok && s.card_total>0){
      num = `<div class="t-num${fewCards?" few":""}"${fewCards?` title="这台只有 ${s.card_total} 张卡（标准 ${CARD_STD} 张），可能有卡掉了或驱动没认全"`:""}>${s.card_idle}<span class="t-tot">/${s.card_total}</span>${fewCards?`<span class="t-few">${s.card_total}卡</span>`:""}</div>
             <div class="t-lb">空闲卡</div>`;
    }else{
      num = `<div class="t-num">-</div><div class="t-lb">无数据</div>`;
    }
    const st = serverState(s);
    let cls = (st==="bad" || st==="prob") ? "bad"
            : st==="full" ? "full"
            : st==="partial" ? "partial" : "ok";
    // 本机 NPU 进程里命中「我的」关键词的容器名（去重；非容器归属不计入）
    const NON_CONT = ["未解析","宿主机进程","K8s Pod","容器(未在列表中)"];
    const myProcs = s.ok ? s.npu_procs.filter(p=>isMine(p.container)||isMine(p.name)) : [];
    const myConts = [...new Set(myProcs.map(p=>p.container).filter(c=>c && NON_CONT.indexOf(c)<0))];
    let mineLine = "";
    if(myProcs.length){
      cls += " mine";
      if(myConts.length){
        const more = myConts.length>1 ? ` 等 ${myConts.length} 个` : "";
        mineLine = `<div class="t-mine" title="我的容器：${esc(myConts.join('、'))}">★ 我的容器：${esc(myConts[0])}${more}</div>`;
      }else{
        mineLine = `<div class="t-mine" title="我的进程 ${myProcs.length} 个（非容器）">★ 我的进程 ${myProcs.length} 个</div>`;
      }
    }
    const idleBadge = idleBadgeHtml(s);
    return `<div class="tile ${cls}${fewCards?" few":""}${idleBadge?" has-idle":""}" draggable="true" data-ip="${esc(m.ip)}" title="点击跳到该机详情；按住拖动可调整顺序">
      <button class="tile-refresh${REFRESHING.has(m.ip)?" spinning":""}" onclick="event.stopPropagation();checkOne('${esc(m.ip)}')" title="只重新检查这台机器">⟳</button>
      <div class="t-ip mono">${esc(s.ip)}</div>
      ${infoLine}
      ${num}
      ${topLine}
      ${mineLine}
      ${probShort?`<div class="t-prob" title="${esc(prob)}">⚠ ${esc(probShort)}</div>`:""}
      ${idleBadge}
    </div>`;
}

// ---------------- 分组（顶部横向 tab 切换 + 每组独立刷新间隔） ----------------
const GRP_DEFAULT = "默认";
const AUTO_OPTIONS = [[0,"关闭"],[15,"15s"],[20,"20s"],[30,"30s"],[60,"60s"],[300,"5min"]];
let GROUP_INTERVALS = {};                       // 组名 -> 秒（未配置则跟随顶部自动刷新）
const grpLast = {};                             // 组名 -> 上次开始检查的时间戳
const grpBusy = {};                             // 组名 -> 是否正在检查
let TAB = (()=>{                                 // 当前选中的分组（?tab= 优先，其次浏览器本地）
  try{
    const q = new URLSearchParams(location.search).get("tab");
    if(q) return q;
    return localStorage.getItem("npu.tab") || "";
  }catch(_){ return ""; }
})();

function groupOf(m){ return (m && m.group ? String(m.group).trim() : "") || GRP_DEFAULT; }
let META_GROUPS = [];                            // 服务端给的分组顺序（含暂时没有机器的空组）
function groupList(){
  const map = new Map();
  META_GROUPS.forEach(n=>map.set(n || GRP_DEFAULT, []));
  META.forEach(m=>{
    const g = groupOf(m);
    if(!map.has(g)) map.set(g, []);
    map.get(g).push(m);
  });
  return [...map.entries()].map(([name, items])=>({name, items}));
}
// 当前 tab：记住的那组没了就退回第一组
function activeGroupName(){
  const names = groupList().map(g=>g.name);
  return names.includes(TAB) ? TAB : (names[0] || GRP_DEFAULT);
}
function setTab(name){
  TAB = name;
  try{ localStorage.setItem("npu.tab", name); }catch(_){}
  renderAll();
  maybeCheckGroup(name);        // 切到没数据 / 已过期的组，顺手刷一次
}
function groupAutoSecs(name){
  const v = GROUP_INTERVALS[name];
  if(v !== undefined && v !== null) return parseInt(v,10) || 0;
  const el = document.getElementById("auto");
  return el ? (parseInt(el.value,10) || 0) : 0;
}
function grpStat(g){
  let idle=0, total=0, bad=0, pend=0;
  g.items.forEach(m=>{
    const s = STATE[m.ip];
    if(!s){ pend++; return; }
    if(!s.ok){ bad++; return; }
    idle += s.card_idle||0; total += s.card_total||0;
  });
  return {idle, total, bad, pend};
}
// 顶部横向 tab：每组的台数 / 空闲卡一眼可见，右边是本组自己的刷新间隔
function renderTabs(){
  const gs = groupList();
  if(!gs.length) return "";
  const cur = activeGroupName();
  const tabs = gs.map(g=>{
    const st = grpStat(g);
    return `<div class="tab${g.name===cur?" on":""}" onclick="setTab('${esc(g.name)}')"
        title="切换到「${esc(g.name)}」分组：${g.items.length} 台，空闲 ${st.idle}/${st.total}">
      <span class="tname">${esc(g.name)}</span>
      <span class="tnum">${g.items.length} 台</span>
      <span class="tnum">空闲 <b>${st.idle}</b>/${st.total}</span>
      ${st.bad?`<span class="tbad">${st.bad} 不通</span>`:""}
      ${st.pend?`<span class="tnum">${st.pend} 检查中</span>`:""}
    </div>`;
  }).join("");
  const secs = groupAutoSecs(cur);
  const opts = AUTO_OPTIONS.map(([v,t])=>
    `<option value="${v}"${v===secs?" selected":""}>${t}</option>`).join("");
  return `<div class="tabs">
    <div class="tabs-list">${tabs}</div>
    <div class="tab-r" title="「${esc(cur)}」组的自动刷新间隔（自己的设置优先，没设置就跟随顶部）">
      本组刷新
      <select data-g="${esc(cur)}" onchange="setGroupInterval(this.dataset.g, this.value)">${opts}</select>
    </div>
  </div>`;
}
// 只渲染当前 tab 那组的磁贴 + 详情卡片
function renderBoard(){
  const name = activeGroupName();
  const g = groupList().find(x=>x.name===name);
  if(!g) return `<div class="card"><div class="cbody muted">还没有设备，点右上角「设备管理」添加。</div></div>`;
  const body = g.items.map(m => STATE[m.ip] ? renderServer(STATE[m.ip]) : skeletonCard(m)).join("");
  return `<div class="board">${g.items.map(tileHtml).join("")}</div>${body}`;
}

function ownerBadge(kind, owner){
  if(kind==="container") return `<span class="badge b-cont" title="${esc(owner)}">容器 ${esc(owner)}</span>`;
  if(kind==="k8s") return `<span class="badge b-k8s">K8s Pod</span>`;
  if(kind==="host") return `<span class="badge b-host">宿主机进程（非容器）</span>`;
  return `<span class="badge b-other">未解析</span>`;
}

// 唯一 die 数（同一 die 上多个进程只算 1 个 die 被占用）
function uniqDies(procs){ return new Set(procs.map(p=>p.npu+":"+p.die)).size; }

function chipCell(c, procsByChip){
  const busy = procsByChip[c.npu+":"+c.die] && procsByChip[c.npu+":"+c.die].length>0;
  let cls="chip";
  if(busy) cls+=" busy";
  else if(c.health==="Critical") cls+=" crit";
  else if(c.health==="Warning") cls+=" warn";
  const pct = c.hbm_tot>0 ? Math.min(100, c.hbm_use/c.hbm_tot*100) : 0;
  const color = busy? "" : (c.health==="Critical"?"#f85149":(c.health==="Warning"?"#d29922":""));
  const barStyle = color? `style="background:${color}"`:"";
  const resid = (!busy && c.hbm_use>0);
  return `<div class="${cls}">
     <div class="top"><span class="phy">NPU${c.npu}·die${c.die}</span>
       <span>${esc(c.health||"-")}</span></div>
     <div class="bar"><i ${barStyle} style="width:${pct.toFixed(1)}%"></i></div>
     <div class="meta"><span>AICore ${c.aicore}%</span>
       <span>${c.hbm_use}/${c.hbm_tot}MB${resid?' <span style="color:#d29922">残留</span>':''}</span></div>
  </div>`;
}

function procGroups(procs){
  if(!procs.length) return `<div class="muted" style="padding:2px 0 10px">无正在运行的 NPU 进程（所有卡空闲）</div>`;
  const map = new Map();
  procs.forEach(p=>{
    const key = (p.kind||"") + "|" + (p.container||"未解析");
    if(!map.has(key)) map.set(key, {kind:p.kind||"", owner:p.container||"未解析", items:[]});
    map.get(key).items.push(p);
  });
  const arr = [...map.values()];
  const mineOf = g => isMine(g.owner) || g.items.some(x=>isMine(x.name));
  arr.sort((a,b)=>(mineOf(b)?1:0)-(mineOf(a)?1:0));
  return arr.map(g=>{
    const items = g.items.slice().sort((a,b)=>a.npu-b.npu || a.die-b.die);
    const cards = [...new Set(items.map(p=>p.npu))].sort((a,b)=>a-b);
    const mine = mineOf(g);
    const h = Math.max(26, items.length*24 + (items.length-1)*4);
    const rows = items.map(p=>`<div class="gi mono">
        <span class="gi-card">NPU${p.npu}·die${p.die}</span>
        <span class="gi-pid">pid ${esc(p.pid)}</span>
        <span class="gi-name" title="${esc(p.name)}">${esc(p.name)}</span>
        <span class="gi-mem">${p.mem} MB</span>
      </div>`).join("");
    return `<div class="grp${mine?' grp-mine':''}">
      <div class="grp-left">
        ${ownerBadge(g.kind, g.owner)}${mine?' '+mineTag('我的'):''}
        <div class="g-cards">占用 <b style="color:var(--fg)">${cards.length}</b> 张卡：${cards.map(c=>'NPU'+c).join('、')}<br>共 ${uniqDies(items)} 个 die / ${items.length} 个进程</div>
      </div>
      <svg class="brace" width="16" height="${h}" viewBox="0 0 16 100" preserveAspectRatio="none" aria-hidden="true">
        <path d="M15,1 C8,1 11,5 11,13 L11,37 C11,45 7,47 1,50 C7,53 11,55 11,63 L11,87 C11,95 8,99 15,99"
              fill="none" stroke="currentColor" stroke-width="1.8" vector-effect="non-scaling-stroke"/>
      </svg>
      <div class="grp-right">${rows}</div>
    </div>`;
  }).join("");
}

function contRows(list){
  if(!list.length) return `<tr><td colspan="4" class="muted">无</td></tr>`;
  return list.map(c=>{
    const mine=isMine(c.name);
    // 来源标记：k8s（crictl 查到）或私有 dockerd（非默认 socket）
    let src = "";
    if(c.src === "k8s") src = `<span class="tag" title="k8s（containerd）里的容器，默认 docker ps 看不到">k8s</span>`;
    else if(c.src) src = `<span class="tag" title="跑在私有 dockerd 上：${esc(c.src)}">私有 dockerd</span>`;
    return `<tr class="${mine?'row-mine':''}">
      <td class="cname"><div class="cname-wrap"><span class="badge ${mine?'b-mine':'b-other'}" title="${esc(c.name)}">${esc(c.name)}</span>${mine?' '+mineTag('我的'):''}${src?' '+src:''}</div></td>
      <td class="mono muted">${esc(c.short)}</td>
      <td>${esc(c.status)}</td>
      <td class="muted" title="${esc(c.image)}">${esc(c.image.length>52?c.image.slice(0,52)+'…':c.image)}</td>
    </tr>`;
  }).join("");
}

function diskRows(disks){
  if(!disks || !disks.length) return `<div class="muted" style="padding:2px 0 8px">无数据</div>`;
  return disks.slice().sort((a,b)=>b.pct-a.pct).map(d=>{
    const color = d.pct>=95 ? "#f85149" : (d.pct>=85 ? "#d29922" : "var(--acc)");
    const emph = d.pct>=95 ? `style="color:${color};font-weight:600"` : "";
    return `<tr>
      <td class="mono">${esc(d.mount)}</td>
      <td class="muted mono" title="${esc(d.fs)}">${esc(d.used)}</td>
      <td class="muted mono">${esc(d.size)}</td>
      <td class="muted mono">${esc(d.avail)}</td>
      <td class="mono" ${emph}>${d.pct}%</td>
      <td style="width:150px"><div class="dbar"><i style="width:${Math.min(100,d.pct)}%;background:${color}"></i></div></td>
    </tr>`;
  }).join("");
}

function renderServer(s){
  const st = serverState(s);
  let dot;
  if(st==="bad") dot = `<span class="dot off"></span>`;
  else if(st==="prob") dot = `<span class="dot warn"></span>`;
  else if(st==="full") dot = `<span class="dot full"></span>`;
  else if(st==="partial") dot = `<span class="dot partial"></span>`;
  else dot = `<span class="dot on"></span>`;
  let body;
  if(!s.ok){
    body = `<div class="cbody"><div class="err">${esc(s.error||"连接失败")}</div></div>`;
  }else{
    const procsByChip={};
    s.npu_procs.forEach(p=>{
      const k=p.npu+":"+p.die; (procsByChip[k]=procsByChip[k]||[]).push(p);
    });
    const chips = s.chips.map(c=>chipCell(c,procsByChip)).join("");
    body = `<div class="cbody">
      <div class="sec-title">芯片状态（${s.card_total||0} 卡 / ${s.chips.length} die）${s.npu_chip?`<span class="tag mono" style="margin-left:8px" title="单卡 FP16 算力 ${s.npu_tflops}T${s.npu_chip_src?"（依据"+esc(s.npu_chip_src)+"）":""}">${esc(s.npu_chip)} · ${s.npu_tflops}T/卡 · 合计 ${(s.card_total||0)*(s.npu_tflops||0)}T</span>`:""}${(s.card_total>0 && s.card_total<CARD_STD)?`<span class="tag fewtag" style="margin-left:8px">标准 ${CARD_STD} 卡，这台少 ${CARD_STD-s.card_total} 张</span>`:""}${s.idle_seconds!=null?`<span class="tag mono t-idle-detail ${idleCls(s.idle_seconds)}" style="margin-left:8px" title="自 ${s.idle_since?new Date(s.idle_since*1000).toLocaleString():"?"} 起没有别人的进程占卡${s.self_cards?`（你自己在用 ${s.self_cards} 张，不计入）`:""}">已空闲 ${fmtIdle(s.idle_seconds)}</span>`:""}</div>
      <div class="grid">${chips||'<span class="muted">无数据</span>'}</div>
      <div class="sec-title">卡占用 → 容器归属（共 ${uniqDies(s.npu_procs)} 个 die 被占用，${s.npu_procs.length} 个进程）</div>
      ${procGroups(s.npu_procs)}
      <details class="sec"><summary>运行中的容器（${s.containers_running.length}）</summary>
      <table><thead><tr><th>容器名</th><th>ID</th><th>状态</th><th>镜像</th></tr></thead>
      <tbody>${contRows(s.containers_running)}</tbody></table></details>
      ${s.docker_error?`<div class="err">docker 异常：${esc(s.docker_error)}</div>`:""}
      ${s.containers_exited.length?`<details class="sec"><summary>已退出 / 停止的容器（${s.containers_exited.length}）</summary>
        <table><thead><tr><th>容器名</th><th>ID</th><th>状态</th><th>镜像</th></tr></thead>
        <tbody>${contRows(s.containers_exited)}</tbody></table></details>`:""}
      <div class="sec-title">磁盘空间（${(s.disks||[]).length} 个挂载点，按使用率排序）</div>
      ${(s.disks&&s.disks.length)?`<table><thead><tr>
        <th>挂载点</th><th>已用</th><th>总量</th><th>可用</th><th>使用率</th><th>占用</th>
      </tr></thead><tbody>${diskRows(s.disks)}</tbody></table>`:diskRows(s.disks)}
    </div>`;
  }
  // 标题行精简：备注为主、IP 次要；型号 / uptime / load / npu-smi 版本收进悬停提示
  const lbl = s.label && s.label !== s.ip ? s.label : "";
  const tip = [
    s.hostname?`主机名 ${s.hostname}`:"",
    s.hw_product?`整机 ${s.hw_product}`:"",
    s.npu_chip?`Ascend910 ${s.npu_chip} · 单卡 FP16 ${s.npu_tflops}T${s.npu_chip_src?"（依据"+s.npu_chip_src+"）":""}`:"",
    s.npu_soc?`soc ${s.npu_soc}`:"",
    s.npu_version?`npu-smi ${s.npu_version}`:"",
    s.uptime||"",
    s.loads?`load ${s.loads}`:"",
    (s.npu_ms!=null)?`本次检查 ${(s.npu_ms/1000).toFixed(1)}s`:""
  ].filter(Boolean).join(" · ");
  return `<div class="card${(s.ok && s.card_total>0 && s.card_total<CARD_STD)?" few":""}" id="srv-${esc(s.ip)}">
    <div class="chead"${tip?` title="${esc(tip)}"`:""}>
      ${dot}
      <span class="ip mono">${esc(s.ip)}</span>
      ${lbl?`<span class="lbl">${esc(lbl)}</span>`:""}
      ${(s.npu_ms!=null && s.npu_ms>20000)?`<span class="tag mono" style="color:#f85149;border-color:#f85149">npu-smi 响应 ${(s.npu_ms/1000).toFixed(1)}s</span>`:""}
      ${s.problem?`<span class="tag" style="color:#f85149;border-color:#f85149">⚠ ${esc(s.problem)}</span>`:""}
      ${(s.ok && s.card_total>0 && s.card_total<CARD_STD)?`<span class="tag fewtag" title="标准 ${CARD_STD} 张卡，这台只认出 ${s.card_total} 张">仅 ${s.card_total} 卡</span>`:""}
      <span class="spacer"></span>
    </div>
    ${body}
  </div>`;
}

const STATE = {};   // ip -> 服务器结果；不存在表示尚未返回
let META = [];
const REFRESHING = new Set();   // 正在单机重新检查的 ip（磁贴 ⟳ 按钮转圈）

// ---------------- 平台系列筛选（A2 / A3 / A5） ----------------
let SERIES_FILTER = "";   // "" = 全部；后端返回 series（芯片型号推断），label 前缀兜底
function seriesOf(ip){
  const s = STATE[ip];
  if(s && s.series) return s.series;
  const m = META.find(x=>x.ip===ip);
  const mm = /^A([235])(?![0-9A-Za-z])/.exec(String((m && m.label) || "").trim());
  return mm ? ("A" + mm[1]) : "";
}
function seriesMatch(ip){
  return !SERIES_FILTER || seriesOf(ip) === SERIES_FILTER;
}
// 筛选只影响可见性：磁贴 / 详情卡片 / 目录项统一加 .hide；统计也只算可见机器
function applySeriesFilter(){
  META.forEach(m=>{
    const show = seriesMatch(m.ip);
    document.querySelectorAll('.tile[data-ip="'+m.ip+'"]').forEach(el=>el.classList.toggle("hide", !show));
    document.querySelectorAll('.toc-item[data-ip="'+m.ip+'"]').forEach(el=>el.classList.toggle("hide", !show));
    const card = document.getElementById("srv-"+m.ip);
    if(card) card.classList.toggle("hide", !show);
  });
  // 与分组展示融合：有筛选时，组内一台可见机器都没有的分组整组隐藏（页面分组块与目录组标题）
  const gany = name => { const g = groupList().find(x=>x.name===name); return !!g && g.items.some(m=>seriesMatch(m.ip)); };
  document.querySelectorAll("#wrap details.grp").forEach(gd=>{
    if(!SERIES_FILTER){ gd.classList.remove("hide"); return; }
    gd.classList.toggle("hide", !gany(gd.dataset.group));
  });
  document.querySelectorAll("#toc .toc-grp").forEach(t=>{
    if(!SERIES_FILTER){ t.classList.remove("hide"); return; }
    t.classList.toggle("hide", !gany(t.dataset.group));
  });
}
function setSeriesFilter(v){
  SERIES_FILTER = v || "";
  applySeriesFilter();
  summary();
  showToast(SERIES_FILTER ? ("已筛选平台 " + SERIES_FILTER) : "已显示全部机器");
}

function summary(){
  let on=0,idleCards=0,busyCards=0,crit=0,cont=0,proc=0,mine=0,pending=0,bad=0,total=0;
  // 顶部汇总只统计当前 tab 这组（并遵守平台筛选）
  const items = (groupList().find(g=>g.name===activeGroupName())||{items:[]}).items;
  items.forEach(m=>{
    if(!seriesMatch(m.ip)) return;   // 筛选时只统计可见机器
    total++;
    const s=STATE[m.ip];
    if(!s){pending++;return;}
    if(!s.ok){bad++;return;}
    if(serverProblem(s)) bad++;
    on++;
    cont += s.containers_running.length;
    proc += s.npu_procs.length;
    s.npu_procs.forEach(p=>{ if(isMine(p.container)||isMine(p.name)) mine++; });
    idleCards += s.card_idle || 0;
    busyCards += s.card_busy || 0;
    s.chips.forEach(c=>{ if(c.health==="Critical") crit++; });
  });
  document.getElementById("s-on").textContent = on + (pending?(" / "+total+"（"+pending+" 检查中）"):"");
  document.getElementById("s-idle").textContent = idleCards;
  document.getElementById("s-busy").textContent = busyCards;
  document.getElementById("s-bad").textContent = bad;
  document.getElementById("s-crit").textContent = crit;
  document.getElementById("s-cont").textContent = cont;
  document.getElementById("s-proc").textContent = proc;
  document.getElementById("s-mine").textContent = mine;
}

function skeletonCard(m){
  const lbl = m.label && m.label !== m.ip ? m.label : "";
  return `<div class="card" id="srv-${esc(m.ip)}">
    <div class="chead"><span class="dot" style="background:#58a6ff"></span>
      <span class="ip mono">${esc(m.ip)}</span>
      ${lbl?`<span class="lbl">${esc(lbl)}</span>`:""}
      <span class="spacer"></span><span class="tag">检查中…</span></div>
    <div class="cbody"><div class="loading">正在检查…</div></div></div>`;
}

// ---------------- 设备目录（右侧，点击快速跳转） ----------------
let tocActiveIp = null;   // 目录高亮指向的机器
let tocLockIp = null;     // 刚点了跳转：短暂锁定，重绘后重新对准目标卡片
let tocLockAt = 0;

function tocMarkActive(ip){
  tocActiveIp = ip;
  document.querySelectorAll(".toc-item").forEach(it=>
    it.classList.toggle("active", it.dataset.ip === ip));
}

function renderTOC(){
  const list = document.getElementById("toc-list");
  if(!list) return;
  const item = m=>{
    const s = STATE[m.ip];
    // 点位与磁贴/卡片同一套状态：蓝检查中 红不通 黄异常 紫满负荷 绿正常
    const st = serverState(s);
    const c = STATE_COLOR[st];
    const lbl = (m.label && m.label !== m.ip) ? m.label : "";
    const note = st==="bad" ? ("✗ " + (s.error || "连接失败"))
               : st==="prob" ? ("⚠ " + s.problem)
               : st==="full" ? "空闲卡 0（全部被占用）"
               : st==="partial" ? ("空闲卡 " + (s.card_idle||0) + "/" + s.card_total) : "";
    const title = (m.label || m.ip) + (note ? "　" + note : "");
    return `<div class="toc-item${m.ip===tocActiveIp?" active":""}" data-ip="${esc(m.ip)}" onclick="tocJump('${esc(m.ip)}')" title="${esc(title)}">
      <span class="dot" style="background:${c}"></span>
      ${lbl?`<span class="mono">${esc(m.ip)}</span><span class="ti-label">${esc(lbl)}</span>`
           :`<span class="ti-label mono">${esc(m.ip)}</span>`}
    </div>`;
  };
  // 目录只列当前 tab 这组的机器（切换 tab 后目录跟着换）
  const g = groupList().find(x=>x.name===activeGroupName());
  const items = g ? g.items : [];
  list.innerHTML = items.map(item).join("");
}
function tocJump(ip){
  const card = document.getElementById("srv-" + ip);
  if(!card) return;
  tocLockIp = ip; tocLockAt = Date.now();
  // 不用平滑动画：部分内嵌浏览器里 behavior:'smooth' 会整个不动，即时跳转最可靠
  card.scrollIntoView({block:"start"});
  tocMarkActive(ip);
}
// 目录底部「回到顶部」：即时回顶并清除目录高亮
function scrollToTop(){
  window.scrollTo(0, 0);
  tocMarkActive("");
}
// 页面滚动时同步目录高亮（当前可见的最上面一台）
let tocRaf = null;
window.addEventListener("scroll", ()=>{
  if(tocRaf) return;
  tocRaf = requestAnimationFrame(()=>{
    tocRaf = null;
    let cur = null;
    for(const it of document.querySelectorAll(".toc-item")){
      const c = document.getElementById("srv-" + it.dataset.ip);
      if(c && c.getBoundingClientRect().top <= 120) cur = it;
    }
    if(cur && cur.dataset.ip !== tocActiveIp) tocMarkActive(cur.dataset.ip);
  });
}, {passive:true});

function renderAll(){
  const savedY = window.scrollY;   // 渲染会整体替换 DOM：先记住滚动位置
  // 记住展开的 <details>（运行中/已退出容器等）：按 机器IP+小节名 记录，重绘后恢复
  // （摘要里的「（N）」数量会变，剥掉后作稳定 key）
  const dKey = d => {
    const card = d.closest(".card");
    const sum = d.querySelector("summary");
    return (card && card.id && sum) ? card.id.slice(4) + "|" + sum.textContent.replace(/[（(].*/, "").trim() : null;
  };
  const openDetails = {};
  document.querySelectorAll("#wrap details[open]").forEach(d=>{
    const k = dKey(d);
    if(k) openDetails[k] = true;
  });
  // 锚点：当前正在看的机器卡片（在视口内才锚定）
  const aEl = (tocActiveIp && document.getElementById("srv-" + tocActiveIp)) || null;
  const aTop = aEl ? aEl.getBoundingClientRect().top : null;
  const anchorTop = (aTop != null && aTop >= 0 && aTop <= window.innerHeight) ? aTop : null;
  document.getElementById("wrap").innerHTML = renderTabs() + renderBoard();
  // 恢复重绘前展开的小节（否则每次自动刷新都会把展开的容器列表缩回去）
  document.querySelectorAll("#wrap details").forEach(d=>{
    if(openDetails[dKey(d)]) d.open = true;
  });
  summary();
  renderTOC();
  applySeriesFilter();   // 重绘会重建 DOM：筛选状态要重新套上
  requestAnimationFrame(()=>{
    // 刚点了目录跳转：重绘后重新对准目标卡片（跳转后 1.5s 内的重绘不打断定位）
    if(tocLockIp && (Date.now() - tocLockAt) < 1500){
      const c = document.getElementById("srv-" + tocLockIp);
      if(c){ c.scrollIntoView({block:"start"}); return; }
    }
    const el = (tocActiveIp && document.getElementById("srv-" + tocActiveIp)) || null;
    if(anchorTop != null && el){
      // 锚定补偿：上方卡片高度变化（如骨架变全量）时按差值修正，卡片不漂移
      const delta = el.getBoundingClientRect().top - anchorTop;
      if(Math.abs(delta) > 1) window.scrollTo(0, savedY + delta);
      return;
    }
    // 其余情况：恢复刷新前的滚动位置（自动刷新不再把页面顶回顶部）
    if(Math.abs(window.scrollY - savedY) > 1) window.scrollTo(0, savedY);
  });
}

let running = false;
let pendingRecheck = false;
let tickTimer = null;
let pendingManual = false;   // 排队中的重跑是否为手动（手动=只查当前筛选出的机器）

// 重绘节流：逐台返回时合并成一次整页重绘；弹窗打开时先不重绘（关掉再补）
let renderTimer = null;
function renderSoon(){
  if(renderTimer) return;
  renderTimer = setTimeout(()=>{
    renderTimer = null;
    const ov = document.getElementById("dev-overlay");
    if(ov && ov.classList.contains("show")) return;
    renderAll();
  }, 200);
}

// 非当前 tab 的组在后台刷新时，只更新顶部 tab 上的数字，不重绘整页
let tabsTimer = null;
function tabsSoon(){
  if(tabsTimer) return;
  tabsTimer = setTimeout(()=>{
    tabsTimer = null;
    const el = document.querySelector("#wrap .tabs");
    if(!el) return;
    const box = document.createElement("div");
    box.innerHTML = renderTabs();
    if(box.firstElementChild) el.replaceWith(box.firstElementChild);
  }, 400);
}

// 自动刷新：每秒看一眼，哪一组到了自己的间隔就只刷那一组
function startTicker(){
  if(tickTimer) clearInterval(tickTimer);
  tickTimer = setInterval(tickTick, 1000);
}
function tickTick(){
  if(!META.length || running) return;
  const now = Date.now();
  groupList().forEach(g=>{
    const secs = groupAutoSecs(g.name);
    if(secs <= 0 || grpBusy[g.name]) return;
    // 非当前 tab 第一次见到时先记时间，等它自己的间隔到了再刷（避免开页面就 90 台一起打）
    if(grpLast[g.name] === undefined){
      grpLast[g.name] = now;
      if(g.name !== activeGroupName()) return;
    }
    if(now - grpLast[g.name] >= secs*1000) checkGroup(g.name);
  });
}

// 切到某个 tab 时：没数据或已过期就顺手刷一次
function maybeCheckGroup(name){
  const g = groupList().find(x=>x.name===name);
  if(!g || grpBusy[name]) return;
  const secs = groupAutoSecs(name);
  const last = grpLast[name] || 0;
  const missing = g.items.some(m=>!STATE[m.ip]);
  if(missing || (secs > 0 && Date.now() - last >= secs*1000)) checkGroup(name);
}

// 自动刷新：读间隔 -> 持久化到服务端（重启保留）-> 保证调度器在跑
async function scheduleAuto(persist){
  const sel = document.getElementById("auto");
  const secs = parseInt(sel.value, 10) || 0;
  startTicker();
  if(persist){
    try{
      const r = await fetch("/api/devices",{method:"POST",
        headers:{"Content-Type":"application/json"},
        body:JSON.stringify({action:"settings", auto_refresh:secs})});
      const j = await r.json();
      showToast(j.ok ? "设置已保存" : (j.message||"保存失败"));
    }catch(e){ showToast("保存失败：" + e.message); }
  }
  return secs;
}

// 并发上限：组内机器逐批检查，避免 50+ 台同时 SSH 把本机压住
async function poolMap(items, limit, fn){
  let idx = 0;
  const n = Math.min(limit || 6, items.length);
  await Promise.all(Array.from({length: n}, async ()=>{
    while(idx < items.length){
      const it = items[idx++];
      await fn(it);
    }
  }));
}

// 单组刷新：只请求本组的机器，返回结果后合并重绘
async function checkGroup(name){
  if(grpBusy[name]) return;
  const g = groupList().find(x=>x.name===name);
  if(!g) return;
  grpBusy[name] = true;
  grpLast[name] = Date.now();
  try{
    await poolMap(g.items, 6, async m=>{
      try{
        const r = await fetch("/api/check?ip="+encodeURIComponent(m.ip),{cache:"no-store"});
        const d = await r.json();
        STATE[m.ip] = d.server;
        const t = document.getElementById("s-time");
        if(t) t.textContent = d.checked_at;
      }catch(e){
        STATE[m.ip] = {ok:false, ip:m.ip, label:m.label, error:String(e),
          chips:[], npu_procs:[], containers_running:[], containers_exited:[],
          hostname:"", uptime:"", loads:"", npu_version:"", npu_ms:null, problem:"",
          card_total:0, card_idle:0, card_busy:0, duration_ms:0};
      }
      // 只有当前 tab 那组才整页重绘；其它组在后台刷，只更新 tab 上的数字
      if(name === activeGroupName()) renderSoon(); else tabsSoon();
    });
  } finally {
    grpBusy[name] = false;
  }
  if(name === activeGroupName()) renderSoon(); else tabsSoon();
}

// 修改某一组的独立刷新间隔（持久化到 settings.group_intervals）
async function setGroupInterval(name, val){
  const secs = parseInt(val, 10) || 0;
  GROUP_INTERVALS[name] = secs;
  grpLast[name] = Date.now();
  try{
    const sel = document.getElementById("auto");
    const r = await fetch("/api/devices",{method:"POST",
      headers:{"Content-Type":"application/json"},
      body:JSON.stringify({action:"settings",
        auto_refresh: parseInt(sel.value,10)||0,
        group_intervals: GROUP_INTERVALS})});
    const j = await r.json();
    showToast(j.ok ? `「${name}」刷新间隔已保存` : (j.message||"保存失败"));
  }catch(e){ showToast("保存失败：" + e.message); }
  renderSoon();
}

// 应用服务端持久化的自动刷新设置（不触发保存）
function applyAutoSetting(secs){
  const sel = document.getElementById("auto");
  const v = String(secs);
  if([...sel.options].some(o=>o.value===v)) sel.value = v;
}

// 应用服务端持久化的设置（自动刷新间隔 + 我的关键词 + SSH 用户/私钥）
function applySettings(st){
  if(!st) return;
  applyAutoSetting(st.auto_refresh);
  GROUP_INTERVALS = (st.group_intervals && typeof st.group_intervals === "object")
    ? st.group_intervals : {};
  if(typeof st.mine_key === "string"){
    MINE_KEYS = parseMineKeys(st.mine_key);
    const el = document.getElementById("mine");
    if(el) el.value = st.mine_key;
  }
  const su = document.getElementById("ssh-user");
  if(su && typeof st.ssh_user === "string") su.value = st.ssh_user;
  const sk = document.getElementById("ssh-key");
  if(sk && typeof st.ssh_key === "string") sk.value = st.ssh_key;
}

// 重新拉取启用设备清单；已不在清单里的结果立即丢弃（屏蔽 / 删除后立刻从页面消失）
async function refreshMeta(){
  const meta = await (await fetch("/api/servers",{cache:"no-store"})).json();
  META = meta.servers;
  META_GROUPS = Array.isArray(meta.groups) ? meta.groups : [];
  const ips = new Set(META.map(m=>m.ip));
  Object.keys(STATE).forEach(ip=>{ if(!ips.has(ip)) delete STATE[ip]; });
  return META;
}

// manual=true（按钮点击）：只重新检查当前筛选（A2/A3/A5）内的机器；
// 无参调用（首次加载 / 自动刷新 / 设备清单变更）：始终检查全部机器。
async function check(manual){
  if(running){ pendingRecheck = true; pendingManual = !!manual; return; }
  running = true; pendingRecheck = false; pendingManual = !!manual;
  const btn=document.getElementById("btn");
  btn.disabled=true; btn.textContent="检查中…";
  let list = META;
  if(!Object.keys(STATE).length){
    document.getElementById("wrap").innerHTML =
      `<div class="loading">正在检查「${esc(activeGroupName())}」分组的服务器…（逐台返回，最快的会先显示）</div>`;
  }
  try{
    await refreshMeta();
    renderAll();
    // 手动刷新：只重查当前 tab 那组（其它组按各自间隔自己刷）；
    // 有平台筛选（A2/A3/A5）时，只重查该组里筛选命中的机器，被筛掉的保留旧数据。
    const name = activeGroupName();
    grpBusy[name] = false;
    if(manual && SERIES_FILTER){
      const items = (groupList().find(g=>g.name===name)||{items:[]}).items;
      list = items.filter(m=>seriesMatch(m.ip));
      await poolMap(list, 6, async m=>{
        try{
          const r = await fetch("/api/check?ip="+encodeURIComponent(m.ip),{cache:"no-store"});
          const d = await r.json();
          STATE[m.ip] = d.server;
          const t = document.getElementById("s-time");
          if(t) t.textContent = d.checked_at;
        }catch(e){
          STATE[m.ip] = {ok:false, ip:m.ip, label:m.label, error:String(e),
            chips:[], npu_procs:[], containers_running:[], containers_exited:[],
            hostname:"", uptime:"", loads:"", npu_version:"", npu_ms:null, problem:"",
            card_total:0, card_idle:0, card_busy:0, duration_ms:0};
        }
        renderSoon();
      });
    }else{
      await checkGroup(name);
    }
  }catch(e){
    document.getElementById("wrap").innerHTML =
      `<div class="card"><div class="cbody err">请求失败：${esc(e)}</div></div>`;
  }finally{
    running = false;
    btn.disabled=false; btn.textContent="刷新 / 重新检查";
    if(manual && SERIES_FILTER) showToast("已刷新筛选出的 " + list.length + " 台机器");
    if(pendingRecheck){ pendingRecheck=false; const m0=pendingManual; pendingManual=false; check(m0); }
  }
}

// 单机重新检查（磁贴右上角 ⟳）：只请求这一台，与全局刷新互不阻塞
async function checkOne(ip){
  if(!ip || REFRESHING.has(ip)) return;
  REFRESHING.add(ip);
  renderAll();          // 让该磁贴的 ⟳ 进入转圈状态
  try{
    const r = await fetch("/api/check?ip="+encodeURIComponent(ip),{cache:"no-store"});
    const d = await r.json();
    STATE[ip] = d.server;
    document.getElementById("s-time").textContent = d.checked_at;
    showToast("已刷新 " + ip);
  }catch(e){
    showToast("刷新 " + ip + " 失败：" + e);
  }finally{
    REFRESHING.delete(ip);
    renderAll();
  }
}

// ---------------- 设备管理 ----------------
let DEVICES = [];
let DEV_PUB = "";

function openDevices(){
  const ov = document.getElementById("dev-overlay");
  ov.classList.add("show");
  document.getElementById("dev-msg").textContent = "";
  // 秒开：先用上一次拿到的清单渲染，再去后台刷新（避免点了之后空白等接口）
  if(DEVICES.length){
    renderDevices();
  }else{
    document.getElementById("dev-list").innerHTML =
      `<tr><td colspan="5" class="muted">加载中…</td></tr>`;
  }
  reloadDevices();
}
function closeDevices(){
  document.getElementById("dev-overlay").classList.remove("show");
  renderAll();          // 弹窗期间暂停了主页面重绘，这里补一次
}

async function reloadDevices(){
  try{
    const d = await (await fetch("/api/devices",{cache:"no-store"})).json();
    DEVICES = d.devices || [];
    DEV_PUB = d.pub || "";
    if(d.settings) applySettings(d.settings);
    renderDevices();
  }catch(e){
    document.getElementById("dev-list").innerHTML =
      `<tr><td colspan="4" class="err">加载失败：${esc(e)}</td></tr>`;
  }
}

function renderDevices(){
  const rows = DEVICES.length ? DEVICES.map(d=>`
    <tr class="${d.enabled?'':'dim-row'}">
      <td><label class="sw"><input type="checkbox" ${d.enabled?'checked':''}
          onchange="toggleDevice('${esc(d.ip)}', this.checked)">${d.enabled?'启用':'已屏蔽'}</label></td>
      <td class="mono">${esc(d.ip)}${d.ssh_user?`<div class="muted">SSH: ${esc(d.ssh_user)}</div>`:''}</td>
      <td><input class="lbl-in" type="text" value="${esc(d.label||'')}" placeholder="备注（可直接修改）"
          onchange="updateLabel('${esc(d.ip)}', this.value)"
          onkeydown="if(event.key==='Enter'){event.preventDefault();this.blur();}"></td>
      <td><input class="lbl-in" type="text" list="grp-names" value="${esc(d.group||'')}" placeholder="默认"
          title="归属分组：从下拉里选，或直接输入新名字（新组会自动多出一个 tab）"
          onchange="updateGroup('${esc(d.ip)}', this.value)"
          onkeydown="if(event.key==='Enter'){event.preventDefault();this.blur();}"></td>
      <td class="ops"><button class="mini ghost" onclick="rekeyDevice('${esc(d.ip)}')"
            title="重新弹出 cmd 窗口，输入该机登录密码以重新写入公钥">修改密码</button><button class="mini ghost" onclick="removeDevice('${esc(d.ip)}')">删除</button></td>
    </tr>`).join("") : `<tr><td colspan="5" class="muted">暂无设备</td></tr>`;
  document.getElementById("dev-list").innerHTML = rows;
  document.getElementById("dev-pub").textContent = DEV_PUB || "-";
  renderGroupChips();
  // 分组下拉建议：已有的组（含空组名 => 默认）
  const dl = document.getElementById("grp-names");
  if(dl){
    const names = new Set([GRP_DEFAULT]);
    DEVICES.forEach(d=>{ if(d.group) names.add(d.group); });
    Object.keys(GROUP_INTERVALS).forEach(n=>names.add(n));
    META_GROUPS.forEach(n=>names.add(n));
    dl.innerHTML = [...names].map(n=>`<option value="${esc(n)}"></option>`).join("");
  }
}

// 设备管理里的分组条：显示每组台数，可改名 / 删除
function renderGroupChips(){
  const el = document.getElementById("grp-chips");
  if(!el) return;
  el.innerHTML = groupList().map(g=>{
    const isDef = g.name === GRP_DEFAULT;
    return `<span class="grp-chip">${esc(g.name)} <b>${g.items.length}</b>
      ${isDef ? "" : `<a class="act" href="javascript:void(0)" onclick="renameGroup('${esc(g.name)}')" title="重命名">✎</a><a class="act del" href="javascript:void(0)" onclick="deleteGroup('${esc(g.name)}')" title="删除（组里的机器回到默认组）">✕</a>`}
    </span>`;
  }).join("");
}

async function applyGroupResult(r, fallback){
  if(!r.ok){ showToast(r.message || fallback); return false; }
  DEVICES = r.devices || DEVICES;
  if(r.settings) applySettings(r.settings);
  await refreshMeta();
  renderDevices();
  renderAll();
  showToast(r.message || fallback);
  return true;
}

async function addGroup(){
  const el = document.getElementById("grp-new");
  const name = ((el && el.value) || "").trim();
  if(!name){ showToast("请输入分组名"); return; }
  try{
    const r = await postDevice({action:"group_add", name});
    if(await applyGroupResult(r, "新增失败")){ if(el) el.value = ""; setTab(name); }
  }catch(e){ showToast("新增失败：" + e.message); }
}

async function renameGroup(oldName){
  const input = prompt("把分组「" + oldName + "」改名为：", oldName);
  if(input === null) return;
  const nv = input.trim();
  if(!nv || nv === oldName) return;
  try{
    const r = await postDevice({action:"group_rename", name:oldName, new:nv});
    if(await applyGroupResult(r, "改名失败")){ if(TAB === oldName) setTab(nv); }
  }catch(e){ showToast("改名失败：" + e.message); }
}

async function deleteGroup(name){
  const g = groupList().find(x=>x.name===name);
  const n = g ? g.items.length : 0;
  const tip = "删除分组「" + name + "」？" + (n ? ("\n这 " + n + " 台机器会回到「" + GRP_DEFAULT + "」分组（机器本身不删）。") : "");
  if(!confirm(tip)) return;
  try{
    const r = await postDevice({action:"group_delete", name});
    if(await applyGroupResult(r, "删除失败")){ if(TAB === name) setTab(GRP_DEFAULT); }
  }catch(e){ showToast("删除失败：" + e.message); }
}

async function postDevice(body){
  const r = await fetch("/api/devices",{method:"POST",
    headers:{"Content-Type":"application/json"}, body:JSON.stringify(body)});
  return await r.json();
}

async function addDevice(){
  const ip = document.getElementById("dev-ip").value.trim();
  const label = document.getElementById("dev-label").value.trim();
  const group = (document.getElementById("dev-group")||{}).value?.trim() || "";
  const msg = document.getElementById("dev-msg");
  if(!ip){ msg.textContent = "请输入 IP 或主机名"; return; }
  const b = document.getElementById("dev-addbtn");
  b.disabled=true; b.textContent="添加中…";
  try{
    const r = await postDevice({action:"add", ip, label, group});
    DEVICES = r.devices || DEVICES;
    renderDevices();
    if(r.ok){
      document.getElementById("dev-ip").value="";
      document.getElementById("dev-label").value="";
      if(document.getElementById("dev-group")) document.getElementById("dev-group").value="";
      msg.textContent = "已加入清单，并已尝试弹出 cmd 窗口安装公钥。"
        + (r.bat? ` 若未弹出，可手动运行：${r.bat}` : "");
      showToast("已加入清单并保存");
    }else{
      msg.textContent = "添加失败：" + (r.message||"");
    }
  }catch(e){ msg.textContent = "添加失败：" + e; }
  finally{ b.disabled=false; b.textContent="添加并配置公钥"; }
}

async function removeDevice(ip){
  if(!confirm("确认从清单删除设备 "+ip+" ？\n（只从面板清单移除，不会影响该机器上的任何容器/进程）")) return;
  await postDevice({action:"remove", ip});
  await reloadDevices();
  await refreshMeta();   // 立即从主页面移除
  renderAll();
  showToast("已删除并保存");
  check();
}

async function toggleDevice(ip, enabled){
  await postDevice({action:"toggle", ip, enabled});
  await reloadDevices();
  await refreshMeta();   // 屏蔽 / 恢复立即反映到主页面
  renderAll();
  showToast(enabled ? "已启用并保存" : "已屏蔽并保存");
  check();
}

// 修改设备备注（持久化，重启保留）
async function updateLabel(ip, label){
  try{
    const r = await postDevice({action:"update", ip, label});
    if(!r.ok){ showToast(r.message||"保存失败"); return; }
    DEVICES = r.devices || DEVICES;
    const m = META.find(x=>x.ip===ip); if(m) m.label = label;
    if(STATE[ip]) STATE[ip].label = label;   // 卡片标题里的备注立即更新
    renderDevices();
    renderAll();
    showToast("备注已保存");
  }catch(e){ showToast("保存失败：" + e.message); }
}

// 修改设备分组（持久化；页面立即按新分组重排）
async function updateGroup(ip, group){
  try{
    const r = await postDevice({action:"update", ip, group});
    if(!r.ok){ showToast(r.message||"保存失败"); return; }
    DEVICES = r.devices || DEVICES;
    const m = META.find(x=>x.ip===ip); if(m) m.group = group;
    renderDevices();
    await refreshMeta();
    renderAll();
    showToast(group ? ("已移到分组「"+group+"」") : "已移回默认分组");
  }catch(e){ showToast("保存失败：" + e.message); }
}

// 修改「我的关键词」：持久化到服务端，立即刷新「我的」标记
async function saveMineKey(v){
  const mk = String(v||"").trim();
  if(mk.length > 256){ showToast("关键词过长（最多 256 字符）"); return; }
  try{
    const r = await postDevice({action:"settings", mine_key: mk});
    if(!r.ok){ showToast(r.message||"保存失败"); return; }
    MINE_KEYS = parseMineKeys(mk);
    renderAll();       // 主页面「我的进程 / ★我的」标记立即更新
    renderDevices();
    showToast(MINE_KEYS.length ? ("已保存 " + MINE_KEYS.length + " 个关键词") : "已清空关键词（不再标记「我的」）");
  }catch(e){ showToast("保存失败：" + e.message); }
}

// 保存 SSH 用户 / 私钥（持久化到服务端；留空表示用默认 root / 自动探测）
async function saveSshSetting(){
  const u = (document.getElementById("ssh-user").value||"").trim() || "root";
  const k = (document.getElementById("ssh-key").value||"").trim();
  const msg = document.getElementById("dev-msg");
  try{
    const r = await postDevice({action:"settings", ssh_user: u, ssh_key: k});
    if(!r.ok){ if(msg) msg.textContent = r.message||"保存失败"; showToast(r.message||"保存失败"); return; }
    if(r.settings) applySettings(r.settings);
    if(typeof r.pub === "string"){ DEV_PUB = r.pub; document.getElementById("dev-pub").textContent = DEV_PUB || "-"; }
    if(msg) msg.textContent = "SSH 设置已保存。";
    showToast("SSH 设置已保存");
  }catch(e){ if(msg) msg.textContent = "保存失败：" + e; showToast("保存失败：" + e.message); }
}

// 重新认证：重新弹出 cmd 窗口，输入该机登录密码重装公钥（不保存密码）
async function rekeyDevice(ip){
  if(!confirm("将重新弹出 cmd 窗口，输入 "+ip+" 的登录密码以重新写入公钥。\n\n继续？")) return;
  const msg = document.getElementById("dev-msg");
  try{
    const r = await postDevice({action:"rekey", ip});
    DEVICES = r.devices || DEVICES;
    renderDevices();
    if(r.ok){
      msg.textContent = "已弹出 cmd 窗口，请输入该机登录密码重新认证。"
        + (r.bat ? ` 若未弹出，可手动运行：${r.bat}` : "");
      showToast("已弹出认证窗口");
    }else{
      msg.textContent = "操作失败：" + (r.message||"");
      showToast(r.message||"操作失败");
    }
  }catch(e){ msg.textContent = "操作失败：" + e; }
}

// ---------------- 设备互通检查 ----------------
let MESH = {};   // ip -> row（该机互相 ping 的结果）

function openMesh(){
  document.getElementById("mesh-overlay").classList.add("show");
  runMesh();
}
function closeMesh(){ document.getElementById("mesh-overlay").classList.remove("show"); }

// ---------------- 空闲排行（按面板自己积累的历史流水统计） ----------------
function openHistory(){
  // 深链接：?hist=1&sort=current_idle&dir=asc 可以直接指定排序
  const q = new URLSearchParams(location.search);
  const sk = q.get("sort");
  if(sk) HIST_SORT = {key: sk, dir: q.get("dir") === "asc" ? 1 : -1};
  document.getElementById("hist-overlay").classList.add("show");
  loadHistory();
}
function closeHistory(){ document.getElementById("hist-overlay").classList.remove("show"); }

function histStateCell(r){
  if(r.state === "idle") return `<span class="dot on"></span>空闲`;
  if(r.state === "busy") return `<span class="dot full"></span>占用`;
  return `<span class="dot off"></span>未知`;
}
// 「我的占用」：星标 + 卡数；有别人在占时一并说明，便于判断能不能直接用
function histMineCell(r){
  if(!r.self_cards) return `<span class="muted">-</span>`;
  const when = r.self_at ? new Date(r.self_at*1000).toLocaleString() : "";
  const tip = `你自己在用 ${r.self_cards} 张卡` +
              (r.card_total ? `（共 ${r.card_total} 张）` : "") +
              (r.others_cards ? `，另外别人还占 ${r.others_cards} 张` : "，别人没占") +
              (when ? `；最后一次检查 ${when}` : "") +
              `。自己的占用不影响空闲计时`;
  return `<span class="hist-mine" title="${esc(tip)}">★ ${r.self_cards} 卡</span>`;
}
// 表头排序：点一次按该列降序，再点切升序；空值永远排最后
let HIST_MACHINES = [];
let HIST_SORT = {key: "current_idle", dir: -1};

function histSort(key){
  if(HIST_SORT.key === key) HIST_SORT.dir = -HIST_SORT.dir;
  else HIST_SORT = {key: key, dir: key === "ip" ? 1 : -1};
  histRender();
}
function histSorted(){
  const key = HIST_SORT.key, dir = HIST_SORT.dir;
  const val = r => {
    if(key === "ip") return String(r.ip||"");
    if(key === "state") return r.state || "";
    const v = r[key];
    return (v === null || v === undefined) ? null : v;
  };
  return HIST_MACHINES.slice().sort((a,b)=>{
    const x = val(a), y = val(b);
    if(x === null && y === null) return 0;
    if(x === null) return 1;            // 空值垫底，跟升降序无关
    if(y === null) return -1;
    if(typeof x === "string") return x.localeCompare(y) * dir;
    return (x - y) * dir;
  });
}
function histTh(key, label){
  const on = HIST_SORT.key === key;
  const ind = on ? (HIST_SORT.dir < 0 ? "▼" : "▲") : "";
  return `<th class="sortable${on?" active":""}" onclick="histSort('${key}')" title="点击按「${label}」排序">${label}<span class="sort-ind">${ind}</span></th>`;
}
// 「上次容器」：最近一次把卡占住的容器名（空下来以后也保留），多个折叠成 +N
function histContCell(r){
  const list = r.last_containers || [];
  const now = r.now_containers || [];
  if(!list.length) return `<span class="muted">-</span>`;
  const first = list[0], more = list.length > 1 ? ` +${list.length-1}` : "";
  const when = r.last_containers_at ? new Date(r.last_containers_at*1000).toLocaleString() : "";
  const tail = now.length ? "（现在还在占卡）" : "";
  const tip = `上次占卡的容器${when?`（${when}）`:""}${tail}：\n` + list.join("\n");
  return `<span class="hist-cont${now.length?" live":""}" title="${esc(tip)}">${esc(first)}${more}</span>`;
}
function histRender(){
  const box = document.getElementById("hist-body");
  const rows = histSorted().map(r=>`<tr>
      <td class="mono">${esc(r.ip)}</td>
      <td class="muted">${esc(r.label||"")}</td>
      <td>${histStateCell(r)}</td>
      <td>${histMineCell(r)}</td>
      <td>${histContCell(r)}</td>
      <td class="mono">${r.current_idle!=null?`<b class="t-idle-detail ${idleCls(r.current_idle)}">${fmtIdle(r.current_idle)}</b>`:"-"}</td>
      <td class="mono">${r.max_idle_seconds!=null?fmtIdle(r.max_idle_seconds):"-"}</td>
      <td class="mono">${r.idle_seconds!=null?fmtIdle(r.idle_seconds):"-"}</td>
      <td class="mono">${r.idle_ratio!=null?(r.idle_ratio*100).toFixed(0)+"%":"-"}</td>
      <td class="muted mono">${r.last_busy_at?new Date(r.last_busy_at*1000).toLocaleString():"-"}</td>
    </tr>`).join("");
  box.innerHTML = `<table><thead><tr>
      ${histTh("ip","IP")}<th>备注</th><th>当前</th>
      ${histTh("self_cards","我的占用")}<th>上次容器</th>
      ${histTh("current_idle","当前连续空闲")}${histTh("max_idle_seconds","最长连续空闲")}
      ${histTh("idle_seconds","累计空闲")}${histTh("idle_ratio","空闲率")}
      ${histTh("last_busy_at","最近被占用")}
      </tr></thead><tbody>${rows}</tbody></table>`;
}
async function loadHistory(){
  const box = document.getElementById("hist-body");
  const hours = document.getElementById("hist-hours").value;
  box.innerHTML = '<div class="loading">加载中…</div>';
  try{
    const j = await (await fetch("/api/history?hours="+encodeURIComponent(hours),{cache:"no-store"})).json();
    const t = document.getElementById("hist-time");
    if(t) t.textContent = "统计于 " + new Date(j.generated_at*1000).toLocaleString() + " · 事件 " + j.events + " 条";
    HIST_MACHINES = j.machines || [];
    if(!HIST_MACHINES.length){
      box.innerHTML = '<div class="muted">还没有历史数据。面板每小时都在记录，跑一段时间后再来看。</div>';
      return;
    }
    histRender();
  }catch(e){
    box.innerHTML = '<div class="err">加载失败：'+esc(e)+'</div>';
  }
}

function meshCell(srcIp, dstIp){
  if(srcIp===dstIp) return `<td class="mesh-diag" title="本机">·</td>`;
  const row = MESH[srcIp];
  if(!row) return `<td class="mesh-pend" title="检查中">…</td>`;
  if(!row.ok) return `<td class="mesh-bad" title="${esc(row.error||"该机不可达")}">✗</td>`;
  const t = (row.targets||[]).find(x=>x.ip===dstIp);
  if(!t) return `<td class="mesh-na" title="未检测">–</td>`;
  if(t.note === "no-ping") return `<td class="mesh-na" title="该机没有 ping 命令，无法探测">?</td>`;
  if(t.recv == null) return `<td class="mesh-bad" title="${esc(t.raw||"无法解析 ping 结果")}">✗</td>`;
  if(t.loss === 0) return `<td class="mesh-ok" title="0% 丢包${t.rtt?"，avg "+t.rtt+" ms":""}">✓</td>`;
  if(t.recv > 0) return `<td class="mesh-warn" title="${t.loss}% 丢包${t.rtt?"，avg "+t.rtt+" ms":""}">${t.loss}%</td>`;
  return `<td class="mesh-bad" title="100% 丢包（${esc(t.raw||"无响应")}）">✗</td>`;
}

function renderMesh(){
  const el = document.getElementById("mesh-body");
  if(!el) return;
  const ips = META.map(m=>m.ip);
  if(!ips.length){ el.innerHTML = `<div class="muted">尚未配置设备</div>`; return; }
  const labelOf = ip => (META.find(m=>m.ip===ip)||{}).label || "";
  const idxOf = ip => ips.indexOf(ip)+1;

  // 汇总：可达 / 不可达方向数
  let total=0, okc=0, badc=0, done=0;
  ips.forEach(s=>{
    if(MESH[s]) done++;
    ips.forEach(t=>{
      if(s===t) return;
      total++;
      const row = MESH[s];
      if(!row) return;
      if(!row.ok){ badc++; return; }
      const x = (row.targets||[]).find(o=>o.ip===t);
      if(x && x.recv>0) okc++; else badc++;
    });
  });
  const pending = ips.length - done;
  const sum = `<div class="mesh-sum">共 <b>${ips.length}</b> 台设备 / ${total} 个方向：
      可达 <b class="ok">${okc}</b>，不可达或未知 <b class="bad">${badc}</b>
      ${pending?`，<span class="muted">${pending} 台仍检查中…</span>`:""}</div>`;

  const head = ips.map(ip=>`<th title="${esc(ip+' '+labelOf(ip))}">${idxOf(ip)}</th>`).join("");
  const rows = ips.map(s=>{
    const cells = ips.map(t=>meshCell(s,t)).join("");
    return `<tr>
      <th class="mesh-rowh" title="${esc(s+' '+labelOf(s))}">
        ${idxOf(s)}. <span class="mono">${esc(s)}</span>
        ${labelOf(s)?`<div class="muted" style="font-size:11px">${esc(labelOf(s))}</div>`:""}
      </th>
      ${cells}
    </tr>`;
  }).join("");

  const legend = `<div class="mesh-legend">
      ${ips.map((ip,i)=>`<b>${i+1}</b> = <span class="mono">${esc(ip)}</span>${labelOf(ip)?"（"+esc(labelOf(ip))+"）":""}`).join("　")}<br>
      ✓ 可达（0% 丢包）　<b style="color:var(--warn)">n%</b> 丢包　✗ 不可达　? 无 ping　– 未检测　· 本机
    </div>`;

  el.innerHTML = `${sum}<div class="mesh-wrap"><table class="mesh">
      <thead><tr><th class="mesh-rowh">发起方 ↓ ／ 目标方 →</th>${head}</tr></thead>
      <tbody>${rows}</tbody></table></div>${legend}`;
}

async function runMesh(){
  const ips = META.map(m=>m.ip);
  const btn = document.getElementById("mesh-runbtn");
  if(!ips.length){ document.getElementById("mesh-body").innerHTML = `<div class="muted">尚未配置设备</div>`; return; }
  MESH = {};
  if(btn){ btn.disabled=true; btn.textContent="检查中…"; }
  document.getElementById("mesh-body").innerHTML = `<div class="loading">正在从各设备互相 ping…（逐台返回，最快的先显示）</div>`;
  document.getElementById("mesh-time").textContent = "";
  try{
    await Promise.all(ips.map(async ip=>{
      try{
        const r = await fetch("/api/mesh?ip="+encodeURIComponent(ip),{cache:"no-store"});
        const d = await r.json();
        MESH[ip] = d.row;
        if(d.checked_at) document.getElementById("mesh-time").textContent = "（检查于 "+d.checked_at+"）";
      }catch(e){
        MESH[ip] = {ip, ok:false, error:String(e), targets:[]};
      }
      renderMesh();
    }));
  }catch(e){
    document.getElementById("mesh-body").innerHTML = `<div class="err">请求失败：${esc(e)}</div>`;
  }finally{
    if(btn){ btn.disabled=false; btn.textContent="重新检查"; }
  }
}

// ---------------- 看板拖动排序（下方卡片联动同一顺序） ----------------
let dragIp = null;
// 磁贴点击 → 跳到该机详情：与拖拽共存，按下位移 <6px 才视为点击
// （无 mousedown 记录的合成/键盘 click 视为位移 0；刚拖完排序的残留 click 忽略）
let tileMouseDown = null;
let tileDraggedAt = 0;
document.addEventListener("mousedown", e=>{
  const t = e.target.closest && e.target.closest(".tile");
  tileMouseDown = t ? {x:e.clientX, y:e.clientY} : null;
}, true);
document.addEventListener("click", e=>{
  if(e.target.closest && e.target.closest(".tile-refresh")) return;   // 单机刷新按钮自己处理
  const t = e.target.closest && e.target.closest(".tile");
  if(!t) return;
  if(tileMouseDown){
    const dx = e.clientX - tileMouseDown.x, dy = e.clientY - tileMouseDown.y;
    tileMouseDown = null;
    if(dx*dx + dy*dy > 36) return;   // 按下后拖动过：是排序拖拽，不是点击
  }else if(Date.now() - tileDraggedAt < 300){
    return;                          // 刚拖完排序，忽略紧随的残留 click
  }
  const ip = t.dataset.ip;
  if(ip) tocJump(ip);              // 复用目录跳转：滚动 + 目录高亮 + 重绘锁定
});
function clearDragMarks(){
  document.querySelectorAll(".tile.drag-over,.tile.dragging")
    .forEach(x=>x.classList.remove("drag-over","dragging"));
}
document.addEventListener("dragstart", e=>{
  const t = e.target.closest && e.target.closest(".tile");
  if(!t) return;
  dragIp = t.dataset.ip;
  t.classList.add("dragging");
  if(e.dataTransfer){ e.dataTransfer.effectAllowed="move"; try{e.dataTransfer.setData("text/plain", dragIp);}catch(_){} }
});
document.addEventListener("dragover", e=>{
  const t = e.target.closest && e.target.closest(".tile");
  if(!t || !dragIp) return;
  e.preventDefault();
  if(e.dataTransfer) e.dataTransfer.dropEffect="move";
  document.querySelectorAll(".tile.drag-over").forEach(x=>x.classList.remove("drag-over"));
  if(t.dataset.ip !== dragIp) t.classList.add("drag-over");
});
document.addEventListener("dragleave", e=>{
  const t = e.target.closest && e.target.closest(".tile");
  if(t) t.classList.remove("drag-over");
});
document.addEventListener("dragend", ()=>{
  clearDragMarks(); dragIp=null;
  tileDraggedAt = Date.now(); tileMouseDown = null;   // 拖完排序：短暂屏蔽残留 click
});
document.addEventListener("drop", async e=>{
  const t = e.target.closest && e.target.closest(".tile");
  clearDragMarks();
  if(!t || !dragIp) return;
  e.preventDefault();
  const targetIp = t.dataset.ip;
  const from = META.findIndex(m=>m.ip===dragIp);
  const to = META.findIndex(m=>m.ip===targetIp);
  dragIp = null;
  if(from<0 || to<0 || from===to) return;
  const [mv] = META.splice(from,1);
  META.splice(to,0,mv);
  renderAll();   // 看板与下方卡片同源，顺序一起变
  try{
    const r = await fetch("/api/devices",{method:"POST",headers:{"Content-Type":"application/json"},
      body:JSON.stringify({action:"reorder", order: META.map(m=>m.ip)})});
    const j = await r.json();
    showToast(j.ok ? "顺序已保存" : (j.message||"保存失败"));
  }catch(e){ showToast("保存失败：" + e.message); }
});

// ===== 右键菜单挂载：磁贴右键弹菜单；点别处 / Esc / 滚动 / 缩放都关掉 =====
document.addEventListener("contextmenu", e=>{
  const t = e.target.closest && e.target.closest(".tile");
  if(!t) return;
  const ip = t.dataset.ip;
  if(!ip) return;
  e.preventDefault();
  openCtx(ip, e.clientX, e.clientY);
});
document.addEventListener("click", e=>{
  const box = document.getElementById("ctx");
  if(box && !box.hidden && !(e.target.closest && e.target.closest("#ctx"))) closeCtx();
}, true);
document.addEventListener("keydown", e=>{ if(e.key === "Escape") closeCtx(); });
window.addEventListener("blur", closeCtx);
window.addEventListener("resize", closeCtx);
window.addEventListener("scroll", closeCtx, true);

// 按 IP 段一键整理：各 octet 按数字比较（9 < 17，避免字符串排序把 17 排到 9 前面），
// 同网段自然聚拢；非 IPv4 的主机名条目排在 IP 之后、按名称排
function ipSortKey(ip){
  const p = String(ip).split(".");
  if(p.length===4 && p.every(x=>/^\d+$/.test(x))) return [0].concat(p.map(Number));
  return [1, String(ip)];
}
function cmpIp(a, b){
  const ka = ipSortKey(a), kb = ipSortKey(b);
  for(let i=0;i<Math.max(ka.length,kb.length);i++){
    const x = ka[i], y = kb[i];
    if(x === undefined) return -1;
    if(y === undefined) return 1;
    if(x !== y) return x < y ? -1 : 1;
  }
  return 0;
}
async function sortByIp(){
  const order = META.map(m=>m.ip).sort(cmpIp);
  if(order.every((ip,i)=>ip===META[i].ip)){ showToast("已经是按 IP 顺序了"); return; }
  META = order.map(ip => META.find(m=>m.ip===ip));
  renderAll();
  try{
    const r = await fetch("/api/devices",{method:"POST",headers:{"Content-Type":"application/json"},
      body:JSON.stringify({action:"reorder", order: META.map(m=>m.ip)})});
    const j = await r.json();
    showToast(j.ok ? "已按 IP 段整理并保存" : (j.message||"保存失败"));
  }catch(e){ showToast("保存失败：" + e.message); }
}

// 初始化：从服务端恢复持久化设置（自动刷新间隔，重启保留）并首次检查
(async function(){
  const sel = document.getElementById("auto");
  sel.addEventListener("change", ()=>scheduleAuto(true));
  const ssel = document.getElementById("series");
  if(ssel) ssel.addEventListener("change", ()=>setSeriesFilter(ssel.value));
  // 弹窗：点击遮罩或按 Esc 关闭
  const ov = document.getElementById("dev-overlay");
  ov.addEventListener("click", e=>{ if(e.target===ov) closeDevices(); });
  const mov = document.getElementById("mesh-overlay");
  if(mov) mov.addEventListener("click", e=>{ if(e.target===mov) closeMesh(); });
  const hov = document.getElementById("hist-overlay");
  if(hov) hov.addEventListener("click", e=>{ if(e.target===hov) closeHistory(); });
  document.addEventListener("keydown", e=>{
    if(e.key==="Escape"){ closeDevices(); closeMesh(); closeHistory(); }
    if(e.key==="Escape"){ closeDevices(); closeMesh(); }
  });
  try{
    const d = await (await fetch("/api/devices",{cache:"no-store"})).json();
    if(d && d.settings) applySettings(d.settings);
  }catch(e){}
  scheduleAuto(false);
  check();
  // 深链接：?hist=1 直接打开空闲排行
  if(new URLSearchParams(location.search).get("hist")) openHistory();
})();

</script>
</body>
</html>
"""


# ---------------- Agent 接入：机器可读的状态与自描述指南 ----------------
# 其他 AI agent 通过这三样感知并使用面板：
#   1) 发现文件  ~/.npu-dashboard/endpoint.json   （服务启动时写入，含 pid）
#   2) 自描述指南 GET /agents.md 或 /agent.json   （告诉 agent 怎么找机器、怎么登录、机房规矩）
#   3) 状态接口  GET /api/agent/status           （空闲名单 free[] / partial[] / full[]）

AGENT_GUIDE_MD = """# NPU 巡检面板 — Agent 指南

本机运行着一个**只读**的昇腾（Ascend）NPU 巡检面板（127.0.0.1:8765），
维护一批可从本机 SSH 免密访问的 NPU 服务器。需要找空闲 NPU 机器时，按下面做。

## 1. 获取机器状态（机器可读）

    curl -s http://127.0.0.1:8765/api/agent/status

返回 JSON，重点字段：

- `machines[]`：每台机器的 ip / 备注(label) / 分组(group) / 主机名 / state / card_idle / card_total /
  occupied_by（当前占用 NPU 的进程与容器）
- `free[]`：全部空闲卡可直接使用的机器 IP —— **优先从这里挑**
- `partial[]`：还有部分空闲卡
- `full[]`：全部被占用，不要去抢
- `unavailable[]`：连不上 / 认证失败，跳过
- state 取值：ok=全空 partial=有空闲卡 full=无空闲卡 prob=有异常 bad=不可达
- `group` 只是页面上的折叠分组（按网段划分），不影响可用性判断；
  不同分组在页面上按各自的间隔刷新，所以同一台机器的 `state` 可能比别的组旧一些

## 2. 登录机器

本机对清单内机器已配置公钥免密（BatchMode 可用）：

    ssh <账号>@<ip>

完整命令（含逐台账号和私钥路径）见 status 里每台机器的 `ssh_cmd` 字段。

## 3. 机房规矩（重要）

- 面板与巡检 100% 只读；你登机后也请遵守：
  - 不 kill / stop / rm 他人的容器与进程
  - 先看 occupied_by，避开别人的任务
  - 跑训练/推理前用 `npu-smi info` 再确认一次卡确实空闲
- 卡的占用随时会变，使用前以机器上的实时 `npu-smi info` 为准

## 4. 其他接口

- `GET /api/servers`        机器清单（ip / 备注 / 分组）
- `GET /api/check?ip=<ip>`  单机完整巡检（芯片 / 容器 / 磁盘）
- `GET /agent.json`         本指南的 JSON 版
- 人看的页面：http://127.0.0.1:8765/
"""

AGENT_MANIFEST = {
    "service": "npu-dashboard",
    "name": "NPU 巡检面板（只读）",
    "description": "本机维护的昇腾 NPU 服务器池的只读巡检面板；"
                   "提供空闲机器发现、单机巡检与 SSH 免密登录信息。",
    "guide": {"markdown": "/agents.md", "json": "/agent.json"},
    "status_api": {"method": "GET", "path": "/api/agent/status",
                   "cache_seconds": 30,
                   "returns": {"free": "全部空闲卡可用的机器 IP 列表",
                               "partial": "还有部分空闲卡的机器",
                               "full": "全部被占用的机器",
                               "unavailable": "不可达/认证失败的机器",
                               "machines": "逐台明细（含 occupied_by 与 ssh_cmd）"}},
    "other_endpoints": ["/api/servers", "/api/check?ip=<ip>", "/api/mesh?ip=<ip>"],
    "usage_rules": [
        "找空闲机器优先从 free[] 里挑",
        "full[] 的机器不要去抢占",
        "登录后遵守只读礼仪：不 kill/stop/rm 他人的容器与进程",
        "使用前以机器上实时 npu-smi info 为准",
    ],
    "human_ui": "http://127.0.0.1:8765/",
}

_DISCOVERY_DIRNAME = ".npu-dashboard"


def _discovery_file():
    base = os.environ.get("USERPROFILE") or os.path.expanduser("~")
    return os.path.join(base, _DISCOVERY_DIRNAME, "endpoint.json")


def write_discovery(port):
    """把面板的存在写成发现文件，其他 agent 读它即可感知服务。"""
    try:
        d = os.path.dirname(_discovery_file())
        os.makedirs(d, exist_ok=True)
        payload = {
            "service": "npu-dashboard",
            "url": "http://127.0.0.1:%d/" % port,
            "status_api": "/api/agent/status",
            "agent_guide": ["/agents.md", "/agent.json"],
            "pid": os.getpid(),
            "started_at": time.strftime("%Y-%m-%d %H:%M:%S"),
        }
        with open(_discovery_file(), "w", encoding="utf-8") as f:
            json.dump(payload, f, ensure_ascii=False, indent=2)
    except OSError:
        pass


def remove_discovery():
    try:
        os.remove(_discovery_file())
    except OSError:
        pass


_AGENT_LOCK = threading.Lock()
_AGENT_CACHE = {"at": 0.0, "payload": None}
AGENT_STATUS_TTL = 30.0


def agent_status_payload():
    """汇总全部机器的检查结果（带 30s 缓存，串行刷新防止打爆机器）。"""
    with _AGENT_LOCK:
        now = time.time()
        if _AGENT_CACHE["payload"] and now - _AGENT_CACHE["at"] < AGENT_STATUS_TTL:
            return _AGENT_CACHE["payload"]
        devs = enabled_devices()
        gmap = {d["ip"]: d.get("group", "") for d in devs}
        with ThreadPoolExecutor(max_workers=10) as ex:
            results = list(ex.map(lambda d: check_server(d["ip"], d["label"]), devs))
        machines, groups = [], {"ok": [], "partial": [], "full": [], "prob": [], "bad": []}
        for s in results:
            key = resolve_ssh_key(s["ip"]) or ""
            user = ssh_user(s["ip"])
            idle, total = s.get("card_idle") or 0, s.get("card_total") or 0
            if not s.get("ok"):
                st = "bad"
            elif s.get("problem"):
                st = "prob"
            elif total > 0 and idle == 0:
                st = "full"
            elif total > 0 and idle < total:
                st = "partial"
            else:
                st = "ok"
            groups[st].append(s["ip"])
            ssh_cmd = ("ssh -i \"%s\" -o BatchMode=yes %s@%s" % (key, user, s["ip"])
                       if key else "ssh %s@%s" % (user, s["ip"]))
            machines.append({
                "ip": s["ip"], "label": s.get("label", ""),
                "group": gmap.get(s["ip"], ""),
                "hostname": s.get("hostname", ""),
                "state": st, "series": s.get("series", ""),
                "card_idle": idle, "card_total": total,
                "problem": s.get("problem", ""),
                "error": "" if s.get("ok") else (s.get("error") or ""),
                "occupied_by": [{"npu": p.get("npu"), "die": p.get("die"),
                                 "container": p.get("container"), "name": p.get("name")}
                                for p in (s.get("npu_procs") or [])][:20],
                "ssh_cmd": ssh_cmd,
                "ssh_user": user,
            })
        payload = {
            "service": "npu-dashboard",
            "generated_at": time.strftime("%Y-%m-%d %H:%M:%S"),
            "cache_seconds": AGENT_STATUS_TTL,
            "usage": "free=全空可直接用 partial=有空闲卡 full=无空闲卡 bad/prob=不可用；规矩见 /agents.md",
            "ssh_user": ssh_user(),
            "machines": machines,
            "free": groups["ok"], "partial": groups["partial"], "full": groups["full"],
            "has_problem": groups["prob"], "unavailable": groups["bad"],
        }
        _AGENT_CACHE["at"] = time.time()
        _AGENT_CACHE["payload"] = payload
        return payload


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, ctype, body):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        parsed = urlparse(self.path)
        path = parsed.path
        if path == "/api/servers":
            data = json.dumps(
                {"servers": [{"ip": d["ip"], "label": d["label"],
                              "group": d.get("group", "")}
                             for d in enabled_devices()],
                 "groups": group_names()},
                ensure_ascii=False,
            ).encode("utf-8")
            self._send(200, "application/json; charset=utf-8", data)
        elif path == "/api/devices":
            self._send(200, "application/json; charset=utf-8",
                       json.dumps({"devices": load_devices(),
                                   "settings": load_settings(),
                                   "file": DEVICES_FILE,
                                   "pub": pubkey_path() or "",
                                   "ssh_key": resolve_ssh_key() or "",
                                   "ssh_user": ssh_user()},
                                  ensure_ascii=False).encode("utf-8"))
        elif path == "/api/agent/status":
            self._send(200, "application/json; charset=utf-8",
                       json.dumps(agent_status_payload(),
                                  ensure_ascii=False).encode("utf-8"))
        elif path in ("/agent.json", "/.well-known/npu-dashboard.json"):
            self._send(200, "application/json; charset=utf-8",
                       json.dumps(AGENT_MANIFEST, ensure_ascii=False,
                                  indent=2).encode("utf-8"))
        elif path in ("/agents.md", "/llms.txt"):
            self._send(200, "text/plain; charset=utf-8",
                       AGENT_GUIDE_MD.encode("utf-8"))
        elif path == "/api/check":
            qs = parse_qs(parsed.query)
            ip = (qs.get("ip") or [""])[0]
            label = next((d["label"] for d in load_devices() if d["ip"] == ip), "")
            try:
                if not ip:
                    raise ValueError("缺少 ip 参数")
                payload = {
                    "checked_at": time.strftime("%Y-%m-%d %H:%M:%S"),
                    "server": check_server(ip, label),
                }
            except Exception as e:  # noqa: BLE001
                payload = {"checked_at": time.strftime("%Y-%m-%d %H:%M:%S"),
                           "server": {"ip": ip, "label": label, "ok": False,
                                      "error": str(e), "chips": [], "npu_procs": [],
                                      "containers_running": [], "containers_exited": [],
                                      "hostname": "", "uptime": "", "loads": "",
                                      "npu_version": "", "npu_ms": None, "problem": "",
                                      "npu_model": "", "npu_soc": "",
                                      "hw_product": "", "hw_board": "",
                                      "npu_chip": "", "npu_tflops": 0,
                                      "npu_chip_src": "",
                                      "card_total": 0, "card_idle": 0, "card_busy": 0,
                                      "docker_error": "", "duration_ms": 0}}
            self._send(200, "application/json; charset=utf-8",
                       json.dumps(payload, ensure_ascii=False).encode("utf-8"))
        elif path == "/api/history":
            qs = parse_qs(parsed.query)
            try:
                hours = float((qs.get("hours") or ["168"])[0])
            except (TypeError, ValueError):
                hours = 168.0
            hours = max(0.5, min(hours, 24 * 30))
            self._send(200, "application/json; charset=utf-8",
                       json.dumps(idle_stats(hours), ensure_ascii=False).encode("utf-8"))
        elif path == "/api/mesh":
            qs = parse_qs(parsed.query)
            ip = (qs.get("ip") or [""])[0]
            label = next((d["label"] for d in load_devices() if d["ip"] == ip), "")
            peers = [d["ip"] for d in enabled_devices()]
            try:
                if not ip:
                    raise ValueError("缺少 ip 参数")
                row = check_mesh(ip, peers)
            except Exception as e:  # noqa: BLE001
                row = {"ip": ip, "ok": False, "error": str(e), "targets": [],
                       "npu": {"available": False, "up": 0, "total": 0},
                       "duration_ms": 0}
            row["label"] = label
            payload = {"checked_at": time.strftime("%Y-%m-%d %H:%M:%S"), "row": row}
            self._send(200, "application/json; charset=utf-8",
                       json.dumps(payload, ensure_ascii=False).encode("utf-8"))
        elif path == "/" or path.startswith("/index"):
            # 页面版本 = 服务启动时间：用来判断浏览器里跑的是不是当前这份代码
            self._send(200, "text/html; charset=utf-8",
                       PAGE.replace("__BUILD__", BUILD_STAMP).encode("utf-8"))
        else:
            self._send(404, "text/plain; charset=utf-8", b"not found")

    def do_POST(self):
        parsed = urlparse(self.path)
        if parsed.path != "/api/devices":
            self._send(404, "application/json; charset=utf-8", b'{"ok":false}')
            return
        try:
            n = int(self.headers.get("Content-Length") or 0)
            body = json.loads(self.rfile.read(n).decode("utf-8") or "{}")
        except Exception:  # noqa: BLE001
            body = {}
        action = str(body.get("action", "")).strip()
        devs = load_devices()
        result = {"ok": True, "message": "", "bat": "", "devices": devs}

        if action == "add":
            ip = str(body.get("ip", "")).strip()
            label = str(body.get("label", "")).strip()
            group = str(body.get("group", "")).strip()[:GROUP_NAME_MAX]
            if not IP_RE.match(ip):
                result = {"ok": False, "message": "IP / 主机名不合法"}
            elif any(d["ip"] == ip for d in devs):
                result = {"ok": False, "message": "该设备已存在"}
            else:
                devs.append({"ip": ip, "label": label, "group": group, "enabled": True})
                save_devices(devs)
                ok, msg, bat = spawn_key_install(ip)
                result = {"ok": ok, "bat": bat, "devices": devs,
                          "message": msg if not ok else "已加入清单，并尝试弹出 cmd 窗口安装公钥"}
        elif action == "remove":
            ip = str(body.get("ip", "")).strip()
            devs = [d for d in devs if d["ip"] != ip]
            save_devices(devs)
            result = {"ok": True, "message": "已删除", "devices": devs}
        elif action == "toggle":
            ip = str(body.get("ip", "")).strip()
            for d in devs:
                if d["ip"] == ip:
                    d["enabled"] = bool(body.get("enabled", True))
            save_devices(devs)
            result = {"ok": True, "message": "已更新", "devices": devs}
        elif action == "reorder":
            order = [str(x) for x in (body.get("order") or [])]
            idx = {ip: i for i, ip in enumerate(order)}
            devs.sort(key=lambda d: idx.get(d["ip"], 10 ** 6))
            save_devices(devs)
            result = {"ok": True, "message": "顺序已保存", "devices": devs}
        elif action == "update":
            ip = str(body.get("ip", "")).strip()
            found = False
            for d in devs:
                if d["ip"] == ip:
                    if "label" in body:
                        d["label"] = str(body.get("label") or "").strip()
                    if "group" in body:
                        d["group"] = str(body.get("group") or "").strip()[:GROUP_NAME_MAX]
                    found = True
            if not found:
                result = {"ok": False, "message": "设备不存在"}
            else:
                save_devices(devs)
                result = {"ok": True, "message": "已保存", "devices": devs}
        elif action == "rekey":
            ip = str(body.get("ip", "")).strip()
            if not any(d["ip"] == ip for d in devs):
                result = {"ok": False, "message": "设备不存在"}
            else:
                ok, msg, bat = spawn_key_install(ip)
                result = {"ok": ok, "bat": bat, "devices": devs,
                          "message": msg if not ok
                          else "已弹出 cmd 窗口，请输入该机登录密码重新认证"}
        elif action in ("group_add", "group_rename", "group_delete"):
            cur = load_settings()
            names = list(cur.get("groups") or [])
            for d in devs:                      # 手写清单里用到的组也算作已知分组
                g = str(d.get("group") or "").strip()
                if g and g not in names:
                    names.append(g)
            gi = dict(cur.get("group_intervals") or {})
            name = str(body.get("name") or "").strip()[:GROUP_NAME_MAX]
            new = str(body.get("new") or "").strip()[:GROUP_NAME_MAX]
            msg = ""
            if action == "group_add":
                if not name:
                    result = {"ok": False, "message": "分组名不能为空"}
                elif name == GROUP_DEFAULT_NAME:
                    result = {"ok": False, "message": "「%s」是内置分组" % name}
                elif name in names:
                    result = {"ok": False, "message": "分组「%s」已存在" % name}
                elif len(names) >= GROUP_MAX:
                    result = {"ok": False, "message": "分组太多了（最多 %d 个）" % GROUP_MAX}
                else:
                    names.append(name)
                    msg = "已新增分组「%s」" % name
            elif action == "group_rename":
                if name == GROUP_DEFAULT_NAME or name not in names:
                    result = {"ok": False, "message": "只能重命名自己新建的分组"}
                elif not new:
                    result = {"ok": False, "message": "新分组名不能为空"}
                elif new == GROUP_DEFAULT_NAME or new in names:
                    result = {"ok": False, "message": "分组名「%s」已被占用" % new}
                else:
                    for d in devs:
                        if str(d.get("group") or "").strip() == name:
                            d["group"] = new
                    if name in gi:
                        gi[new] = gi.pop(name)
                    names[names.index(name)] = new
                    msg = "分组「%s」已改名为「%s」" % (name, new)
            else:  # group_delete
                if name == GROUP_DEFAULT_NAME or name not in names:
                    result = {"ok": False, "message": "只能删除自己新建的分组"}
                else:
                    moved = 0
                    for d in devs:
                        if str(d.get("group") or "").strip() == name:
                            d["group"] = ""
                            moved += 1
                    gi.pop(name, None)
                    names.remove(name)
                    msg = ("已删除分组「%s」%s" % (name, "，%d 台机器回到「%s」" % (moved, GROUP_DEFAULT_NAME) if moved else ""))
            if result.get("ok") is not False:
                cur["groups"] = names
                cur["group_intervals"] = gi
                save_devices(devs, cur)
                result = {"ok": True, "message": msg, "devices": devs,
                          "settings": cur}
        elif action == "settings":
            cur = load_settings()
            try:
                v = int(body.get("auto_refresh", cur["auto_refresh"]))
            except (TypeError, ValueError):
                v = cur["auto_refresh"]
            # 未显式提交的字段沿用当前值（如仅改自动刷新间隔 / 仅改关键词）
            mk = str(body.get("mine_key", cur["mine_key"]) or "").strip()
            su = str(body.get("ssh_user", cur["ssh_user"]) or "").strip() or DEFAULT_SSH_USER
            sk = str(body.get("ssh_key", cur["ssh_key"]) or "").strip()
            gi = cur.get("group_intervals") or {}
            if "group_intervals" in body:
                gi = clean_group_intervals(body.get("group_intervals"))
            if v not in AUTO_CHOICES:
                result = {"ok": False, "message": "自动刷新间隔不合法"}
            elif len(mk) > MINE_KEY_MAX:
                result = {"ok": False, "message": "关键词过长（最多 %d 字符）" % MINE_KEY_MAX}
            elif len(su) > SSH_USER_MAX or any(c.isspace() for c in su):
                result = {"ok": False, "message": "SSH 用户名不合法"}
            elif len(sk) > SSH_KEY_MAX:
                result = {"ok": False, "message": "SSH 私钥路径过长"}
            elif sk and not os.path.isfile(sk):
                result = {"ok": False, "message": "SSH 私钥文件不存在：%s" % sk}
            else:
                cur.update({"auto_refresh": v, "mine_key": mk,
                            "ssh_user": su, "ssh_key": sk,
                            "group_intervals": gi})
                save_devices(devs, cur)
                result = {"ok": True, "message": "设置已保存", "settings": cur,
                          "devices": devs, "pub": pubkey_path() or ""}
        else:
            result = {"ok": False, "message": "未知操作"}
        self._send(200, "application/json; charset=utf-8",
                   json.dumps(result, ensure_ascii=False).encode("utf-8"))

    def log_message(self, *a):
        pass


# ---------------- 系统托盘（可选）：pip install pystray pillow ----------------
def _startup_lnk_path():
    return os.path.join(os.environ.get("APPDATA", ""),
                        "Microsoft", "Windows", "Start Menu", "Programs",
                        "Startup", "NPU Dashboard.lnk")


def autostart_enabled():
    return os.path.exists(_startup_lnk_path())


def set_autostart(enable):
    """开机自启 = 在当前用户的「启动」文件夹放/删一个快捷方式（无需管理员）。"""
    lnk = _startup_lnk_path()
    if enable:
        script = os.path.abspath(sys.argv[0])
        exe = os.path.join(os.path.dirname(sys.executable), "pythonw.exe")
        if not os.path.exists(exe):
            exe = sys.executable
        ps = ("$ws = New-Object -ComObject WScript.Shell; "
              "$s = $ws.CreateShortcut('{lnk}'); "
              "$s.TargetPath = '{exe}'; "
              "$s.Arguments = '\"{script}\"'; "
              "$s.WorkingDirectory = '{wd}'; "
              "$s.Description = 'NPU inspection dashboard (read-only)'; "
              "$s.Save()").format(lnk=lnk, exe=exe, script=script,
                                  wd=os.path.dirname(script))
        subprocess.run(["powershell", "-NoProfile", "-Command", ps],
                       check=True, capture_output=True,
                       creationflags=CREATE_NO_WINDOW)
    elif os.path.exists(lnk):
        os.remove(lnk)


def _tray_image():
    """用 Pillow 现画一个 64x64 图标：深底圆角方块 + 四个彩色小方块，无需图标文件。"""
    from PIL import Image, ImageDraw
    img = Image.new("RGBA", (64, 64), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    d.rounded_rectangle((2, 2, 62, 62), radius=14, fill=(13, 17, 23, 255),
                        outline=(88, 166, 255, 255), width=3)
    for x, y, c in ((12, 12, (63, 185, 80, 255)), (36, 12, (88, 166, 255, 255)),
                    (12, 36, (210, 153, 34, 255)), (36, 36, (163, 113, 247, 255))):
        d.rounded_rectangle((x, y, x + 16, y + 16), radius=5, fill=c)
    return img


def run_with_tray(port, srv):
    try:
        import pystray
    except ImportError:
        return False
    import threading
    threading.Thread(target=srv.serve_forever, daemon=True).start()

    def open_panel(icon=None, item=None):
        webbrowser.open("http://127.0.0.1:%d/" % port)

    def toggle_autostart(icon, item):
        try:
            set_autostart(not autostart_enabled())
            icon.notify("开机自启：" + ("已开启" if autostart_enabled() else "已关闭"))
        except Exception as e:  # noqa: BLE001
            icon.notify("设置失败：%s" % e)

    def quit_app(icon, item):
        remove_discovery()
        icon.stop()
        os._exit(0)

    menu = pystray.Menu(
        pystray.MenuItem("打开面板", open_panel, default=True),
        pystray.MenuItem("开机自启", toggle_autostart,
                         checked=lambda item: autostart_enabled()),
        pystray.Menu.SEPARATOR,
        pystray.MenuItem("退出", quit_app),
    )
    icon = pystray.Icon("npu-dashboard", _tray_image(),
                        "NPU 巡检面板（只读） 127.0.0.1:%d" % port, menu)
    icon.run()
    return True


def _single_instance_mutex(port):
    """Windows 命名互斥体防重复启动。注意：HTTPServer 默认开 SO_REUSEADDR，
    在 Windows 上第二个进程能再次绑定同一端口（不会报错），所以光靠 bind
    失败拦不住重复实例，必须用互斥体。返回 False = 已有实例在跑。"""
    if os.name != "nt":
        return True
    import ctypes
    import ctypes.wintypes as wt
    ctypes.windll.kernel32.CreateMutexW(None, False, "Local\\NPU-Dashboard-%d" % port)
    return ctypes.windll.kernel32.GetLastError() != 183   # 183 = ERROR_ALREADY_EXISTS


def main():
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 8765
    url = "http://127.0.0.1:%d/" % port
    _load_idle_state()
    _reconcile_idle_from_history()
    if not _single_instance_mutex(port):
        print("already running -> %s" % url)
        if sys.stdout is None:   # pythonw 无窗口：把面板打开后安静退出
            webbrowser.open(url)
        return
    try:
        from dashboard_import_ui import with_import
        srv = ThreadingHTTPServer(("127.0.0.1", port), with_import(Handler, lambda: DEVICES_FILE))
    except OSError:
        print("port %d busy: another instance is probably running -> %s" % (port, url))
        if sys.stdout is None:   # pythonw 无窗口：直接把面板打开
            webbrowser.open(url)
        return
    print("NPU dashboard on %s" % url, flush=True)
    write_discovery(port)
    if run_with_tray(port, srv):
        return
    print("hint: pip install pystray pillow  ->  tray icon + windowless mode")
    srv.serve_forever()


if __name__ == "__main__":
    main()
