# Run-Finish-Task.ps1 -- 任务收尾一键检查（供 agent / 人使用）
#
# 这是 .dsh/skills/doc-governance/SKILL.md 的"一键收尾"实现：
#   1) 跑统一门禁 Check-All（11 步）
#   2) 附加检查：CONTEXT 最后更新日期、过程报告残留、临时文件、docs 变更、skill 完整性
#   3) 打印收尾报告与需要人工确认的项
#
# 用法：
#   .\tools\Run-Finish-Task.ps1             # 全量（约 30 秒，含 go test）
#   .\tools\Run-Finish-Task.ps1 -SkipSlow   # 快速（跳过 go test）
#
# 退出码：0 = 全过；1 = 有 FAIL（WARN 不阻断）。
# 注意：本文件含中文，必须是 UTF-8 BOM，否则 PowerShell 5.1 会按 ANSI 解析报假语法错。
#   转 BOM：$c=[IO.File]::ReadAllText($p); [IO.File]::WriteAllText($p,$c,(New-Object Text.UTF8Encoding($true)))

param(
    [switch]$SkipSlow
)

$ErrorActionPreference = 'Continue'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$fail = New-Object System.Collections.Generic.List[string]
$warn = New-Object System.Collections.Generic.List[string]
$info = New-Object System.Collections.Generic.List[string]

function Write-Section([string]$title) {
    Write-Host ''
    Write-Host "=== $title ===" -ForegroundColor Cyan
}

# ---------------------------------------------------------------- 1. 统一门禁
Write-Section '统一门禁（Check-All.ps1）'
$checkAllArgs = @{}
if ($SkipSlow) { $checkAllArgs['SkipSlow'] = $true }
& (Join-Path $PSScriptRoot 'Check-All.ps1') @checkAllArgs
$gateExit = $LASTEXITCODE
if ($gateExit -ne 0) { $fail.Add("Check-All 退出码 $gateExit") }

# ---------------------------------------------------------------- 2. CONTEXT 日期
Write-Section 'CONTEXT 最后更新日期'
$contextPath = Join-Path $root 'CONTEXT.md'
if (Test-Path $contextPath) {
    $contextText = [System.IO.File]::ReadAllText($contextPath, [System.Text.Encoding]::UTF8)
    $m = [regex]::Match($contextText, '最后更新：(\d{4}-\d{2}-\d{2})')
    if ($m.Success) {
        $ctxDate = $m.Groups[1].Value
        $today = (Get-Date).ToString('yyyy-MM-dd')
        if ($ctxDate -eq $today) {
            $info.Add("CONTEXT 最后更新：$ctxDate（今天）")
        } else {
            $warn.Add("CONTEXT 最后更新是 $ctxDate（今天 $today）——本轮若改了状态请刷新")
        }
    } else {
        $fail.Add('CONTEXT.md 缺少「最后更新：YYYY-MM-DD」行')
    }
} else {
    $fail.Add('CONTEXT.md 不存在')
}

# ---------------------------------------------------------------- 3. 过程报告残留
Write-Section '过程报告 / 临时文档残留'
$reportHits = @()
$docsDir = Join-Path $root 'docs'
if (Test-Path $docsDir) {
    $reportHits += Get-ChildItem -Path $docsDir -File -Filter '*.md' -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '(?i)(phase\d*-report|report|临时|排查记录)' } |
        ForEach-Object { $_.FullName.Substring($root.Length + 1) }
}
$rootLeaks = Get-ChildItem -Path $root -File -Filter '*.md' -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -match '(?i)(phase\d*-report|report)' } |
    ForEach-Object { $_.Name }
if ($rootLeaks.Count -gt 0) { $reportHits += $rootLeaks }
if ($reportHits.Count -gt 0) {
    $fail.Add('发现过程报告（不应入库）: ' + ($reportHits -join ', '))
} else {
    $info.Add('未发现 phase/report 类过程文档')
}

# ---------------------------------------------------------------- 4. 临时文件
Write-Section '临时文件扫描（.bak/.tmp/.orig/.log 等）'
$excludePattern = '(?i)(^|\\)(\.git|\.codegraph|node_modules|build\\bin|frontend\\dist|media-tools|dist)(\\|$)'
$tempHits = New-Object System.Collections.Generic.List[string]
Get-ChildItem -Path $root -Recurse -File -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -match '(?i)\.(bak|tmp|orig|rej|swp|log|old)$' } |
    ForEach-Object {
        $rel = $_.FullName.Substring($root.Length + 1)
        if (-not ($rel -match $excludePattern)) { $tempHits.Add($rel) }
    }
if ($tempHits.Count -gt 0) {
    $warn.Add('发现疑似临时文件（确认后删除）: ' + (($tempHits | Select-Object -First 10) -join ', '))
} else {
    $info.Add('未发现临时文件残留')
}

# ---------------------------------------------------------------- 5. docs 变更与索引
Write-Section 'docs 与 skill 变更'
try {
    $porcelain = git status --porcelain 2>&1
    $docChanges = $porcelain | Where-Object { $_ -match '^..\s+docs/' }
    if ($docChanges) {
        $info.Add('docs/ 有变更：')
        $docChanges | ForEach-Object { $info.Add('  ' + $_.Trim()) }
    } else {
        $info.Add('docs/ 无变更')
    }
    $total = ($porcelain | Where-Object { $_ -ne '' }).Count
    $info.Add("git 工作区改动总数：$total（按项目约定不提交）")
} catch {
    $warn.Add('git status 读取失败（忽略）')
}

$skillDir = Join-Path $root '.dsh\skills'
if (Test-Path $skillDir) {
    $skillFiles = Get-ChildItem -Path $skillDir -Recurse -File -Filter 'SKILL.md' -ErrorAction SilentlyContinue
    foreach ($sf in $skillFiles) {
        $head = (Get-Content $sf.FullName -Encoding UTF8 -TotalCount 6) -join "`n"
        $hasName = $head -match '(?m)^name:\s*\S+'
        $hasDesc = $head -match '(?m)^description:\s*\S+'
        if ($hasName -and $hasDesc) {
            $info.Add("skill OK: " + $sf.FullName.Substring($root.Length + 1))
        } else {
            $fail.Add("skill frontmatter 不完整（需 name + description）: " + $sf.FullName.Substring($root.Length + 1))
        }
    }
}

# ---------------------------------------------------------------- 6. 收尾报告
Write-Section '收尾报告'
if ($fail.Count -gt 0) {
    Write-Host "FAIL ($($fail.Count)):" -ForegroundColor Red
    $fail | ForEach-Object { Write-Host "  - $_" -ForegroundColor Red }
}
if ($warn.Count -gt 0) {
    Write-Host "WARN ($($warn.Count)):" -ForegroundColor Yellow
    $warn | ForEach-Object { Write-Host "  - $_" -ForegroundColor Yellow }
}
if ($info.Count -gt 0) {
    Write-Host "INFO ($($info.Count)):" -ForegroundColor Gray
    $info | ForEach-Object { Write-Host "  - $_" -ForegroundColor Gray }
}

Write-Host ''
if ($fail.Count -eq 0) {
    if ($warn.Count -eq 0) {
        Write-Host 'RESULT: OK（收尾通过）' -ForegroundColor Green
    } else {
        Write-Host 'RESULT: OK - 有 WARN 需人工确认' -ForegroundColor Green
    }
    exit 0
} else {
    Write-Host 'RESULT: FAIL（按上面 FAIL 修到 0）' -ForegroundColor Red
    exit 1
}
