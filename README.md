# NPUDash (`npudash`)

一款面向开发者的昇腾 NPU 集群监控与找卡工具，打包为单个可执行文件，内置命令行工具、后台巡检服务、Web 控制台以及 Agent Skill。

它通过本机 OpenSSH 只读连接集群机器，自动采集 `npu-smi` 卡状态、容器与进程归属以及主机负载，并在后台持续记录各节点的连续空闲时长。日常可以通过 Web 界面直观查看集群状态，也可以直接用命令行（支持 `--json`）或接入 AI Agent 快速找空卡、排查占卡进程。

---

## 核心特性

- **只读巡检与容器归属**：基于本机 OpenSSH 采集 `npu-smi`、HBM 显存、Docker / containerd / Kubernetes 容器及进程归属，按关键词标记「我的占用」。
- **连续空闲排行**：后台持久化记录节点空闲起止时间（重启不丢、「我的占用」不打断统计），支持 7 天窗口空闲占比与连续空闲排行。
- **开箱即用的 SSH 免密配置**：支持直接导入 `~/.ssh/config`（保留跳板机与私钥）、一键生成 Ed25519 密钥、通过网页多行文本批量自动部署 `authorized_keys`（本地 `0600` 草稿，配置成功后自动清除临时密码）以及 HostKey 指纹校验；日常直接运行 `npudash open --page batch` 在网页完成配置即可。
- **自适应后台巡检**：活跃时按 `30s` 巡检，切走/关闭网页或无 CLI 调用超过 `15 分钟` 自动降频至 `1 小时`（支持下拉调整或暂停），再次使用时立即唤醒并刷新。
- **单二进制 + 版本自更新 + Agent Skill**：Go 编译单文件内嵌 Web 控制台与 `agentskills.io` Skill，原生支持 `--json` 输出；支持在设置页配置更新策略（自动检查并提示 / 空闲时自动更新 / 仅手动检查）并弹窗查看 Release 说明、一键升级重启。

---

## 界面预览

### 运行态势（浅色 / 深色）

<p align="center">
  <img src="docs/screenshots/overview-light.png" alt="运行态势 - 浅色" width="49%" />
  <img src="docs/screenshots/overview-dark.png" alt="运行态势 - 深色" width="49%" />
</p>

### 连续空闲排行 &nbsp;/&nbsp; 网页多行批量导入

<p align="center">
  <img src="docs/screenshots/idle-ranking.png" alt="连续空闲排行" width="49%" />
  <img src="docs/screenshots/batch-import.png" alt="网页多行批量导入与实时解析预览" width="49%" />
</p>

<details>
<summary>自适应后台巡检设置（活跃 30s ↔ 空闲降频 1h / 暂停 / 不降频）</summary>
<br />
<p align="center">
  <img src="docs/screenshots/settings.png" alt="活动与自适应巡检设置" width="820" />
</p>
</details>

---

## 安装

发布到 GitHub Releases 后无需本地 Go 环境；按当前环境任选一种方式：

```powershell
# 1. Node / pnpm（推荐）
pnpm dlx github:xingcanlee/npu-dashboard install --yes

# 2. npx（新版 npm 默认禁用 git 来源，需显式加 --allow-git=all）
npx --yes --allow-git=all github:xingcanlee/npu-dashboard install --yes

# 3. Windows PowerShell（默认静默 --yes，可通过 $env:NPUDASH_INSTALL_ARGS='--start' 传参）
irm https://raw.githubusercontent.com/xingcanlee/npu-dashboard/main/scripts/install.ps1 | iex
```

```bash
# 4. Linux / macOS（默认静默 --yes，可通过 NPUDASH_INSTALL_ARGS='--start' 传参）
curl -fsSL https://raw.githubusercontent.com/xingcanlee/npu-dashboard/main/scripts/install.sh | sh
```

**源码构建（需 Go 1.27+、Node.js 18+、`pnpm`）：**

```powershell
# Windows
.\build.ps1 check       # tsc + vite build + go test + go vet + bin/npudash.exe
.\build.ps1 install     # 安装到 %LOCALAPPDATA%\npudash\bin 并同步 Agent Skill
```

```bash
# Linux / macOS
pnpm --dir web install --frozen-lockfile && pnpm --dir web build
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o ./bin/npudash ./cmd/npudash
./bin/npudash install --yes
```

**升级与卸载（除 CLI 外，也可在网页「活动与设置 → 版本与更新」设置自动更新并弹窗查看更新说明）：**

```powershell
npudash update                      # 同步更新二进制与已装 Skill（自动停启 daemon）
npudash uninstall                   # 清理二进制、PATH 与 Skill（保留配置）
npudash uninstall --purge-config    # 连同配置、历史记录与草稿一并清空
```

---

## AI Agent Skill 集成

二进制内嵌 [`skills/npudash`](skills/npudash/SKILL.md)（兼容 `agentskills.io` 规范），执行 `npudash install --yes` 会自动探测并同步到本机已有客户端：

```powershell
npudash skill install --target <agents|antigravity|claude|codex|cursor|project>
npudash skill status --all --json
```

**典型 Agent 调用方式与示例：**
- *“找 4 张连续空闲最久的 Ascend A3 卡”* → `npudash free --cards 4 --series A3 --json` / `npudash idle --hours 168 --json`
- *“查下 10.0.1.12 现在是谁的容器占卡”* → `npudash show 10.0.1.12 --json`
- *“导入 ~/.ssh/config 主机并验证免密登录”* → `npudash device import-ssh --verify --json`
- *“把这批新机器批量接入并配置免密”* → Agent 自动打开 `npudash open --page batch` 引导网页录入暂存，再用 `npudash draft apply <id> --json` 自动部署公钥并清除临时密码

**Agent 运行约定**：始终传 `--json` 并校验 `"ok": true`；默认读 daemon 缓存，仅按需传 `--refresh`；严禁读取 `<configDir>/drafts/*.json` 或在对话中索取明文密码。

---

## CLI 命令速查

| 分类 | 命令 | 说明 |
|---|---|---|
| **Daemon** | `npudash start [--port 47821]` / `stop` / `status --json` | 幂等启停守护进程、查看调度模式与健康状态 |
| **Web UI** | `npudash open [--page overview\|idle\|batch\|settings]` | 自动拉起 daemon 并打开本地控制台 |
| **巡检找卡** | `npudash ls --json` / `free --cards N --series A2\|A3` | 列出节点算力、离线告警与可用空卡 |
| **空闲/详情** | `npudash idle --hours 168` / `show <dev>` / `refresh` | 连续空闲排行、单机芯片/进程/容器详情、全量刷新 |
| **设备/免密** | `npudash device add\|rm\|enable\|disable\|import-ssh` | 增删改启停设备或导入 `~/.ssh/config` |
| **密钥/认证** | `npudash key ls\|create` / `auth verify\|setup\|reset-hostkey` | 本地密钥管理、免密校验与 HostKey 重置 |
| **暂存草稿** | `npudash draft list` / `show <id>` / `apply <id>` | 查看草稿摘要（不含密码）并批量部署公钥 |

---

## 运行机制与环境变量

- **自适应巡检调度**：后台根据使用活跃度在活跃与空闲模式间自动切换（可在 Web 设置页下拉配置），切走/关闭网页或无 CLI 调用超阈值后自动降频，回到页面或执行 CLI 命令时立即切回活跃频率并按需刷新：
  - `refreshSeconds`：活跃巡检间隔（默认 `30s`，可选 `15s` ~ `10m`）
  - `idleAfterMinutes`：长时间未用判定（默认 `15m`，可选 `5m` / `15m` / `30m` / `1h`）
  - `idleRefreshSeconds`：空闲巡检策略（默认 `3600s` 即 `1h`，支持 `15m`~`6h`、`-1` 暂停巡检、`-2` 不降频）
- **端口与配置**：监听优先级 `--port` > `NPUDASH_PORT` > `settings.port` > `47821`；默认配置目录 `%APPDATA%\NPU Console\`（Linux/macOS `~/.config/NPU Console/`），可通过 `NPUDASH_CONFIG` 覆盖。
- **分发环境变量**：`NPUDASH_REPO`（默认 `xingcanlee/npu-dashboard`）、`NPUDASH_RELEASE_BASE`（内网 Release 镜像 URL）、`NPUDASH_FORCE_DOWNLOAD=1`、`GITHUB_TOKEN`。

---

## 目录结构

```text
.
├── cmd/
│   └── npudash/            # CLI 唯一入口
├── bin/
│   └── npudash.mjs         # Node 引导器（供 npx / pnpm dlx）
├── scripts/
│   ├── install.ps1         # Windows PowerShell 一键安装脚本
│   └── install.sh          # Linux / macOS 一键安装脚本
├── .github/
│   ├── release.yml         # GitHub Release 自动分类兜底规则
│   └── workflows/
│       └── release.yml     # 多平台交叉编译与 GitHub Release 发布
├── CHANGELOG.md            # 版本更新说明（Release 时自动抽取写入 Body）
├── docs/
│   ├── architecture.md     # 架构分层与安全边界说明
│   └── screenshots/        # README 界面预览截图
├── skills/
│   └── npudash/            # 内嵌 Agent Skill（SKILL.md + references/commands.md）
├── web/                    # React 19 + TypeScript + Vite + Tailwind CSS v4 + Base UI
└── internal/
    ├── model/              # 领域模型与巡检常量
    ├── config/             # 配置持久化、校验与原子备份
    ├── sshkey/             # 本地 SSH 密钥扫描、生成与公钥提取
    ├── openssh/            # ~/.ssh/config 解析与系统 OpenSSH 封装
    ├── remote/             # SSH 命令执行、HostKey 指纹校验与 authorized_keys 写入
    ├── npu/                # npu-smi / docker / crictl / df 纯函数解析
    ├── probe/              # 单机系统与 NPU 巡检编排
    ├── idle/               # 连续空闲状态持久化与窗口空闲排行
    ├── console/            # 核心业务编排层
    ├── batch/              # 批量录入校验、并发部署 SSH 公钥并清除临时密码
    ├── draft/              # 0600 本地草稿存储（对外不暴露密码字段）
    ├── daemon/             # 127.0.0.1 HTTP API、SSE 与自适应巡检调度器
    ├── cli/                # Cobra 子命令、install/update/uninstall 与 --json 输出
    ├── updater/            # GitHub Release 查询、SHA-256 校验、自更新与 Skill 同步
    ├── skillinstall/       # 内嵌 Skill 安装与多客户端同步
    └── web/                # go:embed 内嵌前端构建产物
```

---

## 致谢（Acknowledgements）

本项目的集群巡检模型、`idle-state` / `idle-history` 连续空闲持久化、「我的占用」不打断空闲统计以及 `npu-smi` 与容器归属识别逻辑，参考并演进自 GitCode 开源项目：**[VROOML/npu-dashboard](https://gitcode.com/VROOML/npu-dashboard)**。v2.0.0 在此基础上重构为 Go 单二进制架构，并扩展了自适应空闲降频调度、Web 控制台、批量配置 SSH 免密与 Agent Skill 支持。

## License

[MIT](LICENSE)
