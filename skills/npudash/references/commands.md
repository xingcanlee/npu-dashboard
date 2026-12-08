# `npudash` Command & Schema Reference

## JSON Output Envelope

All commands with `--json` emit a single JSON object to `stdout` (logs/hints go to `stderr`):

```json
{
  "ok": true,
  "data": { ... }
}
```

On failure (non-zero exit code):

```json
{
  "ok": false,
  "error": {
    "code": "auth | key | hostkey | network | timeout | remote | validation | not_found | daemon | internal",
    "message": "Human-readable description",
    "hint": "Actionable next step"
  }
}
```

## Subcommands

### Install, Update, Daemon & Web UI
- `npudash install [--providers agents,antigravity,...] [--project] [--skip-bin] [--no-path] [--start] [--port 47821] [--yes] [--json]` — One-stop install of `npudash` binary, User PATH entry, and Agent Skills.
- `npudash uninstall [--purge-config] [--project] [--json]` — Stop daemon, remove User PATH entry, remove binary and managed Agent Skills.
- `npudash update [--repo xingcanlee/npu-dashboard] [--proxy auto|system|direct] [--check] [--json]` — Self-update binary (SHA256 verified) and sync installed Skills.
- `npudash start [--port 47821] [--json]` — Start background daemon (idempotent).
- `npudash stop [--json]` — Gracefully stop the background daemon.
- `npudash status [--json]` — Show daemon PID, listen address, version, and uptime.
- `npudash open [--page overview|idle|batch|settings] [--port 47821] [--no-browser] [--json]` — Ensure daemon is running and open the local Web console.

### Cluster Inspection & Idle Ranking
- `npudash ls [--idle] [--group <g>] [--series <s >] [--state online|warning|offline] [--refresh] [--json]`
- `npudash show <device-id-or-name-or-host> [--refresh] [--json]`
- `npudash free [--cards <n>] [--series A2|A3|A5] [--group <g>] [--refresh] [--json]`
- `npudash idle [--hours 168] [--series <s >] [--group <g>] [--json]`
- `npudash refresh [<device>] [--json]`

### Devices & OpenSSH Import
- `npudash device add --host <ip> [--name <n>] [--port 22] [--user root] [--group <g>] [--key <path>] [--notes <txt>] [--disabled] [--verify] [--json]`
- `npudash device rm <device> [--json]`
- `npudash device enable <device>` / `npudash device disable <device>`
- `npudash device import-ssh [--config <path>] [--alias <a1,a2>] [--verify] [--dry-run] [--json]`

### Web Drafts (Zero-Exposure Batch Setup)
- `npudash draft list [--json]`
- `npudash draft show <draft-id> [--json]` (sanitized: `hasPassword` boolean only)
- `npudash draft apply <draft-id> [--dry-run] [--no-auth] [--delete-after] [--concurrency 12] [--json]`
- `npudash draft rm <draft-id> [--json]`

### SSH Keys & Authentication
- `npudash key ls [--json]`
- `npudash key create [--name id_ed25519_npudash] [--comment npudash] [--json]`
- `npudash auth verify <device | --all> [--json]`
- `npudash auth setup <device> [--key <path>] [--password-stdin] [--json]`
- `npudash auth reset-hostkey <device> --yes [--json]`

### Settings, Activity & Skills
- `npudash settings get [--json]`
- `npudash settings set [--port 47821] [--refresh-seconds 30] [--concurrency 16] [--my-keywords "alice,bob"] [--theme auto|light|dark] [--default-key <path>] [--update-proxy auto|system|direct] [--json]`
- `npudash activity [--limit 50] [--json]`
- `npudash skill install [--target agents|claude|codex|cursor|antigravity|project] [--dir <path>] [--force] [--json]`
- `npudash skill status [--target ...] [--dir <path>] [--all] [--json]`
- `npudash skill uninstall [--target ...] [--dir <path>] [--force] [--json]`
- `npudash skill show`

## `errorKind` Remediation Guide
- `auth`: Existing keys rejected. Use `npudash auth setup <device>` (interactive) or a staged Web batch draft.
- `key`: Local private key missing, unreadable, or passphrase-protected. Check `npudash key ls --json` or generate a passphrase-less key with `npudash key create`.
- `hostkey`: Remote host key changed vs stored fingerprint. **Do not auto-reset.** Confirm with user first, then run `npudash auth reset-hostkey <device> --yes`.
- `network` / `timeout`: TCP/SSH unreachable. Check host IP, port, VPN, or firewall.

## Native OpenSSH Usage (PowerShell Example)

`npudash auth verify`, `npudash auth setup`, and `npudash draft apply` automatically sync each verified host key into `~/.ssh/known_hosts`. When running custom remote commands with native `ssh`, read connection metadata from `npudash show <device> --json` and connect directly with `StrictHostKeyChecking=yes`:

```powershell
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$device = '199.203.1.4'
$remoteCmd = 'hostname'

$show = npudash show $device --json | ConvertFrom-Json
if (-not $show.ok) {
    throw "npudash show failed: $($show.error.message)"
}

$dev = $show.data.device
$hostAddr = [string]$dev.host
$port = if ($dev.PSObject.Properties['port'] -and $dev.port) { [int]$dev.port } else { 22 }
$user = [string]$dev.username
$keyPath = ''
if ($dev.PSObject.Properties['key_path'] -and $dev.key_path) {
    $keyPath = [string]$dev.key_path
} elseif ($show.data.PSObject.Properties['key'] -and $show.data.key -and $show.data.key.PSObject.Properties['path'] -and $show.data.key.path) {
    $keyPath = [string]$show.data.key.path
}

# If the device has not been verified recently (or ~/.ssh/known_hosts lacks it), sync first:
if (-not ($dev.PSObject.Properties['host_key_fingerprint'] -and $dev.host_key_fingerprint)) {
    $verify = npudash auth verify $device --json | ConvertFrom-Json
    if (-not $verify.ok) { throw "npudash auth verify failed: $($verify.error.message)" }
}

$sshArgs = @('-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-p', "$port")
if (-not [string]::IsNullOrWhiteSpace($keyPath)) {
    $sshArgs += @('-o', 'IdentitiesOnly=yes', '-i', $keyPath)
}
$sshArgs += @("${user}@${hostAddr}", $remoteCmd)

& ssh @sshArgs
if ($LASTEXITCODE -ne 0) {
    throw "ssh exited with code $LASTEXITCODE"
}
```

If `ssh` still reports `No ... host key is known` (for example, the device was verified on an older version of `npudash`), run `npudash auth verify <device> --json` once to populate `~/.ssh/known_hosts` and retry.
