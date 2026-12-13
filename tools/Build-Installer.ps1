# Build the single-file installer for Liudi Downloader (Inno Setup 6).
#
# Steps:
#   1) verify the version in internal/app/version.go, wails.json and
#      frontend/package.json (all three must agree);
#   2) build the app exe with wails unless -SkipBuild, then pick the single
#      app exe under build\bin;
#   3) build the liudi-capture child exe (build\build-capture.ps1) into build\bin
#      so it sits next to the app exe: the host spawns it from its own directory
#      and a missing child is capture_spawn_failed (docs/04 IF-4). Built with
#      -SkipBuild too -- a release without it cannot capture, so reusing the old
#      exe must not skip it;
#   4) check that extension/site-adapters.json is up to date
#      (build\gen-site-adapters.ps1 -Check);
#   5) stage the payload in a fresh temp directory (app exe + capture exe + ...);
#   6) compile installer\setup.iss with ISCC.exe (Inno Setup 6);
#   7) verify dist\release\LiudiDownloader-Setup-<ver>.exe, write
#      dist\release\SHA256SUMS-<ver>.txt and print the RESULT line.
#
# Usage:
#   & '.\tools\Build-Installer.ps1'                  # full build
#   & '.\tools\Build-Installer.ps1' -SkipBuild       # reuse build\bin exe
#   & '.\tools\Build-Installer.ps1' -DryRun          # print plan, write nothing
#   & '.\tools\Build-Installer.ps1' -OutDir dist\rel -Version 2.0.0
#
# Exit code: 0 = success, 1 = any FAIL line.
#
# ASCII only on purpose: Windows PowerShell 5.1 reads a BOM-less script as ANSI,
# and a Chinese literal in this source would corrupt the parser. Chinese file
# names (app exe, usage readme, release folder) are discovered through
# wildcards / enumeration instead of being written down here.
[CmdletBinding()]
param(
    [switch]$SkipBuild,
    [switch]$DryRun,
    [string]$OutDir = 'dist\release',
    [string]$Version
)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
$binDir = Join-Path $repoRoot 'build\bin'
$setupIss = Join-Path $repoRoot 'installer\setup.iss'
$releaseRoot = Join-Path $repoRoot 'dist\release'
$outDirAbs = if ([System.IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $repoRoot $OutDir }
# The capture child exe is the only other exe allowed next to the app exe.
$captureName = 'liudi-capture.exe'

function Write-Step([string]$Text) { Write-Host "`n==> $Text" -ForegroundColor Cyan }
function Write-Info([string]$Text) { Write-Host "    $Text" }
function Write-Warn([string]$Text) { Write-Host "WARN: $Text" -ForegroundColor Yellow }
function Fail([string]$Text) {
    Write-Host "FAIL: $Text" -ForegroundColor Red
    exit 1
}

# Find the Chinese-named usage readme without hard-coding its name: it is the
# only *.txt file in that folder whose name contains non-ASCII characters.
function Find-UsageReadme([string]$Directory) {
    if (-not (Test-Path -LiteralPath $Directory -PathType Container)) { return $null }
    $found = Get-ChildItem -LiteralPath $Directory -File -Filter '*.txt' -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '[^\x00-\x7F]' } |
        Select-Object -First 1
    return $found
}

# Probe order: INNO_SETUP_DIR, then the standard per-machine install folders.
function Find-Iscc {
    $candidates = @()
    if (-not [string]::IsNullOrWhiteSpace($env:INNO_SETUP_DIR)) {
        $candidates += (Join-Path $env:INNO_SETUP_DIR 'ISCC.exe')
    }
    $candidates += 'C:\Program Files (x86)\Inno Setup 6\ISCC.exe'
    $candidates += 'C:\Program Files\Inno Setup 6\ISCC.exe'
    foreach ($candidate in $candidates) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
    }
    return $null
}

# ---------- 1. version ----------
Write-Step 'Read version and verify the three sources'
$versionGo = Join-Path $repoRoot 'internal\app\version.go'
$wailsJson = Join-Path $repoRoot 'wails.json'
$packageJson = Join-Path $repoRoot 'frontend\package.json'
foreach ($file in @($versionGo, $wailsJson, $packageJson)) {
    if (-not (Test-Path -LiteralPath $file -PathType Leaf)) { Fail ('missing version source: ' + $file) }
}
$versionText = Get-Content -LiteralPath $versionGo -Raw -Encoding UTF8
$sourceVersion = [regex]::Match($versionText, 'Version\s*=\s*"([^"]+)"').Groups[1].Value
$wailsVersion = (Get-Content -LiteralPath $wailsJson -Raw -Encoding UTF8 | ConvertFrom-Json).info.productVersion
$packageVersion = (Get-Content -LiteralPath $packageJson -Raw -Encoding UTF8 | ConvertFrom-Json).version
Write-Info ('internal/app/version.go = ' + $sourceVersion)
Write-Info ('wails.json info.productVersion = ' + $wailsVersion)
Write-Info ('frontend/package.json version = ' + $packageVersion)
if ([string]::IsNullOrWhiteSpace($sourceVersion)) { Fail 'cannot read Version from internal/app/version.go' }
if ([string]::IsNullOrWhiteSpace($wailsVersion)) { Fail 'cannot read info.productVersion from wails.json' }
if ([string]::IsNullOrWhiteSpace($packageVersion)) { Fail 'cannot read version from frontend/package.json' }
if ($sourceVersion -ne $wailsVersion -or $sourceVersion -ne $packageVersion) {
    Fail ('version mismatch: version.go=' + $sourceVersion + ', wails.json=' + $wailsVersion + ', package.json=' + $packageVersion + '; align all three first')
}
$effectiveVersion = if ([string]::IsNullOrWhiteSpace($Version)) { $sourceVersion } else { $Version }
Write-Info ('build version: ' + $effectiveVersion)

# Portable release dir of the same version, used as fallback for generated
# docs (SOURCE.txt / RELEASE-NOTES.md / usage readme) that are not in the repo.
$releaseDir = $null
if (Test-Path -LiteralPath $releaseRoot -PathType Container) {
    $candidate = Get-ChildItem -LiteralPath $releaseRoot -Directory -Filter ('*-' + $effectiveVersion + '-win-x64') -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($candidate) { $releaseDir = $candidate.FullName }
}

# ---------- DryRun ----------
if ($DryRun) {
    Write-Step 'DryRun: print the plan, nothing is written'
    $usagePreview = Find-UsageReadme $repoRoot
    if (-not $usagePreview -and $releaseDir) { $usagePreview = Find-UsageReadme $releaseDir }
    $isccPreview = Find-Iscc
    $stagePreview = Join-Path $env:TEMP ('liudi-installer-stage-' + (Get-Date -Format 'yyyyMMddHHmmss'))
    $setupPreview = Join-Path $outDirAbs ('LiudiDownloader-Setup-' + $effectiveVersion + '.exe')
    $sumsPreview = Join-Path $outDirAbs ('SHA256SUMS-' + $effectiveVersion + '.txt')
    Write-Info ('build app (wails build -clean -trimpath -ldflags "-s -w"): ' + (-not $SkipBuild))
    Write-Info ('build capture child (build\build-capture.ps1 -> ' + $binDir + '\' + $captureName + '): always, also with -SkipBuild')
    if ($SkipBuild) {
        $exePreview = @(Get-ChildItem -LiteralPath $binDir -Filter '*.exe' -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -ne $captureName })
        if ($exePreview.Count -eq 1) {
            Write-Info ('app exe: ' + $exePreview[0].FullName)
        } elseif ($exePreview.Count -eq 0) {
            Write-Info ('app exe: none under ' + $binDir + ' (real run would fail)')
        } else {
            Write-Info ('app exe: ' + $exePreview.Count + ' exe files under ' + $binDir + ' (real run would fail)')
        }
    } else {
        Write-Info ('app exe: to be picked from ' + $binDir + ' after the build')
    }
    Write-Info ("adapter check: & '.\build\gen-site-adapters.ps1' -Check")
    Write-Info ('staging dir: ' + $stagePreview)
    Write-Info 'stage items: app exe, liudi-capture.exe (same folder as the app exe), media-tools, adapters, extension, licenses, LICENSE, SOURCE.txt, RELEASE-NOTES.md, usage readme'
    if ($usagePreview) {
        Write-Info ('usage readme: ' + $usagePreview.FullName)
    } else {
        Write-Warn 'usage readme (*.txt with a non-ASCII name) not found; staging would skip it'
    }
    Write-Info ('setup.iss: ' + $setupIss + ' (exists: ' + (Test-Path -LiteralPath $setupIss -PathType Leaf) + ')')
    if ($isccPreview) {
        Write-Info ('ISCC: ' + $isccPreview)
    } else {
        Write-Info 'ISCC: not found (install Inno Setup 6 or set INNO_SETUP_DIR)'
    }
    Write-Info ('output file: ' + $setupPreview)
    Write-Info ('checksum file: ' + $sumsPreview)
    Write-Output 'RESULT: OK (dry-run, setup=<not built>, size=0 MB, sha256=<dry-run>)'
    exit 0
}

# ---------- 2. app exe ----------
Write-Step 'Build app exe'
if ($SkipBuild) {
    Write-Info 'skip build (-SkipBuild); use the existing exe under build\bin'
} else {
    if (-not (Get-Command wails -ErrorAction SilentlyContinue)) {
        Fail 'wails CLI not found on PATH; install the Wails CLI or use -SkipBuild'
    }
    Push-Location $repoRoot
    try {
        & wails build -clean -trimpath -ldflags '-s -w'
        if ($LASTEXITCODE -ne 0) { Fail ('wails build failed (exit ' + $LASTEXITCODE + ')') }
    } finally { Pop-Location }
}
# ---------- 2b. capture child exe ----------
# Same-folder requirement: the host spawns the child from the directory of its
# own exe (docs/01 s.1.1). wails.json already builds it through postBuildHooks,
# but a -SkipBuild run (and any wails build without hooks) must not ship a
# package that cannot capture, so it is built here unconditionally. This is one
# package compiled by go build, measured in seconds.
Write-Step 'Build capture child exe (same folder as the app exe)'
& (Join-Path $repoRoot 'build\build-capture.ps1') -OutDir 'build\bin'
if ($LASTEXITCODE -ne 0) { Fail ('capture child exe build failed (exit ' + $LASTEXITCODE + ')') }
$captureExe = Get-ChildItem -LiteralPath $binDir -Filter $captureName -File -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $captureExe) { Fail ('missing ' + $captureName + ' under ' + $binDir + '; the host would report capture_spawn_failed') }
Write-Info ('capture exe: ' + $captureExe.FullName + ' (' + [math]::Round($captureExe.Length / 1MB, 1) + ' MB)')

$exeFiles = @(Get-ChildItem -LiteralPath $binDir -Filter '*.exe' -File -ErrorAction SilentlyContinue | Where-Object { $_.Name -ne $captureName })
if ($exeFiles.Count -eq 0) { Fail ('no app exe under ' + $binDir + '; run wails build first or drop -SkipBuild') }
if ($exeFiles.Count -gt 1) { Fail ('expected exactly one app exe under ' + $binDir + ' (plus ' + $captureName + '), found ' + $exeFiles.Count + '; clean that folder first') }
$appExe = $exeFiles[0]
Write-Info ('app exe: ' + $appExe.FullName + ' (' + [math]::Round($appExe.Length / 1MB, 1) + ' MB)')

# ---------- 3. generated site adapters ----------
Write-Step 'Check generated site adapters'
$adapterCheckExit = 1
Push-Location $repoRoot
try {
    try {
        & '.\build\gen-site-adapters.ps1' -Check
        $adapterCheckExit = $LASTEXITCODE
    } catch {
        Write-Info ('adapter check raised an error: ' + $_.Exception.Message)
        $adapterCheckExit = 1
    }
} finally { Pop-Location }
if ($adapterCheckExit -ne 0) {
    Fail ('extension/site-adapters.json is stale or could not be checked (exit ' + $adapterCheckExit + '); run .\build\gen-site-adapters.ps1 first')
}

# ---------- 4. staging ----------
Write-Step 'Stage payload directory'
$timestamp = Get-Date -Format 'yyyyMMddHHmmss'
$stage = Join-Path $env:TEMP ('liudi-installer-stage-' + $timestamp)
if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
New-Item -ItemType Directory -Path $stage -Force | Out-Null
Write-Info ('staging: ' + $stage)

function Copy-StageDirectory([string]$Name) {
    $source = Join-Path $repoRoot $Name
    if (-not (Test-Path -LiteralPath $source -PathType Container)) {
        Write-Warn ('skip ' + $Name + '/ (not found at repo root)')
        return
    }
    Copy-Item -LiteralPath $source -Destination (Join-Path $stage $Name) -Recurse -Force
    Write-Info ($Name + '/ <- repo root')
}

function Copy-StageDocument([string]$Name) {
    $source = Join-Path $repoRoot $Name
    if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
        $source = $null
        if ($releaseDir) {
            $fallback = Join-Path $releaseDir $Name
            if (Test-Path -LiteralPath $fallback -PathType Leaf) { $source = $fallback }
        }
    }
    if (-not $source) {
        Write-Warn ('skip ' + $Name + ' (not found at repo root or release dir)')
        return
    }
    Copy-Item -LiteralPath $source -Destination (Join-Path $stage $Name) -Force
    Write-Info ($Name + ' <- ' + $source)
}

Copy-Item -LiteralPath $appExe.FullName -Destination (Join-Path $stage $appExe.Name) -Force
Write-Info ($appExe.Name + ' <- ' + $appExe.DirectoryName)
Copy-Item -LiteralPath $captureExe.FullName -Destination (Join-Path $stage $captureExe.Name) -Force
Write-Info ($captureExe.Name + ' <- ' + $captureExe.DirectoryName + ' (same folder as the app exe)')
foreach ($dirName in @('media-tools', 'adapters', 'extension', 'licenses')) { Copy-StageDirectory $dirName }
foreach ($docName in @('LICENSE', 'SOURCE.txt', 'RELEASE-NOTES.md')) { Copy-StageDocument $docName }

# The usage readme only exists in the portable release output (Chinese name).
$usageReadme = Find-UsageReadme $repoRoot
if (-not $usageReadme -and $releaseDir) { $usageReadme = Find-UsageReadme $releaseDir }
if ($usageReadme) {
    Copy-Item -LiteralPath $usageReadme.FullName -Destination (Join-Path $stage $usageReadme.Name) -Force
    Write-Info ($usageReadme.Name + ' <- ' + $usageReadme.DirectoryName)
} else {
    Write-Warn 'usage readme (*.txt with a non-ASCII name) not found in repo root or release dir; skipped'
}

$stagedFiles = @(Get-ChildItem -LiteralPath $stage -Recurse -File)
$stagedBytes = 0
if ($stagedFiles.Count -gt 0) { $stagedBytes = ($stagedFiles | Measure-Object -Property Length -Sum).Sum }
Write-Info ('staged: ' + $stagedFiles.Count + ' files, ' + [math]::Round($stagedBytes / 1MB, 1) + ' MB')

# ---------- 5. compile with Inno Setup ----------
Write-Step 'Compile installer with Inno Setup 6'
if (-not (Test-Path -LiteralPath $setupIss -PathType Leaf)) {
    Fail ('missing installer script: ' + $setupIss + ' (the installer track is still writing it)')
}
$iscc = Find-Iscc
if (-not $iscc) {
    Fail 'ISCC.exe not found; install Inno Setup 6 or set INNO_SETUP_DIR to the directory containing ISCC.exe'
}
Write-Info ('ISCC: ' + $iscc)
if (-not (Test-Path -LiteralPath $outDirAbs -PathType Container)) {
    New-Item -ItemType Directory -Path $outDirAbs -Force | Out-Null
    Write-Info ('created output dir: ' + $outDirAbs)
}
$setupPath = Join-Path $outDirAbs ('LiudiDownloader-Setup-' + $effectiveVersion + '.exe')
$previousWriteTime = $null
if (Test-Path -LiteralPath $setupPath -PathType Leaf) {
    $previousWriteTime = (Get-Item -LiteralPath $setupPath).LastWriteTimeUtc
}
$isccArgs = @(
    ('/DStageDir=' + $stage),
    ('/DAppVersion=' + $effectiveVersion),
    ('/DOutputDir=' + $outDirAbs),
    $setupIss
)
Write-Info ('compile: ISCC.exe ' + ($isccArgs -join ' '))
& $iscc @isccArgs
if ($LASTEXITCODE -ne 0) { Fail ('ISCC failed (exit ' + $LASTEXITCODE + ')') }

# ---------- 6. verify + checksum ----------
Write-Step 'Verify setup exe and write checksum'
if (-not (Test-Path -LiteralPath $setupPath -PathType Leaf)) {
    Fail ('installer not produced: ' + $setupPath + ' (check OutputBaseFilename/OutputDir in installer\setup.iss)')
}
$setupInfo = Get-Item -LiteralPath $setupPath
if ($previousWriteTime -and $setupInfo.LastWriteTimeUtc -le $previousWriteTime) {
    Fail ('ISCC returned 0 but did not rewrite ' + $setupPath + '; check OutputBaseFilename/OutputDir in installer\setup.iss')
}
$setupHash = (Get-FileHash -LiteralPath $setupPath -Algorithm SHA256).Hash.ToLowerInvariant()
$sumsFile = Join-Path $outDirAbs ('SHA256SUMS-' + $effectiveVersion + '.txt')
[System.IO.File]::WriteAllText($sumsFile, ($setupHash + '  ' + $setupInfo.Name + "`n"), (New-Object System.Text.UTF8Encoding($false)))
Write-Info ('installer: ' + $setupInfo.FullName)
Write-Info ('size: ' + $setupInfo.Length + ' bytes (' + [math]::Round($setupInfo.Length / 1MB, 1) + ' MB)')
Write-Info ('sha256: ' + $setupHash)
Write-Info ('checksum file: ' + $sumsFile)
Write-Output ('RESULT: OK (setup=' + $setupInfo.FullName + ', size=' + [math]::Round($setupInfo.Length / 1MB, 1) + ' MB, sha256=' + $setupHash + ')')
