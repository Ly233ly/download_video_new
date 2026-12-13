# build/build-capture.ps1 -- build the WeChat Channels capture child exe (liudi-capture.exe).
#
# Why this exists: the capture child is a SECOND executable of the product (docs/01
# s.1.1). The host spawns it from the directory of its own exe -- the same base
# directory the media tools are resolved from (internal/app/downloader.go). A
# missing child makes the host report capture_spawn_failed (docs/04 IF-4), so every
# build that produces the app exe must also produce this exe in the SAME directory.
#
# Callers (both build paths):
#   - wails.json postBuildHooks 'windows/*'  -> wails build / wails dev
#   - tools/Build-Installer.ps1              -> release packaging
#
# Usage:
#   & '.\build\build-capture.ps1'                      # -> build\bin\liudi-capture.exe
#   & '.\build\build-capture.ps1' -OutDir dist\portable
#
# Exit code: 0 = exe produced, 1 = build failed or exe missing.
#
# ASCII only on purpose: Windows PowerShell 5.1 decodes a BOM-less .ps1 as ANSI, so
# a Chinese literal here would corrupt the parser (docs/12 s.1.1). All Chinese
# output lives in the Go sources this script compiles.
[CmdletBinding()]
param(
    [string]$OutDir = 'build\bin'
)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
$outPath = if ([System.IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $repoRoot $OutDir }

function Write-Info([string]$Text) { Write-Host "    $Text" }
function Fail([string]$Text) {
    Write-Host "FAIL: $Text" -ForegroundColor Red
    exit 1
}

$go = Get-Command go -ErrorAction SilentlyContinue
if ($null -eq $go) {
    Fail 'go not found on PATH; add the Go toolchain first (e.g. C:\Users\<user>\go-sdk\go\bin)'
}

if (-not (Test-Path -LiteralPath $outPath -PathType Container)) {
    New-Item -ItemType Directory -Path $outPath -Force | Out-Null
    Write-Info ('created output dir: ' + $outPath)
}
$target = Join-Path $outPath 'liudi-capture.exe'

Push-Location $repoRoot
try {
    # Same link flags as the app build in tools\Build-Installer.ps1 so the child has
    # the same release shape on both paths (trimmed paths, no debug info).
    Write-Info ('go build -trimpath -ldflags "-s -w" -o ' + $target + ' ./cmd/liudi-capture')
    & go build -trimpath -ldflags '-s -w' -o $target ./cmd/liudi-capture
    if ($LASTEXITCODE -ne 0) { Fail ('go build ./cmd/liudi-capture failed (exit ' + $LASTEXITCODE + ')') }
} finally { Pop-Location }

if (-not (Test-Path -LiteralPath $target -PathType Leaf)) { Fail ('capture exe not produced: ' + $target) }
$info = Get-Item -LiteralPath $target
if ($info.Length -le 0) { Fail ('capture exe is empty: ' + $target) }
Write-Info ('capture exe: ' + $info.FullName + ' (' + [math]::Round($info.Length / 1MB, 1) + ' MB)')
Write-Output ('RESULT: OK (capture=' + $info.FullName + ', bytes=' + $info.Length + ')')
exit 0
