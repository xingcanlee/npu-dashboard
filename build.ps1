[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('build', 'web', 'test', 'vet', 'check', 'install', 'clean')]
    [string]$Action = 'build',

    [switch]$RebuildWeb
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repoRoot = (Resolve-Path -LiteralPath $PSScriptRoot).Path
$go = Get-Command go.exe -ErrorAction SilentlyContinue
if (-not $go) {
    throw '找不到 Go。请安装 go.mod 要求的 Go 版本，并将 go.exe 加入 PATH。'
}

if ($PSVersionTable.PSVersion.Major -ge 7) {
    $PSNativeCommandUseErrorActionPreference = $true
}

$binDir = Join-Path $repoRoot 'bin'
$outExe = Join-Path $binDir 'npudash.exe'
$webDir = Join-Path $repoRoot 'web'
$webDistIndex = Join-Path $repoRoot 'internal\web\dist\index.html'

function Invoke-Go {
    param([Parameter(Mandatory)][string[]]$Arguments)

    & $go.Source -C $repoRoot @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Go 命令失败（退出码 $LASTEXITCODE）：go $($Arguments -join ' ')"
    }
}

function Require-Pnpm {
    $pnpm = Get-Command pnpm -ErrorAction SilentlyContinue
    if (-not $pnpm) {
        throw '找不到 pnpm。请使用 pnpm 安装与构建前端（禁止使用 npm）。'
    }
    return $pnpm
}

function Set-NormalIntegrityLevel {
    param([Parameter(Mandatory)][string]$Path)

    $icacls = Get-Command icacls.exe -ErrorAction SilentlyContinue
    if (-not $icacls) {
        return
    }
    & $icacls.Source $Path '/setintegritylevel' 'Medium' | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "无法设置应用完整性级别：$Path（退出码 $LASTEXITCODE）。"
    }
}

function Build-Web {
    $pnpm = Require-Pnpm
    if (-not (Test-Path -LiteralPath (Join-Path $webDir 'node_modules'))) {
        & $pnpm.Source --dir $webDir install
        if ($LASTEXITCODE -ne 0) {
            throw "pnpm install 失败（退出码 $LASTEXITCODE）"
        }
    }
    & $pnpm.Source --dir $webDir exec tsc --noEmit
    if ($LASTEXITCODE -ne 0) {
        throw "前端 TypeScript 检查失败（退出码 $LASTEXITCODE）"
    }
    & $pnpm.Source --dir $webDir build
    if ($LASTEXITCODE -ne 0) {
        throw "pnpm build 失败（退出码 $LASTEXITCODE）"
    }
}

function Build-Binary {
    if ($RebuildWeb -or -not (Test-Path -LiteralPath $webDistIndex)) {
        Build-Web
    }
    New-Item -ItemType Directory -Path $binDir -Force | Out-Null
    Invoke-Go @(
        'build'
        '-trimpath'
        '-buildvcs=false'
        '-ldflags=-s -w'
        '-o', $outExe
        './cmd/npudash'
    )
    Set-NormalIntegrityLevel -Path $outExe
}

function Install-Local {
    Build-Binary
    $installDir = Join-Path $env:LOCALAPPDATA 'npudash\bin'
    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
    $destExe = Join-Path $installDir 'npudash.exe'
    if (Test-Path -LiteralPath $destExe) {
        $oldExe = "$destExe.old.exe"
        Remove-Item -LiteralPath $oldExe -Force -ErrorAction SilentlyContinue
        Move-Item -LiteralPath $destExe -Destination $oldExe -Force -ErrorAction SilentlyContinue
    }
    Copy-Item -LiteralPath $outExe -Destination $destExe -Force
    Set-NormalIntegrityLevel -Path $destExe
    Write-Output "已安装 npudash 到 $destExe"
    & $destExe install --yes
    if ($LASTEXITCODE -ne 0) {
        throw "初始化安装或配置 PATH/Skill 失败（退出码 $LASTEXITCODE）"
    }
}

switch ($Action) {
    'web' {
        Build-Web
    }
    'build' {
        Build-Binary
        Write-Output $outExe
    }
    'test' {
        Invoke-Go @('test', './...')
    }
    'vet' {
        Invoke-Go @('vet', './...')
    }
    'check' {
        Build-Web
        Invoke-Go @('test', './...')
        Invoke-Go @('vet', './...')
        Build-Binary
        Write-Output $outExe
    }
    'install' {
        Install-Local
    }
    'clean' {
        Remove-Item -Force -ErrorAction SilentlyContinue $outExe, (Join-Path $binDir 'npudash'), (Join-Path $binDir 'npu-console.exe')
        Remove-Item -Recurse -Force -ErrorAction SilentlyContinue (Join-Path $repoRoot 'internal\web\dist')
    }
}
