# Check-Docs.ps1 - 文档卫生与文档↔代码一致性门禁。
#
# 检查项（任一 FAIL 即退出码 1）：
#   1. 文档断链      所有 md 的相对链接必须可解析（跳过代码围栏与外部 URL）
#   2. 孤儿文档      docs/ 顶层每份文档都必须被其它文档链接
#   3. 索引登记      docs/ 顶层每份文档都必须出现在 README.md
#   4. 最后更新      CONTEXT.md 必须带「最后更新：YYYY-MM-DD」，且不得落后文档改动 7 天以上（WARN）
#   5. 重复标题      同一份文档内不得出现重复的 `## ` 标题
#   6. 编号连续      docs/NN-*.md 必须从 01 连续编号，且 README 索引覆盖每个编号
#   7. API 一致性    internal/api/routes.go 的路由必须都在 docs/04-INTERFACES.md 有端点条目
#   8. 目录结构      必需目录存在；docs 顶层命名规范；tools 脚本命名规范（WARN）
#
# 用法：& '.\tools\Check-Docs.ps1'
# 退出码：0 = 全部通过（WARN 不影响退出码）；1 = 至少一个 FAIL。
#
# 说明：本文件含中文，必须以 UTF-8 **带 BOM** 保存（PowerShell 5.1 对无 BOM
# UTF-8 会按 ANSI 解码并报假语法错）。write 工具写出的文件无 BOM，改完用：
#   $p = 'E:\AIWork\DSH\download_refactor\tools\Check-Docs.ps1'
#   $c = [System.IO.File]::ReadAllText($p, [System.Text.Encoding]::UTF8)
#   [System.IO.File]::WriteAllText($p, $c, (New-Object System.Text.UTF8Encoding($true)))
# 转换一次即可。

param(
    [string]$Root = (Split-Path $PSScriptRoot -Parent)
)

$ErrorActionPreference = 'Stop'
$script:fail = New-Object System.Collections.Generic.List[string]
$script:warn = New-Object System.Collections.Generic.List[string]

function Add-Fail([string]$msg) { $script:fail.Add($msg) }
function Add-Warn([string]$msg) { $script:warn.Add($msg) }

# 扫描范围：仓库内的 markdown，排除依赖、构建产物与本地索引。
$skipPattern = '(\\(node_modules|\.git|\.codegraph|media-tools|dist|build\\bin|frontend\\node_modules|frontend\\wailsjs)\\|\\build\\bin\\)'
$mdFiles = @(Get-ChildItem -Path $Root -Recurse -Filter '*.md' -File |
    Where-Object { $_.FullName -notmatch $skipPattern })
$readmePath = Join-Path $Root 'README.md'
$readme = Get-Content -LiteralPath $readmePath -Raw -Encoding UTF8

function Get-StrippedText([System.IO.FileInfo]$file) {
    $raw = Get-Content -LiteralPath $file.FullName -Raw -Encoding UTF8
    # 去掉代码围栏，避免把示例里的链接/标题当成真内容。
    return [regex]::Replace($raw, '(?s)```.*?```', '')
}

function Resolve-DocLink([System.IO.FileInfo]$file, [string]$target) {
    $t = $target.Trim()
    if ($t -match '^(https?:|mailto:|ftp:|#)') { return $null }
    $pathPart = ($t -split '#')[0]
    if ([string]::IsNullOrWhiteSpace($pathPart)) { return $null }
    try { $pathPart = [System.Uri]::UnescapeDataString($pathPart) } catch { }
    $full = [System.IO.Path]::GetFullPath((Join-Path $file.DirectoryName $pathPart))
    return $full
}

# ---- 1. 断链 -----------------------------------------------------------------
$broken = @()
foreach ($f in $mdFiles) {
    $text = Get-StrippedText $f
    foreach ($m in [regex]::Matches($text, '\]\(([^)]+)\)')) {
        $resolved = Resolve-DocLink $f $m.Groups[1].Value
        if ($null -eq $resolved) { continue }
        if (-not (Test-Path -LiteralPath $resolved)) {
            $broken += ("{0} -> {1}" -f $f.FullName, $m.Groups[1].Value)
        }
    }
}
foreach ($b in $broken) { Add-Fail ("断链: " + $b) }

# ---- 2/3. 孤儿文档 + README 索引 ---------------------------------------------
$docsRoot = Join-Path $Root 'docs'
$topDocs = @(Get-ChildItem -Path $docsRoot -Filter '*.md' -File)
$referencePatterns = @{}
foreach ($f in $mdFiles) {
    $text = Get-StrippedText $f
    foreach ($m in [regex]::Matches($text, '\]\(([^)]+)\)')) {
        $t = $m.Groups[1].Value.Trim()
        if ($t -match '^(https?:|mailto:|#)') { continue }
        $pathPart = ($t -split '#')[0]
        if ([string]::IsNullOrWhiteSpace($pathPart)) { continue }
        try { $pathPart = [System.Uri]::UnescapeDataString($pathPart) } catch { }
        $target = [System.IO.Path]::GetFullPath((Join-Path $f.DirectoryName $pathPart))
        if (-not $referencePatterns.ContainsKey($target)) { $referencePatterns[$target] = @() }
        $referencePatterns[$target] += $f.FullName
    }
}
foreach ($d in $topDocs) {
    $key = $d.FullName
    $refs = @()
    if ($referencePatterns.ContainsKey($key)) { $refs = $referencePatterns[$key] }
    $selfOnly = ($refs.Count -gt 0 -and @($refs | Where-Object { $_ -ne $d.FullName }).Count -eq 0)
    if ($refs.Count -eq 0 -or $selfOnly) {
        Add-Fail ("孤儿文档: docs/{0} 没有被任何其它文档链接" -f $d.Name)
    }
    if ($readme -notmatch [regex]::Escape($d.Name)) {
        Add-Fail ("未索引: docs/{0} 未出现在 README.md" -f $d.Name)
    }
}
$adrDir = Join-Path $docsRoot 'adr'
if (Test-Path -LiteralPath $adrDir) {
    foreach ($d in @(Get-ChildItem -Path $adrDir -Filter '*.md' -File)) {
        $key = $d.FullName
        $refs = @()
        if ($referencePatterns.ContainsKey($key)) { $refs = $referencePatterns[$key] }
        if ($refs.Count -eq 0) { Add-Warn ("孤儿 ADR（建议被引用）: docs/adr/{0}" -f $d.Name) }
    }
}

# ---- 4. CONTEXT.md 最后更新 --------------------------------------------------
$ctxPath = Join-Path $Root 'CONTEXT.md'
$ctx = Get-Content -LiteralPath $ctxPath -Raw -Encoding UTF8
$dateMatch = [regex]::Match($ctx, '最后更新：(\d{4}-\d{2}-\d{2})')
if (-not $dateMatch.Success) {
    Add-Fail 'CONTEXT.md 缺少「最后更新：YYYY-MM-DD」行'
} else {
    $dateText = $dateMatch.Groups[1].Value
    try {
        $ctxDate = [datetime]::ParseExact($dateText, 'yyyy-MM-dd', [System.Globalization.CultureInfo]::InvariantCulture)
    } catch {
        Add-Fail ("CONTEXT.md 最后更新日期非法: {0}" -f $dateText)
        $ctxDate = $null
    }
    if ($null -ne $ctxDate) {
        $newest = $mdFiles | Where-Object { $_.FullName -ne $ctxPath } |
            Sort-Object LastWriteTime -Descending | Select-Object -First 1
        if ($newest -and $newest.LastWriteTime.Date -gt $ctxDate.AddDays(7)) {
            Add-Warn ("CONTEXT.md 最后更新 {0} 落后于 {1} 的修改时间 {2}" -f $dateText, $newest.Name, $newest.LastWriteTime.ToString('yyyy-MM-dd'))
        }
    }
}

# ---- 5. 重复标题 -------------------------------------------------------------
foreach ($f in $mdFiles) {
    $text = Get-StrippedText $f
    $heads = @([regex]::Matches($text, '(?m)^##\s+(.+?)\s*$') | ForEach-Object { $_.Groups[1].Value.Trim() })
    $dupes = @($heads | Group-Object | Where-Object { $_.Count -gt 1 })
    foreach ($g in $dupes) {
        Add-Fail ("重复标题: {0} 中「## {1}」出现 {2} 次" -f $f.Name, $g.Name, $g.Count)
    }
}

# ---- 6. 编号连续 + README 编号索引 -------------------------------------------
$numbered = @(Get-ChildItem -Path $docsRoot -Filter '*.md' -File |
    Where-Object { $_.Name -match '^(\d{2})-' } |
    ForEach-Object { [int]([regex]::Match($_.Name, '^(\d{2})-').Groups[1].Value) } |
    Sort-Object -Unique)
if ($numbered.Count -gt 0) {
    $expectMax = $numbered[-1]
    $missing = @(1..$expectMax | Where-Object { $numbered -notcontains $_ })
    if ($missing.Count -gt 0) {
        Add-Fail ("docs 编号缺号: {0}" -f (($missing | ForEach-Object { '{0:D2}' -f $_ }) -join ','))
    }
    foreach ($n in $numbered) {
        $numText = '{0:D2}' -f $n
        if ($readme -notmatch ('\|\s*' + $numText + '\s*\|')) {
            Add-Fail ("README 索引缺少编号 {0}" -f $numText)
        }
    }
}

# ---- 7. API 文档 ↔ 代码一致性 -------------------------------------------------
$routesPath = Join-Path $Root 'internal\api\routes.go'
$doc04Path = Join-Path $docsRoot '04-INTERFACES.md'
if ((Test-Path -LiteralPath $routesPath) -and (Test-Path -LiteralPath $doc04Path)) {
    $routesGo = Get-Content -LiteralPath $routesPath -Raw -Encoding UTF8
    $constMap = @{}
    foreach ($m in [regex]::Matches($routesGo, '(?m)^\s*(Path\w+)\s*=\s*"([^"]+)"')) {
        $constMap[$m.Groups[1].Value] = $m.Groups[2].Value
    }
    $codeRoutes = New-Object System.Collections.Generic.List[string]
    foreach ($m in [regex]::Matches($routesGo, '\{http\.Method(Get|Post|Put|Delete|Patch),\s*(Path\w+),')) {
        $method = $m.Groups[1].Value.ToUpperInvariant()
        $path = $constMap[$m.Groups[2].Value]
        if ($path) { $codeRoutes.Add($method + ' ' + $path) }
    }
    $doc04 = Get-Content -LiteralPath $doc04Path -Raw -Encoding UTF8
    $docRoutes = New-Object System.Collections.Generic.List[string]
    # 端点标题：#### `GET /path`
    foreach ($m in [regex]::Matches($doc04, '(?m)^####\s+`(GET|POST|PUT|DELETE|PATCH) ([^`]+)`')) {
        $p = ($m.Groups[2].Value -split '\?')[0]
        $docRoutes.Add(($m.Groups[1].Value + ' ' + $p).Trim())
    }
    # 端点表格：方法单元格可能是「PUT / POST / DELETE」，路径单元格可能含多个 `...`（用 · 分隔）或 query 模板
    foreach ($line in ($doc04 -split "`r?`n")) {
        if ($line -notmatch '^\|') { continue }
        $cells = @($line.Trim().Trim('|').Split('|') | ForEach-Object { $_.Trim() })
        if ($cells.Count -lt 2) { continue }
        $methods = @([regex]::Matches($cells[0], '\b(GET|POST|PUT|DELETE|PATCH)\b') | ForEach-Object { $_.Groups[1].Value })
        if ($methods.Count -eq 0) { continue }
        foreach ($pm in [regex]::Matches($cells[1], '`([^`]+)`')) {
            $pp = ($pm.Groups[1].Value -split '\?')[0]
            if ($pp -notmatch '^/') { continue }
            foreach ($meth in $methods) { $docRoutes.Add($meth + ' ' + $pp) }
        }
    }
    $codeSet = @($codeRoutes | Sort-Object -Unique)
    $docSet = @($docRoutes | Sort-Object -Unique)
    foreach ($r in $codeSet) {
        if ($docSet -notcontains $r) {
            Add-Fail ("API 一致性: 代码注册了 {0}，docs/04-INTERFACES.md 没有对应端点条目" -f $r)
        }
    }
    foreach ($r in $docSet) {
        if ($codeSet -notcontains $r) {
            Add-Warn ("API 一致性: docs/04 有 {0}，routes.go 未注册（文档超前或代码删了）" -f $r)
        }
    }
}

# ---- 8. 目录结构与命名 -------------------------------------------------------
$requiredDirs = @('docs', 'tools', 'internal', 'extension', 'adapters', 'frontend', 'build', 'tests', 'design', 'media-tools')
foreach ($d in $requiredDirs) {
    if (-not (Test-Path -LiteralPath (Join-Path $Root $d))) { Add-Fail ("缺目录: {0}" -f $d) }
}
$docWhiteList = @('baseline.md', 'handover.md')
foreach ($f in @(Get-ChildItem -Path $docsRoot -Filter '*.md' -File)) {
    if ($docWhiteList -contains $f.Name) { continue }
    if ($f.Name -notmatch '^\d{2}-[A-Za-z0-9-]+\.md$') {
        Add-Fail ("docs 顶层命名不规范（应为 NN-TITLE.md）: {0}" -f $f.Name)
    }
}
foreach ($f in @(Get-ChildItem -Path (Join-Path $Root 'tools') -File)) {
    if ($f.Name -notmatch '^(Check|Gen|New|Run)-[A-Za-z0-9-]+\.ps1$') {
        Add-Warn ("tools 顶层脚本命名不规范: {0}" -f $f.Name)
    }
}

# ---- 输出 --------------------------------------------------------------------
Write-Host '=== Check-Docs ==='
Write-Host ("扫描 markdown 文件 {0} 个（排除 node_modules/.git/build 产物）" -f $mdFiles.Count)
if ($script:fail.Count -eq 0) {
    Write-Host '  FAIL: 0'
} else {
    Write-Host ("  FAIL: {0}" -f $script:fail.Count)
    foreach ($x in $script:fail) { Write-Host ("    - " + $x) }
}
if ($script:warn.Count -eq 0) {
    Write-Host '  WARN: 0'
} else {
    Write-Host ("  WARN: {0}" -f $script:warn.Count)
    foreach ($x in $script:warn) { Write-Host ("    - " + $x) }
}
Write-Host ''
if ($script:fail.Count -gt 0) {
    Write-Host 'RESULT: FAIL'
    exit 1
}
Write-Host 'RESULT: OK'
exit 0
