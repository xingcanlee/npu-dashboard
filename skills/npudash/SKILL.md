---
name: npudash
description: Inspect Ascend NPU clusters, find free or longest-idle NPU cards, diagnose occupied processes/containers, and safely onboard servers or configure passwordless SSH using the `npudash` CLI. Use whenever the user asks about NPU availability, free cards, idle rankings, server status, adding NPU machines, or setting up SSH passwordless login for NPU hosts.
license: MIT
metadata:
  author: npu-dashboard
  version: "2.2.1"
---

# NPUDash (`npudash`)

Use `npudash` with `--json` for deterministic machine-readable output. The background daemon keeps device status and continuous idle durations cached locally so queries return immediately.

## Core Conventions

1. **Always pass `--json`** when parsing results, and check `"ok": true` before reading `"data"`.
2. **Choose the right tool first**:
   - Inspect device status (chips, HBM, processes, containers, disks): use `npudash show <device> --json` (and `npudash ls --json` / `free --json` / `idle --json` for cluster queries).
   - Verify passwordless SSH login & record host key fingerprint: use `npudash auth verify <device> --json`.
   - Use native OpenSSH (`ssh`) **only** when the task requires running custom remote commands that `npudash` does not directly provide.
3. **Use cached state first**: run `npudash ls --json`, `npudash free --json`, or `npudash idle --json`. Only pass `--refresh` (or run `npudash refresh`) when the user asks for real-time numbers or cache timestamps look stale.
4. **Open Web UI when requested**: run `npudash open` (or `npudash open --page batch|idle|overview|settings`) to launch the local browser console.
5. **Never prompt for plaintext passwords in chat** and **never read credential files or draft JSON files**.

---

## Common Workflows

### 1. Cluster Overview & Finding Free Cards
- Full cluster status:
  ```bash
  npudash ls --json
  ```
- Find machines with at least `N` idle cards (optionally filter by series `A2`/`A3`/`A5` or group):
  ```bash
  npudash free --cards 2 --series A2 --json
  ```
- Continuous idle ranking (default 7 days / 168h; own processes matching `myKeywords` do not interrupt continuous idle):
  ```bash
  npudash idle --hours 168 --json
  ```
- Inspect single device details (chips, HBM, temp, power, processes, containers, disks):
  ```bash
  npudash show <name-or-id> --json
  ```

### 2. Onboarding from Existing OpenSSH Config (`~/.ssh/config`)
1. Discover & import (or verify) hosts without touching passwords:
   ```bash
   npudash device import-ssh --verify --json
   ```
   Or preview first with `--dry-run`.

### 3. Safe Batch Onboarding (Web Batch Input & Staged Drafts)

1. Open the Web batch onboarding page (`批量导入`) for the user:
   ```bash
   npudash open --page batch
   ```
2. Ask the user to paste multi-line comma/Tab-separated hosts in the text editor (or switch to the table editor) and click **"保存暂存"** in the browser.
3. List and inspect sanitized staged drafts (returns metadata & `hasPassword` boolean only; passwords are never exposed):
   ```bash
   npudash draft list --json
   npudash draft show <draft-id> --json
   ```
4. Confirm with the user, then apply (automatically verifies existing keys, installs keys using one-time passwords, and wipes succeeded passwords):
   ```bash
   npudash draft apply <draft-id> --json
   ```
   If any rows fail, report the per-row `error`, `errorKind`, and `hint` so the user can fix only those rows in the Web UI and re-run `npudash draft apply <draft-id> --json`.

### 4. Single-Device SSH Verification & Troubleshooting
- Verify passwordless login and record host key fingerprint:
  ```bash
  npudash auth verify <name-or-id> --json
  ```
- If verification fails with `errorKind: "auth"` or `"key"` and the user wants to set up one machine interactively, guide the user to run `npudash auth setup <name-or-id>` in their terminal (hidden TTY prompt) or open the Web UI (`npudash open --page overview`).

### 5. Running Custom Remote Commands via Native OpenSSH

When a task requires custom remote commands beyond `npudash show` / `npudash auth verify`:

1. **Read connection metadata**: Run `npudash show <device> --json`, check `"ok": true`, and read `data.device.host`, `data.device.port`, `data.device.username`, and optional `data.device.key_path` (or `data.key.path`).
2. **Use `~/.ssh/known_hosts` synced by NPUDash**: `npudash auth verify`, `npudash auth setup`, and `npudash draft apply` automatically sync the verified host public key into `~/.ssh/known_hosts`, so you can run `ssh -o BatchMode=yes -o StrictHostKeyChecking=yes` directly.
3. **Sync once if missing**: If `ssh` reports that the host key is not yet in `known_hosts`, run `npudash auth verify <device> --json` first to verify and sync `~/.ssh/known_hosts`, then retry `ssh`.
4. **Stop on host key mismatch**: If a host key mismatch occurs, never disable host key checking or auto-reset; confirm with the user and run `npudash auth reset-hostkey <device> --yes` (which clears both NPUDash and `~/.ssh/known_hosts`), then re-verify.

See [references/commands.md](references/commands.md) for a concise PowerShell example.

---

## Hard Security Guardrails

1. **NEVER read credential files or draft storage**: Do NOT call file-reading or search tools on `<configDir>/drafts/*.json`. Pass only draft IDs to `npudash`.
2. **NEVER ask for plaintext SSH passwords in chat**, and never pass passwords on a command line.
3. **NEVER reset SSH host key fingerprints automatically**: If `errorKind` is `"hostkey"`, report the mismatch warning and ask the user to verify whether the machine was reinstalled or reassigned before running `npudash auth reset-hostkey <device> --yes`.
4. **NEVER disable or bypass OpenSSH host key verification**: Never pass `StrictHostKeyChecking=no` or `UserKnownHostsFile=/dev/null` / `NUL`.

For full CLI flags, JSON response schemas, and error-code remediation, read [references/commands.md](references/commands.md).
