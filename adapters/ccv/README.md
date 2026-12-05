# Adobe CCV 播放器适配器（`ccv`）

> 层：**L1**（纯声明，无 `extension.js`）。
> 声明：[`adapter.json`](adapter.json)；生成物：[`extension/site-adapters.json`](../../extension/site-adapters.json)（由 `build/gen-site-adapters.ps1` 生成，禁止手改，A-105）。
> 最后核对：2026-12（按 2026-12-05 抓取方实测证据核对：Behance 作品页内嵌的 CCV iframe 与 `window.ccv$serverData`；媒体直链未在本机复测，见「验证方法」与「已知问题」）。

## 1. 匹配范围

| 项 | 内容 |
| --- | --- |
| 主机 | `www-ccv.adobe.io`（`match.hosts`，不含 `ccv.adobe.io`、`adobe.io` 等其它子域） |
| 优先级 | `priority: 100`（与其它站点适配器同级，高于 `generic` 的 0；主线里唯一命中 `www-ccv.adobe.io` 的声明） |
| 识别 | `^/v1/player/ccv/([A-Za-z0-9_-]+)/embed`（播放器 iframe 地址 `https://www-ccv.adobe.io/v1/player/ccv/<CCV_ID>/embed?api_key=behance1&bgcolor=%23191919`；查询参数不参与识别） |
| ID | CCV ID（`$1`，允许字母、数字、`_`、`-`） |
| canonical | `https://www-ccv.adobe.io/v1/player/ccv/{id}/embed`（主机在 `match.hosts` 内，含 `{id}`，A-119） |
| `requireId` | `false`：`/v1/player/ccv/...` 之外的页面（站点首页等）不产出页面解析候选，但仍允许通用路径工作 |
| 不覆盖 | **Behance 作品页本身**（`behance.net` / `www.behance.net` 归 [`adapters/behance/`](../behance/README.md)）；CCV 只负责播放器 iframe 自己的页面形态 |

## 2. 抓取方法

1. Behance 作品页里的自有视频是 **Adobe CCV 播放器 iframe**：`<iframe src="https://www-ccv.adobe.io/v1/player/ccv/<CCV_ID>/embed?api_key=behance1&bgcolor=%23191919">`（主机归本适配器，作品页归 Behance）。
2. iframe 文档里有一个内联 JSON 全局 **`window.ccv$serverData`**（标识符带 `$`，键名不能省）：
   `m3u8URL`（master 清单）、`mp4URL`（完整 MP4）、`posterframe`（海报）、`duration`、`ccvid`。本适配器只声明读取这个全局，不注入任何代码。
3. 内容脚本按 `manifest.json` 的 `all_frames: true` 注入**所有帧**；iframe 帧按 `location.hostname` 命中本适配器，走扩展的**子帧 `pageData` 通道**：在帧的 main world 读 `globalThis["ccv$serverData"]` → 按声明取两条流地址 → 以 `addMedia` 上报候选（`resolver: "page"`、`qualitySource: "page_data"`）。
4. 因为地址来自声明数据，**不需要**网络层裸流放行（不声明 `allowUnboundStream`）：iframe 的媒体请求即使被 webRequest 捕获，也仍按 B-205 当技术资源隐藏。
5. 媒体直链在 CDN（`cdn-prod-ccv.adobe.com`）上，实测**不需要 Referer/Cookie**：`m3u8URL` 与 `mp4URL` 直接 GET 均 200（mp4 完整 3,202,457 字节，`ffprobe`：h264 1024x576 + aac / 15.07s）；`master.m3u8` 含 576/720/1080 三档。桌面端按普通直链处理（`resolve.engine: yt-dlp` 只做兜底，候选本身是直链）。

`capture` 取值与依据：

| 字段 | 值 | 依据 |
| --- | --- | --- |
| `primarySelection` | `all` | 同一 iframe 声明产出 HLS + MP4 两条候选，都算同一个视频的可选来源，不能只留一个 |
| `allowDirectStream` | `true` | 清单/MP4 都是 http(s) 直链 |
| `requireBlobSource` | `false` | 站点不是 blob-only |
| `allowUnboundStream` | **不声明** | 候选由声明数据产出，不依赖网络裸流；放行只会让 `.ts`/`.mp4` 分片全部可见可提交（提交后端判 `fixed_range_fragment`），按 B-205 默认隐藏 |
| `containers` | **不声明** | iframe 内是 CCV 自己的播放器 UI，容器选择器不稳定；候选不从 DOM 选 |
| `unboundStreamRoles` | **不声明** | 没有核对过 CCV CDN 的轨道命名；裸流也不放行，无使用场景 |

`pageData` 取值与依据：

| 字段 | 值 | 依据 |
| --- | --- | --- |
| `globals` | `["ccv$serverData"]` | iframe 里 `window.ccv$serverData` 实测存在；`$` 在标识符里合法（JS 标识符允许 `$`），扩展按 `globalThis[name]` 原样读取 |
| `streams[0]` | `{role: "video", path: "ccv$serverData", urlPaths: ["m3u8URL"], ext: "m3u8"}` | 引擎要求 `path` 解析出的元素是**对象**，再用 `urlPaths` 在里面取地址；因此 path 指向 `ccv$serverData` 本身（Go 侧也要求声明了 path 就必须有 urlPaths） |
| `streams[1]` | `{role: "video", path: "ccv$serverData", urlPaths: ["mp4URL"], ext: "mp4"}` | 同上；MP4 是完整文件，不是分片 |
| `durationPaths` | `["ccv$serverData.duration"]`（实测 15.034，扩展按四舍五入上报 15） | iframe 全局里已有精确时长 |
| `coverPaths` | `["ccv$serverData.posterframe"]` | 海报图直链，实测存在 |
| `groupKeyPaths` | `["ccv$serverData.ccvid"]` | HLS/MP4 归到同一个视频（同组两条来源） |

`title` 声明 `template: "{description}"` + `fallback: "Adobe CCV 视频 {id}"`；本适配器没有 `metadata`/`titlePaths`，帧内 `pageData` 候选的标题回退为帧内页面标题（`document.title`），iframe 的 `document.title` 是否适合当作品标题**未核对**（见「已知问题」第 2 条）。`resolve` 只声明 `engine: yt-dlp` + `requiresFreshCookies: false`（候选是直链，不依赖登录态）。

## 3. 字段映射

| 页面元素/来源 | 候选字段 | 状态 |
| --- | --- | --- |
| `ccv$serverData.m3u8URL` | 候选 URL，`extraExt: "m3u8"`，`role: video` | 实测（Behance 内嵌 iframe；master 清单，576/720/1080 三档） |
| `ccv$serverData.mp4URL` | 候选 URL，`extraExt: "mp4"`，`role: video` | 实测（3,202,457 字节；ffprobe h264 1024x576 + aac / 15.07s） |
| `ccv$serverData.ccvid` | `groupKey`（HLS/MP4 同组）与 `streamId` 前缀 | 实测 |
| `ccv$serverData.duration` | 候选 `duration`（四舍五入，15.034 → 15） | 实测 |
| `ccv$serverData.posterframe` | 候选 `thumbnailUrl` | 实测 |
| iframe 地址里的 `<CCV_ID>` | 页面身份 / canonical | 实测（`/v1/player/ccv/<CCV_ID>/embed`） |
| 页面标题 | 候选 `title`（`pageData` 没有 `titlePaths`） | **未核对**：取帧内 `document.title`，可能不是作品标题（见「已知问题」第 2 条） |

## 4. 与通用路径的差异

- **放宽** `allowDirectStream` / `requireBlobSource`：CCV 的清单与 MP4 都是 http(s) 直链，非 blob。
- **放宽** `primarySelection: all`：同一 iframe 声明 HLS + MP4 两条来源，`current-player` 只会留一个。
- **收紧** 无：`requireId: false`、不声明 `containers`、不声明 `allowUnboundStream`，能声明化的部分都保持最小。
- **未做的 L2**：没有 `extension.js`。读 iframe 里的 `ccv$serverData` 由通用引擎的 `pageData` 通道完成，站点差异只在声明里。

## 5. 已知问题

1. **未在本机复测**：media 直链/iframe 全局的证据来自 2026-12-05 抓取方实测（本任务不联网、不启动浏览器）。CCV iframe 的 HTML 结构若改（全局改名、JSON 移到 `<script>` 里、需要签名参数才能出数据），`globals` 会失效；本适配器只声明了 `globals`，没有 `scriptMarkers`/`jsonScripts` 兜底。
2. **标题/封面不完整**：`pageData` 没有标题路径，候选 `title` 为空，帧内上报回退到 `document.title`——iframe 的 `document.title` 可能是播放器/站点标题而不是作品标题；封面有 `posterframe`，不受影响。
3. **HLS 与 MP4 同组两条候选**：popup 里会看到同一个视频的两个来源，需要用户选择；HLS 走清单，桌面端是否需要 yt-dlp 重新解析、下载后画质是否为最高档，**未核对**（`master.m3u8` 三档只核对了清单结构，未逐档 ffprobe）。
4. **签名地址会过期**：`hdnts` 等参数是 iframe 加载时生成的，地址离开 iframe 后一段时间可能失效；候选应在拿到后尽快提交下载，桌面端如需重取可交给 yt-dlp 解析页面。
5. **只核对了 Behance 内嵌形态**：CCV 播放器也可能出现在其它嵌入方；其它嵌入页面未核对（`match.hosts` 只按主机匹配，不受嵌入方限制，但嵌入方页面自身的身份/候选归属未核对）。
6. **子帧 `pageData` 通道依赖扩展版本**：该通道由扩展通用引擎实现（子帧注入 + 帧内声明发现 + `pageData` 上报），不属于本声明；扩展较旧时 iframe 不会产出候选（且不会像旧版 Behance 那样用裸流兜底）。
7. **桌面下载链路未跑**：本任务边界不启动浏览器、不联网、不跑 wails；`yt-dlp` 对 CCV 直链的兼容性未实测。

## 6. 验证方法

手工（需要浏览器，联网）：

1. Chrome 打开含自有视频的 Behance 作品页，DevTools 确认视频是 `www-ccv.adobe.io/v1/player/ccv/<CCV_ID>/embed` 的 iframe。
2. 点扩展，期望看到同一视频的 HLS（`.m3u8`）与 MP4 两条候选，封面为该视频的 `posterframe`，时长 ≈ 15 秒（示例视频）。
3. 若列表为空：确认 `extension/site-adapters.json` 里有 `ccv`（先跑 `build/gen-site-adapters.ps1`）；在 iframe 的 frame 上下文执行 `window.ccv$serverData`，确认全局存在；确认扩展含子帧 `pageData` 通道；并在 Service Worker 控制台检查站点声明是否加载成功。

离线（不联网、无依赖）：

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| [`fixtures/identity.json`](fixtures/identity.json) | embed URL → CCV ID、canonical、负例（首页、`/other`、空 ID、含点 ID） | `tests/js/test_adapter_ccv.js` |
| [`fixtures/page-data.json`](fixtures/page-data.json) | `ccv$serverData` → m3u8/mp4 两条候选、duration、海报、ccvid 分组 | `tests/js/test_adapter_ccv.js` |

```powershell
& '.\build\gen-site-adapters.ps1'          # 生成 extension/site-adapters.json
node tests\js\test_adapter_ccv.js          # 身份夹具、canonical、pageData 候选、生成物透传
& '.\build\gen-site-adapters.ps1' -Check   # 生成物与 adapters/ 一致
go test ./internal/adapter/ -count=1       # 声明方言校验（含 globals 的 $ 与 streams 的 urlPaths）
```

夹具全部脱敏（A-111）：媒体地址换成 `example.invalid`，CCV ID 与 `hdnts` 签名参数是示例值；`fixtures/page-data.json` 的 `note` 记录了结构来源与实测事实。`tests/js/test_adapter_page_data.js` 会自动覆盖本适配器的声明形状（F 组遍历 `adapters/*/adapter.json`），无需单独登记。

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-12-05 | 新建 `adapters/ccv/`：L1 声明（hosts / iframe identity / canonical / `primarySelection: all` / 直链放宽 / `pageData` 读 `ccv$serverData` 的 m3u8+mp4 / `title` 兜底 / resolve）、`fixtures/identity.json`、`fixtures/page-data.json`、`tests/js/test_adapter_ccv.js`；同步 Behance 移除 `allowUnboundStream`、`adapters/README.md` 索引、`internal/adapter/adapter_test.go` 数量与顺序 | 2026-12-05 实测：Behance 作品页内嵌 CCV iframe 的 `window.ccv$serverData`（m3u8URL/mp4URL/posterframe/duration/ccvid）；m3u8/mp4 直接 GET 200、mp4 3,202,457 字节 / ffprobe h264 1024x576 + aac / 15.07s、master.m3u8 576/720/1080 三档；[14 §5.5、§6](../../docs/14-SITE-ADAPTERS.md) |
