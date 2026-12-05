# Check-All.ps1 - 项目统一门禁入口（一条命令跑完全部交付前检查）。
#
# 步骤（按序执行，任何一步失败不会中断后续步骤，最后汇总）：
#   1. gofmt -l internal              格式
#   2. go vet ./...                   静态检查
#   3. go build ./...                 编译
#   4. go test -count=1 ./...         单元/契约测试（-SkipSlow 跳过）
#   5. Check-ContractCoverage.ps1     契约覆盖（B/P/A）
#   6. Check-BrandVersion.ps1         版本号四源一致
#   7. gen-site-adapters.ps1 -Check   适配器生成物新鲜
#   8. Check-Docs.ps1                 文档卫生（断链/孤儿/索引/API 一致性）
#   9. markdownlint                   文档格式（若 frontend 本地已安装）
#  10. tests/js/test_*.js             扩展 17 个 node 测试
#
# 用法：
#   & '.\tools\Check-All.ps1'            # 全量
#   & '.\tools\Check-All.ps1' -SkipSlow  # 跳过 go test（快速自查）
# 退出码：0 = 全部通过；1 = 至少一步失败。WARN 不改变退出码。
#
# 注意：本文件含中文，必须保存为 UTF-8 **带 BOM**（PowerShell 5.1 无 BOM 会按
# ANSI 解码并报假语法错）。write 工具写出的文件无 BOM，改完用：
#   $p='E:\AIWork\DSH\download_refactor\tools\Check-All.ps1'
#   $c=[System.IO.File]::ReadAllText($p,[System.Text.Encoding]::UTF8)
#   [System.IO.File]::WriteAllText($p,$c,(New-Object System.Text.UTF8Encoding($true)))

param(
    [switch]$SkipSlow
)

$ErrorActionPreference = 'Continue'
$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
$script:results = New-Object System.Collections.Generic.List[object]

function Add-Result([string]$name, [string]$status, [string]$detail) {
    $script:results.Add([pscustomobject]@{ Name = $name; Status = $status; Detail = $detail })
}

# scriptblock 约定：输出诊断行，最后 `return <int>` 退出码（0=成功）。
function Invoke-Step([string]$name, [scriptblock]$action) {
    Write-Host ""
    Write-Host ("=== {0} ===" -f $name)
    $raw = @()
    $code = 0
    try {
        $raw = @(& $action 2>&1 | ForEach-Object { $_ })
        $numeric = @($raw | Where-Object { $_ -is [int] -or $_ -is [long] })
        if ($numeric.Count -gt 0) { $code = [int]$numeric[-1] }
    } catch {
        $code = 1
        $raw += ("异常: " + $_.Exception.Message)
    }
    $textLines = @($raw | Where-Object { -not ($_ -is [int]) -and -not ($_ -is [long]) } | ForEach-Object { "$_" })
    if ($textLines.Count -gt 0) {
        foreach ($line in ($textLines | Select-Object -Last 8)) { Write-Host ("    " + $line) }
    }
    if ($code -eq 0) {
        Add-Result $name 'PASS' ''
    } else {
        Add-Result $name 'FAIL' ("exit={0}" -f $code)
    }
}

try {
    Invoke-Step 'gofmt' {
        $bad = @(gofmt -l internal 2>&1 | Where-Object { "$_" -ne '' })
        if ($bad.Count -gt 0) { Write-Output ($bad -join "`n"); return 1 }
        return 0
    }

    Invoke-Step 'go vet' { go vet ./... 2>&1; return $LASTEXITCODE }

    Invoke-Step 'go build' { go build ./... 2>&1; return $LASTEXITCODE }

    if ($SkipSlow) {
        Add-Result 'go test' 'SKIP' '-SkipSlow'
    } else {
        Invoke-Step 'go test' { go test -count=1 ./... 2>&1; return $LASTEXITCODE }
    }

    Invoke-Step '契约覆盖' { & (Join-Path $PSScriptRoot 'Check-ContractCoverage.ps1') 2>&1; return $LASTEXITCODE }

    Invoke-Step '品牌版本' { & (Join-Path $PSScriptRoot 'Check-BrandVersion.ps1') 2>&1; return $LASTEXITCODE }

    Invoke-Step '适配器生成物' { & (Join-Path $root 'build\gen-site-adapters.ps1') -Check 2>&1; return $LASTEXITCODE }

    Invoke-Step '文档卫生' { & (Join-Path $PSScriptRoot 'Check-Docs.ps1') 2>&1; return $LASTEXITCODE }

    $mdlint = Join-Path $root 'frontend\node_modules\.bin\markdownlint-cli2.cmd'
    if (Test-Path -LiteralPath $mdlint) {
        Invoke-Step 'markdownlint' {
            $globs = @('docs/**/*.md', 'adapters/**/*.md', '.dsh/**/*.md', 'design/**/*.md', 'README.md', 'CONTEXT.md', 'AGENTS.md')
            & $mdlint @globs 2>&1
            return $LASTEXITCODE
        }
    } else {
        Add-Result 'markdownlint' 'SKIP' 'frontend 未安装 markdownlint-cli2'
    }

    $frontendDir = Join-Path $root 'frontend'
    if (Test-Path -LiteralPath (Join-Path $frontendDir 'node_modules')) {
        Invoke-Step '前端测试' {
            Push-Location $frontendDir
            try {
                $env:CI = 'true'
                pnpm test 2>&1
                return $LASTEXITCODE
            } finally {
                Pop-Location
            }
        }
    } else {
        Add-Result '前端测试' 'SKIP' 'frontend 未安装依赖'
    }

    Invoke-Step '扩展测试' {
        $testFiles = @(Get-ChildItem (Join-Path $root 'tests\js') -Filter 'test_*.js' -File | Sort-Object Name)
        $pass = 0
        $fail = 0
        $failedNames = @()
        foreach ($t in $testFiles) {
            $null = & node $t.FullName 2>&1
            if ($LASTEXITCODE -eq 0) { $pass++ } else { $fail++; $failedNames += $t.Name }
        }
        Write-Output ("{0} 个测试文件：PASS={1} FAIL={2}" -f $testFiles.Count, $pass, $fail)
        if ($fail -gt 0) { Write-Output ("失败: " + ($failedNames -join ', ')); return 1 }
        return 0
    }
}
finally {
    Pop-Location
}

# ---- 汇总 ----
Write-Host ""
Write-Host '=== Check-All 汇总 ==='
$failed = @($script:results | Where-Object { $_.Status -eq 'FAIL' })
foreach ($r in $script:results) {
    $mark = switch ($r.Status) { 'PASS' { 'OK  ' } 'FAIL' { 'FAIL' } 'SKIP' { 'SKIP' } default { $r.Status } }
    $detail = ''
    if ($r.Detail) { $detail = ' ' + $r.Detail }
    Write-Host ("  [{0}] {1}{2}" -f $mark, $r.Name, $detail)
}
Write-Host ""
if ($failed.Count -gt 0) {
    Write-Host ("RESULT: FAIL（{0} 项失败）" -f $failed.Count)
    exit 1
}
Write-Host 'RESULT: OK'
exit 0
