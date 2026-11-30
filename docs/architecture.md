# NPUDash (`npudash`) — 架构与模块说明

状态：CLI + 自适应 Daemon + 内嵌 Web UI + Agent Skill（Go 1.27 + Vite / React / Tailwind CSS v4 / Base UI）

---

## 1. 总体架构

```text
Agent / 用户 ──▶ npudash CLI (--json / table)
                     │  (127.0.0.1:47821 HTTP，自动探测或按需拉起)
                     ▼
              npudash daemon (后台常驻唯一写者)
                ├── internal/console (设备 / 密钥 / 巡检 / 设置 / 空闲统计编排)
                ├── internal/idle    (idle-state.json + idle-history.jsonl 连续空闲追踪)
                ├── internal/draft   (drafts/*.json 0600 暂存，对外不暴露密码字段)
                ├── internal/batch   (批量录入结构、校验与并发部署 SSH 公钥)
                ├── scheduler        (活跃/空闲自适应巡检：活跃 30s ↔ 空闲 1h / 暂停 + 使用即唤醒)
                ├── /api/events      (SSE 实时推送状态、设置与调度模式变更)
                └── internal/web     (go:embed 内嵌前端静态产物)
```

---

## 2. 依赖分层（单向）

- `internal/model`：纯数据结构与常量，无外部业务包依赖。
- `internal/npu`：纯解析函数（`npu-smi` / `docker` / `crictl` / `df`），无 IO。
- `internal/remote` / `internal/openssh` / `internal/sshkey`：OpenSSH 传输、指纹校验与本地密钥发现。
- `internal/probe`：`remote` + `npu` 装配。
- `internal/config` / `internal/idle`：配置持久化与连续空闲追踪。
- `internal/console`：唯一核心服务编排层，无任何 GUI 依赖。
- `internal/batch` / `internal/draft`：批量导入与本地草稿存储层。
- `internal/daemon` / `internal/cli`：后台 HTTP API、自适应调度器与 Cobra 命令行外壳。
- `skills/` + `internal/skillinstall/`：Agent Skill 源文件嵌入与多客户端同步安装器。

---

## 3. 安全边界与资源控制

1. **网络隔离**：Daemon 仅绑定 `127.0.0.1`，校验 `Host`、`Origin` 与 `Sec-Fetch-Site` 防 DNS Rebinding 与跨站 CSRF；本机浏览器可直接打开并收藏 `http://127.0.0.1:47821/`。
2. **凭据隔离**：
   - CLI 不提供明文 `--password` 参数；单机配置免密通过 TTY 无回显输入，批量配置免密通过 Web 暂存草稿。
   - `draft` 对外视图（`ImportDraftSummary` / `ImportDraftDetail` / `DraftRowView`）在类型层面不包含密码字段；批量执行成功后自动清除成功行的临时密码。
   - `SKILL.md` 约束 Agent 严禁读取 `drafts/*.json`，且严禁未经用户确认执行 `auth reset-hostkey --yes`。
3. **自适应节能调度**：
   - 区分主动请求（CLI 查询、页面打开/前台可见心跳、用户交互）与被动同步（`/api/events`、`/api/health`、`GET /api/bootstrap?passive=1`）。
   - 长时间未使用默认降频至 `1 小时`（支持设置页下拉调整为 `15m / 30m / 1h / 2h / 6h / 暂停 / 不降频`），用户回到页面或执行 CLI 命令时立即切回活跃频率并按需刷新。

---

## 4. 验证命令

```powershell
pnpm --dir web exec tsc --noEmit
pnpm --dir web build
go test ./...
go vet ./...
.\build.ps1 check
```
