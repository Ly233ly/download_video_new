# 交接文档：留底下载器 2.0

> **写于**：2026-10-18 00:05（本机时区 +08:00）。上一轮对话结束时的现场交接，**已删除全部已完成的历史细节**（历史见 git 工作区与各阶段报告）。
> **当前状态**：本轮所有工作已交付并验证（新片场、B 站真机下载通过；调试采集完整化、缓存补全已部署）——**没有进行中的任务**，下一个窗口从 §10 的下一步开始。
> **读者**：接手这个项目的下一个窗口（人或 agent）。目标：**不看历史对话**也能继续干活——现场状态、还没修好的、怎么查、怎么重建、哪些坑不能再踩。
> 其它文档是本项目规范（`docs/01`~`docs/16`，见 [CONTEXT.md](../CONTEXT.md) §2）；本文只讲**现场状态与动作**，与规范冲突时以规范为准。

---

## 1. 三十秒上手

- **项目根**：`E:\AIWork\DSH\download_refactor`（**注意**：`CONTEXT.md` 里可能写作 `E:\DSH\download_refactor`，那是**空壳目录**，实际代码只在 `E:\AIWork\DSH\download_refactor`）。
- **它是什么**：Windows 桌面下载器（Wails v2 + Go 1.2x + React/TS）+ Chrome 扩展（MV3）。扩展只负责**发现媒体并把候选交给本机桌面端**；下载、合并、导入 Eagle 全在桌面端。本机 API 只监听 `127.0.0.1`。
- **用户当前诉求**：站点逐个收口——`新片场`、`bilibili`、`站酷`、`douyin`、`vimeo`、`instagram` 必须能抓能下。**当前进度：新片场、B 站、站酷已端到端成功**（新片场与 B 站均用户真机验证通过），douyin/vimeo/instagram 未验。抓取走声明式适配器（[14](14-SITE-ADAPTERS.md)），**不要改公共发现代码让某个站点通过**。
- **不要提交 git**：用户明确要求（多轮重申）。工作区现 **132 项脏改动**全部保留在工作区（见 §9）。

---

## 2. 本机现场（2026-10-17 23:31 实测）

| 项 | 值 |
| --- | --- |
| 安装目录 | `C:\Users\MSI\AppData\Local\Programs\LiudiDownloader\` |
| 已安装 exe | `留底下载器.exe`，18,722,304 B，sha256 **`BA315018E5DDF6D9BFA7CF1C28F2C677C55FCBC48DD646322D8C19FBCF71626D`**（2026-10-17 23:31:20 构建部署） |
| 当前运行 | 进程 **PID 33492**（23:31:32 启动），API `http://127.0.0.1:47652`；重启后 PID 会变，以 `api-port.json` 的 `pid` 为准 |
| 仓库里的 exe | `build\bin\留底下载器.exe`，与安装目录同一份 |
| 数据 / 日志 | `%LOCALAPPDATA%\LiudiDownloader\data.db`、`…\logs\liudi.log`、`…\api-port.json`、`…\debug\`（调试采集） |
| 产物目录 | `E:\Users\MSI\Downloads\留底下载器\已完成\`（本机 Downloads 被重定向到 E 盘；冲突时加 ` (1)`） |
| 备份 exe | 安装目录只保留 1 个回滚点 `backup-exe-20261017-233129.exe`（18,718,208 B） |
| 2.0 扩展 ID | **`cfefnmhhollflbhgbdmphgnpeaeipfil`**（`extension/manifest.json` 的 `key` 决定；桌面端白名单只认它） |
| 旧 1.6.1 扩展 ID | `jamblfhgpepkcggnbcobckbgbcidlgia`，**必须停用/移除**（Origin 不在白名单） |
| API | `http://127.0.0.1:47652`（端口见 `api-port.json`；`GET /health` 免 Origin 校验） |

**桌面端 API 握手规则**：① 带正确 `Origin: chrome-extension://cfefnmhhollf…` → 放行；② **不带 Origin** 但带 `X-Liudi-Client: 1` → 放行（扩展 Service Worker 的 CORS-exempt 通道，见 §3 表格）；③ 其它一律 `403 forbidden_origin`。

手测最省事（第 2 条）：

```powershell
(Invoke-WebRequest 'http://127.0.0.1:47652/api/plans?limit=10' -Headers @{'X-Liudi-Client'='1'} -UseBasicParsing).Content
```

---

## 3. 已修完的（**别再修，只留落点**）

| 断点 | 落点 |
| --- | --- |
| 扩展 ↔ 桌面端握手 403：扩展 SW 跨源请求 CORS-exempt 不带 `Origin`，被 `originGate` 挡 | `X-Liudi-Client: 1` 自定义头（`internal/api/constants.go` + `middleware.go`；`extension/js/eagle-bridge.js` 全部请求补头）；测试 `middleware_test.go` |
| B 站 0 候选：`__playinfo__` 不再内联 + 裸流被判技术资源 | `capture.allowUnboundStream` 声明（`adapters/bilibili/adapter.json`）+ `background.js` 的 `siteAllowsUnboundStream`；**不要去改 `unboundPageMedia` 的默认行为** |
| 新片场缺 Referer（历史；真正根因是 Range，见 §4.4 教训） | `internal/api/data.go` 的 `defaultReferer()` 兜底（同主机给完整页、跨主机只给 origin） |
| 弹窗皮肤与设计稿不符 | `extension/css/eagle-bridge.css` 重写（主色 `#2f6df6`、token 提到 `:root`）；**单列布局未做**（见 §4.2） |
| Wails 把 `context.Context` 算入参，前端只传 1 个 | `internal/ui/` 14 个绑定方法去掉 `ctx` 形参改 `context.Background()`（规则见 [04 §3.1](04-INTERFACES.md) B5） |
| 扩展载荷与 `/api/plan` 契约对不上 | `internal/api/data.go` 双字段名并存 + `effective*()` 归一 |
| `/api/sites` 恒 501（扩展静默吞错） | 新建 `internal/api/sites.go`（契约 [04 §2.6](04-INTERFACES.md)） |
| `/api/mode` 缺失 | 新建 `internal/api/mode.go`（GET 走 Settings 视图、POST 走 SetSettingInt） |
| 浏览器下载模式静默失效：写 `"1"`、按整数读失败 | `Service.SetSettingInt` 落裸数字 + 读取端容错（[04 §2.5](04-INTERFACES.md)） |
| 弹窗每次都出 3 个候选（页面占位 + 背景音 + 直链） | 默认选择不选 resolver 占位（`createDefaultSelection`/`defaultActiveGroupId`）、冗余组隐藏（`partitionGroups`）；用例 `tests/js/test_popup_logic.js` |
| 点 mp3 背景音下载后报「文件校验未通过：缺少视频内容」 | 单音频流按音频容器落地（`internal/api/data.go` 的 `effectiveContainer`/`withContainerExtension`，测试 `TestCreatePlanBody_SingleAudioStreamUsesAudioContainer`） |
| 新片场页面只有页面占位候选、拿页面地址当直链 → 403 | `adapters/xinpianchang/` 专用声明（`allowDirectStream` + `allowUnboundStream`，**不要 `unboundStreamRoles`**：单文件 MP4 拆轨会丢音轨）+ 上面的默认选择修复 |
| 新片场 CDN 直链 403（浏览器却能播） | `internal/media/downloader.go` 的 `openMedia`：403 且非续传时补 `Range: bytes=0-` 重试一次（**通用、无站点硬编码**，日志 `direct_range_retry`）；根因见 §4.4 |

**2026-10-17 当晚又修完的**（细节见 [CONTEXT.md](../CONTEXT.md) 当前状态与 [docs/14 §10.1](14-SITE-ADAPTERS.md)）：B 站 `output_no_video`（根因是生产 `planRunner` 丢 `Tracks` 字段，已复用 `service.EngineRequest` 映射；**用户真机已验证**）、新片场 403（见 §4.4 教训；**用户真机已验证**）、P6 浏览器下载模式（脚本探针已验、**未真机**）、调试采集完整化（schema 2、完整 Cookie/头/HTML、1 MB 上限）、缓存统计补全（debug 采集 + 全量日志纳入统计/清理，保留期默认 3 天）。

---

## 4. **还没修好的（接手第一件事）**

### 4.1 仍是 501 的端点

`/api/source`、`/api/jobs`、`/api/preview`、`/api/plan/import`（真值以 `internal/api/routes.go` 的 `routeTable()` 为准）。

- **`/api/source`**：扩展上报「来源事件」（`media` / `page_download_click` / `manual` / `ignore` / `site_disabled`），原本用于旧版 IDM 导入的来源归因。`handleSource`（`internal/api/handlers.go:259`）是 501 占位，扩展上报失败后**静默放弃**（`eagle-bridge.js` 的 `flushPendingEvents` 遇错 `break`），所以日志里会成批出现 `501 not_implemented`——**不影响弹窗下载**。两个处理选项：**A**（成本低）确认不用 IDM 自动归档后，让扩展不再上报（或桌面端静默接受）；**B**（成本高）保留 IDM 自动导入能力 → 补实现事件内存表 + 3 秒去重 + `jobs`/`plan/import`/`preview`。
- **`/api/jobs`**（旧导入任务列表）、**`/api/preview`**（任务预览图）、**`/api/plan/import`**（补导 Eagle）：均属旧 IDM/Eagle 导入链路，新主线（弹窗直接建计划下载）不依赖，保持 501。
- 已实现：`/api/upload`（PUT/POST/DELETE，P6 用）、`/api/debug/capture`（调试采集）、`/api/sites`、`/api/mode`。

### 4.2 弹窗皮肤剩余项

单列布局（方案 B，要动 `eagle-bridge-ui.js` 结构并核对 DOM ≤60）、`.bridge-info` 的 ⓘ 字体字符（[09-UI](09-UI.md) §4.7 禁止）、tooltip 缺滚动关闭、候选行缩略图无法单独加圆角、`P-105`「12 行」在 574px 窗口下物理不可达、次级文字对比度 2.4~2.6:1 低于 WCAG AA。另有一个**改动前就存在**的越界 bug：`extension/js/eagle-bridge-ui-logic.js:1066` 查询的 `.bridge-group-item` 类从未被任何代码添加 ⇒ `closest()` 恒 null，批量勾选同步是空操作。

### 4.3 测试残留（已经清过一轮，剩下不多）

- `E:\Users\MSI\Downloads\留底下载器\已完成\`：目前 3 个文件——1 个背景音 mp3（82,591 B，测试残留，可删）、新片场 mp4（19.5 MB，真机验证产物）、B 站 mp4（47.8 MB，用户真机验证产物）。**后两个是真产物，别删**。
- 临时目录 `…\临时\`：已清空（空目录残留也已被清理）。
- 安装目录备份 exe：只留 1 个回滚点。
- `debug\` 调试采集：约 18 MB（3 个 capture 文件），**有意保留**（用户排查材料，可在设置页「清理缓存」一键清）。
- DB 里的旧失败/取消计划记录：用户数据，用任务页「删除记录」或 `POST /api/plan/remove?id=<id>` 删。

### 4.4 未真机验证的站与路径

- **B 站普通下载**：用户已真机验证通过（2026-10-17 23:56，含双轨合并）。
- **P6 浏览器下载模式**：B 站 `BV1ccJS6xE5r` 已由脚本探针验证（h264+aac），**用户手动点下载→浏览器上传→合并**这条真机路径未验。
- **douyin / vimeo / instagram**：有专用适配器，均未真机跑过（Chrome 154 禁止命令行加载扩展，需用户配合）。

**两条关键根因（别再猜错方向）**：

1. **B 站 `output_no_video`**：根因不在发现层，在生产路径 `internal/app/downloader.go` 的 `planRunner.Run` 曾自己拼 `media.Request`、**没传 `Tracks`** ⇒ 只下视频。已改成复用 `service.EngineRequest` 映射。
2. **新片场 403**：CDN（`xpccdn`）**只认带 `Range` 的请求**（浏览器 `<video>` 总带 Range；无 Range → 403）。**不是签名时效/WAF/防盗链**。通用修复在 `internal/media/downloader.go` 的 `openMedia`：首次无 Range → 403 且非续传时补 `Range: bytes=0-` 重试一次（日志 `direct_range_retry`）；401 不重试；正常 CDN 零额外请求。

---

## 5. 怎么取证（这套方法很有效）

```powershell
# 1) 日志尾部（唯一的"运行时真话"）
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\logs\liudi.log" -Tail 40 -Encoding UTF8

# 2) 计划全量（含 errorCode / errorMessage / finalPath / resolvedKind）
(Invoke-WebRequest 'http://127.0.0.1:47652/api/plans?limit=10' -Headers @{'X-Liudi-Client'='1'} -UseBasicParsing).Content

# 3) 健康与端口
(Invoke-WebRequest 'http://127.0.0.1:47652/health' -UseBasicParsing).Content
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\api-port.json" -Encoding UTF8
```

- **界面文本**（判断"横幅报错还在不在"）：Windows UI Automation —— `Add-Type -AssemblyName UIAutomationClient` + `UIAutomationTypes`，`RootElement.FindFirst(Children, PropertyCondition(ProcessIdProperty, $targetPid))` 再 `FindAll(Descendants, TrueCondition)` 收集 `$e.Current.Name`。**`$pid` 是 PowerShell 只读自动变量，换名（如 `$targetPid`）**；`Get-Process -Name '留底下载器'` 中文名可能匹配不到，用 `Where-Object { $_.ProcessName -like '*留底*' }`。
- **Chrome 里到底装了哪个扩展**：扩展记录只在 `Secure Preferences`（`Preferences` 里是 0 条），**扫描前必须先退出 Chrome**，遍历 `…\User Data\<profile>\Secure Preferences` 打印每个扩展的 id/location/path 并对照 §2 的两个 ID。
- **读库**：`data.db` 是 SQLite，只读方式打开。现成的临时脚本（python 在 PATH 里时）：
  ```powershell
  @'
  import sqlite3, json
  db = r'C:\Users\MSI\AppData\Local\LiudiDownloader\data.db'
  con = sqlite3.connect(f'file:{db}?mode=ro', uri=True)
  for row in con.execute("select key, value from settings order by key"):
      print(row)
  for row in con.execute("select id, media_kind, resolved_kind, state, error_code, error_message, output_path, created_at from plans order by created_at desc limit 10"):
      print(row)
  '@ | python -
  ```
  **不要**为一次性排查往仓库加 Go 包（[12](12-CONVENTIONS.md) §1.1：`tools/` 只放脚本、Go 包一律在 `internal/`）——用完即删。
- **调试采集**：扩展设置页「开发者 → 采集当前页」落 `%LOCALAPPDATA%\LiudiDownloader\debug\capture-*.jsonl`（schema 2、单条 ≤1 MB、7 级裁剪）。**含完整 Cookie/签名 URL，是本地敏感文件**，只用于排查（[04 §2.7](04-INTERFACES.md)）。

---

## 6. 重建与部署（逐条可用）

```powershell
$root = 'E:\AIWork\DSH\download_refactor'
$dst  = 'C:\Users\MSI\AppData\Local\Programs\LiudiDownloader'

# ---- 构建 ----
cd $root
wails build -s

# 若改了 adapters/*/adapter.json，必须先重新生成扩展侧声明：
& '.\build\gen-site-adapters.ps1'

# ---- 停进程（中文进程名要用 -like）----
Get-Process | Where-Object { $_.ProcessName -like '*留底*' } | Stop-Process -Force
Start-Sleep 2

# ---- 备份 + 覆盖 ----
$exe = Join-Path $dst '留底下载器.exe'
Copy-Item -LiteralPath $exe -Destination (Join-Path $dst ('backup-exe-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.exe')) -Force
Copy-Item -LiteralPath (Join-Path $root 'build\bin\留底下载器.exe') -Destination $exe -Force
# 扩展与适配器（数据文件，随部署同步；改过 extension/ 或 adapters/ 必须做）
robocopy (Join-Path $root 'extension') (Join-Path $dst 'extension') /MIR /NJH /NJS /NP /NDL
robocopy (Join-Path $root 'adapters') (Join-Path $dst 'adapters') /MIR /NJH /NJS /NP /NDL

# ---- 启动 + 校验 ----
Start-Process -FilePath $exe -WorkingDirectory $dst
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\logs\liudi.log" -Tail 10 -Encoding UTF8
# 期望依次出现：restore_checked → tools_ready → adapters_ready count=6 → api_listening addr=127.0.0.1:47652
#              → bootstrapped → [WebView2] Environment created successfully → ui_attached
```

**注意**：备份 exe 每次部署都会新增一个（~19 MB/个），定期只留最近 1–2 个。

---

## 7. 门禁（改完必须全绿，全部实测可用）

```powershell
cd $root
gofmt -l internal ; go vet ./... ; go build ./... ; go test -count=1 ./...
& '.\tools\Check-ContractCoverage.ps1'      # 期望 RESULT: OK（B 123 / P 10 / A 22）
& '.\tools\Check-BrandVersion.ps1'          # 期望 OK - all 4 sources report 2.0.0
& '.\build\gen-site-adapters.ps1' -Check    # 期望 OK（当前 6 adapters）

# 扩展 JS 测试：16 个文件，直接用 node 跑（CommonJS、无框架、不需装依赖）
Get-ChildItem tests/js/test_*.js | ForEach-Object { node $_.FullName; "exit=$LASTEXITCODE $($_.Name)" }

# 前端（在 frontend\ 下；先 $env:CI='true' 再 pnpm install，否则 ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY）
cd frontend ; $env:CI='true' ; pnpm test     # vitest 142/142
```

**CodeGraph**：改完代码必须 `& 'C:\Users\MSI\AppData\Local\codegraph\current\bin\codegraph.cmd' sync 'E:\AIWork\DSH\download_refactor'`（不依赖文件 watcher）。

---

## 8. 坑（都是真实踩过的，别再踩）

1. **不要用 PowerShell 读写源码**。`Get-Content -Raw` + `Set-Content -Encoding utf8` 会给文件加 BOM、把中文变乱码、把 CRLF 改成 LF 并粘连注释行——因此**毁过一次未纳入 git 的测试文件**。**改源码只用 read/edit/write 工具**。
2. **PowerShell 读文件一律加 `-Encoding UTF8`**；`.NET` 的当前目录 ≠ `$PWD`，`[System.IO.File]` 一律传绝对路径。
3. **`WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=…` 完全无效**（Wails 的 `setupChromium()` 覆盖它）。**别再试 CDP 探针**，取证用 §5。
4. **`glob` 工具传绝对 `path` 时对 `internal/service/*_test.go` 会误报 "No files found"**，用 `Get-ChildItem` 才可信。
5. **`edit` 的 `old_string` 含中文引号（`"…"`，U+201C/U+201D）时从 read 输出复制常匹配失败**；改用不含引号的短片段做锚点。
6. **markdown 表格里的裸 `|` 会断列**（含行内代码），必须写 `\|`。
7. **桌面端 Origin 白名单只认一个 ID，扩展请求不带 Origin 是正常的**——排查"扩展点了没反应"先看日志是 403 还是压根没有请求，别把"装错扩展"误判成功能缺陷（[07 §7](07-EXTENSION.md)）。
8. **CodeGraph 索引不自动跟踪**：每次调用必须显式传 `projectPath = E:\AIWork\DSH\download_refactor`；`codegraph.cmd` 在 `C:\Users\MSI\AppData\Local\codegraph\current\bin\`。节点/文件数长期不动就是该 sync 的信号。
9. **扩展 JS 与安装目录是两份**：部署后必须 robocopy 同步 `extension\` 与 `adapters\`；用户重载扩展用 `chrome://extensions` ⟳ + F5（Chrome 154 禁止命令行加载扩展）。
10. **文档里的「实现状态」可能过时**：`docs/04` §2.3 曾把 `/api/source` 算作已实现（实际 `handleSource` 是 501 占位），已于 2026-10-18 修正。**端点是否 501 永远以 `internal/api/routes.go` 的 `routeTable()` 为准**。
11. **排错先看日志里的 `event=` 字段**：直链被拒是 `direct_rejected`（带 `status`/`target_host`/`target_path`，**不带 query**），Range 重试是 `direct_range_retry`，交付是 `delivered`。没有对应事件就说明请求根本没发出（扩展侧/适配器问题）。

---

## 9. git 状态

- 工作区 **132 项脏改动**（约 80 个已跟踪文件被修改 + 50 个新增文件/目录），**全部未提交**（用户要求）。`docs/handover.md` 本身是未跟踪文件。
- 本地领先 `origin/main` 若干提交；**不要 push、不要 commit**，直到用户明确要求。

---

## 10. 下一步（按优先级）

1. **真机验证 P6 浏览器下载模式**（§4.4）：打开浏览器下载模式后，B 站双轨计划在扩展里点下载 → 上传 → 合并，确认产物 h264+aac。（B 站普通下载已用户验证通过）
2. **补验 douyin / vimeo / instagram**（§4.4）：需用户配合重载扩展并打开站点。
3. **收口剩余 501 端点**（§4.1）：先决定 A（停上报）/ B（补实现旧 IDM 导入链路）。
4. **弹窗皮肤剩余项**（§4.2）。
5. 有余力：`docs/14` 的 ZCOOL 站点声明（目前 generic 能下，未补专用声明）。
6. 清掉 §4.3 里那个背景音 mp3 测试残留（用户真产物保留）。

**交接时的最后一句**：桌面端下载引擎本身是好的（直链、站酷、B 站、新片场都成功下过），卡住的都是**每个站点的取址与防盗链**——按站点逐个收口，不要改公共发现代码来让某个站点通过（[14](14-SITE-ADAPTERS.md) 的八步流程）。
