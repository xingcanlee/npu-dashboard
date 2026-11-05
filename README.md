# NPU 巡检面板（只读）

昇腾（Ascend）A2 / A3 / A5 平台多机 NPU 巡检的本地只读面板。单文件 Python，核心功能仅用标准库 + 系统自带 `ssh`；可选安装 `pystray` + `pillow` 启用系统托盘（无窗口后台运行）。

每台机器会识别出具体芯片 SKU（9382 / 9362 / 9372 / 9392 / 910Bx）并换算单卡 FP16 算力与整机合计，直接显示在磁贴和详情卡片上；顶栏可按 A2 / A3 / A5 平台筛选。

支持通过网页或命令行从 Excel / CSV 批量导入设备，并为每台设备保存独立的 SSH 账号和私钥路径。默认使用表格密码配置本机已有公钥，免密验证成功后登记；已有免密登录时可选择仅登记设备。

每次浏览器刷新即触发一轮针对全部服务器的**只读**检查：

- `npu-smi info`：每张卡每个 die 的健康 / AICore / HBM 占用
- `npu-smi info -t board -i 0 -c 0`：芯片型号（`NPU Name`）与芯片级 `Board ID`，用于识别具体 SKU 和单卡算力
- `docker ps -a`：容器清单
- `/proc/<pid>/cgroup`：把占用 NPU 的进程映射回容器名称
- `df -hP`：磁盘占用（本地块设备 + NFS 网络盘；机器卡片显示最紧张的挂载点，悬停看全部挂载点，详情卡片里有按使用率排序的完整表格）

另外提供 **设备互通检查**（右上角按钮）：从每台设备只读地去 `ping` 其它设备，生成「行=发起方 / 列=目标方」的可达性矩阵（✓ 可达、`n%` 丢包、✗ 不可达）。

机器卡片会按「设备管理」里的**我的关键词**自动高亮你自己的容器（绿色描边 + ★ 标记）；页面右侧有**设备目录**，点击任一机器即可快速滚动到它的详情卡片，滚动时目录同步高亮当前查看的机器。

> 巡检操作只读：不 `stop` / 不 `rm` / 不 `exec` 进任何容器。互通检查只执行 `ping -c 2 -W 2` 这类查询。新增设备或默认批量导入时，会将本机公钥写入目标账号的 SSH 授权文件；选择“仅登记设备”时跳过公钥配置和验证。

## 看板功能

- **分组 tab**：设备可分组（默认分组 `默认`），顶部横向切换，每个分组可单独设置刷新间隔（跟随全局 / 30s / 1min / 5min …）
- **平台筛选**：顶栏按 A2 / A3 / A5 筛选机器；筛选状态下点「刷新」只重查命中的机器，被筛掉的保留上一次结果
- **磁贴**：显示空闲卡 / 总卡、健康色、我的容器 ★；右上角 `⟳` 只重查这一台，点磁贴跳到该机详情
- **少卡高亮**：少于标准 8 卡（`CARD_STD`）的机器整块标橙，详情里写明「标准 8 卡，这台少 N 张」
- **设备目录**：右侧按当前 tab 列出机器与状态点，点击定位、滚动同步高亮，底部有「回到顶部」
- **详情卡片**：逐 die 的芯片状态与占用进程、容器清单（运行中 / 已退出）、按使用率排序的磁盘表

## 芯片型号与算力

型号取自 `npu-smi info -t board -i 0 -c 0` 的 **`NPU Name`**（`-c 0` 是芯片级查询；不加时只查整板，`Product Name` 常为 `NA`）。取不到时依次退到：芯片级 `Board ID` → `/etc/vaws/host-info.json` 的 `soc` → DMI 整机型号 → 单 die HBM 容量。

磁贴显示 `NPU 9382 · 752T`，详情卡片显示 `Ascend910 9382 · 单卡 FP16 752T · 合计 6016T`；鼠标悬停可看到判定依据（如「npu-smi NPU Name 9382」）、`soc` 与整机型号。

Atlas A3 平台（910C 系列，双 die 合封，128GB HBM/卡、带宽 1.6T×2）有四个算力档：

| 对外名称 | SKU | 单卡 FP16 | 芯片级 Board ID |
| --- | --- | --- | --- |
| Ascend910 9392 | 9392 | 800T | 0xB0 |
| Ascend910 9382 | 9382 | 752T | 0xB1 |
| Ascend910 9372 | 9372 | 626T | 0xB2 |
| Ascend910 9362 | 9362 | 562T | 0xB3 |

Atlas A2 平台（910B 系列，单 die）按公开规格：910B1 400T / B2 376T / B3 313T / B4 280T。

> 同属 A3 的 93xx 不能一律按 800T 计。若 `host-info.json` 的 `soc` 与实际芯片不一致（例如写成 `ascend910_9391`、`910b1` 或 `560t`），面板以 `npu-smi` 的结果为准。
>
> npu-smi 表格解析兼容三种版面：A3 双 die（`Chip Phy-ID`）、A2 单 die（只有 `Chip`，卡号取最近的 Row A）、A5 950DT（`NPU ID`/`Name` 独立成列）。

## 环境要求

只需要两样东西：**Python 3** 和 **SSH（OpenSSH 客户端）**。

| 依赖 | 说明 |
| --- | --- |
| Windows 10/11 | 已在 Windows 上验证 |
| Python 3 | 从 python.org 装，勾选 “Add python.exe to PATH” |
| OpenSSH 客户端 | Windows 可选功能：设置 → 应用 → 可选功能 → 添加功能 → OpenSSH 客户端 |

> 核心功能不需要 pip（全部用 Python 标准库 + 系统自带 `ssh`）。可选：`pip install pystray pillow` 启用系统托盘与无窗口后台模式。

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

## 系统托盘 / 开机自启

装有 `pystray` 和 `pillow`（`pip install pystray pillow`）时，`启动面板.bat` 会在**无窗口后台**启动服务，任务栏右下角出现托盘图标（新图标可能收在隐藏图标 `^` 里，可拖出常驻）：

- **打开面板**：双击托盘图标或点菜单项，用浏览器打开面板
- **开机自启**：勾选项，点击即在开/关之间切换（在当前用户的「启动」文件夹放/删快捷方式，无需管理员权限）
- **退出**：停止服务并移除图标

未安装这两个库时自动退回传统控制台窗口模式（关窗口即停服务）。无窗口模式日志位于 `%LOCALAPPDATA%\npu-dashboard\log.txt`。

## 首次使用

1. 打开页面右上角 **设备管理**
2. 设置 **SSH 用户**（默认 `root`）与 **SSH 私钥**（留空则自动探测 `%USERPROFILE%\.ssh\` 下的 `id_ed25519` / `id_rsa` / `id_ecdsa`）。**注意**：若 `.ssh` 下有多把 `id_*` 私钥（例如其它工具生成的），自动探测可能选错导致全部「认证失败」——此时请在设备管理里**显式填写私钥路径**
3. 按需 **增加机器**：填写 IP 与备注；新增时会弹出一个本地窗口，**只让你输入一次登录密码**用于把本机公钥写入目标机，程序本身**不保存任何密码**
4. 填写 **我的关键词**（可多个，用 **逗号**（`,` 或 `，`）、**空格**、**分号**（`;` 或 `；`）或 **顿号**（`、`）分隔）：容器名或 NPU 进程名里**包含任一关键词**即标记为「我的」

设备清单保存 `ip / 备注 / 分组 / 是否启用` 及可选的逐台 SSH 账号、私钥路径，落盘在本地 `devices.json`（已被 `.gitignore` 排除，不会提交/分发），不保存密码。**备注只用于页面显示**，芯片型号和平台系列（A2/A3/A5）一律按机器实际回报判定，不依赖备注文字；备注可以整批留空。

## 从 Excel 批量导入环境

网页入口：**设备管理 → 导入表格**。选择文件，可指定工作表和表头行，先预览设备，再确认导入；页面显示进度和逐台结果，完成后自动更新设备列表。默认安装并验证公钥；已有免密登录时勾选“已有免密，仅登记”。上传文件仅在本机服务的内存中解析，不保存原表格或密码。单个文件上限 10 MiB、最多 1000 台设备。

网页和命令行共用下列依赖及配置规则。升级后重启服务并刷新网页，即可看到导入按钮；依赖需要安装到**启动面板所用的 Python** 中。网页扩展独立放在 `dashboard_import_ui.py`、`dashboard_import.js`、`dashboard_import.css`，主程序只通过两行代码接入。

使用同目录的 `import_devices.py`，支持 `.xlsx`、`.xlsm`、`.xls`、`.csv`、`.tsv`。表头默认在第 1 行，Excel 默认读取第 1 个工作表。必需三列，顺序不限：

| IP | 账号 | 密码 | 备注（可选） | 启用（可选） |
| --- | --- | --- | --- | --- |
| 192.0.2.10 | root | 示例密码 | 环境 A | 是 |
| 192.0.2.11 | ubuntu | 示例密码 | 环境 B | 否 |

账号、密码请在 Excel 中设为**文本**，以保留前导零等原始字符。密码原样使用，首尾空格不会被去掉。支持 `IP地址 / 用户名 / password / 环境名称 / enabled` 等常见中英文表头。

导入列请使用实际值。`.xlsx/.xlsm` 中的公式会被拒绝；旧 `.xls` 格式读取的是缓存结果，无法识别返回文本的公式，导入前请先粘贴为值。

安装导入工具的依赖（面板本身仍然不需要这些库）：

```powershell
python -m pip install -r requirements-import.txt
```

先校验表格、预览合并结果（不联网、不写配置）：

```powershell
python import_devices.py "环境表.xlsx" --dry-run
```

正式导入：

```powershell
python import_devices.py "环境表.xlsx"
```

工具默认使用每行密码登录该账号，将本机已有的 SSH 公钥写入目标账户的 `~/.ssh/authorized_keys`，再调用 OpenSSH 验证免密登录；只有验证成功的设备才写入配置。已有免密访问时，可以跳过公钥配置，直接登记：

```powershell
python import_devices.py "环境表.xlsx" --skip-key-install
```

其他选项示例（表头在第 3 行，使用指定工作表及私钥）：

```powershell
python import_devices.py "环境表.xls" --sheet "环境信息" --header-row 3 --ssh-key "$env:USERPROFILE\.ssh\id_ed25519"
```

- `--config PATH`：指定面板配置文件，默认工具同目录的 `devices.json`。请与网站「设备管理」显示的清单文件路径保持一致。
- `--timeout SECONDS`：SSH 各连接 / 命令步骤的超时时间。
- 按 IP 合并，不删除表格外的设备；保留已有面板设置。省略备注或启用列时，保留旧设备对应值，新设备默认启用。
- 重复 IP 的内容完全相同时合并，有冲突时整表拒绝；缺列、非法 IP / 账号、非文本密码等校验错误也会在连接及写盘前报告。
- 原配置会自动备份为 `devices.json.<时间戳>.bak`，新配置采用原子替换；导入期间避免同时在网页修改设备或设置。
- 密码只在运行期间用于公钥配置，不写入 `devices.json`、备份、日志或命令行。部分设备认证失败时，保留成功设备，程序以非零退出码返回，失败设备的旧配置保留。
- 每台设备的 `ssh_user` / `ssh_key` 优先于网页中的全局设置，设备管理中会显示导入账号；未指定私钥时使用设备已有私钥、全局私钥或自动探测到的本机私钥。工具不生成新密钥。

**首次使用本次更新时，请退出并重新启动面板服务**，以加载逐台账号功能。此后导入后刷新网页即可，无须重启。导入工具不会重启当前服务，也不执行 NPU、容器等巡检命令。

## Agent 接入（机器可读）

面板对本机上的其他 AI agent 自暴露三件套：

1. **发现文件**：`~/.npu-dashboard/endpoint.json`（服务启动时写入，含 pid 与地址）——agent 读它即可感知面板
2. **自描述指南**：`GET /agents.md`（或 `/agent.json`、`/llms.txt`）——告诉 agent 怎么找机器、怎么登录、机房只读规矩
3. **状态接口**：`GET /api/agent/status` —— 返回 `free[]`（全空可直接用）/ `partial[]` / `full[]` / `unavailable[]` 名单与逐台明细（含 `occupied_by` 占用进程和开箱即用的 `ssh_cmd`），带 30 秒缓存

给 agent 的一句话：

```text
读取 http://127.0.0.1:8765/agents.md，按指南从 /api/agent/status 的 free[] 里挑一台空闲 NPU 机器并用 ssh 登录
```

```powershell
curl.exe -s http://127.0.0.1:8765/api/agent/status
```

## 工作原理

```
浏览器  ──HTTP──▶  127.0.0.1:8765 (本机单文件服务)
                        │  ssh -i <私钥> -o IdentitiesOnly=yes -n
                        ▼
              NPU 服务器（只读命令）
```

- 服务只监听 `127.0.0.1`，不对外暴露
- 私钥 / 用户名自动探测，可在页面覆盖，不依赖 `~/.ssh/config` 里的别名
- 托盘模式：托盘菜单「退出」即停止服务；控制台模式：关闭窗口即停止

## 目录结构

```
npu_dashboard.py     主程序（服务 + 内嵌页面）
import_devices.py    Excel / CSV 批量导入（密码仅用于首次配置公钥）
dashboard_import_ui.py / dashboard_import.js / dashboard_import.css  网页导入扩展
requirements-import.txt  导入工具的可选依赖
tests/               单元测试（npu-smi 解析、设备导入、导入 HTTP 接口）
启动面板.bat          启动器（双击运行，自动定位同目录脚本）
install.ps1          一键安装脚本（建桌面快捷方式）
devices.json         本地设备清单 / 设置（运行时生成，不提交；批量导入时先备份为 devices.json.<时间戳>.bak）
LICENSE              许可证
```

## 测试

```powershell
python -m unittest discover -s tests -v
```

覆盖 npu-smi 表格解析（A3 双 die / A2 单 die / A5 四列）、设备清单读写、批量导入的 HTTP 接口与凭据不外泄等回归项。

> Windows 上 `tests/test_device_import.py::test_default_import_persists_only_successful_devices` 会因临时目录的 8.3 短路径（`L00800~1` vs `l00800873`）断言失败，属已知环境问题，与功能无关。

## 说明

- 本工具面向内网 NPU 巡检场景，默认设备清单里的 IP 为示例，请替换成你自己的机器
- 巡检仅供只读观测；设备接入支持配置 SSH 公钥，不提供停止、删除容器等业务运维操作
- 芯片型号与算力来自 `npu-smi`；老驱动不支持 `-c 0` 时会自动降级到 `soc` / 整机型号 / HBM 推断，磁贴悬停里能看到这一台用的是哪条依据
- 面板只监听本机 `127.0.0.1`，请勿把端口映射到公网

## 许可证

MIT License，见 [LICENSE](LICENSE)。可自由使用、复制、修改、分发。
