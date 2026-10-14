# ============================================================
#  NPU Dashboard (read-only) - one-click installer for Windows
#  Usage:  powershell -ExecutionPolicy Bypass -File .\install.ps1
#  What it does:
#    1) checks Python 3 and ssh
#    2) creates a desktop shortcut to the launcher
# ============================================================
$ErrorActionPreference = "Stop"

$dir = Split-Path -Parent $MyInvocation.MyCommand.Path
$script = Join-Path $dir "npu_dashboard.py"

if (-not (Test-Path $script)) {
    Write-Host "[ERROR] npu_dashboard.py not found next to this script." -ForegroundColor Red
    exit 1
}

# --- locate python 3 ---
$pyExe = $null
$pyPrefix = @()
if (Get-Command py -ErrorAction SilentlyContinue) {
    $pyExe = "py"; $pyPrefix = @("-3")
} elseif (Get-Command python -ErrorAction SilentlyContinue) {
    $pyExe = "python"
} elseif (Get-Command python3 -ErrorAction SilentlyContinue) {
    $pyExe = "python3"
}
if (-not $pyExe) {
    Write-Host "[ERROR] Python 3 not found." -ForegroundColor Red
    Write-Host "        Install it from https://www.python.org/downloads/windows/" -ForegroundColor Yellow
    Write-Host "        and tick 'Add python.exe to PATH' during setup." -ForegroundColor Yellow
    exit 1
}
try {
    $ver = (& $pyExe @pyPrefix --version 2>&1) -join " "
    Write-Host "[OK] Python: $pyExe $ver" -ForegroundColor Green
} catch {
    Write-Host "[ERROR] Failed to run '$pyExe $($pyPrefix -join ' ')'." -ForegroundColor Red
    exit 1
}

# --- check ssh (OpenSSH client) ---
if (-not (Get-Command ssh -ErrorAction SilentlyContinue)) {
    Write-Host "[WARN] 'ssh' not found. Enable the OpenSSH Client optional feature:" -ForegroundColor Yellow
    Write-Host "       Settings > Apps > Optional features > Add a feature > OpenSSH Client" -ForegroundColor Yellow
}

# --- find the launcher (*.bat) in this folder ---
$launch = (Get-ChildItem -Path $dir -Filter *.bat -File | Select-Object -First 1)
if (-not $launch) {
    Write-Host "[ERROR] No launcher (*.bat) found in this folder." -ForegroundColor Red
    exit 1
}

# --- create desktop shortcut ---
try {
    $desktop = [Environment]::GetFolderPath("Desktop")
    $lnk = Join-Path $desktop "NPU-Dashboard.lnk"
    $ws = New-Object -ComObject WScript.Shell
    $sc = $ws.CreateShortcut($lnk)
    $sc.TargetPath = $launch.FullName
    $sc.WorkingDirectory = $dir
    $sc.Description = "NPU Dashboard (read-only)"
    $sc.Save()
    Write-Host "[OK] Desktop shortcut created: $lnk" -ForegroundColor Green
} catch {
    Write-Host "[WARN] Could not create desktop shortcut: $_" -ForegroundColor Yellow
}

Write-Host ""
Write-Host "Done. Double-click 'NPU-Dashboard' on your Desktop to start." -ForegroundColor Cyan
Write-Host "Panel URL: http://127.0.0.1:8765/" -ForegroundColor Cyan
Write-Host "First run: open Device manager in the page to set your SSH user/private key and add machines." -ForegroundColor Cyan
