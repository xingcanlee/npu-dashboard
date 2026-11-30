# Changelog

All notable changes to **NPUDash (`npudash`)** will be documented in this file.

## [v2.0.0] - 2026-11-30

### 新特性
- **Go 单文件架构**：将原先的 Python 脚本重写为 Go 单文件二进制，内嵌 CLI、后台守护进程、Web 控制台静态资源以及 `agentskills.io` Agent Skill。
- **CLI 与 `--json` 契约**：提供 `npudash ls / free / idle / show / refresh / device / draft / key / auth / skill / open / start / stop / status`，统一 `--json` 输出并支持 `install` / `uninstall` / `update`。
- **自适应后台守护进程**：本地 HTTP + SSE 实时推送，活跃时按 `30s` 巡检，无网页/CLI 活动超过 `15 分钟` 自动降频至 `1 小时`（可调或暂停），再次访问即时唤醒刷新。
- **开箱即用 SSH 免密与批量接入**：支持导入 `~/.ssh/config`（保留跳板机与私钥配置）、一键生成 Ed25519 密钥、网页多行文本批量自动部署公钥与 HostKey 指纹校验；仅本机 `0600` 暂存，部署成功后自动清除临时密码。
- **连续空闲排行与我的占用归属**：持久化记录各节点空闲起止时间与 7 天空闲占比，「我的占用」不打断连续空闲计时。
- **版本检查与在线自更新**：支持在「活动与设置」配置更新策略（自动检查并提示 / 空闲时自动更新 / 仅手动检查）、弹出查看 GitHub Release 更新说明，并支持网页一键下载、SHA-256 校验、自动同步 Agent Skill 与后台服务平滑重启。
