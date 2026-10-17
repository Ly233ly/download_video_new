# Vimeo

| | |
| --- | --- |
| ID | `vimeo` |
| 层 | **L1（纯声明）**——ID 规则、当前播放器选取、封面/描述、HLS 与渐进式流清单都在 `adapter.json` 里，按 A-101 不得写 L2 |
| 状态 | **部分核对**——2026-10-08 播放器页 `playerConfig` 结构实测命中；观看页没有内联播放配置、`progressive` 为空数组（两项**未核对**） |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`vimeo.com` 与其全部子域，显式含播放器域 `player.vimeo.com`（内容脚本 `all_frames`，内嵌帧里也会跑）。

覆盖：`/76979871`、`/video/76979871`、`/<id>/<hash>`（未列出视频）、`player.vimeo.com/video/<id>?h=…`（嵌入参数忽略）。ID 规则是 `[0-9]{6,12}`，取不到 ID 时 `requireId: false` → **仍会上报候选**（页面地址交给 yt-dlp 解析）。

**不覆盖**：频道/合辑路径（`/channels/staffpicks/<id>`、`/showcase/…`、`/ondemand/…`）里的视频不会被识别成单条 ID（这类页面按"取不到 ID"处理）；用户主页、搜索页、直播间（`/live/…`）不在声明范围内。

---

## 2. 抓取方法

Vimeo 把播放清单放在**播放器页**的内联全局量 `playerConfig` 里（2026-10-08 实测：`https://player.vimeo.com/video/76979871` 有 `window.playerConfig = {…}`；而 `https://vimeo.com/76979871` 观看页**没有** `playerConfig`，也没有 `<video>`——那是 JS 外壳）。所以：观看页走 ID + 元数据，真正的清单在内嵌播放器帧里读。

链路：

1. **选主播放器**——`primarySelection: current-player`；**不声明 `capture.containers`**（`pickAdapterContainer` 取不到就退回通用容器策略，是安全降级）。
2. **解析身份**——`^/(?:video/)?([0-9]{6,12})/?$`（以及 `/<id>/<hash>` 形态）；信号文本里出现 `vimeo.com/<id>` 时由第三条文本规则兜底。
3. **规范化地址**为 `https://vimeo.com/<id>`（`canonicalizePageUrl: true`）——内嵌帧的地址因此被改写回观看页。
4. **通用 `<video>` 通道**——`allowDirectStream: true`：Vimeo 的部分页面/嵌入确实给出可直下的地址（`<video src>` 或 `<source>` 是 http(s)），允许直连流参与候选；`requireBlobSource: false` 表示不强求 blob。
5. **pageData 通道**——读 `playerConfig`，按 `streams` 产出候选：
   - `playerConfig.request.files.hls.cdns.*`（**`.*` 表示遍历 CDN 对象的值**）→ **video** 候选，地址取 `avc_url` → `url`，扩展名 `m3u8`（实测两个 CDN 的 `avc_url`/`url`/`fallback_url` 后缀都是 `.m3u8`）；
   - `playerConfig.request.files.progressive[]` → **video** 候选，地址取 `url`，画质取 `quality`，扩展名 `mp4`。
6. 标题取 `playerConfig.video.title`（同时有 `metadata.description` 的 `og:title`/`twitter:title` 兜底）、封面取 `playerConfig.video.thumbnail_url`（兜底 `og:image`/`twitter:image`）、归组键取 `playerConfig.video.id`。

第 5 步在打包成 HLS 时**音视频在同一份 m3u8 里**，所以只声明 video 候选：一次上报里没有 audio 候选，`separateAv` 为 false，桌面端按合轨处理。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 标题 | `playerConfig.video.title`（pageData）→ `metadata.description` 的 `og:title`/`twitter:title`；模板 `{description}`，兜底 `Vimeo 视频 <id>` |
| 页面地址 | 规范化后的 `https://vimeo.com/<id>` |
| 清晰度 | `progressive` 取元素的 `quality`（如 `1080p`）过 `qualityMap` → `1080P`；HLS 候选不带画质标签（同一 m3u8 内含自适应档位） |
| 音轨 | HLS/渐进式均是**合轨**（`separateAv: false`），不需要合并 |
| 归组键 | `playerConfig.video.id`（备用 CDN 与不同协议归到一组） |
| 封面 | `playerConfig.video.thumbnail_url`；兜底 `og:image` / `twitter:image` |

---

## 4. 与通用路径的差异

| 项 | 通用 | Vimeo | 原因 |
| --- | --- | --- | --- |
| 上报前提 | 必须有 blob 源 | **允许直连流**（`allowDirectStream: true`） | 部分 Vimeo 页面/嵌入给出的就是 http(s) 地址，没有 blob |
| 播放器 | 全部上报 | **只上报主播放器** | 观看页会带推荐位/嵌入预览 |
| 身份 ID | 可选 | **可选**（`requireId: false`） | 频道页等取不到 ID 时仍要能用（交给 yt-dlp） |
| 流来源 | `<video>` 的 `src`/`<source>` | **播放器页的 `playerConfig`** | 观看页是 JS 外壳，清单只在内嵌播放器帧里 |
| 容器 | `article`/`[role=dialog]`/`figure` 等 | **不声明 containers** | 播放器嵌在 `player.vimeo.com` 帧里，通用容器策略已够用；硬写选择器会锁死改版 |

**代价**：放宽 blob 约束后，通用路径的"防广告"能力变弱，靠"只上报主播放器 + 允许 yt-dlp 兜底"来收敛。

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | `request.files.progressive[]` **未核对**：2026-10-08 抓的 `/video/76979871` 里 `progressive` 是空数组；换 `/video/1084537`（401 未授权）与 `/video/148751763`（404 未找到）也没拿到非空样本。元素字段名（`quality`/`width`/`height`/`fps`/`url`）沿用旧播放器惯例，只有"同族字段确实叫 `quality`"是实测（`request.files.dash.streams[0]` = `{"profile":"116","id":"3e8cd9c0-…","fps":24,"quality":"240p"}`） | 待验证 |
| 2 | `qualityMap` 的键集合里只有 `240p` 在真实响应里见过，其余（`360p`/`480p`/`540p`/`720p`/`1080p`）是按同一命名法推断；命中不了只会显示空标签，不影响下载 | 待验证 |
| 3 | 观看页（`vimeo.com/<id>`）**没有** `playerConfig`：只有内嵌 `player.vimeo.com` 帧里有。若站点把播放器改成非 iframe 的私有实现，pageData 会降级为"没有这段声明"（A-122），此时只剩元数据 + yt-dlp | 兜底已就位 |
| 4 | `request.drm` / `request.files.hls_cenc` 是真实的 DRM 标记（实测存在，`cdms` 下有 fairplay/playready/widevine），但**未声明 `drmPaths`**：引擎的 `pagePathFlag` 只把 `true`/非空字符串/非零数字/非空数组算命中，`request.drm` 是对象、`request.drm.asset` 是恒存在的字符串，两者都会误报 | 设计如此 |
| 5 | 声明路径**带声明名前缀**（`playerConfig.…`），与 [14 §5.5](../docs/14-SITE-ADAPTERS.md) 示例不一致（实际根是包装对象）；已额外声明去掉前缀的孪生流兜底，按地址去重不重复出候选 | 待主代理统一规范 |
| 6 | `playerConfig` 在内联脚本里出现多次，只有第一个能解析成 JSON（另外两处是别处的同名标识符）。引擎按"首个成功解析"取值，实测正确 | 设计如此 |
| 7 | 未列出视频（`/<id>/<hash>`、`?h=`）的 `h=` 哈希不参与声明：规范化地址会丢掉它，交给 yt-dlp 时可能失败 | 未解决 |

---

## 6. 验证方法

### 手工

1. 打开 `https://vimeo.com/76979871` → 候选 ≥ 1，标题为视频标题，封面为 `i.vimeocdn.com` 缩略图。
2. 打开 `https://player.vimeo.com/video/76979871`（或任意网页里的 Vimeo 嵌入）→ 候选地址应为 `.m3u8`（两个 CDN 各一条），扩展名 `m3u8`。
3. 下载 → 桌面端应拿到可播放的成品（HLS 合轨，无需合并）。
4. 未列出视频：带 `?h=` 的嵌入帧 → 页面地址被规范化为 `https://vimeo.com/<id>`（**已知问题 7**：哈希丢失可能失败，记录现象）。
5. 付费/受限视频（DRM）：候选可能只有清单没有分片，下载会失败——这属于**已知问题 4**，记录上游报错原文。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址/信号 → 视频 ID（`/id`、尾斜杠、`/video/`、`player.vimeo.com`、`?h=` 与嵌入参数、`/<id>/<hash>`；负例：频道页、首页、5 位 ID、用户主页） | `tests/js/test_adapter_vimeo.js`（主代理落地的离线引擎级测试） |
| `fixtures/page-data.json` | 真实播放器页形态（`playerConfig` 包装对象、2 个 HLS CDN、`progressive: []`）→ 2 条 `m3u8` 候选 + title/cover/groupKey 校验 | 同上 |
| `fixtures/page-data-progressive.json` | **未核对**的渐进式形态 → 3 条 `mp4` 候选（`idPath: quality` 驱动 streamId 与画质标签），`hls.cdns` 故意留空以单独覆盖该路径 | 同上 |

夹具全部离线、不访问站点；顶层键是扩展侧采到的包装对象（键名＝声明的全局名）。

`go test ./internal/adapter/` 会用真实加载器扫 `adapters/` 树校验声明（含 `cdns.*` 这一 `*` 段的路径方言）。注意：`*` 段目前只有扩展侧引擎支持，Go 校验器只是"不拒绝"，[14 §5.5](../docs/14-SITE-ADAPTERS.md) 的方言表里还没有 `a.*`——需要主代理把它写进规范。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-10-08 | 建立适配器：`identity`（3 条规则，含 `/<id>/<hash>` 与 `player.vimeo.com`）、`capture`（current-player、允许直连流、不声明 containers）、`metadata`（og:title/og:image + twitter 兜底）、`pageData`（`playerConfig` 的 HLS CDN 与 progressive）与三个夹具 | 2026-10-08 匿名抓取 `https://vimeo.com/76979871`（13244 字节，无 `playerConfig`）与 `https://player.vimeo.com/video/76979871`（41048 字节，`window.playerConfig = {…}` 可解析，`request.files.hls.cdns` 两个 CDN 的地址后缀均为 `.m3u8`，`progressive` 为空数组）；[14 §5.5](../docs/14-SITE-ADAPTERS.md)、§11；契约 A-101/A-107/A-110/A-111/A-112/A-119/A-122 |
