---
name: liudi-verification
description: 留底下载器 2.0 的验证与站点攻克流程。用于：验证下载链路（构建→启动→API 建计划→轮询→ffprobe 校验→清理）；攻克尚未支持、或被 WAF/登录态/签名拦住的站点（Chrome v20 Cookie 解密 + Scrapling 浏览器自动化拿媒体直链）；半人工定位（扩展开发者调试采集 capture-日期.jsonl）；排查下载产物异常（无声、只有视频轨、无数据、进度卡住）。含项目门禁命令与实测坑清单。
---

# 留底下载器：验证与站点攻克

> 项目根 `E:\AIWork\DSH\download_refactor`。本 skill 是操作手册；契约以 `docs/` 为准：验证协议 [17](../../../docs/17-VERIFICATION.md)、适配器 [14](../../../docs/14-SITE-ADAPTERS.md)、下载错误码 [05 §7](../../../docs/05-DOWNLOAD.md)、错误/日志/红线 [12](../../../docs/12-CONVENTIONS.md)。

## 0. 何时用

- 改完下载/解析代码，要证明"真的能下"（测试变绿 ≠ 下载成功）。
- 用户给链接要求验证能否下载。
- 新站点下不了：先判定是声明问题、解析问题，还是 WAF/登录态问题。
- 产物不对：无声、只有视频轨、文件过小、进度卡住。

## 1. 前置检查

1. 代理：需要外网时 FlClash `127.0.0.1:7890`；系统代理注册表 `ProxyEnable`（0=关）。
2. Chrome 状态：Cookie 解密要求 Chrome **完全关闭**；调试采集要求 Chrome 开着且页面已播放。
3. 桌面端：`build\bin\留底下载器.exe`；启动后读 `%LOCALAPPDATA%\LiudiDownloader\api-port.json`（`{"port":47652,"pid":N}`）。开发环境必须设 `LIUDI_TOOLS_DIR=E:\AIWork\DSH\download_refactor`（语义是"**包含** media-tools 的目录"）。
4. 媒体工具：`media-tools\ffmpeg.exe`、`ffprobe.exe`；health 返回 `mediaToolsReady:true`。
5. 扩展：`chrome://extensions` 加载 `extension\`（ID `cfefnmhhollflbhgbdmphgnpeaeipfil`）。改过扩展代码必须点「重新加载」+ 页面 F5。

## 2. 验证协议（首选）

脚本 `tools\verify\verify-link.ps1`（UTF-8 **带 BOM**，PowerShell 5.1）：

```powershell
.\tools\verify\verify-link.ps1 -Url '<媒体直链>'                                   # 直链
.\tools\verify\verify-link.ps1 -Url '<页面地址>' -MediaKind page -WaitSeconds 400   # 页面链接
```

退出码 0=PASS / 1=FAIL / 2=BLOCKED。流程：环境→媒体工具→系统代理→启动/复用桌面端→health→POST /api/plan→轮询终态→产物校验（大小+ffprobe）→清理（stop→remove）。

手工协议（脚本不可用时）：

- 所有请求头带 `X-Liudi-Client: 1`（漏带 → `forbidden_origin`）。
- `POST http://127.0.0.1:<port>/api/plan` body：`{url, sourceUrl, mediaKind:"direct"|"page", outputName, outputContainer:"mp4", mergeMode:"single"|"local_streamcopy", streams:[], headers:{Referer, User-Agent}}`。
- 轮询 `GET /api/plans?limit=5` → `data.items[]`；终态 completed/failed，失败看 `errorCode`（[05 §7](../../../docs/05-DOWNLOAD.md)）。
- 校验：文件大小 == downloadedBytes == 源 Content-Length；`ffprobe -v error -show_entries stream=codec_type,codec_name,width,height,duration -of json <file>`——**合成分轨必须同时有 video 与 audio**。
- 清理：`POST /api/plan/stop` → `POST /api/plan/remove`（queued 计划直接 remove 会 409）。
- **页面计划的当前载荷形状**（扩展实际发送的形态，`internal/api/data.go` 里两套字段名并存）：`{pageUrl, pageTitle, outputName, outputContainer, mergeMode, mediaKind:"page", route:"desktop", qualityLabel, streams:[{clientIndex,url,role,name,extension,mimeType,resolver}], runtimeHeaders:[{referer,origin,"user-agent",authorization,cookie,extra}]}`。**不带 `runtimeHeaders`** 就是一条「无凭据对照计划」。
- **判定「解析是否通过」用不可能的画质档**：给对照计划声明 `qualityLabel:"9999p"`（`pickVideoFormat` 匹配不到就不退档），它会在**解析成功之后**的选轨阶段报 `manifest_no_matching_stream`——既证明 yt-dlp 那一段通了，又**不产生任何下载**。判据：报 `manifest_no_matching_stream` = 解析通过；报 `page_resolve_failed` = 解析本身失败。

## 3. 全自动攻克新站点（五步）

**步骤 1 · 解密 Chrome Cookie**（管理员 shell，Chrome 完全关闭）

- 前置：Python 3.15（`%LOCALAPPDATA%\Programs\Python\Python315`）+ `PythonForWindows pycryptodome cryptography pywin32`。
- 脚本：`%TEMP%\liudi-cookie-skill\decrypt_cookies_v2.py`（支持 v20 flag 0x03 Chromekey1 / 0x04 Chromekey2）。
- 加密链路：Cookie DB(SQLite) → `encrypted_value = "v20" + AES-GCM`；AES key 来自 `Local State.os_crypt.app_bound_encrypted_key`：Base64 去 `APPB` 前缀 → SYSTEM DPAPI → 用户 DPAPI → blob `[header_len][header][content_len][flag][iv][ct][tag]` → flag 决定 CNG 密钥（0x03 Chromekey1 / 0x04 Chromekey2）→ CNG 解密 → XOR 硬编码 key（0x03 `CCF8A1CEC56605B8517552BA1A2D061C03A29E90274FB2FCF59BA4B75C392390`；0x04 `208A6DA7114A44E6B463114BD9DA397E939ADEFEDBF4588117926B0F2C503158`）→ AES-256-GCM key。参考实现 `runassu/chrome_v20_decryption`。
- 红线：Cookie 是登录凭据，只在本机内存/临时文件使用，不提交、不写日志、不进样例；用完即删。
- Chrome 在运行时不要复制 profile（ABE 解不出），要求用户关 Chrome 再跑。

**步骤 2 · Scrapling 浏览器自动化**（Python 3.15，`scrapling 0.5.2`）

| 场景 | 用什么 |
| --- | --- |
| 普通静态页/带 cookie 请求 | `Fetcher` / `FetcherSession`（curl_cffi，TLS 指纹） |
| Cloudflare/反爬/JS 挑战 | `StealthyFetcher` / `StealthySession`（Chromium；0.5 已无 `DynamicFetcher`） |
| 抓页面自身签名接口 | `StealthySession(headless=True, record_requests=True)` + `s.context.add_cookies(pw)` + `s.network.search(url_pattern=..., limit=None)` |

```python
import json
from scrapling.fetchers import StealthySession
cookies = json.load(open(r"C:\Users\MSI\AppData\Local\Temp\cookies-decrypt.json", encoding="utf-8"))
pw = [{"name": c["name"], "value": c["value"], "domain": c["domain"], "path": c.get("path", "/"),
       "secure": bool(c.get("secure")), "httpOnly": bool(c.get("httpOnly")),
       **({"expires": float(c["expirationDate"])} if c.get("expirationDate") else {})} for c in cookies]
with StealthySession(headless=True, record_requests=True) as s:
    s.context.add_cookies(pw)
    page = s.fetch("https://目标站点/页面")
    for resp in s.network.search(url_pattern="目标接口关键字", limit=None):
        print(resp.status, resp.url, len(resp.body or b""))
```

- 兜底：Scrapling 被 WAF 拦时，用 playwright 原版 + `%LOCALAPPDATA%\ms-playwright\chromium-1248\chrome-win64\chrome.exe` 直接驱动 Chromium（patchright 的 `add_init_script` 可能失效）。

**步骤 3 · 提取媒体直链**

- 来源：页面内联 `__NEXT_DATA__`/`__INITIAL_STATE__`；页面接口响应（如抖音 `aweme/v1/web/aweme/detail`、新片场 `mod-api.xinpianchang.com`）；网络记录里的 `video/mp4`、`audio/*`。
- Range 验证：`Range: bytes=0-` 是否 206（部分 CDN 强制）；是否要求 Referer/UA；Content-Type + ftyp 魔数是否正确。

**步骤 4 · 交产品下载**

- 用 `/api/plan`（同 §2），`mediaKind:"direct"`、`headers` 带 Referer/UA、`mergeMode:"single"`。
- 失败查 `errorCode`：`douyin_session_expired`（适配器把 yt-dlp 的 `Fresh cookies` 映射而来；抖音页面占位走 yt-dlp 时恒报这个码，补 Cookie 或刷新页面都无效）、`download_redirect_cross_origin`（跨注册域 / 换 scheme / 换端口的重定向被安全中止；同注册域（eTLD+1）内的跨主机跳转自 2026-12-24 起剥离 `Cookie` / `Authorization` / `Proxy-Authorization` 后跟随，IP 字面量主机仍要求主机完全相同，见 [ADR-007](../../../docs/adr/ADR-007-redirect-same-registrable-domain.md)）、`blocked_local_target`（本机/内网地址）、`output_no_video`（只有音频）。

**步骤 5 · 沉淀为声明式适配器**（产品要正式支持时）

- 按 [docs/14 §11](../../../docs/14-SITE-ADAPTERS.md) 八步：`adapters/<site>/adapter.json` 声明 `identity/capture/pageData`；`build\gen-site-adapters.ps1` 生成 `extension/site-adapters.json`；扩展侧测试 `tests/js/`；[docs/17 §3.7](../../../docs/17-VERIFICATION.md) 记证据。
- 不为单站点改公共发现代码（A-105）。

## 4. 半人工兜底：开发者调试模式

触发：WAF/JSVM/登录态在自动化环境过不去。

1. 用户真实 Chrome 打开目标页并播放/加载完成；
2. 扩展 →「设置」→ 打开「开发者调试」→「采集当前」；
3. 采集写入 `%LOCALAPPDATA%\LiudiDownloader\debug\capture-YYYYMMDD.jsonl`（每行一条快照：page / network（含请求头+响应片段）/ videos / candidates / pageData）；
4. 分析 `network` / `videos` 定位真实媒体 URL → 回步骤 4，或据此补步骤 5 的声明；
5. 边界：采集文件含 Cookie、Authorization、签名参数，**只本地排错，不上传不提交**，排障后清空 debug 目录；采集是页面当时快照，切页/刷新后需要重采。

## 5. 已知坑（实测踩过，优先看）

- PowerShell 5.1 解析 UTF-8 **无 BOM** 的 .ps1 会报假语法错（"字符串缺少终止符"）：脚本存带 BOM；`write`/`edit` 会丢 BOM，改完用 `[System.IO.File]::WriteAllText($p,$c,(New-Object System.Text.UTF8Encoding($true)))` 转换。
- `GET /api/plans` 漏 `X-Liudi-Client: 1` → `forbidden_origin`；响应是 `data.items`（不是数组）。
- 产品拒绝本机/内网直链（`blocked_local_target`）：e2e 用公网素材，如 `https://media.w3.org/2010/05/sintel/trailer.mp4`（4,372,373 B）。
- 跨**注册域**重定向（换注册域 / 换 scheme / 换端口）被 `download_redirect_cross_origin` 安全中止（B-304 设计），不是 bug；同注册域（eTLD+1）内的跨主机 302 自 2026-12-24 起剥离 `Cookie` / `Authorization` / `Proxy-Authorization` 后跟随（[ADR-007](../../../docs/adr/ADR-007-redirect-same-registrable-domain.md)）。
- 抖音：纯 HTTP 必被 JSVM 挑战页拦（yt-dlp 报 `Fresh cookies`），必须浏览器；`aweme detail` 需 `a_bogus` 签名，扩展用 `pageData.hooks` 拦页面自身响应；**分轨必须同时声明视频与音频**（`play_addr` + `bit_rate_audio[]`），默认选择同组有音频即合并、同分辨率优先 H.264。**2026-12-31 教训**：抖音聊天界面上下滑动只发 `aweme/v1/web/multi/aweme/detail`（条目在 `aweme_details`），要单独声明 hook；`itemsPath` 用 wildcard `aweme_details.*` 而不是 `[]`（`[]` 会把轮播序号并进 `streamId`，同一视频出两张卡）；视频轨取 `video.play_addr_h264`（图文作品的 `play_addr` 是背景音乐 mp3）。见 [17 K70](../../../docs/17-VERIFICATION.md)。
- hooks 的数组字段 `path` 要写 `[]`（如 `aweme_detail.video.bit_rate_audio[]`），否则拿到的是整个数组而不是元素。
- 改 `extension/` 代码后必须重载扩展 + F5；只 F5 跑的还是旧代码。**重载还会清空已捕获候选**：`chrome.runtime.onInstalled`（`reason=update`）会 `chrome.storage.session.clear()`，所以重载 + F5 之后必须**重新播放页面**才会有候选（2026-12-24 实测）。
- 系统代理开着时产品下载可能被限速（实测 84 KB/s vs 直连 7.8 MB/s）——测速前确认代理状态。
- `LIUDI_TOOLS_DIR` = 包含 media-tools 的目录，不是 media-tools 本身。
- `build\bin\adapters` 不会自动同步：需 `robocopy adapters build\bin\adapters /MIR`。
- **内嵌播放器站点**（Behance 的 Adobe CCV / 内嵌 Vimeo）要同时满足两件事：`pageData` 在**所有帧**上报（`content-script.js` 的 `startFramePageDataReporting`；只改顶层永远读不到 iframe 里的 `ccv$serverData` / `playerConfig`），且**不要**用 `capture.allowUnboundStream: true` 兜底——它会把 `.ts`/range 分片放行成候选，点下载被后端 `fixed_range_fragment` 拒收（"这是一段固定字节分片"）。
- **清单变体是相对地址时**（`hls_720/index.m3u8`、Vimeo 的相对音频清单）必须继承主清单 query，否则签名（`hdnts` / `pathsig`）丢失、FFmpeg 一启动就非零退出、日志只有退出码。快速判据：照抄命令行手工补 query，补上就成功。
- **`resolver: "page"` 不等于页面占位**：`pageData.streams` / `pageData.hooks` 产出的候选也带这个标记，但地址是媒体本体。UI 判型看 `qualitySource`（`page_*`）或地址后缀；按 resolver 抢先判型会让清单候选被"内容页必须带数字 ID"规则整条过滤，表现为 popup 零候选（[17 K12](../../../docs/17-VERIFICATION.md)）。
- **"抓不到"先读采集文件再改代码**：`%LOCALAPPDATA%\LiudiDownloader\debug\capture-YYYYMMDD.jsonl` 里通常已经有候选；用 UI 真实分组逻辑离线回放（`require('./extension/js/eagle-bridge-ui-logic.js')` → `groupCandidates(items)` + `partitionGroups(groups)`）就能区分"没抓到"和"抓到但被 UI 扔掉"，比开浏览器快得多。
- **观看页的播放器可能不在页面里**：Vimeo 独立观看页（`https://vimeo.com/<id>`）是顶层 `<video src="blob:…">` + MSE，HTML 里没有 `playerConfig`、也没有播放器 iframe，`pageData` 永远取不到；`playerConfig` 只在 `https://player.vimeo.com/video/<id>` 播放器页（部分视频匿名 401、带会话 Cookie 200）。判据：采集里 `pageData.reason=not_found` 且候选只有 `vod-adaptive-*.vimeocdn.com` 的裸分片。修法是声明式通道 `pageData.request` 的 `html`/`scriptMarkers`/`credentials`（见 `adapters/vimeo/adapter.json` 与 [17 K14](../../../docs/17-VERIFICATION.md)），不是加站点代码。
- **无限流多帖站点先看 hook 候选条数**（Instagram 实测）：采集里 454 条候选、hook 只产出约 40 条 = 8 帖，说明 `PAGE_DATA_STREAM_LIMIT` 在单 hook 内截断了后续 hook（轮播 hook 排在后位永远不执行）；轮播 `carousel_media[]` 内层 `code`/`caption`/`user` 值全为 `null`，标题会退化成页面标题。修法是「每 hook 独立限流 + 总上限」+ 父级继承 + hook 级 `titleTemplate` + `mediaIndex/mediaCount` 透传（[17 K15](../../../docs/17-VERIFICATION.md)）。判据：popup 行标题 `@作者 · 文案`，轮播帖详情出现「视频 1/N」。
- **改弹窗布局先跑离线验收，别开浏览器对图**：`python design\preview\shoot.py` 用真实 CSS/JS + `chrome` 桩 + 六套夹具在 `file://` 渲染六态（普通/轮播/批量/空态/任务/设置），对 `design/spec-v2.json` 做 124 项几何断言（±2px）+ 59 项行为断言（含「设置是右列抽屉、左侧候选仍可见」「点设置外面即关闭」「候选增长后轮播列表滚动不回顶 60/60/60」「ⓘ 气泡只留一个、离开即收」），输出 `design/screens/actual-*.png`（与 `v2-*.png` 参考图同尺寸）。断言选择器必须取自实现（`.bridge-nav`/`.bridge-nav-gear`/`.bridge-inspector-preview`/`#bridgeCandidateFooter` 等），照抄设计稿类名会得到一片 MISSING（[17 K16](../../../docs/17-VERIFICATION.md)）。**源码只用编辑工具改**：用 PowerShell `Set-Content -NoNewline` 拼过一次 `eagle-bridge-ui.js`，把 3000 行压成一行、`//` 注释吞掉后续代码，只能 `git checkout` + 压缩转录重放恢复。
- **界面上的"连接状态"可能是写死的，不是探测结果**（2026-12-05 实测）：Eagle 正在运行、`GET /health` 也返回 `eagleAvailable:true`，桌面端顶栏却一直显示「Eagle 未连接」——`TopBar.tsx` 那段 pill 是硬编码文案。验证这类状态时先拿**后端权威值**（`/health`、`AppStatus` 绑定）与**界面文案**对一次，再看它们是否同源；修法是三态 store（unknown/connected/disconnected，读失败保留上一轮结论）+ 启动/聚焦/可见性刷新，点击可重探（[17 K28](../../../docs/17-VERIFICATION.md)）。
- **改 `.ps1` 之后要确认 BOM**：`edit` 工具写回 PowerShell 脚本会丢 UTF-8 BOM，Windows PowerShell 5.1 于是按 ANSI 读中文，注释/字符串被拆坏、整脚本报「意外的标记 }」。改完用 `[System.IO.File]::WriteAllText($p, $s, (New-Object System.Text.UTF8Encoding($true)))` 补 BOM 再跑。
- **`page_resolve_failed` 看不到 cause**（B-722 既定决策）：桌面端不记录 yt-dlp 的 stderr，失败日志只有 `plan_retry_scheduled code=page_resolve_failed`，连退出码都没有。要判定「是解析失败还是选轨失败 / 是不是会话头导致」，用 §2 的**无凭据对照计划 + 不可能画质档**；不要指望从日志里读出原因。
- **P4 带会话头解析失败会先去头重试一次**（2026-12-24 起）：桌面端带 `runtimeHeaders` 解析失败时去掉全部运行时请求头再试一次；只重试「yt-dlp 非零退出且适配器未翻译出站点错误码」与「解析输出无法理解」两类，调用方取消、工具超时或启动失败、输出超限被截断、适配器已翻译出站点错误、本来就没有请求头**不重试**；两次都失败返回第一次的错误并注明两次退出码。排查 `page_resolve_failed` 时先按这条排除会话头（[17 K56](../../../docs/17-VERIFICATION.md)）。
- **进程内诊断用 `go test -overlay`（仓库零改动）**：把临时 `*_test.go` 写到 `%TEMP%`，写一份 `overlay.json`（`{"Replace":{"<包目录>/zz_diag_test.go":"<临时文件绝对路径>"}}`），再 `go test -overlay <overlay.json> -run <TestName> -v ./internal/media`。这样能直接调用**包内未导出函数**（`parsePageInfo`、`fetchPageInfo`、`writeResolveConfig`…）并用真实工具复现，不用复制整个包，也不会在仓库里留下删不掉的临时文件。
- **后台桌面里的 Chrome 只接受后台点击**：`computer_*` 的键盘组合键、文本输入、滚轮在后台桌面 Chrome 上会判 `background_unavailable`，要 `delivery_mode: "foreground"`（后台桌面是独立会话，不影响用户自己的桌面）；**扩展图标别按坐标点**——工具栏并排多个扩展，坐标容易点到别的（实测点成了 Eagle for Chrome 的菜单），用无障碍树按名字定位：`computer_app_state` 带 `query: "留底浏览器扩展"` 取 token，再 `element_token` 点击；弹窗里的大按钮用桌面域前台点击（`scope: "desktop"`）。
- **抖音页面刷新可能弹滑块验证码**（人机验证）：不得绕过，按 computer-use 规矩请用户接管后台桌面完成（回复末尾 `<genui-computer-takeover reason="…" />` 并结束本轮等待），接管回来后先重新观察再继续。刷新前先确认页面确实需要刷新——验证码会让当轮真机验证中断（2026-12-24 实测）。

## 6. 门禁（改代码后）

```powershell
gofmt -l internal ; go vet ./... ; go build ./... ; go test -count=1 ./...
& '.\tools\Check-ContractCoverage.ps1'    # 期望 RESULT: OK
& '.\tools\Check-BrandVersion.ps1'        # 期望 OK（4 源版本一致）
& '.\build\gen-site-adapters.ps1' -Check  # 期望 OK（适配器生成物最新）
node tests\js\<file>.js                   # 扩展 34 个测试逐个跑（全部 test_*.js）
```

前端（`frontend\`）：`$env:CI='true'; pnpm install; pnpm test`。

## 7. 红线

- Cookie 明文/签名直链不写入 git、日志、文档样例（[12 §4.3](../../../docs/12-CONVENTIONS.md)）。
- 不把失败写成成功；未验证的边界按 [17 §3.8](../../../docs/17-VERIFICATION.md) 记 K-xx。
- 全自动流程只在本机使用用户自己的登录态，不对外提供绕过能力。

## 8. 任务收尾（每次任务完成前必做，配合 AGENTS.md §5）

1. **知识归属判断**：是否改变架构事实/模块职责/开发规则？否 → 只更新 `CONTEXT.md` 状态行；是 → 改权威原文档，不建新文档。
2. **重要设计决策** → `docs/adr/ADR-00x.md`（背景 / 决策 / 影响 / 替代方案），不写过程报告。
3. **删除临时过程文档**：报告、排查笔记、临时测试脚本不入库；删除前确认引用清零。
4. **更新 `CONTEXT.md`**：「最后更新」日期 + §2 本轮进展/§3 待办。
5. **未验边界不隐藏**：写进 `docs/17-VERIFICATION.md` §3.8（`K-xx`）。
6. **跑门禁**：`tools\Run-Finish-Task.ps1`（= Check-All + 收尾检查；或至少 `tools\Check-Docs.ps1` + 相关检查），全绿才算完成；文档改动用 `Check-Docs` 验证断链/孤儿/索引/API 一致性。
