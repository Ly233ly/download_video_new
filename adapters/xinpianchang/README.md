# 新片场

| | |
| --- | --- |
| ID | `xinpianchang` |
| 层 | **L1（纯声明）**——身份规则与抓取开关全部由 `adapter.json` 表达，无 `extension.js` |
| 状态 | **尚未人工核对**（`updatedFor: null`）——证据来自 2026-10-17 调试采集（`debug/capture-20261017.jsonl`），不是按新架构人工浏览核对 |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`xinpianchang.com` 与其全部子域（含 `www.` 与 `edu.` 编辑器子域）。

覆盖：内容页 `/a<数字>`（6–30 位数字，如 `/a13825133`），带尾斜杠、查询串、锚点均可。取不到 ID 的页面**不产生候选**（`requireId: true`）。

**不覆盖**：首页与信息流（`/recommend`）、专题/课程列表页（如 `edu.xinpianchang.com/subject/35`）、任何非 `/a<数字>` 路径——这些页面没有可归属的视频，扩展只应回退到通用路径。

---

## 2. 抓取方法

**关键实测（2026-10-17）**：新片场视频页 `https://www.xinpianchang.com/a13825133` 的 `<video src>` 是**真实 MP4 直链**（`us-xpc5-l2.xpccdn.com/.../*.mp4?e=…&j=…`，响应头 `application/octet-stream`、ISO MP4、19,542,706 字节、时长 94.64 秒、`readyState=4`）。**请求必须带 `Range` 头**（如 `Range: bytes=0-`）才返回 206 分段；不带 Range 的裸请求会被 CDN 当成非播放器/非媒体请求回 **403**（浏览器 `<video>` 发媒体请求时总带 Range，所以浏览器能播、旧版 IDM 能下；桌面端已由通用 `internal/media/downloader.go` 的 `openMedia` 补 Range 重试覆盖，见 [05 §4.1](../../docs/05-DOWNLOAD.md)）。因此媒体直链本身不需要 Referer/Origin/Cookie。

这与旧结论并不矛盾：**页面地址**（`https://www.xinpianchang.com/a<id>`）对非浏览器请求回 403（⻅ [handover §3.3](../../docs/handover.md)），但**媒体直链**可以直接下载。因此：

1. **桌面端页面解析（P4）不可行**——本适配器**不声明** `resolve.canonicalizePageUrl`，也不会有 `page` 候选被当作直链。
2. 扩展侧候选来自两个通道：
   - **通用直链通道（主修复）**：`<video>` 元素的 `src` 是 http 直链（不是 blob），由 `capture.allowDirectStream: true` 放行。实测视频页的 `<video src>` 就是真实 MP4 地址，这是新片场候选的来源。
   - **播放器绑定的媒体请求**：播放器发起的 MP4 请求（实测响应 `application/octet-stream`、组键 `frame-0:player-…`）作为网络层候选上报。
   **`capture.allowUnboundStream: true` 只是兜底**：该开关放行的是"没有播放器绑定、且 MIME 为 `video/*` / `audio/*`"的裸请求（判据见 `extension/js/background.js` 的 `unboundPageMedia`）。实测新片场的 MP4 裸请求响应是 `application/octet-stream`，**不满足该 MIME 门限**——这类请求能否成为候选取决于它是否被播放器绑定（实测是绑定的），`allowUnboundStream` 只防"某天 CDN 改回 `video/mp4` 且请求不再绑定播放器"的回归。
3. **刻意不声明 `capture.unboundStreamRoles`**：直链是单文件完整 MP4（视频与音轨在同一文件里）。若声明 `.mp4 → video`，候选会被当成"显式视频轨"走分轨合并（ffmpeg 只 map 视频流），**文件里的音轨反而被丢掉**；不声明时候选落为普通文件，界面默认直链下载（direct），完整文件原样保存。分轨声明是给 B 站那种音视频**分离**的 DASH 用的（[14 §5.6](../../docs/14-SITE-ADAPTERS.md)）。

页面里还观察到页面背景音（`oss-xpc0.xpccdn.com/.../*.mp3`）与客服音效（`visitor-static.meiqiacloud.com/.../*.ogg`）——它们不是视频内容，由通用过滤与用户选择处理，本适配器不特殊对待。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 视频 ID | `identity.urlRules` 第一条按 URL pathname `/a<数字>` 取 `$1`；第二条文本规则兜底（同一 ID 从任意文本里抽） |
| 页面地址 | `identity.canonical`：`https://www.xinpianchang.com/a{id}`（`edu.` 等子域入口收敛到 `www.`） |
| 标题 | **不声明 `title`**——走通用启发式（页面 `<title>` / og 标题）。2026-10-17 采集到视频页 `<video>` 的 `title` 是通用文件名，故未编造模板 |
| 封面 | **不声明 `metadata`**——走通用封面链（`og:image` / 页面大图） |
| 视频源 | `<video src>` 的真实 MP4 直链（通用直链通道）+ 网络层的 MP4 请求（裸流通道） |
| 容器 | `capture.containers: ["video"]`：只认页面里的 `<video>` 容器 |
| 主播放器 | `capture.primarySelection: "current-player"`：视频页只有一个主播放器（推荐/列表页没有 `<video>`，不会误报） |

---

## 4. 与通用路径的差异

| 项 | 通用（generic） | 新片场 | 原因 |
| --- | --- | --- | --- |
| 直连流 | 只认 blob 源（`requireBlobSource: true`、`allowDirectStream: false`） | **允许直连**（`allowDirectStream: true`、`requireBlobSource: false`） | 播放器给的就是 http 直链，不放行等于"一个候选都没有" |
| 裸请求 | 隐藏（技术资源计数） | **兜底放行**（`allowUnboundStream: true`） | 只对"无播放器绑定 + MIME 为 `video/*`/`audio/*`"的裸请求生效；实测 octet-stream 请求靠播放器绑定进入候选（见 §2） |
| 裸流分轨 | 不适用 | **不声明** | 单文件完整 MP4，拆轨会丢音轨（见 §2） |
| 身份 ID | 可选 | **必需**（`requireId: true`） | 首页/专题页也会请求媒体片段，没有内容 ID 无法归组 |
| 页面解析 | 可用 | **不可行**（不声明 `resolve`） | 页面地址对非浏览器请求 403；直链已足够 |

**为什么不放宽 generic**：`generic` 的"只认 blob 源"是两条既有测试钉住的设计决策（[handover §4.2](../../docs/handover.md)）。新片场需要的是**站点级**放开，因此按 [14 §5.6](../../docs/14-SITE-ADAPTERS.md) 的"只覆盖 capture 的声明"方案建适配器（这正是 §12 的 `SA6` 里列的出路之一）。

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | **尚未人工核对**（`updatedFor: null`）：证据全部来自一次调试采集，未按新架构人工浏览确认（**真机下载已成功**，见 [handover §11.7](../../docs/handover.md)） | 待人工核对 |
| 2 | **页面上的「页面视频 · 最佳可用」候选（`resolver: page`）URL 是页⾯地址**：桌面端把它当直链会 403。扩展侧默认选择逻辑已修复（同组有真实媒体时不再让 resolver 抢默认、默认激活组优先真实媒体），**2026-10-17 22:58 真机验证通过** | 已解决 |
| 3 | 未观察到 HLS/m3u8 形态：采集到的播放器请求都是 MP4 直链；若该站改版为 HLS，裸流通道仍会捕获 `.m3u8` 并经通用清单路径处理 | 待观察 |
| 4 | 标题/封面走通用启发式，可能不如站点专用模板准确 | 设计如此（无人工核对前不编造声明） |
| 5 | **`application/octet-stream` 的裸请求存在盲点**：`allowUnboundStream` 的判据只认 MIME 为 `video/*` / `audio/*` 的裸请求。若某天播放器请求不再被播放器绑定、响应仍是 `application/octet-stream`，它不会成为候选（DOM 直链通道通常仍能兜住） | 设计如此（真机已验证直链通道可下） |

---

## 6. 验证方法

### 手工

1. 打开 `https://www.xinpianchang.com/a13825133`，等播放器出画面。
2. 打开扩展弹窗 → 应看到**真实 MP4 直链**候选（大小约 19.5 MB / 时长约 1:35），而不是只有「页面视频 · 最佳可用」。
3. 点下载 → 桌面端应走**直链下载**（`resolved_kind=direct`），不应改走页面解析（`route_fallback` 到 `page` 在该站必然 403）。
4. 打开 `https://www.xinpianchang.com/recommend` → **不产生**新片场适配器候选（首页无内容 ID）。
5. 打开 `https://edu.xinpianchang.com/subject/35` → 同样不产生候选（专题页）。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址/信号 → 视频 ID 的正反例（内容页、尾斜杠、查询串、锚点、编辑器子域、首页、短数字、非 a 前缀、信号里的完整地址、裸文本） | `tests/js/test_adapter_xinpianchang.js`（A–F 组） |

跨端方面：`internal/adapter/xinpianchang_test.go` 断言同一套身份规则与规范地址（`ResolveID`/`canonicalOf`），并钉住 `capture` 的三个开关与"不声明裸流分轨"这一取舍；`internal/adapter/adapter_test.go` 的 `TestLoad_RealAdapters` 断言加载与字段。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-10-17 | 建立适配器：`match`（主域 + 子域）、`identity`（`/a<数字>` 路径规则 + 文本规则、canonical、`requireId`）、`capture`（video 容器、current-player、允许直连、不要求 blob、允许裸流、**不声明分轨**）与 `fixtures/identity.json` | 2026-10-17 调试采集（`debug/capture-20261017.jsonl`）：视频页 `<video src>` 为真实 MP4 直链；**请求必须带 `Range` 头才 206（无 Range → 403，桌面端已由通用 `openMedia` 补 Range 重试覆盖）**；页面地址对非浏览器请求 403（[handover §3.3](../../docs/handover.md)、§11.7）；[14 §5.6](../../docs/14-SITE-ADAPTERS.md)、§11、§12 `SA6`；契约 A-101/A-110/A-111/A-112/A-114 |
