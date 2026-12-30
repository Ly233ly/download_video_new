# Vimeo

| | |
| --- | --- |
| ID | `vimeo` |
| 层 | **L1（纯声明）**——ID 规则、当前播放器选取、封面/描述、HLS/DASH/渐进式流清单都在 `adapter.json` 里，按 A-101 不得写 L2 |
| 状态 | **部分核对**——2026-12-04 重核播放器页 `playerConfig` 与观看页：pageData 候选（HLS 清单、DASH 清单、未列出视频 `h=` 哈希身份）已核对；2026-12-05 新增观看页的 `pageData.request`（远程 HTML + 脚本标记）通道并离线覆盖，下载链路、音轨是否合轨、DRM 仍未跑真机 |
| 最后核对 | 2026-12-05（观看页二次请求通道离线夹具验证；真机未复测）；2026-12-04（匿名会话抓 `player.vimeo.com` 播放器页与 `vimeo.com` 观看页；`updatedFor: "2026-12"`） |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`vimeo.com` 与其全部子域，显式含播放器域 `player.vimeo.com`（内容脚本 `all_frames: true`，内嵌帧里也会跑）。

覆盖：`/76979871`、`/76979871/`、`/video/76979871`、`/<id>/<hash>`（未列出视频）、`/video/<id>/<hash>`、`player.vimeo.com/video/<id>`、`player.vimeo.com/video/<id>?h=<hash>`（以及 `?embedded=true&h=<hash>` 这类参数顺序）。ID 规则是 `[0-9]{6,12}`。

**身份规则是 3 条 `pattern` 文本规则**（不写 `path`/`query`，2026-12-04 改）：

1. `//(?:www.)?vimeo.com/(?:video/)?<id>/<hash>[/?#]` → id `<id>/<hash>`；
2. `//player.vimeo.com/video/<id>?…h=<hash>` → id `<id>/<hash>`；
3. `//(?:www.|player.)?vimeo.com/(?:video/)?<id>[/?#]` → id `<id>`。

原因是扩展与 Go 两端都先匹配 path/query 规则、**命中即返回**，而播放器 iframe 的 pathname 只有裸 `<id>`：只要保留裸 ID 的 path 规则，它就会先命中并吞掉 `?h=` 哈希（旧夹具有 hash 形态期望 id 不含哈希，正是这个 bug）。`identity.canonical` 只支持 `{id}` 占位（A-119：两端实现都只替换 `{id}`，没有 `{hash}`），所以有哈希时把哈希折进 id：canonical 仍是 `https://vimeo.com/{id}`，替换后输出 `https://vimeo.com/<id>/<hash>`；无哈希时输出 `https://vimeo.com/<id>`。取不到 ID 时 `requireId: false` → **仍会上报候选**（页面地址交给 yt-dlp 解析，注意已知问题 8）。

**不覆盖**：频道/合辑路径（`/channels/staffpicks/<id>`、`/showcase/…`、`/ondemand/…`）里的视频不会被识别成单条 ID（这类页面按"取不到 ID"处理）；用户主页、搜索页、直播间（`/live/…`）不在声明范围内。

---

## 2. 抓取方法

Vimeo 把播放清单放在**播放器页**的内联全局量 `playerConfig` 里（2026-12-04 实测：`https://player.vimeo.com/video/<id>?h=<hash>` 页面约 31427 字节，`playerConfig` 在脚本里出现 18 次，只有首个能配平成 JSON；`https://vimeo.com/<id>` 观看页约 12422 字节，**没有** `playerConfig`，也没有 `<video>`——只有 `og:title`/`og:image`/`twitter:*` 元数据）。所以：播放器帧里直接读 `playerConfig`；**观看页**则由 background 跨域 GET 一次播放器页 HTML，再从内联脚本里按标记抽 `playerConfig`（`pageData.request` 的 `html + scriptMarkers` 通道，2026-12-05 新增）。

链路：

1. **选主播放器**——`primarySelection: current-player`；**不声明 `capture.containers`**（`pickAdapterContainer` 取不到就退回通用容器策略，是安全降级）。
2. **解析身份**——上面 3 条文本规则（含哈希折进 id）。
3. **规范化地址**为 `https://vimeo.com/<id>`（有哈希则 `https://vimeo.com/<id>/<hash>`，`canonicalizePageUrl: true`）——内嵌帧的地址因此被改写回观看页。
4. **通用 `<video>` 通道**——`allowDirectStream: true`：部分页面/嵌入确实给出可直下的 http(s) 地址，允许直连流参与候选；`requireBlobSource: false` 表示不强求 blob。
5. **pageData 通道**——在播放器帧里读 `playerConfig`。采集侧 `background.js` 的 `normalizeDeclaredPageData`（约 :1094）把按声明名取到的值包成 `{ playerConfig: {…} }` 再交给 `pageDataStreamCandidates`（`content-script.js` 约 :768），所以**声明里的路径必须带 `playerConfig.` 前缀**（例：`playerConfig.request.files.hls.cdns.*`）。三条声明：
   - `playerConfig.request.files.hls.cdns.*`（`.*` 遍历两个 CDN 对象的值）→ **video** 候选，地址取 `avc_url` → `url`，扩展名 `m3u8`；2026-12-04 实测两 CDN（`akfire_interconnect_quic`/`fastly_skyfire`）的 HLS 地址后缀都是 `/playlist.m3u8`，HTTP `Content-Type: application/x-mpegURL`，正文以 `#EXTM3U` 开头的**主清单**；
   - `playerConfig.request.files.dash.cdns.*` → **video** 候选，地址取 `avc_url` → `url`，声明扩展名 `mpd`；但 2026-12-04 实测两 CDN 的 DASH 地址后缀是 `/playlist.json`（HTTP `Content-Type: application/json`，Vimeo 私有 JSON 清单，**不是标准 MPD**）——见已知问题 2；
   - `playerConfig.request.files.progressive[]` → **video** 兜底候选，地址取 `url`，画质取 `quality`，扩展名 `mp4`。2026-12-04 真实页面**没有** `progressive` 键（不是空数组），因此真实页面这条不产出候选，仅作历史兜底（已知问题 1）。
6. **观看页的二次请求通道（`pageData.request`，2026-12-05 新增）**——观看页顶层播放器是 `<video src="blob:…">` + MSE 直连 DASH，页面里**没有** `playerConfig`、也没有播放器 iframe，内联数据通道永远取不到数据。声明里因此另加一段 `request`：
   - `url: "https://player.vimeo.com/video/{videoId}"`（`{videoId}` 是内建模板变量，由身份规则从观看页地址解析，不需要页面数据）；
   - `html: true` + `scriptMarkers: ["playerConfig"]`：background 跨域 GET 整页 HTML（`credentials: "include"`，带站点会话 Cookie），内容脚本按标记从内联脚本里抽 `playerConfig` JSON；
   - 响应侧路径（`titlePaths`/`coverPaths`/`groupKeyPaths`/`durationPaths`）与 `streams` 的三条流目录与上面 pageData 完全相同，抽到的 JSON 直接喂同一套候选引擎。
   - 抽不到（反爬页/改版/videoId 缺失）一律静默降级（A-122），不影响其它通道。
7. 标题取 `playerConfig.video.title`（兜底 `metadata.description` 的 `og:title`/`twitter:title`）、封面取 `playerConfig.video.thumbnail_url`（兜底 `og:image`/`twitter:image`）、归组键取 `playerConfig.video.id`。

画质档位：`playerConfig.request.files.dash.streams[]` 的元素形如 `{profile, id, fps, quality}`（2026-12-04 实测 `quality` 覆盖 `240p`~`2160p` 七档），**没有 `url`**，不能当直链候选；本适配器也不声明档位——按并行任务的设计，**清单档位由扩展在「清单模式」解析主清单得到**（[05-DOWNLOAD](../../docs/05-DOWNLOAD.md)）。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 标题 | `playerConfig.video.title`（pageData）→ `metadata.description` 的 `og:title`/`twitter:title`；模板 `{description}`，兜底 `Vimeo 视频 <id>` |
| 页面地址 | 规范化后的 `https://vimeo.com/<id>`（未列出视频为 `https://vimeo.com/<id>/<hash>`） |
| 清晰度 | HLS/DASH **清单候选不带画质标签**（同一份主清单内含自适应档位，档位由扩展清单模式解析）；只有 progressive 元素取 `quality` 过 `qualityMap` → `1080P` 等（该形态 2026-12-04 已不存在） |
| 音轨 | 适配器只声明 video 流，扩展据此上报 `separateAv: false`；真实 `request.files.hls.separate_av` 为 `true`，HLS 主清单是否自带音轨/是否需要音频流合并**仍未核对**（见已知问题 3） |
| 归组键 | `playerConfig.video.id`（备用 CDN 与不同协议归到一组；扩展把它转成字符串） |
| 封面 | `playerConfig.video.thumbnail_url`；兜底 `og:image` / `twitter:image` |

---

## 4. 与通用路径的差异

| 项 | 通用 | Vimeo | 原因 |
| --- | --- | --- | --- |
| 上报前提 | 必须有 blob 源 | **允许直连流**（`allowDirectStream: true`） | 部分 Vimeo 页面/嵌入给出的就是 http(s) 地址，没有 blob |
| 播放器 | 全部上报 | **只上报主播放器** | 观看页会带推荐位/嵌入预览 |
| 身份 ID | 可选 | **可选**（`requireId: false`） | 频道页等取不到 ID 时仍要能用（交给 yt-dlp） |
| 流来源 | `<video>` 的 `src`/`<source>` | **播放器页的 `playerConfig`**（HLS/DASH 清单） | 观看页是 JS 外壳，清单只在内嵌播放器帧里 |
| 容器 | `article`/`[role=dialog]`/`figure` 等 | **不声明 containers** | 播放器嵌在 `player.vimeo.com` 帧里，通用容器策略已够用；硬写选择器会锁死改版 |

**代价**：放宽 blob 约束后，通用路径的"防广告"能力变弱，靠"只上报主播放器 + 允许 yt-dlp 兜底"来收敛。

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | `request.files.progressive[]` 形态**仍未在真实页面复验**：2026-12-04 抓的播放器页 `request.files` 只有 `hls`/`dash` 两个键，连 `progressive` 键都没有（不是空数组）。元素字段名（`quality`/`width`/`height`/`fps`/`url`）沿用旧播放器惯例，只有"同族字段确实叫 `quality`"是实测（`request.files.dash.streams[]` 元素 = `{"profile":"116","id":"…","fps":24,"quality":"240p"}`） | **已核对：真实不存在**，保留声明仅作历史兜底；夹具 `page-data-progressive.json` 覆盖声明路径 |
| 2 | `qualityMap` 覆盖 `240p`~`1080p` 六档（命名与 2026-12-04 实测的 `dash.streams[].quality` 一致）；`1440p`/`2160p` 未加入（真实页面没有 progressive，加了也无从命中）。**DASH 清单候选声明 `ext: mpd`，但真实地址是 `playlist.json`（`application/json`）**：桌面端清单模式目前只认 `m3u8`/`m3u`/`mpd`（[03-DATA](../../docs/03-DATA.md)），这条候选能否被解析**未跑真机核对** | 档位来源已核对；DASH 内容类型/下载链路**仍未核对**（可能需并行任务的清单模式支持或改声明的取舍） |
| 3 | 观看页（`vimeo.com/<id>`）**没有** `playerConfig`（2026-12-04 实测约 12422 字节，只有 og/twitter meta，无 `<video>`）。2026-12-05 起由 `pageData.request` 通道覆盖：background GET 播放器页 HTML，按 `scriptMarkers: ["playerConfig"]` 抽 JSON；但**真机未复测**（匿名/带 Cookie 的播放器页 HTML 是否稳定含 `playerConfig`、是否有反爬拦截未核对）。另：未列出视频的身份 id 是 `<id>/<hash>`，`{videoId}` 渲染成 `player.vimeo.com/video/<id>/<hash>` 而播放器页需要 `?h=<hash>`，该形态二次请求预计 404 并静默降级（声明未带 `h` 参数）。真实 `hls.separate_av` 为 `true`，适配器只声明 video 流，音轨是否合轨未核对 | HTML 通道离线夹具已覆盖；真机、未列出视频形态与音轨**未核对** |
| 4 | `request.drm` / `request.files.hls_cenc` 是真实的 DRM 标记，但**未声明 `drmPaths`**：引擎的 `pagePathFlag` 只把 `true`/非空字符串/非零数字/非空数组算命中，`request.drm` 是对象、`request.drm.asset` 是恒存在的字符串，两者都会误报。2026-12-04 该视频 `request.drm` 与 `files.hls_cenc` 都不存在 | **设计如此**（不声明），DRM 视频未核对 |
| 5 | 旧文档说"声明路径带前缀与 [14 §5.5](../../docs/14-SITE-ADAPTERS.md) 不一致、额外声明了去前缀的孪生流兜底"——**该描述作废**：pageData 根就是包装对象 `{playerConfig:{…}}`（采集侧按声明名包一层，见 §2 第 5 步），路径带前缀是正确且唯一的形态；仓库里从未保留孪生流，本次也没有加 | **已核对并修正文档**；`test_adapter_vimeo.js` 的 F/G 段回归（去掉前缀的输入不产出候选） |
| 6 | `playerConfig` 在内联脚本里出现多次，只有第一个能配平成 JSON（2026-12-04：18 处命中，其余是别处的同名标识符）。引擎按"首个成功解析"取值 | **已核对，设计如此** |
| 7 | 未列出视频（`/<id>/<hash>`、`?h=<hash>`）的 `h=` 哈希不参与身份规则：规范化地址会丢掉它，交给 yt-dlp 时可能失败 | **已解决**（2026-12-04）：身份规则改为纯文本规则，哈希折进 id，canonical 由 `https://vimeo.com/{id}` 替换成 `https://vimeo.com/<id>/<hash>`；`fixtures/identity.json` 15 例覆盖（含 `?embedded=true&h=…`、负例） |
| 8 | yt-dlp 解析 Vimeo 不可用：2026-12-04 用**升级前**的随包解析器（`2026.06.09`）实测 `media-tools\yt-dlp.exe --simulate --dump-single-json https://vimeo.com/<id>` 返回 `ERROR: [vimeo] <id>: Failed to fetch macos OAuth token: HTTP Error 401: Unauthorized`。2026-12-05 起观看页有 HTML 二次请求通道，不再依赖 yt-dlp 兜底；但该通道真机未复测 | **上游故障 + 新通道待真机验证**（随包解析器已升 `2026.12.12`，未复测） |

---

## 6. 验证方法

### 手工

1. 打开嵌入播放器帧（例如 `https://player.vimeo.com/video/76979871`，或任意网页里的 Vimeo 嵌入）→ 候选应为 **2 条 `.m3u8`（两个 CDN）+ 2 条 DASH 清单（声明扩展名 `mpd`、真实 URL 是 `playlist.json`）**；标题为视频标题，封面为 `i.vimeocdn.com` 缩略图。
2. 打开 `https://vimeo.com/76979871` 观看页 → 应看到 `pageData.request` 通道产出的 HLS 主清单候选（预期 2 条 `.m3u8`；DASH 两个 CDN 与 HLS 同 role/同位序，在 `pageDataApiCandidates` 里按 `role:identity` 去重会撞车被 HLS 先占，属已知行为），标题/封面来自播放器页 `playerConfig`；若播放器页返回反爬页则静默降级，只剩元数据 + 通用 `<video>`。**该链路 2026-12-05 仅离线验证，真机未复测**。
3. 下载播放器帧的 HLS 候选 → 桌面端应拿到可播放的成品；同时确认 `separateAv` 行为与音轨是否正常（已知问题 3）。
4. 未列出视频：带 `?h=` 的播放器帧 → 上报的页面地址应为 `https://vimeo.com/<id>/<hash>`（不再丢哈希）。
5. 付费/受限视频（DRM）：候选可能只有清单没有分片，下载会失败——这属于**已知问题 4**，记录上游报错原文。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址/信号 → 视频 ID 与 canonical（`/id`、尾斜杠、`/video/`、播放器帧、`?h=`、`/id/hash`、负例：频道页、首页、5 位 ID、用户主页、showcase） | `tests/js/test_adapter_vimeo.js` |
| `fixtures/page-data.json` | 2026-12-04 真实播放器页形状（`playerConfig` 包装对象、2 个 HLS CDN、2 个 DASH CDN 的 `avc_url`/`url`，DASH 地址按真实后缀用 `.json`；`dash.streams[]` 七档 `quality`；无 `progressive`）→ 4 条候选 + title/cover/groupKey/drm 校验 | 同上 |
| `fixtures/page-data-progressive.json` | **仍未核对**的渐进式形态 → 3 条 `mp4` 候选（`idPath: quality` 驱动 streamId 与画质标签），`hls.cdns` 故意留空以单独覆盖该路径 | 同上 |
| `fixtures/player-page.html` | 脱敏播放器页整页 HTML：诱饵脚本（先出现 `playerConfig` 词但不是赋值目标）+ `<script>window.playerConfig = {…}</script>`（video/hls/dash/progressive 三套流目录）→ 覆盖 `request.html + scriptMarkers` 抽取、`{videoId}` 渲染、空 videoId 降级、HTML→候选链路 | `tests/js/test_adapter_vimeo.js` I 段 |

夹具全部离线、不访问站点；顶层键是扩展侧采到的包装对象（键名＝声明的全局名），地址全部为 `example.invalid` 伪造地址，签名/会话参数已删除（A-111 红线）。

### 命令（仓库根）

```powershell
& '.\build\gen-site-adapters.ps1'          # 由 adapter.json 重建 extension/site-adapters.json（生成物，不提交）
node tests\js\test_adapter_vimeo.js        # 本适配器离线测试，退出码 0
node tests\js\test_adapter_page_data.js    # 所有适配器的源文件 ↔ 生成物一致性（含 pageData）
go test ./internal/adapter/ -run TestLoad -count=1   # 真实加载器扫 adapters/ 树校验声明（含 cdns.* 的 * 段路径方言）
```

注意：`*` 段路径方言由扩展侧引擎实现，Go 校验器只做"不拒绝"（见 [14 §5.5](../../docs/14-SITE-ADAPTERS.md)）。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-10-08 | 建立适配器：`identity`（3 条规则，含 `/<id>/<hash>` 与 `player.vimeo.com`）、`capture`（current-player、允许直连流、不声明 containers）、`metadata`（og:title/og:image + twitter 兜底）、`pageData`（`playerConfig` 的 HLS CDN 与 progressive）与夹具 | 2026-10-08 匿名抓取 `https://vimeo.com/76979871`（13244 字节，无 `playerConfig`）与 `https://player.vimeo.com/video/76979871`（41048 字节，`window.playerConfig = {…}` 可解析，`request.files.hls.cdns` 两个 CDN 的地址后缀均为 `.m3u8`，`progressive` 为空数组）；[14 §5.5](../../docs/14-SITE-ADAPTERS.md)、§11；契约 A-101/A-107/A-110/A-111/A-112/A-119/A-122 |
| 2026-12-04 | 重核并改进：①身份规则由 path/query 规则改为 3 条 `pattern` 文本规则，未列出视频 `h=` 哈希折进 id（canonical 仍 `{id}`，输出 `/id/hash`），`fixtures/identity.json` 15 例；②pageData 核对为包装对象根、路径必须带 `playerConfig.` 前缀，删除"孪生流"旧表述，新增 2026-12-04 播放器页形状夹具（HLS×2 + DASH×2、`dash.streams[]` 七档画质、无 progressive、无 DRM 字段）；③新增 `tests/js/test_adapter_vimeo.js`；④`version` 1→2、`updatedFor` 2026-10→2026-12。同时记录实测：观看页无 `playerConfig`、`request.files` 无 `progressive`、DASH 真实地址是 `playlist.json`（`application/json`，非标准 MPD）、yt-dlp 因 macOS OAuth 401 不可用 | 2026-12-04 匿名抓取播放器页（31427 字节，`playerConfig` 18 处命中，首个可解析；`request.files` 仅 `hls`/`dash`；HLS 地址 `Content-Type: application/x-mpegURL`、`#EXTM3U` 主清单；DASH 地址 `Content-Type: application/json`、`playlist.json`）与观看页（12422 字节，仅 og/twitter meta）；扩展侧引擎 `background.js:1094`/`content-script.js:768`/`eagle-bridge-candidate-logic.js:1093`；Go `internal/adapter/identity.go:16`/`internal/app/downloader.go:112`；[14 §5.5/§7.2/§8](../../docs/14-SITE-ADAPTERS.md)；A-110/A-111/A-119 |
| 2026-12-05 | 新增观看页通道：`pageData.request` 段（`url: "https://player.vimeo.com/video/{videoId}"`、`html: true`、`credentials: "include"`、`scriptMarkers: ["playerConfig"]`，响应侧路径与三条流目录同 pageData）。原因：观看页顶层是 `<video src="blob:…">` + MSE 直连 DASH，**没有** `playerConfig`、没有播放器 iframe，原 `globals` 通道在观看页永远为空；改由 background 跨域 GET 播放器页 HTML，再按标记抽 `playerConfig` JSON。新增脱敏夹具 `fixtures/player-page.html`、`test_adapter_vimeo.js` I 段；扩展侧新增内建模板变量 `videoId` 与 `pageDataHtmlMarkerJson`。 | 2026-12-05 离线夹具与测试；桌面端已用 `request.files.hls.cdns.*.avc_url`（带签名 HLS 主清单）验证 1920x1080 / 426x240 下载成功（真机扩展侧未复测）；[14 §5.5](../../docs/14-SITE-ADAPTERS.md)、A-119/A-122 |
