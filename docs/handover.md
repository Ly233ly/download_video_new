# 交接文档：留底下载器 2.0

> **写于**：2026-10-18（2026-12-30 更新：全仓文档普查与同步——§4.5 改写为 YouTube 已修复（K66）、B 站回退记入 K68、§1 / §6 / §7 / §9 / §10 的状态与计数对齐，并新增 K69（根 `dist/` 未入库 + 三份载荷文档不在仓库）与全仓目录结构表（README / docs/01 / docs/12 / docs/18）；2026-12-25 更新：抖音精选直链真机通过、页面占位未通过（K61–K65）、§4.4 / §8 / §10；2026-12-24 更新：P6 失败上报与真机验收 K60、§3 / §4.4 / §9 / §10；2026-12-13 更新：阶段 5 视频号捕获与「导出诊断信息」的部署 / 门禁 / git 状态与 §10 下一步；此前为 2026-12-13、2026-12-02）。本文件记**现场状态与动作**；规范见 `docs/01`~`docs/18`（[CONTEXT.md](../CONTEXT.md) 是入口），与规范冲突以规范为准。
> **当前状态**：A+B 验证协议、新片场/抖音扩展支持、扩展 UI 16 项、抖音分轨合并等均已完成（证据见 [17-VERIFICATION.md](17-VERIFICATION.md)）；**2026-12-13 新增 §11：视频号「不会捕获」的根因、已定契约与实现清单——接手先看 §11（规范 + 后端 + 前端已实现，自动门禁全绿，**真机未验**）**；其余从 §10 的下一步开始。

## 1. 三十秒上手

- **项目根**：`E:\AIWork\DSH\download_refactor`（旧文档的 `E:\DSH\download_refactor` 是空壳目录，实际代码只有前者）。
- **它是什么**：Windows 桌面下载器（Wails v2 + Go + React/TS）+ Chrome 扩展（MV3）。扩展只负责**发现媒体并把候选交给本机桌面端**；下载、合并、导入 Eagle 全在桌面端；本机 API 只监听 `127.0.0.1`。
- **用户当前诉求**：站点逐个收口——`新片场`、`bilibili`、`站酷`、`douyin`、`vimeo`、`behance`、`instagram` 必须能抓能下。**进度：新片场、B 站、站酷、抖音、Vimeo（观看页）、Behance（内嵌 Vimeo + Adobe CCV）已端到端成功**（除 Vimeo/Behance 为 2026-12-05 用户真机确认外，其余亦真机验证），**Instagram 扩展侧也已于 2026-12-05 真机通过**（见 §4.4），**YouTube 公开视频已于 2026-12-26 端到端验证**（见 §4.5）。抓取走声明式适配器（[14](14-SITE-ADAPTERS.md)），**不要改公共发现代码让某个站点通过**。
- **不要提交 git**：用户明确要求（多轮重申，见 AGENTS.md §4）。

## 2. 本机现场（以实际为准）

| 项 | 值 |
| --- | --- |
| 安装目录 | `C:\Users\MSI\AppData\Local\Programs\LiudiDownloader\`（若不存在则用 `build\bin\留底下载器.exe` 直接跑） |
| 仓库里的 exe | `build\bin\留底下载器.exe`（部署时复制到安装目录） |
| 当前运行 | 以 `%LOCALAPPDATA%\LiudiDownloader\api-port.json` 的 `pid`/`port` 为准；API `http://127.0.0.1:47652` |
| 数据 / 日志 | `%LOCALAPPDATA%\LiudiDownloader\data.db`、`…\logs\liudi.log`、`…\api-port.json`、`…\debug\`（调试采集） |
| 产物目录 | `E:\Users\MSI\Downloads\留底下载器\已完成\`（本机 Downloads 重定向到 E 盘；重名加 `(1)`） |
| 2.0 扩展 ID | **`cfefnmhhollflbhgbdmphgnpeaeipfil`**（`extension/manifest.json` 的 `key` 决定；桌面端白名单只认它） |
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
| B 站 0 候选（`__playinfo__` 运行时填充 + 裸流被判技术资源） | `capture.allowUnboundStream`（`adapters/bilibili/adapter.json`）+ `background.js` `siteAllowsUnboundStream`；**2026-12-19 起默认行为已改**：未声明站点不再整类隐藏裸请求（结构完整即候选，见 [07 §6](07-EXTENSION.md)）；B 站仍靠本声明补 `role` / `groupKey` 分轨 |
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
| P6 浏览器下载模式 | 已实现并部署（`/api/upload` 三方法 + `openMedia` Range 修复）；**2026-12-24 真机通过正常链路**（`browser/browser` 3.2 s `completed`、4,006,019 B、ffprobe h264 1920×1080 + aac），关掉模式后的直链兜底同轮通过；**403 快失败已验**（0.10 秒 `upload_aborted` + 日志带脱敏原因），见 [17 K60](17-VERIFICATION.md) |
| 调试采集完整化 | schema 2、完整 Cookie/头/HTML、单条 1 MB 上限；缓存统计纳入 debug 与日志（保留期默认 3 天） |
| P3 双轨合并（FFmpeg）真机验收 | 2026-12-24 在**最终构建**上通过：两条轨各自独立取回（视频 32,574,093 B + 音频 222,643 B，与源文件字节数逐一相符）→ FFmpeg `-map 0:v:0 -map 1:a:0 -c copy` → 交付 `acc3-dual-track.mkv`（31,949,323 B，theora 1920×1080 + vorbis，容器时长 23.128 s）。**判别性核对**：交付音轨末包 `pts=5.978 s`，原始音频源实测 `6.001 s`；若 `-map` 写错成从第一条输入取音频，音轨会是 23 s。证据见 [17 §3.7](17-VERIFICATION.md)。**别再重复验**；P6 浏览器中转已于 2026-12-24 真机通过正常链路（[17 K60](17-VERIFICATION.md)） |

## 4. **还没修好的（接手第一件事）**

### 4.2 弹窗皮肤剩余项

单列布局（方案 B，动 `eagle-bridge-ui.js` 结构并核对 DOM ≤60）、`.bridge-info` 的 ⓘ 字体字符（[09-UI](09-UI.md) §4.7 禁止）、tooltip 缺滚动关闭、候选行缩略图单独圆角、`P-105`「12 行」在 574px 下物理不可达、次级文字对比度低于 WCAG AA。

### 4.3 测试残留

- `E:\Users\MSI\Downloads\留底下载器\已完成\`：真产物（新片场/抖音/B 站等）**别删**；测试残留（如早期 82,591 B 背景音 mp3）可删。2026-12-24 P6 验收的两条产物（`HTML视频.mp4` 4,006,019 B、`HTML Video.mp4` 788,493 B）也是验收残留，本机策略拦删除、留在原地。
- `debug\` 调试采集有意保留（用户排查材料，设置页「清理缓存」可清）；DB 旧计划记录是用户数据，用任务页删除。
- 安装目录备份 exe 定期只留最近 1–2 个。

### 4.4 未真机验证的站与路径

- **P6 浏览器下载模式**：**2026-12-24 真机通过**（通用视频页：弹窗点「下载到电脑」→ 上传 → 合并 → `completed`，产物 ffprobe h264 1920×1080 + aac）；关掉浏览器下载模式后的直链兜底同轮通过。**403 快失败已验**（2026-12-24 21:09）：抖音视频轨 403 时计划 **0.10 秒**转 `failed`（`upload_aborted`），日志带脱敏原因 `媒体地址返回 403`，不再静默挂 5 分钟；见 [17 K60](17-VERIFICATION.md)。**局限仍在**：源站只认页面上下文发起的请求时（抖音视频轨就是这种），扩展上下文取源恒 403、加请求头修不了，**下载本身仍然失败**——现在只是失败得又快又可诊断；要真能下需新增「页面上下文取字节」传输（架构级，本轮未做）。
- **Instagram 扩展侧**：有专用适配器，后端 DASH 双轨合并已 E2E 通过；**扩展侧已于 2026-12-05 真机通过**——首页无限流多帖出「@作者 · 文案」帖子级标题（hook 级 `titleTemplate`），轮播帖详情按「视频 1/N」拆分并支持「全部下载」，清单档位可选。**Vimeo 观看页、Behance（内嵌 Vimeo + Adobe CCV）同日真机通过。**
- **抖音精选（信息流卡片，2026-12-25 真机）**：**直链路径通过**——同一精选页连下 5 条 `direct/direct` 计划（`mergeMode=av`；第 5 条是第 3 条的重复提交，落盘 `… (1).mp4`）全部 `completed`，`ffprobe` 全部 h264 1920×1080 + aac（证据见 [17 §3.7](17-VERIFICATION.md)）。**页面占位路径未通过**：正在播放的那条视频在采集里没有任何直链候选（52 条直链属于 feed 里另外 26 条视频），点占位建的计划 2 秒内 `failed`、`errorCode=douyin_session_expired`；日志 `page_resolve_attempt attempt=1 with_runtime_headers=true header_names=Cookie,Origin,Referer exit_code=1 outcome=site_error`——**Cookie / Origin / Referer 都带上了仍然失败，且 `site_error` 不重试**。本机可确认的只有「带齐会话头仍失败」；「缺的是 `aweme/detail` 的请求签名、不是 Cookie」来自外部资料（两份独立实测 + 提取器源码片段），本机按 B-722 不记录 yt-dlp stderr、未本地复核；上游 [PR #17826](https://github.com/yt-dlp/yt-dlp/pull/17826) 经 GitHub API 核实仍 `open` 未合并（[17 K61](17-VERIFICATION.md)）。三条候选修法都不成立，**本轮零代码改动**。可用替代路径（**文档记载，本次未验**）：打开 `douyin.com/video/<id>` 详情页再提交（hook 只在详情页有 `aweme_detail`，见 §8 第 13 条）。**K55 / K36 仍未被真实抖音验证**：这批地址探测为 `206` 直出、无 `Location`（[17 K62](17-VERIFICATION.md)）。
- **两条关键根因（别再猜错方向）**：
  1. **B 站 `output_no_video`**：不在发现层，在生产路径 `internal/app/downloader.go` 的 `planRunner.Run` 曾自己拼 `media.Request`、**没传 `Tracks`** ⇒ 只下视频。已改成复用 `service.EngineRequest` 映射。
  2. **新片场 403**：CDN（`xpccdn`）**只认带 `Range` 的请求**（浏览器 `<video>` 总带 Range；无 Range → 403）。**不是签名时效/WAF/防盗链**。通用修复在 `openMedia`（日志 `direct_range_retry`）。

### 4.5 YouTube「通用下载」（2026-12-26 已修复并真机验证；K59 的「出口环境」定论已被推翻）

- **结论**：解析失败由扩展带过来的**浏览器会话头**引起——页面占位候选带 `referer` / `origin` / `user-agent`（`content-script.js`），`eagle-bridge.js` 再补 `chrome.cookies.getAll` 的 Cookie（含 HttpOnly 与登录态）；同一地址**不带 `runtimeHeaders`** 的对照计划在桌面端**解析通过**（[17 K53](17-VERIFICATION.md)）。
- **已裁决并实施（2026-12-24，判据仍待验——2026-12-26 的端到端验证用的是不带 `runtimeHeaders` 的公开视频计划）**：桌面端 P4 改为「带运行时请求头解析失败 → 去掉全部运行时请求头再试一次」，只重试 yt-dlp 非零退出且适配器未翻译出站点错误码、解析输出无法理解两类；调用方取消、工具超时或启动失败、输出超限被截断、适配器已翻译出站点错误、本来就没有请求头**不重试**；扩展侧不改（抖音依赖会话 Cookie）。口径见 [17 K56](17-VERIFICATION.md)。
- **根因（2026-12-26 定论）：随包解析器过期半年**——旧版 `2026.06.09` 解析成功，但产出的地址缺 `n`、带 `rqh=1`，取字节必然 `HTTP 403`；同一条代理、同一出口换成 `2026.12.12` 后同一视频 100% 下完。**不是出口 IP、不是我们的代码、不是缺 Cookie，PO Token 也不是必要条件**（新版地址同样无 `pot`）。K59 当时把 403 定论为「本机出口环境」，缺的关键对照正是「同一出口换新版解析器」，补上后结论反转（[17 K59](17-VERIFICATION.md)）。
- **已实施**：随包 `media-tools/yt-dlp.exe` 升到 `2026.12.12`（SHA-256 与官方一致）、选轨改「分辨率 → 直链优先 → 码率」、双轨含清单改走 FFmpeg 双输入、诊断页与诊断导出加解析器过期提示（90 天阈值，只提示不阻断）；规范落点与证据见 [17 K66](17-VERIFICATION.md)。
- **真机验证（2026-12-26）**：单轨计划 `p_7dfe1e1e…`（629,172 B，h264 320×240 + aac）与双轨计划 `p_6b9e441f…`（16,273,134 B，vp9 3840×2160 + aac）均 `completed`、ffprobe 通过。
- **仍未验 / 未修**：清单轨双输入分支未端到端验证（实测视频每个分辨率都有直链）；**M10 登录会话下载仍未修复**（本轮只测公开视频）；抖音未回归。
- **副作用（2026-12-26 回归发现，未修）**：解析器升级解锁了 B 站 1080p，而选中的 format 30080 会 302 跳到 `yirujs.com`（跨注册域），被 [ADR-007](adr/ADR-007-redirect-same-registrable-domain.md) 拒绝——这条视频从「能下 480p」变成「下不动」，修法待用户裁决（[17 K68](17-VERIFICATION.md)）。
- **别再重复排查**：解析侧的会话头、网络与代理、yt-dlp / deno 副本、地址规范化、输出体积、工具超时都已实测排除；取字节侧的 403 根因是随包解析器过期（见上），**不要再往「换出口节点」方向查**。
- **可诊断性缺口**：桌面端按 B-722 不记录 yt-dlp 的 stderr，`page_resolve_failed` 的失败日志连退出码都没有。
- **与 M10 同源，别宣称已修复**：本次定位只证明「不带会话凭据时该地址可解析」，**不构成 M10 的修复**；「浏览器下载模式」仍是用户侧退路。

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

cd $root ; wails build -s   # postBuildHooks 会一并产出 build\bin\liudi-capture.exe（阶段 5）
# 改过 adapters/*/adapter.json 必须先重新生成扩展侧声明：
& '.\build\gen-site-adapters.ps1'

Get-Process | Where-Object { $_.ProcessName -like '*留底*' } | Stop-Process -Force ; Start-Sleep 2
$exe = Join-Path $dst '留底下载器.exe'
Copy-Item -LiteralPath $exe -Destination (Join-Path $dst ('backup-exe-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.exe')) -Force
Copy-Item -LiteralPath (Join-Path $root 'build\bin\留底下载器.exe') -Destination $exe -Force
# 捕获子进程（阶段 5）：必须与主 exe 同目录，缺失时「开始捕获」报 capture_spawn_failed
Copy-Item -LiteralPath (Join-Path $root 'build\bin\liudi-capture.exe') -Destination (Join-Path $dst 'liudi-capture.exe') -Force
# 扩展与适配器（改过 extension/ 或 adapters/ 必须做）
robocopy (Join-Path $root 'extension') (Join-Path $dst 'extension') /MIR /NJH /NJS /NP /NDL
robocopy (Join-Path $root 'adapters') (Join-Path $dst 'adapters') /MIR /NJH /NJS /NP /NDL

Start-Process -FilePath $exe -WorkingDirectory $dst
Get-Content "$env:LOCALAPPDATA\LiudiDownloader\logs\liudi.log" -Tail 10 -Encoding UTF8
# 期望：restore_checked → tools_ready → adapters_ready count=9 → api_listening addr=127.0.0.1:47652
#       → bootstrapped → [WebView2] Environment created successfully → ui_attached
```

**注意**：备份 exe 每次部署新增一个（~19 MB/个），定期只留最近 1–2 个；改完扩展或适配器后必须让用户 `chrome://extensions` 点「重新加载」（⟳）+ F5，三者（生成物/部署/重载）缺一不生效。

## 7. 门禁（改完必须全绿，全部实测可用）

```powershell
cd $root
gofmt -l internal ; go vet ./... ; go build ./... ; go test -count=1 ./...
& '.\tools\Check-ContractCoverage.ps1'      # 期望 RESULT: OK（B 120 / P 10 / A 23；回归表 56 行：A 43 · A+M 12 · M 1）
& '.\tools\Check-BrandVersion.ps1'          # 期望 OK - all 4 sources report 2.0.0
& '.\build\gen-site-adapters.ps1' -Check    # 期望 OK（当前 8 adapters）
Get-ChildItem tests/js/test_*.js | ForEach-Object { node $_.FullName; "exit=$LASTEXITCODE $($_.Name)" }  # 34 个文件
cd frontend ; $env:CI='true' ; pnpm test     # vitest 340/340（18 个测试文件）
```

**gofmt 基线（已收口，2026-12-24）**：本机 `core.autocrlf=true`，但 `.gitattributes` 已加 `*.go text eol=lf`，8 个既有 CRLF 基线文件已转 LF，`gofmt -l internal` 现**无输出**（历史与判据见 [17 K54](17-VERIFICATION.md)）。新增文件一律写 **LF** 并保持 gofmt 干净。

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
13. **抖音 hook 只在 `/video/<id>` 详情页有 `aweme_detail` 响应**；`jingxuan?modal_id=` 推荐流页不发该接口（靠裸流通道 `unboundStreamRoles`）。改 `adapters/*`/`extension/*` 后必须重跑 `gen-site-adapters.ps1` + 重载扩展 + F5，三者缺一不生效。**2026-12-25 补充**：精选页的「页面占位」候选走桌面端 yt-dlp 解析时恒 `douyin_session_expired`——适配器把 yt-dlp 的 `Fresh cookies (not necessarily logged in) are needed` 映射成这个码；**带齐 Cookie / Origin / Referer 仍然 `site_error`，别再去试「补 Cookie / 换 UA / 加 Referer / 刷新页面」**（本机已确认带齐会话头仍失败；「缺的是请求签名」来自外部资料，见 [17 K61](17-VERIFICATION.md)）。
14. **`pageData.hooks` 的 `streams[].path` 用 `[]` 才是逐元素展开**（如 `bit_rate_audio[]`）；不写 `[]` 取到整个数组、产不出候选。
15. **扩展 `page-hook.js` 的注入在 document_start**（MAIN world）；若 hook 不生效先确认扩展已重载、页面已刷新、`window.__liudiPageHook === true`。
16. **观看页的播放器可能不在页面里**：Vimeo 独立观看页（`vimeo.com/<id>`）是顶层 `<video src="blob:…">` + MSE，HTML 里既没有 `playerConfig` 也没有播放器 iframe（只剩 `player.vimeo.com/static/proxy.html`），`pageData` 永远取不到；配置只在 `https://player.vimeo.com/video/<id>` 播放器页（部分视频匿名 401、带会话 Cookie 200）。修法是声明式 `pageData.request` 的 `html`/`scriptMarkers`/`credentials`（[17 §3.8 K14](17-VERIFICATION.md)），不是站点代码。判据：采集里 `pageData.reason=not_found` 且候选只有 `vod-adaptive-*.vimeocdn.com` 裸分片。

## 9. git 状态

- **工作区干净**；2026-12-30 按用户要求把累计改动（2026-12-26 起的 YouTube 修复 + 本次全仓文档同步，共 34 个文件）一次提交并推送到 `origin/main`；上一次提交是 `2b1b459`（推送后 git 状态一致性修正）。`docs/handover.md` 已跟踪。
- **不要 commit、不要 push**，直到用户明确要求（AGENTS.md §4：工作区改动由用户自己决定何时提交）。

## 10. 下一步（按优先级）

> **最高优先的阻断项已裁决并实施**：抖音直链跨源重定向（K36）已于 2026-12-24 裁决为「scheme 相同 + 端口相同 + 可注册域（eTLD+1）相同即跟随，主机名不同时剥离 `Cookie` / `Authorization` / `Proxy-Authorization`，IP 字面量主机仍要求主机完全相同」并实施（[ADR-007](adr/ADR-007-redirect-same-registrable-domain.md)、[05 §4.1](05-DOWNLOAD.md)、[17 K55](17-VERIFICATION.md)），**真机待验**。**2026-12-25 复核：仍未被真实抖音验证**——当日 5 条抖音直链计划全部 `completed`，但对真正下载的 4 个 `groupKey` 各发一次不跟随重定向的 `Range: bytes=0-0` 探测，4 条全部 `206`、无 `Location`（这批地址本身不重定向）；且成功路径本来就不打重定向日志，「日志里没有重定向事件」既不能证明走了、也不能证明没走（[17 K62](17-VERIFICATION.md)）。本节只列不依赖规范变更的现场动作。

1. **真机验证视频号捕获与诊断导出**（[17 §3.8 K39–K41](17-VERIFICATION.md)）：部署带 `liudi-capture.exe` 的构建 → 装证书 → 开始捕获 → 微信播放 → 页内与桌面下载 → 停止后确认系统代理恢复；诊断页导出一次并「打开导出目录」。**M5 高清仍未通过**，不要宣称视频号高清可用。
2. ~~真机验证 P6 浏览器下载模式~~：**2026-12-24 已通过**（正常链路 + 直链兜底，见 [17 K60](17-VERIFICATION.md)）；**403 快失败也已验**（0.10 秒失败 + 脱敏原因）。
3. ~~补验 Instagram 扩展侧~~：**已于 2026-12-05 真机通过**（首页多帖出帖子级标题、轮播「视频 1/N」全部下载可用；后端 DASH 双轨合并早前已 E2E 通过）。
4. **弹窗皮肤剩余项**（§4.2）。
5. 有余力：`docs/14` 的 ZCOOL 站点声明（目前 generic 能下，未补专用声明）。
6. **YouTube 会话头修法已裁决并实施**（[17 K53 / K56](17-VERIFICATION.md)）：桌面端 P4「带运行时请求头解析失败 → 去掉全部运行时请求头再试一次」，只重试 yt-dlp 非零退出且适配器未翻译出站点错误码、解析输出无法理解两类；调用方取消、工具超时或启动失败、输出超限被截断、适配器已翻译出站点错误、本来就没有请求头**不重试**；扩展侧不改（抖音依赖会话 Cookie）。**判据仍待验**（2026-12-26 的端到端验证用的是不带 `runtimeHeaders` 的公开视频计划），**不构成 M10 的修复**。
7. **抖音页面占位路径（等上游，别自己造轮子）**：等 yt-dlp [PR #17826](https://github.com/yt-dlp/yt-dlp/pull/17826) 合并后升级 `media-tools` 的 yt-dlp 再复验；复验判据 = 同一精选页提交页面占位后计划不再 `douyin_session_expired`。**不要**为此改公共发现代码或自建抖音解析器（[14](14-SITE-ADAPTERS.md) 八步流程、A-105 / A-118）。要补「正在播放的那条没有直链候选」的声明只差一次登录态页面观察（调大采集的 `network` / `performance` 上限后重采，或在已登录页面读一次 `__INLINE_PLAYER_DATA__` 的结构），拿到结构后改动只在 `adapters/douyin/adapter.json`、下载路径一行不动（[17 K61 / K63](17-VERIFICATION.md)）。另：适配器给用户看的文案是「抖音需要当前浏览器的新鲜会话，请刷新抖音页面后重试」，对这条路径无效——**是否改文案待用户裁决，本轮未动 `adapters/`**。YouTube 公开视频已端到端验证（[17 K66](17-VERIFICATION.md)），**M10 登录会话下载仍未修复**。

**2026-11-30 ~ 12-02 已做完**（已提交）：A+B 验证协议与 B 站 `mark_completed_failed` 修复（T5）、docs/17 验证协议（T1–T4）、新片场声明式页面 API（T10）、扩展 UI 16 项（T11）、抖音页面 hook 通道（T12）、采集攻克流程沉淀为项目级 skill `liudi-verification`（T13）、抖音分轨默认合并（T14，真机 PASS）。证据全部在 [17](17-VERIFICATION.md)。

**交接时的最后一句**：桌面端下载引擎本身是好的（直链、站酷、B 站、新片场、抖音都成功下过），卡住的都是**每个站点的取址与防盗链**——按站点逐个收口，不要改公共发现代码让某个站点通过（[14](14-SITE-ADAPTERS.md) 八步流程）。

## 11. 视频号「不会捕获」：根因、已定契约与待实现清单（2026-12-13）

> 本节是**接手第一件事**。规范已按本节契约改完（§11.4），**后端与前端已于 2026-12-13 实现完毕并通过自动门禁**；§11.6 的真机验证步骤仍然有效，但 2026-12-13 深夜复验**未通过**：微信 4.2.1.11 的流量完全不进捕获代理（[17 K43](17-VERIFICATION.md)），现场与下一步见 **§11.8**，待决项见 §11.7。

### 11.1 根因（已定位，别再猜）

1. **系统代理被其他软件抢占**：捕获启动时写入 `ProxyEnable=1 / ProxyServer=127.0.0.1:<捕获端口>`，随后被 FlClash（`iKuuuVPNCore`，`C:\Program Files\FlClash\app\iKuuuVPNCore.exe`，监听 `127.0.0.1:7890`）改回 `7890`；微信 `WeChatAppEx` 的连接全部指向 7890，**一条也不进捕获代理** → 候选 0 / 观察 0。
2. **界面谎报「已应用」**：`capture.State.ProxyApplied` 是启动时写死的快照，捕获期间从不回读注册表，所以既不报警也不提示。
3. **页面在捕获开始前就已加载**：bridge 只在页面重新加载时注入；参考项目同样要求「退出当前视频并重新进入播放」。

2026-12-13 19:57 现场：主进程 PID 34784、捕获子进程 PID 34112（19:41:59 启动，端口 7184）、系统代理 = FlClash 的 7890。

### 11.2 现场证据（可复现）

```powershell
# 凭据里我们写的是什么（applied 才是我们写的）
Get-Content (Join-Path $env:LOCALAPPDATA 'LiudiDownloader\proxy-restore.json') -Raw -Encoding UTF8
# 现场是什么（被改写后 ProxyServer 变成 7890，ProxyOverride 里没有 finder 条目）
Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings' | Select-Object ProxyEnable,ProxyServer,ProxyOverride,AutoConfigURL
# 谁占着 7890
Get-NetTCPConnection -LocalPort 7890 -State Listen | ForEach-Object { Get-Process -Id $_.OwningProcess | Select-Object Id,ProcessName,Path }
# 微信连到哪
$w = @((Get-Process | Where-Object { $_.ProcessName -like '*WeChat*' -or $_.ProcessName -like '*Weixin*' }).Id)
Get-NetTCPConnection -State Established | Where-Object { $w -contains $_.OwningProcess } | Select-Object OwningProcess,RemoteAddress,RemotePort
```

### 11.3 捕获链路本身是好的（别再怀疑链路）

2026-12-13 用 curl 经捕获端口自测，证书信任链、TLS 终止、bridge 注入、隧道与出网全部正常：

```powershell
$root = Join-Path $env:LOCALAPPDATA 'LiudiDownloader\certs\root.pem'
# 200，且响应里已注入 bridge 脚本（/__download_station_wechat__/bridge.js?token=…）
curl.exe -sS -x http://127.0.0.1:7184 --cacert $root --ssl-no-revoke -o NUL -w "code=%{http_code} size=%{size_download}" --max-time 25 "https://channels.weixin.qq.com/"
# 404：走隧道、不终止 TLS（B-704 正确）
curl.exe -sS -x http://127.0.0.1:7184 -o NUL -w "code=%{http_code}" --max-time 25 "https://finder.video.qq.com/"
# 200：普通流量透明转发
curl.exe -sS -x http://127.0.0.1:7184 -o NUL -w "code=%{http_code}" --max-time 25 "https://example.com/"
```

拦截主机与参考项目一致（`channels.weixin.qq.com` + `res.wx.qq.com` 终止 TLS，`finder.video.qq.com` 绕过）。**curl 必须加 `--ssl-no-revoke`**：叶证书没有 CRL/OCSP，Schannel 会因「吊销状态未知」拒连——这不是证书链问题（Chromium 不做吊销检查）。

### 11.4 已定契约（规范已改，代码已实现）

| 文档 | 内容 |
| --- | --- |
| `docs/02-BEHAVIOR.md` | 新增行为条目：捕获期间系统代理被改写必须现场发现并告知；重新接管只由用户触发；停止时把抢占者的设置原样还回去；**不得自动抢** |
| `docs/04-INTERFACES.md` | §3.3.6 `capture.State` 11→14 字段（`proxyLost` / `proxyNotice` / `proxyStats`）；§3.2 绑定 `CaptureReacquire()`；§5.2 父→子方法 4→5（`set_upstream`）；§5.3 `state` 带 `proxyStats`；§3.3.9 诊断导出的捕获分组加 `proxyLost` / `proxyStats` |
| `docs/06-WECHAT.md` | 新增 §7.6「检测与重新接管」：归属判据、2 秒轮询 + 1 秒 `state` 超时、重新接管七步、停止归属；§7.5 子进程边界句同步 |
| `docs/09-UI.md` | 视频号页系统代理卡改现场三态 + 「重新接管流量」次按钮；状态卡数据驱动提示；只读「代理诊断」区 |
| `docs/11-ACCEPTANCE.md` | T-WX-21（被改写→重新接管→停止还回抢占者）、T-WX-22（`set_upstream` 校验与热替换）、T-WX-23（计数无秘密、轮询阈值） |
| `docs/17-VERIFICATION.md` | §3.8 K42（本次真机现场与待验项） |
| `docs/adr/ADR-005` | 补充决策：检测 + **手动**重新接管，不自动抢（B-719、参考项目 1.6.x「修复代理冲突」经验） |
| `docs/12-CONVENTIONS.md` | §4.6 允许进入导出的捕获代理事实（`proxyLost` + 十项 `proxyStats`，作为 stderr 透传的替代出口）；§5.2 新增 T7：新增绑定方法必须带来用例 |

### 11.6 真机验证步骤

1. **先重新构建**（`wails build` 只能输出到 `build\bin`，**必须先关闭正在运行的留底下载器与捕获子进程**），再验证链路：视频号页「停止捕获」→「开始捕获」（会把 FlClash 的 7890 串成上游）→ 在微信里**退出视频号页面再重新进入**并播放 → 候选应增长。（2026-12-13 收尾时**未重新构建**：运行中的 exe 仍是旧版本，本节第 2、3 步的契约验证必须先构建。）
2. **新构建验证契约**：开始捕获后到 FlClash 里重开系统代理 → 视频号页应显示「已被其他软件改写」+ `proxyNotice` → 点「重新接管流量」→ 恢复已应用 → 停止捕获 → 系统代理应等于**抢占者**的值。
3. **计数核对**：代理诊断区 `connectionsHandled` / `tlsIntercepted` / `bridgeServed` / `htmlInjected` 应随播放增长；`tlsFailed` 持续增长说明证书信任有问题。

### 11.7 待决与已知缺口

- **gofmt 门禁已转绿**（2026-12-24）：8 个既有 CRLF 文件已收口为 LF，`.gitattributes` 已加 `*.go text eol=lf`；`gofmt -l internal` 现无输出。
- **启动前不校验上游可达性**：系统代理指向已失效的回环端口时，捕获期间会连带断网（本轮未纳入）。
- **FlClash 是否会再次抢回**：19:41:59 写入后至少维持数分钟才被改写，像事件驱动而非持续监听——需真机观察；若持续抢回，只能让用户在 FlClash 里关掉系统代理。
- **构建**：`wails build` 只能输出到 `build\bin`（无输出目录选项），**构建前必须先关掉正在运行的程序**。
- **`docs/01` §6 未同步**：系统代理机制叙述没提 `proxyLost` 与重新接管（门禁不报，2026-12-13 按「不扩大范围」未改）。

### 11.8 2026-12-13 深夜真机复验现场（未解决，2026-12-14 记录）

> 用户要求「问题未解决，先记录」。本节记录事实与下一步，本轮未改代码；同一条边界见 [17 K43](17-VERIFICATION.md)。

**现场（2026-12-13 22:32–22:48）**：新构建（含 `set_upstream` / `Reacquire` / 十项统计）启动后点「开始捕获」，系统代理写成 `127.0.0.1:3927`（界面「已应用」）；代理诊断随微信播放增长（已处理请求 17 / TLS 已解析 13 / 已注入页面 1 / 已插桩脚本 9 / 上游失败 0），**候选 0**。同一时刻 `WeChatAppEx` / `Weixin` 的连接全是 **IPv6 直连腾讯**，没有一条连到 3927；微信每次打开视频号都新起一个 `WeChatAppEx` 容器进程。捕获期间系统代理被外部反复改写（`ProxyEnable` 1↔0、`ProxyServer` 回 7890 或残留 3927），**FlClash 进程当时并未运行**，改写来源未定。用户反馈：「我只要开启了代理就会一直白屏」「我们的程序没有收到微信流量」。

**已做的外部修改（用户机器上的微信配置，非仓库代码）**：按参考项目 issue #604 的社区方案，把两份微信 `engineConfig.json` 的 `featureSwitch.handleFinder` 由 `true` 改为 `false`（路径 `C:\Users\MSI\AppData\Roaming\Tencent\xwechat\radium\users\<uid>\xworker\liteapp\local\packages\ilinkres_uzhblidb\engineConfig\15\dist\engineConfig.json`，两个 uid 各一份）；备份在 `%TEMP%\dsh-bak\engineConfig-*-20261213-224016.json`；微信完全退出后重启，配置未被覆盖回 `true`。**恢复方法**：用备份覆盖回去，或把该键改回 `true` 后完全退出微信再启动。

**为什么这次没成（顺序错误，尚未验证）**：旧实验是「先重启微信、后开捕获」——容器启动时系统代理还是关闭的，之后开捕获不会让已启动的容器重新读代理。**「先开捕获 → 微信退出视频号页面 → 重新打开视频号（新建容器读代理）→ 播放」的顺序尚未验证**，这是下一步第一件事。

**若顺序也无效：LiteApp 注入（参考项目已有实现）**：`E:\AIWork\0GitWork\wx_channels_download` 已为微信 4.2 的 LiteApp 形态做了注入支持——`pkg/scraper/wxchannels/liteapp.go`（687 行，匹配 `res.wx.qq.com` 的 libpag SDK 脚本并在响应末尾追加 runtime 注入脚本）+ `inject/runtime.js`（366 行，只在 `liteapp.weixin.qq.com` 生效）+ `/__assets/wxchannels/liteapp/bootstrap` 端点。该方案与我们的代理架构不冲突（同样在 TLS 终止后改写响应），但要新增 liteapp 专用的注入与协议分支，工作量不小。

**白屏待查点（未证实）**：①`internal/wechat/proxy.go` 的 `decodeBody` 只解 gzip/deflate——上游若回 `br`/`zstd`，注入逻辑会把压缩体当明文改写并删掉 `Content-Encoding`，页面必然白屏；②`internal/wechat/inject.go` 的 `InstrumentJS` 对大型 bundle 做字节级括号计数改写，可能破坏语法。

**下一步（按优先级）**：①顺序复验（§11.6 第 1 步的改版）：先开捕获 → 微信退出视频号页面 → 重新打开 → 播放，观察 3927 是否出现 `WeChatAppEx` 连接、`bridgeServed` / `htmlInjected` 是否增长、候选是否出现；②若顺序无效，先确认白屏是否与注入有关（用 curl 经 3927 拉 `channels.weixin.qq.com` 看是否 200 且可渲染，或临时关掉 HTML/JS 注入对照）；③若 LiteApp 确实不走代理，按参考项目 `liteapp.go` + `runtime.js` 方案补注入（需用户确认再动大改）；④**不得**宣称视频号捕获已修复或 M5 已修复。
