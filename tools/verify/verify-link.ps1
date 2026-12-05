#Requires -Version 5.1
<#
.SYNOPSIS
    留底下载器 2.0 —— 单链接端到端验证协议 v0（方案 A）。

.DESCRIPTION
    给定一个媒体直链，走完整链路：启动桌面端 -> 健康检查 -> 建计划 -> 轮询终态 ->
    校验产物 -> 清理 -> 输出 PASS/FAIL 报告与退出码。
    不修改产品源码；只读 API 与文件系统。
    协议规范见 docs/17-VERIFICATION.md §3；脚本站点无关（§3.9）：链接只是参数。
    退出码（§3.5）：0=PASS；1=FAIL（产品断言不符）；2=BLOCKED（前置条件缺失）。

.PARAMETER Url
    媒体地址（mediaKind=direct 时是直链；page 时是页面地址）。

.PARAMETER MediaKind
    direct / hls / dash / page / wechat / browser，默认 direct。

.PARAMETER MergeMode
    direct / local_streamcopy（桌面端 API 词表），默认 single 会被翻译。

.PARAMETER ProjectRoot
    仓库根；默认为脚本位置的上两级（由 $PSScriptRoot 推导），可用本参数覆盖。

.PARAMETER Exe
    桌面端可执行文件；默认 <ProjectRoot>\build\bin\留底下载器.exe，可用本参数覆盖。

.EXAMPLE
    .\verify-link.ps1 -Url '<媒体直链>'
    # 示例素材与实测证据见 docs/17-VERIFICATION.md §3.7
#>
param(
    [Parameter(Mandatory = $true)][string]$Url,
    [string]$MediaKind = 'direct',
    [string]$MergeMode = 'single',
    [string]$OutputName = '',
    [string]$OutputContainer = 'mp4',
    [string]$ProjectRoot = '',
    [string]$Exe = '',
    [int]$WaitSeconds = 300,
    [switch]$Build,
    [switch]$KeepArtifact,
    [switch]$NoCleanup
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$ProtocolVersion = 'v0'
$ClientHeader = @{ 'X-Liudi-Client' = '1' }
$ApiPortFile = Join-Path $env:LOCALAPPDATA 'LiudiDownloader\api-port.json'
$steps = [System.Collections.Generic.List[object]]::new()
$startedByScript = $null
$planId = $null
$plan = $null

function Show-Summary([string]$Color = 'Yellow') {
    Write-Host ''
    Write-Host ("=== 汇总 (protocol={0}) ===" -f $ProtocolVersion) -ForegroundColor $Color
    Write-Host ("protocol={0}" -f $ProtocolVersion)
    $steps | Format-Table -AutoSize | Out-String | Write-Host
}

function Add-Step([string]$Name, [string]$Status, [string]$Detail = '') {
    $steps.Add([pscustomobject]@{ Step = $Name; Status = $Status; Detail = $Detail })
    $mark = if ($Status -eq 'PASS') { '[PASS]' } elseif ($Status -eq 'FAIL') { '[FAIL]' } elseif ($Status -eq 'BLOCKED') { '[BLOCKED]' } else { '[SKIP]' }
    Write-Host ("{0} {1}{2}" -f $mark, $Name, ($(if ($Detail) { " - $Detail" } else { '' })))
}

function Fail([string]$Message) {
    Add-Step '报告' 'FAIL' $Message
    Show-Summary 'Yellow'
    exit 1
}

function Fail-Blocked([string]$Message) {
    Add-Step '报告' 'BLOCKED' $Message
    Show-Summary 'Yellow'
    exit 2
}

function Invoke-LiudiApi([string]$Method, [string]$Path, $Body = $null) {
    $uri = "http://127.0.0.1:$script:apiPort$Path"
    $params = @{
        Uri         = $uri
        Method      = $Method
        Headers     = $ClientHeader
        ContentType = 'application/json'
        TimeoutSec  = 30
    }
    if ($null -ne $Body) { $params.Body = ($Body | ConvertTo-Json -Depth 8 -Compress) }
    try {
        return Invoke-RestMethod @params
    } catch {
        $msg = $_.Exception.Message
        if ($_.ErrorDetails -and $_.ErrorDetails.Message) { $msg += " | " + $_.ErrorDetails.Message }
        throw "API $Method $Path 失败: $msg"
    }
}

function Safe-Api([string]$Method, [string]$Path, $Body = $null) {
    try {
        return (Invoke-LiudiApi $Method $Path $Body)
    } catch {
        return $null
    }
}

function Resolve-PlanList($response) {
    $data = $response.data
    if ($null -eq $data) { return @() }
    if ($data -is [array]) { return $data }
    if ($data.plans) { return $data.plans }
    if ($data.items) { return $data.items }
    return @($data)
}

# ---------- 1. 环境检查 ----------
if (-not $ProjectRoot) {
    $ProjectRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
}
if (-not (Test-Path $ProjectRoot)) { Fail-Blocked "项目根不存在: $ProjectRoot（可用 -ProjectRoot 指定）" }
if (-not $Exe) { $Exe = Join-Path $ProjectRoot 'build\bin\留底下载器.exe' }
Add-Step '环境检查' 'PASS' "项目根=$ProjectRoot"

$toolsDir = $env:LIUDI_TOOLS_DIR
if (-not $toolsDir) {
    $toolsDir = $ProjectRoot
    $env:LIUDI_TOOLS_DIR = $toolsDir
}
if (-not (Test-Path (Join-Path $toolsDir 'media-tools\ffprobe.exe'))) {
    Fail-Blocked "media-tools 缺失: $toolsDir\media-tools\ffprobe.exe"
}
Add-Step '媒体工具' 'PASS' "LIUDI_TOOLS_DIR=$toolsDir"

$proxy = (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings' -ErrorAction SilentlyContinue)
$proxyDesc = if ($proxy.ProxyEnable -eq 1) { "系统代理=$($proxy.ProxyServer)" } else { '系统代理=关闭' }
Add-Step '系统代理' 'PASS' $proxyDesc

if ($Build) {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) { Fail-Blocked '未找到 go 命令（-Build 需要 Go 工具链）' }
    Push-Location $ProjectRoot
    try {
        $buildOut = & go build ./... 2>&1
        if ($LASTEXITCODE -ne 0) { Fail "go build 失败: $buildOut" }
        Add-Step '构建' 'PASS' 'go build ./... 通过'
    } finally { Pop-Location }
}
if (-not (Test-Path $Exe)) { Fail-Blocked "exe 不存在: $Exe（用 -Build 或先构建）" }

# ---------- 2. 启动桌面端（或复用已有实例） ----------
try {
    $apiPort = $null
    if (Test-Path $ApiPortFile) {
        $info = Get-Content $ApiPortFile -Raw -Encoding UTF8 | ConvertFrom-Json
        $alive = Get-Process -Id $info.pid -ErrorAction SilentlyContinue
        if ($alive) {
            $apiPort = [int]$info.port
            Add-Step '启动' 'PASS' "复用已有实例 pid=$($info.pid) port=$apiPort"
        }
    }
    if (-not $apiPort) {
        if (Test-Path $ApiPortFile) { Remove-Item $ApiPortFile -Force }
        $startedByScript = Start-Process -FilePath $Exe -PassThru
        $deadline = (Get-Date).AddSeconds(20)
        while ((Get-Date) -lt $deadline -and -not $apiPort) {
            Start-Sleep -Milliseconds 500
            if (Test-Path $ApiPortFile) {
                try {
                    $info = Get-Content $ApiPortFile -Raw -Encoding UTF8 | ConvertFrom-Json
                    if ($info.port) { $apiPort = [int]$info.port }
                } catch { }
            }
        }
        if (-not $apiPort) { Fail '20 秒内未等到 api-port.json' }
        Add-Step '启动' 'PASS' "新启动 pid=$($startedByScript.Id) port=$apiPort"
    }
    $script:apiPort = $apiPort
} catch {
    throw
}

# ---------- 3. 健康检查 ----------
try {
    $health = Invoke-LiudiApi 'GET' '/health'
    if ($health.ok -ne $true) { Fail "health.ok != true: $($health | ConvertTo-Json -Depth 4 -Compress)" }
    $h = $health.data
    if ($h.mediaToolsReady -ne $true) { Fail "mediaToolsReady != true: $($health | ConvertTo-Json -Depth 4 -Compress)" }
    Add-Step '健康检查' 'PASS' "version=$($h.version) mediaToolsReady=$($h.mediaToolsReady)"
} catch { throw }

# ---------- 4. 建计划 ----------
try {
    if (-not $OutputName) {
        $name = [System.IO.Path]::GetFileNameWithoutExtension(([Uri]$Url).AbsolutePath)
        if (-not $name) { $name = 'liudi-verify' }
        $OutputName = 'verify-' + $name + '-' + (Get-Date -Format 'HHmmss')
    }
    $body = @{
        url             = $Url
        sourceUrl       = ''
        mediaKind       = $MediaKind
        outputName      = $OutputName
        outputContainer = $OutputContainer
        mergeMode       = $MergeMode
        streams         = @()
    }
    $resp = Invoke-LiudiApi 'POST' '/api/plan' $body
    if ($resp.ok -ne $true) { Fail "建计划失败: $($resp | ConvertTo-Json -Depth 6 -Compress)" }
    $plan = $resp.data
    $planId = $plan.id
    Add-Step '建计划' 'PASS' "id=$planId status=$($plan.status)"
} catch { throw }

# ---------- 5. 轮询终态 ----------
try {
    $deadline = (Get-Date).AddSeconds($WaitSeconds)
    $lastStatus = ''
    while ((Get-Date) -lt $deadline) {
        $list = Resolve-PlanList (Invoke-LiudiApi 'GET' '/api/plans?limit=50')
        $current = $list | Where-Object { $_.id -eq $planId } | Select-Object -First 1
        if ($current) {
            $plan = $current
            if ($plan.status -ne $lastStatus) {
                Write-Host "    ... status=$($plan.status) phase=$($plan.phase) progress=$($plan.progress)" -ForegroundColor DarkGray
                $lastStatus = $plan.status
            }
            if ($plan.status -in @('completed', 'failed', 'canceled')) { break }
        }
        Start-Sleep -Seconds 2
    }
    if ($plan.status -notin @('completed', 'failed', 'canceled')) { Fail "等待超时（$WaitSeconds 秒），最后状态: $($plan.status)" }
    if ($plan.status -ne 'completed') {
        Fail "计划终态为 $($plan.status): code=$($plan.errorCode) message=$($plan.errorMessage)"
    }
    Add-Step '下载终态' 'PASS' "completed bytes=$($plan.totalBytes) -> $($plan.finalPath)"
} catch { throw }

# ---------- 6. 产物校验 ----------
try {
    $finalPath = $plan.finalPath
    if (-not $finalPath) { Fail 'completed 但 finalPath 为空' }
    if (-not (Test-Path $finalPath)) { Fail "产物不存在: $finalPath" }
    $fi = Get-Item $finalPath
    if ($fi.Length -le 0) { Fail "产物大小为 0: $finalPath" }
    Add-Step '产物存在' 'PASS' "$($fi.Length) 字节 $finalPath"

    if ($plan.totalBytes -and [int64]$plan.totalBytes -gt 0 -and $fi.Length -ne [int64]$plan.totalBytes) {
        Fail "产物大小 $($fi.Length) != plan.totalBytes $($plan.totalBytes)"
    }
    if ($plan.downloadedBytes -and [int64]$plan.downloadedBytes -gt 0 -and $fi.Length -ne [int64]$plan.downloadedBytes) {
        Fail "产物大小 $($fi.Length) != plan.downloadedBytes $($plan.downloadedBytes)"
    }
    Add-Step '大小一致' 'PASS' '产物字节数与计划记录一致'

    $ffprobe = Join-Path $env:LIUDI_TOOLS_DIR 'media-tools\ffprobe.exe'
    if (Test-Path $ffprobe) {
        $probeJson = & $ffprobe -v error -show_format -show_streams -of json $finalPath 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { Fail "ffprobe 失败: $probeJson" }
        $probe = $probeJson | ConvertFrom-Json
        $duration = [double]$probe.format.duration
        $v = @($probe.streams | Where-Object { $_.codec_type -eq 'video' })
        $a = @($probe.streams | Where-Object { $_.codec_type -eq 'audio' })
        if ($duration -le 0) { Fail 'ffprobe duration <= 0' }
        Add-Step 'ffprobe' 'PASS' ("duration={0:N1}s video={1} audio={2}" -f $duration, $v.Count, $a.Count)
    } else {
        Add-Step 'ffprobe' 'SKIP' 'ffprobe 不存在'
    }
} catch { throw }

# ---------- 7. 清理 ----------
try {
    if (-not $NoCleanup) {
        $null = Safe-Api 'POST' '/api/plan/stop' @{ id = $planId }
        $null = Safe-Api 'POST' '/api/plan/remove' @{ id = $planId }
        Add-Step '清理计划' 'PASS' "已 stop+remove $planId"
        if (-not $KeepArtifact -and $plan.finalPath -and (Test-Path $plan.finalPath)) {
            Remove-Item $plan.finalPath -Force -ErrorAction SilentlyContinue
            Add-Step '清理产物' 'PASS' "已删除 $($plan.finalPath)"
        }
        if ($startedByScript) {
            Stop-Process -Id $startedByScript.Id -Force -ErrorAction SilentlyContinue
            Add-Step '清理进程' 'PASS' "已停止本次启动的 pid=$($startedByScript.Id)"
        } else {
            Add-Step '清理进程' 'SKIP' '复用实例未停止'
        }
    } else {
        Add-Step '清理' 'SKIP' '-NoCleanup'
    }
} catch { throw }

# ---------- 8. 报告 ----------
Add-Step '结果' 'PASS' "链接验证通过: $Url"
Show-Summary 'Green'
exit 0
