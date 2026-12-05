# Behance 适配器（`behance`）

> 层：**L1**（纯声明，无 `extension.js`）。
> 声明：[`adapter.json`](adapter.json)；生成物：[`extension/site-adapters.json`](../../extension/site-adapters.json)（由 `build/gen-site-adapters.ps1` 生成，禁止手改，A-105）。
> 最后核对：2026-12（按 2026-12-04 用 headless Chromium 取回的真实作品页存档核对，见「验证方法」）。

## 匹配范围

| 项 | 内容 |
| --- | --- |
| 主机 | `behance.net`、`www.behance.net`（`match.hosts`，不含其它子域） |
| 优先级 | `priority: 100`（与其它站点适配器同级，高于 `generic` 的 0） |
| 识别 | 作品页 `^/gallery/(\d+)/[^/]+/?$`（`/gallery/238756213/Figure-F03`、带尾斜杠、带 `?tracking*` 参数）；另一条 `^/gallery/(\d+)/?$` 兜住没有 slug 的 `/gallery/<id>/` 形态 |
| ID | 作品数字 ID（`$1`） |
| canonical | `https://www.behance.net/gallery/{id}/`（主机在 `match.hosts` 内，含 `{id}`，A-119） |
| `requireId` | `false`：认不出作品 ID 的 Behance 页面（搜索页、用户主页等）不产出页面解析候选，但仍允许通用路径工作 |
| 不覆盖 | 其它子域（如 `support.behance.net`）；内嵌在页面里的 **Vimeo / Adobe CCV 播放器帧**按域名归各自的适配器（Vimeo → `vimeo.com` / `*.vimeo.com`；CCV → `www-ccv.adobe.io`，见 [`adapters/ccv/`](../ccv/README.md)），由帧自己的声明负责该帧的身份/标题/媒体，不在本适配器里重复 |

## 抓取方法

链路（2026-12-05 更新，见「已知问题」第 1 条）：

1. 内容脚本在**所有帧**注入（`extension/manifest.json` 的 `all_frames: true`），但声明驱动的顶层页面发现只在**顶层帧**执行：`content-script.js` 的 `discoverPageResolvers` 与 `startPageResolverDiscovery` 都有 `window.top !== window` 门禁。
2. 因此 Behance 页面本身不会产出 DOM 视频候选：真实存档里 `.mp4` 出现 0 次、`<video>` 播放器 0 个（只有 2 处自定义标签 `<videoCopy>`）、`og:video`/`twitter:player` 都是 0 次——顶层帧确实没有可解析的播放器。
3. 作品页的视频是**内嵌 iframe**：Vimeo（`player.vimeo.com/video/...`）或 Adobe CCV（`www-ccv.adobe.io/v1/player/ccv/<CCV_ID>/embed`）。`content-script.js` 的 `startFramePageDataReporting` / `reportFrameDeclaredPageData` 在**每个帧**都启动，按当前帧主机名命中帧内适配器：Vimeo 适配器读 `playerConfig`、CCV 适配器读 `ccv$serverData`，把清单/直链作为正式候选上报。顶层 Behance 页没有 `pageData` 声明，实际产出候选的是 iframe 帧。
4. 帧内没有 `pageData` 声明或取不到声明数据时，帧在网络层发出的媒体请求仍由 `background.js` 的 webRequest 监听捕获，但默认按 B-205 判为“无法归属播放器的裸媒体”只当技术资源隐藏——**不再**由本适配器放行；本页裸分片（`.ts`/`.mp4` 分片）默认隐藏、不可提交。
5. 播放器加载的 HLS/DASH 清单（`.m3u8`/`.mpd`）按扩展名/响应类型单独识别，本来就是可见候选，不依赖第 3/4 条。

`capture` 取值与依据：

| 字段 | 值 | 依据 |
| --- | --- | --- |
| `primarySelection` | `all` | 同一作品页可能有多个视频（本页 2 个），不能只留“当前播放器”一个 |
| `allowDirectStream` | `true` | Behance 的媒体是 http(s) 直链而非 blob；本页实测没有原生 `<video>`，该字段在本页不产生行为，保留是为了将来出现原生直链视频时不被 blob-only 收紧卡掉 |
| `requireBlobSource` | `false` | 同上：站点不是 blob-only |
| `allowUnboundStream` | **不声明**（2026-12-05 移除） | 内嵌帧的清单改由子帧 `pageData` 采集（Vimeo/CCV 各自的声明）；本页裸分片按 B-205 默认隐藏。放行裸流会让 `.ts`/`.mp4` 分片全部可见可提交，提交后后端判 `fixed_range_fragment` |
| `containers` | **不声明** | 真实存档里没有 `<video>`/播放器容器标签，`<videoCopy>` 不是播放器；`project-module` 是布局模块外层（图片模块也用，出现 336 次），选不出稳定的“播放器容器”，按 [14 §5](../../docs/14-SITE-ADAPTERS.md) 不声明 |
| `unboundStreamRoles` | **不声明** | 没有核对过 Vimeo/CCV CDN 的轨道命名规则；无规则的站点走 MIME 推断即可（且裸流已不再放行） |

`pageData` **不在本页声明**：真实存档里 `__INITIAL_STATE__` 0 次，也没有稳定的内联 JSON 带媒体地址（A-118 不满足）。内嵌帧的清单由**帧自己的适配器**声明 `pageData`（Vimeo 的 `playerConfig`、CCV 的 `ccv$serverData`），经子帧通道采集，本适配器不重复。`resolve` 按惯例声明 `engine: yt-dlp` + `canonicalizePageUrl: true`（桌面端只在解析页面地址时用，本页候选是媒体直链，不经 yt-dlp）。

## 字段映射

| 页面元素/来源 | 候选字段 | 状态 |
| --- | --- | --- |
| 地址栏 `/gallery/<id>/<slug>` → `identity.urlRules` | 作品 ID / canonical 页面地址 | 实测（真实作品页地址） |
| `meta[property="og:title"]` 的 `content`（存档值 `Figure \| F.03`） | `metadata.description` → 标题模板 `{description}` | 实测存在（1 次）；但本页顶层无视频，标题主要来自帧内/网络层上下文 |
| `meta[name="twitter:title"]` 的 `content` | `metadata.description` 的兜底选择器 | 实测存在（1 次） |
| `meta[property="og:image"]` 的 `content`（`mir-s3-cdn-cf.behance.net` 的 PNG） | `metadata.cover` | 实测存在（1 次） |
| `meta[name="twitter:image"]` 的 `content` | `metadata.cover` 的兜底选择器 | 实测存在（1 次） |
| `<h1>`（class 是 CSS Modules 哈希名，只能用裸 `h1`） | 通用路径的标题兜底 | 实测存在（1 次）；L1 `metadata` 同一字段只能有一个 `attribute`，无法把 `og:title`（content）与 `h1`（text）放进同一字段，故未写进声明 |
| `meta[property="og:description"]` | —— | **不存在（0 次），不声明** |
| 内嵌 Vimeo / CCV iframe | 视频候选与视频自己的标题/封面/时长 | 归 Vimeo / CCV 适配器（子帧 `pageData`）；本适配器只负责页面身份与 og 元数据（见「抓取方法」第 3 条） |

## 与通用路径的差异

- **不再放宽** `capture.allowUnboundStream`（2026-12-05 移除）：内嵌帧清单由子帧 `pageData` 采集，本页裸分片按 B-205 默认隐藏——与 `generic` 的「裸流不算正式候选」口径一致，不再往放宽方向走（[14 §5.6](../../docs/14-SITE-ADAPTERS.md)）。
- **放宽** `allowDirectStream` / `requireBlobSource`：本站媒体是 http(s) 直链而非 blob。
- **放宽** `primarySelection: all`：同 URL 多视频，`current-player` 会只留一个。
- **收紧** 无：`requireId: false`、不声明 `containers`、不声明 `pageData`，能声明化的部分都保持最小。
- **未做的 L2**：没有 `extension.js`。帧内清单读取已由通用引擎的**子帧 `pageData` 通道**覆盖（适配器只声明数据来源），本适配器不重复实现。

## 已知问题

1. **本页裸分片默认隐藏**：内嵌 Vimeo/CCV 清单由子帧 pageData 采集；本页裸分片按 B-205 默认隐藏。移除 `capture.allowUnboundStream` 后，帧内没有 `pageData` 声明或取不到数据时，网络层媒体请求只当技术资源保留、不产出候选。这是有意收窄：此前裸放行会让 `.ts`/`.mp4` 分片全部可见可提交，提交后端判 `fixed_range_fragment`。
2. **子帧 `pageData` 通道依赖扩展侧**：该通道由扩展通用引擎实现（子帧注入 + 帧内声明发现 + `pageData` 上报），不属于 Behance 声明；若扩展版本较旧、没有子帧通道，则内嵌 Vimeo/CCV 帧不会产出候选（本页也不再“兜底”裸流）。Vimeo / CCV 的帧内解析分别由 `adapters/vimeo/`、`adapters/ccv/` 负责。
3. **Behance 对非浏览器 403（WAF）**：curl/代理直连都是 403，本适配器的核对数据来自 headless Chromium（Scrapling StealthyFetcher，代理）取回的真实 HTML。桌面端 `yt-dlp` 解析 Behance 页面可能同样被挡；本页候选是直链媒体，不依赖页面解析。**桌面下载链路未核对**。
4. **`og:description` 不存在**，因此描述字段只有 `og:title` 兜底；未核对其它页面形态（照片项目、纯图片项目）是否也没有。
5. **未核对**：点击扩展后 popup 里的实际候选数量与逐条下载（真机回归未做，只有离线门禁与 HTTP 存档核对）；只有 slug 缺失的 `/gallery/<id>/` 形态是否会被 Behance 跳转（规则已兜住，未抓真实响应）。
6. **声明按主机生效、不区分页面类型**：`identity` 规则对整个 `behance.net` / `www.behance.net` 生效，不只作品页；作品页 URL 认不出 ID 时按 `requireId: false` 回退到通用路径。其它页面类型（搜索页、个人主页）未核对。

## 验证方法

手工（需要浏览器，联网）：

1. Chrome 打开 `https://www.behance.net/gallery/238756213/Figure-F03`（多视频作品页）。
2. 点扩展，期望看到该页的内嵌视频候选（本页应为 2 个 Vimeo 播放器对应的媒体），逐条选中可单独下载。
3. 若列表为空：确认 `extension/site-adapters.json` 里有 `behance` 且 `capture` **不含** `allowUnboundStream`（先跑 `build/gen-site-adapters.ps1`）；再确认内嵌帧对应的适配器（Vimeo/CCV）声明了 `pageData`，且扩展侧子帧通道在帧内执行。在 Service Worker 控制台检查站点声明是否加载成功。

离线（不联网、无依赖）：

```powershell
& '.\build\gen-site-adapters.ps1'          # 生成 extension/site-adapters.json
node tests\js\test_adapter_behance.js      # 身份夹具、canonical、capture 字段（无 allowUnboundStream）、A-102
& '.\build\gen-site-adapters.ps1' -Check   # 生成物与 adapters/ 一致
```

- 夹具：[`fixtures/identity.json`](fixtures/identity.json)（正例：主形态、尾斜杠、`?tracking`、裸域、无 slug；负例：搜索页、首页、用户主页、`/gallery`、非数字 ID、Vimeo/CCV 播放器地址）。
- 桌面端加载与字段/正则方言校验在 `go test ./internal/adapter/`（`internal/adapter/adapter_test.go` 用真实目录树扫描）。注意该测试里 `TestLoad_RealAdapters` 的适配器数量与顺序是**写死的清单**，新增目录后需按 [14 §11](../../docs/14-SITE-ADAPTERS.md) 第 9 步同步（`ccv` 新增时已同步：数量 7 → 8、`wantOrder` 加 `ccv`）。

## 变更记录

| 日期 | 改动 | 依据 |
| --- | --- | --- |
| 2026-12-04 | 新增 `adapters/behance/`：L1 声明（hosts / 作品页 identity / canonical / `primarySelection: all` / 直链放宽 / `allowUnboundStream` / og 元数据 / resolve）、`fixtures/identity.json`、`tests/js/test_behance.js` | 2026-12-04 headless Chromium 取回的真实作品页存档（2 个 Vimeo 内嵌帧、`og:title`/`og:image`/`twitter:title`/`twitter:image` 各 1 次、`og:description`/`og:video` 0 次、无 `<video>` 播放器）；[14 §5、§5.6、§8](../../docs/14-SITE-ADAPTERS.md)；`background.js:641`、`:813-827`；`content-script.js:634`、`:1060` |
| 2026-12-05 | 收窄裸流放行：移除 `capture.allowUnboundStream`（version 1 → 2）；内嵌 Vimeo/CCV 清单改由子帧 `pageData` 采集（新增 `adapters/ccv/`）；测试重命名为 `tests/js/test_adapter_behance.js`；`internal/adapter/adapter_test.go` 同步适配器数量与顺序 | 提交裸放行的 `.ts`/`.mp4` 分片会被后端判 `fixed_range_fragment`；帧内清单/直链已可由子帧 `pageData` 声明采集（CCV iframe 的 `ccv$serverData` 实测：m3u8/mp4 直链可直接 GET，mp4 h264 1024x576 + aac / 15.07s）；B-205 |
