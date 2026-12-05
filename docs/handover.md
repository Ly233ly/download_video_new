# 交接文档：留底下载器 2.0

> **写于**：2026-10-18（2026-12-02 更新）。本文件记**现场状态与动作**；规范见 `docs/01`~`docs/17`（[CONTEXT.md](../CONTEXT.md) 是入口），与规范冲突以规范为准。
> **当前状态**：A+B 验证协议、新片场/抖音扩展支持、扩展 UI 16 项、抖音分轨合并等均已完成（证据见 [17-VERIFICATION.md](17-VERIFICATION.md)）；**没有进行中的任务**，从 §10 的下一步开始。

## 1. 三十秒上手

- **项目根**：`E:\AIWork\DSH\download_refactor`（旧文档的 `E:\DSH\download_refactor` 是空壳目录，实际代码只有前者）。
- **它是什么**：Windows 桌面下载器（Wails v2 + Go + React/TS）+ Chrome 扩展（MV3）。扩展只负责**发现媒体并把候选交给本机桌面端**；下载、合并、导入 Eagle 全在桌面端；本机 API 只监听 `127.0.0.1`。
- **用户当前诉求**：站点逐个收口——`新片场`、`bilibili`、`站酷`、`douyin`、`vimeo`、`behance`、`instagram` 必须能抓能下。**进度：新片场、B 站、站酷、抖音、Vimeo（观看页）、Behance（内嵌 Vimeo + Adobe CCV）已端到端成功**（除 Vimeo/Behance 为 2026-12-05 用户真机确认外，其余亦真机验证），**仅 Instagram 扩展候选待真机**（其后端双轨合并已 E2E 通过）。抓取走声明式适配器（[14](14-SITE-ADAPTERS.md)），**不要改公共发现代码让某个站点通过**。
- **不要提交 git**：用户明确要求（多轮重申）。工作区约 100+ 项脏改动全部保留（见 §9）。

## 2. 本机现场（以实际为准）

| 项 | 值 |
| --- | --- |
| 安装目录 | `C:\Users\MSI\AppData\Local\Programs\LiudiDownloader\`（若不存在则用 `build\bin\留底下载器.exe` 直接跑） |
| 仓库里的 exe | `build\bin\留底下载器.exe`（部署时复制到安装目录） |
| 当前运行 | 以 `%LOCALAPPDATA%\LiudiDownloader\api-port.json` 的 `pid`/`port` 为准；API `http://127.0.0.1:47652` |
| 数据 / 日志 | `%LOCALAPPDATA%\LiudiDownloader\data.db`、`…\logs\liudi.log`、`…\api-port.json`、`…\debug\`（调试采集） |
| 产物目录 | `E:\Users\MSI\Downloads\留底下载器\已完成\`（本机 Downloads 重定向到 E 盘；重名加 `(1)`） |
| 2.0 扩展 ID | **`cfefnmhhollflhbgbdmphgnpeaeipfil`**（`extension/manifest.json` 的 `key` 决定；桌面端白名单只认它） |
| 旧 1.6.1 扩展 ID | `jamblfhgpepkcggnbcobckbgbcidlgia`，**必须停用/移除**（Origin 不在白名单） |

**桌面端 API 握手规则**：① 带正确 `Origin: chrome-extension://cfefnmhhollf…` → 放行；② **不带 Origin** 但带 `X-Liudi-Client: 1` → 放行（扩展 SW 的 CORS-exempt 通道）；③ 其它一律 `403 forbidden_origin`。

```powershell
(Invoke-WebRequest 'http://127.0.0.1:47652/api/plans?limit=10' -Headers @{'X-Liudi-Client'='1'} -UseBasicParsing).Content
Invoke-WebRequest 'http://127.0.0.1:47652/health' -UseBasicParsing
```

## 3. 已修完的（**别再修，只留落点**）

| 断点 | 落点 |
| --- | --- |
| 扩展 ↔ 桌面端握手 403（SW 跨源请求 CORS-exempt 不带 Origin） | `X-Liudi-Client: 1` 头（`internal/api/constants.go` + `middleware.go`；`extension/js/eagle-bridge.js` 全部请求补头）；测试 `middleware_test.go` |
| B 站 0 候选（`__playinfo__` 运行时填充 + 裸流被判技术资源） | `capture.allowUnboundStream`（`adapters/bilibili/adapter.json`）+ `background.js` `siteAllowsUnboundStream`；**不要改 `unboundPageMedia` 默认行为** |
| 新片场直链 403（根因是缺 `Range`，见 §4.4） | `internal/media/downloader.go` `openMedia`：403 且非续传时补 `Range: bytes=0-` 重试一次（通用、无站点硬编码，日志 `direct_range_retry`）；Referer 兜底在 `internal/api/data.go` `defaultReferer()` |
| 弹窗皮肤与设计稿不符 | `extension/css/eagle-bridge.css` 重写（主色 `#2f6df6`、token 提到 `:root`）；单列布局未做（§4.2） |
| Wails 把 `context.Context` 算入参，前端只传 1 个 | `internal/ui/` 14 个绑定方法去掉 `ctx` 形参（规则 [04 §3.1](04-INTERFACES.md) B5） |
| 扩展载荷与 `/api/plan` 契约对不上 | `internal/api/data.go` 双字段名并存 + `effective*()` 归一 |
| `/api/sites` 恒 501 | `internal/api/sites.go`（[04 §2.6](04-INTERFACES.md)） |
| `/api/mode` 缺失 | `internal/api/mode.go`（GET 走 Settings 视图、POST 走 SetSettingInt） |
| 浏览器下载模式静默失效（写 `"1"`、按整数读失败） | `Service.SetSettingInt` 落裸数字 + 读取端容错（[04 §2.5](04-INTERFACES.md)） |
| 弹窗每次出 3 个候选（占位+背景音+直链） | 默认不选 resolver 占位（`createDefaultSelection`/`defaultActiveGroupId`）、冗余组隐藏（`partitionGroups`）；用例 `tests/js/test_popup_logic.js` |
| 点 mp3 背景音下载报「缺少视频内容」 | 单音频流按音频容器落地（`internal/api/data.go` `effectiveContainer`/`withContainerExtension`） |
| 新片场只有页面占位候选、拿页面地址当直链 → 403 | `adapters/xinpianchang/` 专用声明（`allowDirectStream`+`allowUnboundStream`，**不要 `unboundStreamRoles`**：单文件 MP4 拆轨会丢音轨）+ 默认选择修复 |
| 抖音扩展出不了候选（hook 无输入 / 裸流被隐藏） | `extension/js/page-hook.js`（MAIN world 拦截 `aweme/v1/web/aweme/detail`）+ `adapters/douyin/adapter.json` 的 `pageData.hooks` + `capture.allowUnboundStream`/`unboundStreamRoles`（jingxuan 推荐流页裸流兜底）；测试 `test_page_hook.js`、`test_adapter_douyin.js` |
| 抖音下载产物**无声**（分轨只提交单条视频轨） | `eagle-bridge-ui-logic.js` `createDefaultSelection`（同组有音频即合并）+ `qualityScore` 编码偏好（avc1>av01>hevc）；产品端合并链路本就支持（`internal/media/merge.go`）；2026-12-02 真机 PASS（219,927,039 B，h264 1920×1080 + aac 192 kbps；[17 §3.7 K10](17-VERIFICATION.md)） |
| 扩展侧边栏 16 个 UI 问题 | `eagle-bridge.css` + `eagle-bridge-ui.js` + `eagle-bridge-ui-logic.js`（U1–U16，CDP 396×574/320×420 实测） |
| 长等待无自唤醒、站点采集靠人肉排查 | 项目级 skill [`liudi-verification`](../.dsh/skills/liudi-verification/SKILL.md)（Cookie 解密 + Scrapling 全自动 / 调试采集半人工）；长等待用后台 job + `schedule_create` 自唤醒 |
| B 站 `output_no_video`（生产路径丢 `Tracks`） | `internal/app/downloader.go` 的 `planRunner.Run` 复用 `service.EngineRequest` 映射（2026-10-17 修，用户真机复验） |
| P6 浏览器下载模式 | 已实现并部署（`/api/upload` 三方法 + `openMedia` Range 修复）；**未真机** |
| 调试采集完整化 | schema 2、完整 Cookie/头/HTML、单条 1 MB 上限；缓存统计纳入 debug 与日志（保留期默认 3 天） |

## 4. **还没修好的（接手第一件事）**

### 4.1 仍是 501 的端点

`/api/source`、`/api/jobs`、`/api/preview`、`/api/plan/import`（真值以 `internal/api/routes.go` 的 `routeTable()` 为准）。

- **`/api/source`**：扩展上报来源事件（`media`/`page_download_click`/`manual`/`ignore`/`site_disabled`），原用于旧版 IDM 导入归因。`handleSource` 是 501 占位，扩展上报失败后静默放弃 → 日志成批 `501`，**不影响弹窗下载**。选项：**A**（低成本）确认不用 IDM 自动归档 → 让扩展停止上报或桌面端静默接受；**B**（高成本）补事件内存表 + 去重 + `jobs`/`plan/import`/`preview`。
- **`/api/jobs`/`/api/preview`/`/api/plan/import`**：旧 IDM/Eagle 导入链路，新主线不依赖，保持 501。
- 已实现：`/api/upload`（PUT/POST/DELETE，P6 用）、`/api/debug/capture`、`/api/sites`、`/api/mode`。

### 4.2 弹窗皮肤剩余项

单列布局（方案 B，动 `eagle-bridge-ui.js` 结构并核对 DOM ≤60）、`.bridge-info` 的 ⓘ 字体字符（[09-UI](09-UI.md) §4.7 禁止）、tooltip 缺滚动关闭、候选行缩略图单独圆角、`P-105`「12 行」在 574px 下物理不可达、次级文字对比度低于 WCAG AA。另有**改动前就存在**的越界 bug：`eagle-bridge-ui-logic.js:1066` 查询的 `.bridge-group-item` 类从未被添加 ⇒ `closest()` 恒 null，批量勾选同步是空操作。

### 4.3 测试残留

- `E:\Users\MSI\Downloads\留底下载器\已完成\`：真产物（新片场/抖音/B 站等）**别删**；测试残留（如早期 82,591 B 背景音 mp3）可删。
- `debug\` 调试采集有意保留（用户排查材料，设置页「清理缓存」可清）；DB 旧计划记录是用户数据，用任务页删除。
- 安装目录备份 exe 定期只留最近 1–2 个。

### 4.4 未真机验证的站与路径

- **P6 浏览器下载模式**：B 站 `BV1ccJS6xE5r` 已由脚本探针验证（h264+aac），**用户手动点下载→上传→合并**这条真机路径未验。
- **Instagram 扩展侧**：有专用适配器，后端 DASH 双轨合并已 E2E 通过；**扩展侧已于 2026-12-05 真机通过**——首页无限流多帖出「@作者 · 文案」帖子级标题（hook 级 `titleTemplate`），轮播帖详情按「视频 1/N」拆分并支持「全部下载」，清单档位可选。**Vimeo 观看页、Behance（内嵌 Vimeo + Adobe CCV）同日真机通过。**
- **两条关键根因（别再猜错方向）**：
  1. **B 站 `output_no_video`**：不在发现层，在生产路径 `internal/app/downloader.go` 的 `planRunner.Run` 曾自己拼 `media.Request`、**没传 `Tracks`** ⇒ 只下视频。已改成复用 `service.EngineRequest` 映射。
  2. **新片场 403**：CDN（`xpccdn`）**只认带 `Range` 的请求**（浏览器 `<video>` 总带 Range；无 Range → 403）。**不是签名时效/WAF/防盗链**。通用修复在 `openMedia`（日志 `direct_range_retry`）。

## 5. 怎么取证（这套方法很有效）

> **攻克未支持/被拦站点**（登录态、WAF/签名、定位直链）按项目级 skill [`liudi-verification`](../.dsh/skills/liudi-verification/SKILL.md)：全自动 = Chrome v20 Cookie 解密 + Scrapling；攻克不了 = 扩展「开发者调试 → 采集当前」写 `debug/capture-日期.jsonl` 人工分析。

```powershell
# 1) 日志尾部（唯一的"运行时真话"）
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\logs\liudi.log" -Tail 40 -Encoding UTF8
# 2) 计划全量（含 errorCode / errorMessage / finalPath / resolvedKind）
(Invoke-WebRequest 'http://127.0.0.1:47652/api/plans?limit=10' -Headers @{'X-Liudi-Client'='1'} -UseBasicParsing).Content
# 3) 健康与端口
Invoke-WebRequest 'http://127.0.0.1:47652/health' -UseBasicParsing
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\api-port.json" -Encoding UTF8
```

- **界面文本**：Windows UI Automation（`Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes`；`RootElement.FindFirst(Children, PropertyCondition(ProcessIdProperty,$targetPid))` → `FindAll(Descendants, TrueCondition)` 收集 `Current.Name`）。**`$pid` 是只读自动变量，换名**；进程名用 `Where-Object { $_.ProcessName -like '*留底*' }`。
- **Chrome 里装了哪个扩展**：扩展记录只在 `Secure Preferences`（`Preferences` 是 0 条），**扫描前先退出 Chrome**，遍历 `…\User Data\<profile>\Secure Preferences` 打印 id/location/path 对照 §2。
- **读库**：SQLite 只读打开（一次性脚本用完即删，**不要**往仓库加 Go 包——[12 §1.1](12-CONVENTIONS.md)）：

  ```python
  import sqlite3
  db = r'C:\Users\MSI\AppData\Local\LiudiDownloader\data.db'
  con = sqlite3.connect(f'file:{db}?mode=ro', uri=True)
  print(con.execute("select key, value from settings order by key").fetchall())
  print(con.execute("select id, media_kind, resolved_kind, state, error_code, output_path from plans order by created_at desc limit 10").fetchall())
  ```

- **调试采集**：扩展设置页「开发者 → 采集当前页」落 `%LOCALAPPDATA%\LiudiDownloader\debug\capture-*.jsonl`（schema 2、单条 ≤1 MB、7 级裁剪）。**含完整 Cookie/签名 URL，本地敏感文件**，仅排查用（[04 §2.7](04-INTERFACES.md)）。

## 6. 重建与部署（逐条可用）

```powershell
$root = 'E:\AIWork\DSH\download_refactor'
$dst  = 'C:\Users\MSI\AppData\Local\Programs\LiudiDownloader'

cd $root ; wails build -s
# 改过 adapters/*/adapter.json 必须先重新生成扩展侧声明：
& '.\build\gen-site-adapters.ps1'

Get-Process | Where-Object { $_.ProcessName -like '*留底*' } | Stop-Process -Force ; Start-Sleep 2
$exe = Join-Path $dst '留底下载器.exe'
Copy-Item -LiteralPath $exe -Destination (Join-Path $dst ('backup-exe-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.exe')) -Force
Copy-Item -LiteralPath (Join-Path $root 'build\bin\留底下载器.exe') -Destination $exe -Force
# 扩展与适配器（改过 extension/ 或 adapters/ 必须做）
robocopy (Join-Path $root 'extension') (Join-Path $dst 'extension') /MIR /NJH /NJS /NP /NDL
robocopy (Join-Path $root 'adapters') (Join-Path $dst 'adapters') /MIR /NJH /NJS /NP /NDL

Start-Process -FilePath $exe -WorkingDirectory $dst
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\logs\liudi.log" -Tail 10 -Encoding UTF8
# 期望：restore_checked → tools_ready → adapters_ready count=6 → api_listening addr=127.0.0.1:47652
#       → bootstrapped → [WebView2] Environment created successfully → ui_attached
```

**注意**：备份 exe 每次部署新增一个（~19 MB/个），定期只留最近 1–2 个；改完扩展或适配器后必须让用户 `chrome://extensions` 点「重新加载」（⟳）+ F5，三者（生成物/部署/重载）缺一不生效。

## 7. 门禁（改完必须全绿，全部实测可用）

```powershell
cd $root
gofmt -l internal ; go vet ./... ; go build ./... ; go test -count=1 ./...
& '.\tools\Check-ContractCoverage.ps1'      # 期望 RESULT: OK（B 123 / P 10 / A 22）
& '.\tools\Check-BrandVersion.ps1'          # 期望 OK - all 4 sources report 2.0.0
& '.\build\gen-site-adapters.ps1' -Check    # 期望 OK（当前 6 adapters）
Get-ChildItem tests/js/test_*.js | ForEach-Object { node $_.FullName; "exit=$LASTEXITCODE $($_.Name)" }  # 17 个文件
cd frontend ; $env:CI='true' ; pnpm test     # vitest 142/142
```

**CodeGraph**：改完代码必须 `& 'C:\Users\MSI\AppData\Local\codegraph\current\bin\codegraph.cmd' sync 'E:\AIWork\DSH\download_refactor'`（不依赖文件 watcher）。

## 8. 坑（都是真实踩过的，别再踩）

1. **不要用 PowerShell 读写源码**：`Get-Content -Raw` + `Set-Content -Encoding utf8` 会加 BOM、毁中文、粘注释行——因此**毁过一次未纳入 git 的测试文件**。源码只用 read/edit/write 工具。
2. **PowerShell 读文件一律 `-Encoding UTF8`**；`.NET` 当前目录 ≠ `$PWD`，`[System.IO.File]` 传绝对路径。
3. **`WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=…` 无效**（Wails `setupChromium()` 覆盖）。**别再试 CDP 探针**，取证用 §5。
4. **`glob` 工具传绝对 `path` 对 `internal/service/*_test.go` 会误报 "No files found"**，用 `Get-ChildItem` 才可信。
5. **`edit` 的 `old_string` 含中文引号（“…”）时从 read 输出复制常匹配失败**；改用不含引号的短片段做锚点。
6. **markdown 表格里的裸 `|` 会断列**（含行内代码），必须写 `\|`。
7. **桌面端 Origin 白名单只认一个 ID，扩展请求不带 Origin 是正常的**——排查"点了没反应"先看日志是 403 还是没请求，别把"装错扩展"误判成功能缺陷（[07 §7](07-EXTENSION.md)）。
8. **CodeGraph 索引不自动跟踪**：调用必须显式传 `projectPath`；节点/文件数长期不动就是该 sync 的信号。
9. **扩展 JS 与安装目录是两份**：部署后必须 robocopy 同步 `extension\` 与 `adapters\`；用户重载用 `chrome://extensions` ⟳ + F5（Chrome 158 禁止命令行加载扩展）。
10. **端点是否 501 永远以 `internal/api/routes.go` 的 `routeTable()` 为准**（文档曾过时）。
11. **排错先看日志里的 `event=` 字段**：直链被拒 `direct_rejected`（带 status/target_host/target_path，不带 query）、Range 重试 `direct_range_retry`、交付 `delivered`；没有对应事件说明请求根本没发出（扩展侧/适配器问题）。
12. **DASH 分轨站点（B 站/抖音）默认选择必须合并**：单轨产物**无声但不报错**，验收必须 `ffprobe` 确认 audio 流。`pageData.hooks[].streams` 必须同时声明视频轨与音频轨（抖音 `play_addr` 只有视频轨，声音在 `bit_rate_audio[]`）。
13. **抖音 hook 只在 `/video/<id>` 详情页有 `aweme_detail` 响应**；`jingxuan?modal_id=` 推荐流页不发该接口（靠裸流通道 `unboundStreamRoles`）。改 `adapters/*`/`extension/*` 后必须重跑 `gen-site-adapters.ps1` + 重载扩展 + F5，三者缺一不生效。
14. **`pageData.hooks` 的 `streams[].path` 用 `[]` 才是逐元素展开**（如 `bit_rate_audio[]`）；不写 `[]` 取到整个数组、产不出候选。
15. **扩展 `page-hook.js` 的注入在 document_start**（MAIN world）；若 hook 不生效先确认扩展已重载、页面已刷新、`window.__liudiPageHook === true`。
16. **观看页的播放器可能不在页面里**：Vimeo 独立观看页（`vimeo.com/<id>`）是顶层 `<video src="blob:…">` + MSE，HTML 里既没有 `playerConfig` 也没有播放器 iframe（只剩 `player.vimeo.com/static/proxy.html`），`pageData` 永远取不到；配置只在 `https://player.vimeo.com/video/<id>` 播放器页（部分视频匿名 401、带会话 Cookie 200）。修法是声明式 `pageData.request` 的 `html`/`scriptMarkers`/`credentials`（[17 §3.8 K14](17-VERIFICATION.md)），不是站点代码。判据：采集里 `pageData.reason=not_found` 且候选只有 `vod-adaptive-*.vimeocdn.com` 裸分片。

## 9. git 状态

- 工作区大量脏改动（约 100+ 个已跟踪文件被修改 + 多个新增文件/目录，含 `docs/17`、`tools/verify/`、`.dsh/skills/`），**全部未提交**（用户要求）。`docs/handover.md` 本身是未跟踪文件。
- 本地领先 `origin/main` 若干提交；**不要 push、不要 commit**，直到用户明确要求。

## 10. 下一步（按优先级）

1. **真机验证 P6 浏览器下载模式**（§4.4）：打开浏览器下载模式 → B 站双轨计划点下载 → 上传 → 合并，确认产物 h264+aac。
2. ~~补验 Instagram 扩展侧~~：**已于 2026-12-05 真机通过**（首页多帖出帖子级标题、轮播「视频 1/N」全部下载可用；后端 DASH 双轨合并早前已 E2E 通过）。
3. **收口剩余 501 端点**（§4.1）：先决定 A（停上报）/ B（补实现旧 IDM 导入链路）。
4. **弹窗皮肤剩余项**（§4.2）。
5. 有余力：`docs/14` 的 ZCOOL 站点声明（目前 generic 能下，未补专用声明）。

**2026-11-30 ~ 12-02 已做完**（工作区未提交）：A+B 验证协议与 B 站 `mark_completed_failed` 修复（T5）、docs/17 验证协议（T1–T4）、新片场声明式页面 API（T10）、扩展 UI 16 项（T11）、抖音页面 hook 通道（T12）、采集攻克流程沉淀为项目级 skill `liudi-verification`（T13）、抖音分轨默认合并（T14，真机 PASS）。证据全部在 [17](17-VERIFICATION.md)。

**交接时的最后一句**：桌面端下载引擎本身是好的（直链、站酷、B 站、新片场、抖音都成功下过），卡住的都是**每个站点的取址与防盗链**——按站点逐个收口，不要改公共发现代码让某个站点通过（[14](14-SITE-ADAPTERS.md) 八步流程）。
