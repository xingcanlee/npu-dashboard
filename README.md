# NPU 巡检面板（只读）

昇腾（Ascend）A3 平台多机 NPU 巡检的本地只读面板。单文件 Python，无需安装任何第三方依赖（仅用标准库 + 系统自带 `ssh`）。

每次浏览器刷新即触发一轮针对全部服务器的**只读**检查：

- `npu-smi info`：每张卡每个 die 的健康 / AICore / HBM 占用
- `docker ps -a`：容器清单
- `/proc/<pid>/cgroup`：把占用 NPU 的进程映射回容器名称

另外提供 **设备互通检查**（右上角按钮）：从每台设备只读地去 `ping` 其它设备，生成「行=发起方 / 列=目标方」的可达性矩阵（✓ 可达、`n%` 丢包、✗ 不可达），并汇总每台机器 NPU 互联口（RoCE）的链路状态（`x/8 UP`）。

> 绝对只读：不 `stop` / 不 `rm` / 不 `exec` 进任何容器，不做任何变更。互通检查也只执行 `ping -c 2 -W 2` 与 `hccn_tool -i N -link -g` 这类查询，不改变任何配置。

## 环境要求

只需要两样东西：**Python 3** 和 **SSH（OpenSSH 客户端）**。

| 依赖 | 说明 |
| --- | --- |
| Windows 10/11 | 已在 Windows 上验证 |
| Python 3 | 从 python.org 装，勾选 “Add python.exe to PATH” |
| OpenSSH 客户端 | Windows 可选功能：设置 → 应用 → 可选功能 → 添加功能 → OpenSSH 客户端 |

> 不需要 pip，也不需要安装任何第三方库（全部用 Python 标准库 + 系统自带 `ssh`）。

## 一句话安装

把下面这一整行复制给 AI 助手（或直接在 Windows PowerShell 里执行），它会自动完成克隆、检查环境并创建桌面快捷方式：

```powershell
git clone https://gitcode.com/VROOML/npu-dashboard.git "$env:USERPROFILE\npu-dashboard"; cd "$env:USERPROFILE\npu-dashboard"; powershell -ExecutionPolicy Bypass -File .\install.ps1
```

安装脚本会：

1. 检查 Python 3 与系统 `ssh` 是否可用
2. 在本文件夹里找到启动器（`启动面板.bat`）
3. 在桌面创建快捷方式 `NPU-Dashboard.lnk`
4. 打印面板地址与首次使用提示

装好后**双击桌面的 `NPU-Dashboard`** 即可启动。

## 手动安装

```
1. 下载 / 克隆本仓库到任意目录
2. 双击 启动面板.bat
3. 浏览器打开 http://127.0.0.1:8765/
```

## 首次使用

1. 打开页面右上角 **设备管理**
2. 设置 **SSH 用户**（默认 `root`）与 **SSH 私钥**（留空则自动探测 `%USERPROFILE%\.ssh\` 下的 `id_ed25519` / `id_rsa` / `id_ecdsa`）
3. 按需 **增加机器**：填写 IP 与备注；新增时会弹出一个本地窗口，**只让你输入一次登录密码**用于把本机公钥写入目标机，程序本身**不保存任何密码**
4. 填写 **我的关键词**（可多个，用 **逗号**（`,` 或 `，`）、**空格**、**分号**（`;` 或 `；`）或 **顿号**（`、`）分隔）：容器名或 NPU 进程名里**包含任一关键词**即标记为「我的」

设备清单只保存 `ip / 备注 / 是否启用`，落盘在本地 `devices.json`（已被 `.gitignore` 排除，不会提交/分发）。

## 工作原理

```
浏览器  ──HTTP──▶  127.0.0.1:8765 (本机单文件服务)
                        │  ssh -i <私钥> -o IdentitiesOnly=yes -n
                        ▼
              NPU 服务器（只读命令）
```

- 服务只监听 `127.0.0.1`，不对外暴露
- 私钥 / 用户名自动探测，可在页面覆盖，不依赖 `~/.ssh/config` 里的别名
- 关闭启动器窗口即停止服务

## 目录结构

```
npu_dashboard.py     主程序（服务 + 内嵌页面）
启动面板.bat          启动器（双击运行，自动定位同目录脚本）
install.ps1          一键安装脚本（建桌面快捷方式）
devices.json         本地设备清单 / 设置（运行时生成，不提交）
LICENSE              许可证
```

## 说明

- 本工具面向内网 NPU 巡检场景，默认设备清单里的 IP 为示例，请替换成你自己的机器
- 仅供只读观测，不提供任何变更 / 运维能力

## 许可证

MIT License，见 [LICENSE](LICENSE)。可自由使用、复制、修改、分发。
