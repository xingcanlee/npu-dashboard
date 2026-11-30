$ErrorActionPreference = 'Stop'

$repo = if ($env:NPUDASH_REPO) { $env:NPUDASH_REPO } else { 'xingcanlee/npu-dashboard' }
$base = if ($env:NPUDASH_RELEASE_BASE) { $env:NPUDASH_RELEASE_BASE } else { "https://github.com/$repo/releases/latest/download" }
$arch = if ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq 'Arm64') { 'arm64' } else { 'amd64' }
$asset = "npudash_windows_${arch}.zip"

$binDir = Join-Path $env:LOCALAPPDATA 'npudash\bin'
New-Item -ItemType Directory -Path $binDir -Force | Out-Null
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("npudash-inst-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp -Force | Out-Null

try {
    $zipPath = Join-Path $tmp $asset
    $headers = @{ 'User-Agent' = 'npudash-installer' }
    if ($env:GITHUB_TOKEN) { $headers['Authorization'] = "Bearer $($env:GITHUB_TOKEN)" }
    Invoke-WebRequest -Uri "$base/$asset" -OutFile $zipPath -Headers $headers -UseBasicParsing
    Expand-Archive -LiteralPath $zipPath -DestinationPath $tmp -Force

    $dest = Join-Path $binDir 'npudash.exe'
    $oldDest = "$dest.old.exe"
    Remove-Item -LiteralPath $oldDest -Force -ErrorAction SilentlyContinue
    $wasRunning = $false
    if (Test-Path -LiteralPath $dest) {
        try {
            $statusJson = & $dest status --json 2>$null
            if ($statusJson -and ($statusJson | ConvertFrom-Json).data.running) {
                $wasRunning = $true
            }
        } catch {
            # Ignore status probe errors during upgrade.
        }
        try { & $dest stop 2>$null | Out-Null } catch {}
        try {
            Move-Item -LiteralPath $dest -Destination $oldDest -Force
        } catch {
            Start-Sleep -Milliseconds 300
            Move-Item -LiteralPath $dest -Destination $oldDest -Force
        }
    }

    Copy-Item -LiteralPath (Join-Path $tmp 'npudash.exe') -Destination $dest -Force
    Remove-Item -LiteralPath $oldDest -Force -ErrorAction SilentlyContinue
    if ($wasRunning -and ($args -notcontains '--start')) {
        & $dest install --start @args
    } else {
        & $dest install @args
    }
} finally {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $tmp
}
