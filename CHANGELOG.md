# Changelog

All notable changes to **NPUDash (`npudash`)** will be documented in this file.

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
