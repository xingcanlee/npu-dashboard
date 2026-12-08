# Changelog

All notable changes to **NPUDash (`npudash`)** will be documented in this file.

## [v2.2.1] - 2026-12-08

### 系统 `known_hosts` 自动同步与 Agent Skill 优化
- **验证成功后自动同步系统 `~/.ssh/known_hosts`**：执行 `npudash auth setup`、`auth verify`、`draft apply` 或 `device add --verify` 时，自动将握手核验通过的主机公钥按 OpenSSH 标准格式（支持默认 22 端口、`[host]:port` 非默认端口及同主机多算法共存，写入无 BOM UTF-8、线程安全且并发可重入）同步至 `~/.ssh/known_hosts`，让本机或 Agent 直接调用 `ssh -o BatchMode=yes -o StrictHostKeyChecking=yes` 即可免交互登录；支持识别 `|1|...` 哈希条目，并在同主机同算法出现不同公钥冲突时拒绝静默覆盖、记入审计日志。
- **重置指纹时同步清理系统记录**：执行 `npudash auth reset-hostkey <device> --yes` 时，除清除 NPUDash 本地指纹外同步移除 `~/.ssh/known_hosts` 中对应主机记录（兼容逗号分隔多主机行与哈希条目）。
- **完善 Agent Skill 工具选择与 OpenSSH 指引**：更新 `SKILL.md` 与 `references/commands.md`，明确设备状态查看用 `npudash show <device> --json`、免密与信任同步用 `npudash auth verify <device> --json`、仅在执行自定义远端命令时调用原生 `ssh`（直接启用严格主机校验，无需繁琐的临时 `known_hosts` 脚手架）。

## [v2.2.0] - 2026-11-30

### 新增更新代理配置与 Windows 系统代理支持
- **「设置」新增代理配置下拉框**：支持 **自动（默认）**、**使用系统代理**、**不使用代理** 三种模式；其中「自动」优先遵守环境变量代理（`HTTP_PROXY` / `HTTPS_PROXY`）与 `NO_PROXY`，环境变量未指定代理规则时自动读取当前 Windows 用户的系统代理（支持 `ProxyServer` / `ProxyOverride` 绕过规则及 PAC / WPAD），系统也未配置时直连。
- **全更新链路共用并实时生效**：检查版本、下载更新包与下载 `checksums.txt` 校验文件共用同一套代理配置，保存设置后下次检查立即生效（无需重启后台），并在设置页「版本与更新」、更新弹窗及 CLI 输出中显示本次实际连接方式（环境变量代理 / 系统代理 / 直连，且对代理凭据脱敏）。
- **新增 CLI 代理参数**：支持 `npudash settings set --update-proxy <auto|system|direct>` 持久化配置与 `npudash update --proxy <auto|system|direct>` 临时覆盖，并在 `--json` 输出中返回 `proxyMode`、`proxyRoute` 与 `proxyUrl`。

## [v2.1.0] - 2026-11-30

### 性能优化与体验升级（面向 60+ 节点集群）
- **全链路 goroutine 并发化与并发度可配置**：新增 `maxConcurrency` 设置（默认 `16`，支持 `1–64`，可在 Web「设置」页或 `npudash settings set --concurrency` 调整）；全量巡检、批量巡检/验证默认并发提升至 `16`，批量草稿导入默认并发提升至 `12`，`OpenSSH` 扫描 (`ssh -G`) 与导入验证并发 `8`，`npudash auth verify --all` 改为并发执行；导入阶段直接复用扫描结果，避免每台重复 `ssh -G`。
- **单机巡检合并往返与 SSH 长连接复用**：单次远端巡检脚本直接基于 `npu-smi info` 进程列表附带采集 `/proc/$pid/cgroup`，消除此前对同一批进程重复执行两次 cgroup 命令的冗余；新增 `remote.Pool` 对私钥直连设备复用 `*ssh.Client`（空闲 3 分钟自动回收，断连自动重连重试），直连拨号超时优化至 `8s`。
- **私钥解析缓存与批量验证优化**：`sshkey` 按文件大小与修改时间缓存私钥解析与 `ssh.Signer`；多私钥验证改为单次 SSH 握手批量尝试（每批最多 4 把），批量导入带密码行仅对目标私钥做 1 次握手，失败即转入密码安装公钥；单台设备操作不再全量扫描 `~/.ssh`。
- **批处理合并落盘与并发 ID 去重**：全量巡检、批量导入草稿、`OpenSSH` 导入和批量设备操作期间改为内存聚合更新，批次结束后统一原子写盘 1 次（`npu-console.json` 与 `idle-state.json`），大幅减少 Windows NTFS 同步落盘锁竞争；使用原子单调序列修复高频并发生成设备/事件 ID 的碰撞问题。
- **巡检增量 SSE 推送与实时进度**：全量巡检期间后台每 `300ms` 节流推送 `devices_progress` 事件，前端页面实时增量更新已完成的设备状态并在顶栏展示 `巡检中 x/y` 进度，不再等待慢节点/离线超时节点拖住整页刷新。
- **文档视觉完善**：使用 2x HiDPI 重新生成 README 预览截图。

## [v2.0.1] - 2026-11-30

### 问题修复与体验优化
- **修复 Windows `npudash uninstall` 残留可执行文件的问题**：卸载自身时先原子重命名移出安装目录并立即清理 `%LOCALAPPDATA%\npudash`，再使用独立 `cmd.exe` 命令行完成延时删除，消除残留。
- **加固三端安装入口与 SHA-256 校验**：`bin/npudash.mjs`、`scripts/install.ps1`、`scripts/install.sh` 均增加下载压缩包与 `checksums.txt` 的 SHA-256 校验；`npudash.mjs` 在执行 `install` 时自动停止旧后台并刷新二进制而非跳过旧版本。
- **修复一键脚本交互阻塞与 `npx` 安装说明**：`install.ps1` / `install.sh` 未传参时默认传入 `--yes`（支持 `NPUDASH_INSTALL_ARGS` 覆盖），避免 `irm ... | iex` / `curl | sh` 阻塞等待输入；README 补充新版 `npx` 所需的 `--allow-git=all` 参数说明。
- **完善安装 PATH 提示与 Skill 全量状态检查**：`npudash install` 区分 `inCurrentPath` 与 `inPath` 并提示当前终端刷新命令；新增 `npudash skill status --all [--json]` 一次汇总全部客户端 Skill 状态。

## [v2.0.0] - 2026-11-30

### 新特性
- **Go 单文件架构**：将原先的 Python 脚本重写为 Go 单文件二进制，内嵌 CLI、后台守护进程、Web 控制台静态资源以及 `agentskills.io` Agent Skill。
- **CLI 与 `--json` 契约**：提供 `npudash ls / free / idle / show / refresh / device / draft / key / auth / skill / open / start / stop / status`，统一 `--json` 输出并支持 `install` / `uninstall` / `update`。
- **自适应后台守护进程**：本地 HTTP + SSE 实时推送，活跃时按 `30s` 巡检，无网页/CLI 活动超过 `15 分钟` 自动降频至 `1 小时`（可调或暂停），再次访问即时唤醒刷新。
- **开箱即用 SSH 免密与批量接入**：支持导入 `~/.ssh/config`（保留跳板机与私钥配置）、一键生成 Ed25519 密钥、网页多行文本批量自动部署公钥与 HostKey 指纹校验；仅本机 `0600` 暂存，部署成功后自动清除临时密码。
- **连续空闲排行与我的占用归属**：持久化记录各节点空闲起止时间与 7 天空闲占比，「我的占用」不打断连续空闲计时。
- **版本检查与在线自更新**：支持在「活动与设置」配置更新策略（自动检查并提示 / 空闲时自动更新 / 仅手动检查）、弹出查看 GitHub Release 更新说明，并支持网页一键下载、SHA-256 校验、自动同步 Agent Skill 与后台服务平滑重启。
