# Instagram

| | |
| --- | --- |
| ID | `instagram` |
| 层 | **L1（纯声明）**——短码规则、当前播放器选取、标题/封面、feed 流目录与 DASH 档位都只在 `adapter.json` 里，按 A-101 不得写 L2；媒体直链由扩展侧通用引擎（webRequest）+ 页面 hook 通道处理，不需要站点代码 |
| 状态 | **部分核对**——2026-12-04 登录态实测首页与 Reels 的 feed 接口、媒体字段与 DASH 档位（见 §2 第 5 条）；2026-12-05 复核补测作者字段与轮播内层形态（`user.username`、内层 `code`/`caption`/`user` 全为 `null`，见 §2 第 5 条）；登录墙下的 `og` 选择器、story、explore 仍未逐条核对 |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`instagram.com` 与其全部子域。

覆盖：`/p/<短码>/`（帖子）、`/reel/<短码>/`、`/reels/<短码>/`、`/tv/<短码>/`（IGTV 遗留形态），短码字符集 `[A-Za-z0-9_-]`、长度 5–20；埋点与私有 API 参数（`?utm_source=…`、`?__a=1`、`?__d=dis`）不影响取码。

**不覆盖**：快照 `/stories/…`、个人主页 `/用户名/`、话题页 `/explore/…`——这些页面地址解析不出短码（`requireId: false`，候选仍会上报，但标题只能用页面级元数据）。

---

## 2. 抓取方法

Instagram 的媒体直链可以在 **webRequest 层**看到（`scontent*.cdninstagram.com` / `*.fbcdn.net`，地址带 `&bytestart=`/`&byteend=` 分段参数与 `efg` 参数，URL 还原由扩展侧通用引擎完成）；2026-12-04 登录态复核后，**首页信息流与 Reels 流的完整流目录也能从页面自己的接口响应里拿到**，因此本适配器同时走「页面 hook 通道」声明流目录。本适配器负责**身份、标题、封面、流目录与清晰度档位**。

链路：

1. **选主播放器**——`primarySelection: current-player`；**不声明 `capture.containers`**（退回通用容器策略：`article`/`[role=dialog]`/`figure` 等）。
2. **解析身份**——`^/(?:p|reel|reels|tv)/([A-Za-z0-9_-]{5,20})/?` → `$1`；页面地址里没带短码时由文本规则从信号里抓 `instagram.com/p/…` 这类地址。
3. **规范化地址**为 `https://www.instagram.com/p/<短码>/`（`canonicalizePageUrl: true`；`/reel/`、`/tv/` 也会被改写成 `/p/`，短码相同即同一媒体）。
4. **通用 `<video>` 通道**——`allowDirectStream: true`：页面里的播放器是 blob 源，允许直连流只是为了让已经出现在 DOM 里的 http(s) 地址也能上报；webRequest 层仍是兜底来源。
5. **页面 hook 通道（`pageData.hooks`，2026-12-04 登录态实测）**——首页与 Reels 页的视频来自两个页面自己请求的接口：
   - 首页信息流：`GET https://www.instagram.com/graphql/query`（约 368 KB JSON），媒体列表在 `data.xdt_api__v1__feed__timeline__connection.edges[].node.media`；
   - Reels 流：`POST https://www.instagram.com/api/graphql`（约 631 KB JSON），媒体列表在 `data.xdt_api__v1__clips__home__connection_v2.edges[].node.media`。
   每条 `media` 节点带 `code`（短码）、`pk`、`id`（`<media_pk>_<user_pk>`）、`caption.text`、`user.username` / `user.full_name` / `user.profile_pic_url`（作者；真实响应里**没有** `owner` 键，作者信息只在 `user` 下）、`image_versions2.candidates[].url`（封面）、`carousel_media[]`（轮播），以及 `video_dash_manifest`（**字符串**形式的 DASH MPD）。**2026-12-05 复核补充**：真实响应（顶层与轮播内层）都**没有** `video_duration` 字段——`durationPaths` 声明保留（有值就用），取不到时时长回落 0；轮播内层元素的 `code`/`caption`/`user` 三键存在但值全为 `null`（41/41 实测），身份只有 `pk`/`id`/`carousel_parent_id`、视频字段与顶层同形状。因此轮播的 2 条 hooks 把 `groupKeyPaths` 收窄成 `["code"]`（内层 null → 继承父 media 的短码，同一轮播的内层元素归到父帖一组），标题用 `titleTemplate` 继承父 media 的作者与文案。声明用 `itemsPath` 把响应拆成「每条 media 一个元素」，每条 media 产出自己的 `groupKey`（`code` → `pk`），因此首页一屏多个视频是独立候选组；轮播再用一条 hook 把 `carousel_media[]` 拆成元素。
6. **清晰度与音轨（`dashPath`）**——`video_dash_manifest` 是 on-demand DASH MPD：视频 AdaptationSet 下有 360p/540p/720p/1080p 的 `<Representation>`，音频 AdaptationSet 下有一个 `audio/mp4` 的 `<Representation>`，每个 Representation 只有一个 `<BaseURL>`（一个完整 fMP4 文件，带 `SegmentBase`）。声明同时给了两条流：`video`（`dashPath` 优先 + `video_versions[]` 兜底）与 `audio`（只有 `dashPath`），从而按「视频轨 + 音频轨」合并下载。`video_versions[]` 的多个 `type`（101/102/103）实测是**同一分辨率的不同编码**，不能当清晰度档位，只作兜底。
7. **帖子页（`/p/<短码>/`、`/reel(s)/<短码>/`）——整页 HTML 通道（`pageData.request`，2026-12-05 增补）**——帖子页是 SSR：媒体数据**不经过 XHR/fetch**，而是内联在首屏 HTML 的 `<script type="application/json" data-sjs>` 里（`adp_PolarisPostRootQueryRelayPreloader_*` → `result.data.xdt_api__v1__media__shortcode__web_info.items[]`，同一条 media 形状与 feed 响应一致，含 `video_versions[]`、`video_dash_manifest`、`caption.text`、`user.username`、`code`）。因此 hook 通道抓不到「点进去的当前这条」，改用 `pageData.request`：
   - `url: "https://www.instagram.com/p/{videoId}/"`（`{videoId}` 由身份规则从地址解析短码）、`html: true`、`credentials: "include"`、`scriptMarkers: ["xdt_api__v1__media__shortcode__web_info"]`；
   - 后台代发这次 GET（不占页面 CORS），响应文本按标记括号配平抽出内联 JSON；声明的路径以标记键为前缀（`xdt_api__v1__media__shortcode__web_info.items[0].…`）；
   - 标题用 `request.titleTemplate: "@{…items[0].user.username} · {…items[0].caption.text}"`，其余 `groupKeyPaths`/`coverPaths`/`durationPaths`/`streams` 与 hook 同形状（`dashPath` 优先、`video_versions[]` 兜底 + 独立音频轨）。
   - HTML 模式的响应上限是 **3 MiB**（`PAGE_API_HTML_BYTE_LIMIT`）：帖子页首屏 HTML 实测约 1.9 MB，旧的 1 MiB 统一上限会直接判 `too_large`。
   - 失败（未登录、改版、超过上限）同样按 A-122 静默降级，只留 webRequest/DOM 通道。
8. **降级**——hook 拦截失败、页面未登录、接口改版或响应超过 hook 上限（1 MiB）时，按 A-122 视为没有这段声明，只剩第 4 条的 webRequest/DOM 通道。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 标题 | `pageData.hooks[].titleTemplate: "@{user.username} · {caption.text}"`（作者 + 文案，如 `@example_user · 示例文案`；轮播内层的 `user`/`caption` 为 `null`，占位取不到值时继承父 media，见 [14 §5.5](../../docs/14-SITE-ADAPTERS.md)）；无 hook 数据时退回 `metadata.description`（`og:title` → `og:description` → `meta[name="description"]`，未核对），模板 `{description}`，兜底 `Instagram 媒体 <短码>` |
| 页面地址 | 规范化后的 `https://www.instagram.com/p/<短码>/`；信息流候选的 groupKey 用 media 的 `code`（无短码时用 `pk`） |
| 清晰度 | `video_dash_manifest` 的 `FBQualityLabel`（实测 360p/540p/720p/1080p）；缺 `FBQualityLabel` 时用 `<height>p`；`video_versions[]` 没有档位字段（同分辨率多编码） |
| 音轨 | `video_dash_manifest` 的 `audio/mp4` `<Representation>`（`role: "audio"`，与视频轨同组、按 DASH 双轨合并） |
| 归组键 | 顶层每条 media 用 `code`（无短码时回退 `pk`）；轮播内层 `code` 为 `null`，`groupKeyPaths: ["code"]` 让它继承父 media 的短码，同一轮播的元素因此归父帖一组；`itemsPath` 保证一次响应里的多条 media 各自成组 |
| 封面 | `image_versions2.candidates[].url`（取第一个非空）；无 hook 数据时退回 `metadata.cover`（`og:image`，未核对） |
| 时长 | `video_duration`（秒，hook 的 `durationPaths`）；**2026-12-05 实测真实响应没有该字段**，声明保留作前向兼容，取不到时时长回落 0 |

---

## 4. 与通用路径的差异

| 项 | 通用 | Instagram | 原因 |
| --- | --- | --- | --- |
| 上报前提 | 必须有 blob 源 | **允许直连流**（`allowDirectStream: true`、`requireBlobSource: false`） | 登录墙/JS 外壳下 DOM 里可能既没有 blob 也没有 `<video>`，放宽后由 webRequest 层补足 |
| 播放器 | 全部上报 | **只上报主播放器** | 弹窗/嵌入页会同时挂多个播放器 |
| 身份 ID | 可选 | **可选**（`requireId: false`） | 主页/快照页取不到短码，但仍要能抓 webRequest 层直链 |
| 流来源 | `<video>` 的 `src`/`<source>` | **页面 hook 通道的 feed 接口**（主）+ webRequest 层（兜底） | 登录态下首页/Reels 的完整流目录只出现在页面自己请求的 `graphql/query`、`api/graphql` 响应里 |
| pageData | 有就采 | **声明 `request`（帖子页 HTML）+ `hooks`（5 条，feed/reels）** | feed 接口一次响应多条 media；帖子页是 SSR，数据只在内联 JSON 里 |

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | **未登录状态是登录墙**：2026-10-08 抓 `https://www.instagram.com/p/CqLM8bIrQzN/` 与 `/embed/captioned/` 都只有 JS 外壳（`<title>Instagram</title>`、meta 与内容无关、`og:image`/`scontent`/`fbcdn`/`bytestart` 全为 0 次、无 canonical）。2026-12-04 登录态已能拿到 feed 接口与完整字段，但 **`og` 选择器仍未在登录态下逐条核对**，`updatedFor` 仍为 `null` | 部分核对（pageData 已实测；og 未核对） |
| 2 | 未登录时**标题与封面会缺失**（og 元数据不存在且拿不到 feed 响应），候选标题退化为 `Instagram 媒体 <短码>`、封面为空 | 已缓解（登录态走 pageData hooks）；匿名仍会出现，设计如此 |
| 3 | 短码选择器按地址形态写：2026-12-04 登录态确认 `/`、`/reels/` 可正常打开并返回 feed，但帖子页的短码/og 结构仍未逐条复验 | 部分核对 |
| 4 | `/reel/`、`/reels/`、`/tv/` 都被规范化成 `/p/<短码>/`：三种形态的短码空间实际互通，但若站点今后区分命名空间，规范化地址可能指向不存在的 `/p/` 地址 | 未解决 |
| 5 | 快照（`/stories/…`）与主页不产生 ID：这类页面的候选没有归组键，分类与命名依赖通用引擎 | 设计如此 |
| 6 | 不声明 `errors`：没有可靠的上游错误原文样本（匿名拿不到页面、hook 只读响应体不读错误），按 A-112 只放真实用到的声明 | 设计如此 |
| 7 | 声明路径前缀问题对本适配器不适用：`pageData.hooks` 的路径都相对响应根（`itemsPath` 再相对每条 media），不涉及页面全局路径前缀 | 记录 |
| 8 | 首页/Reels 响应体积实测约 368 KB / 631 KB，hook 响应体上限是 1 MiB：目前均在限内，若站点继续加字段可能超限而被整体丢弃（A-122，不截断半个 JSON） | 待观察 |
| 9 | 候选依赖页面自己发起 feed 请求：登录态 + 页面实际滚动加载前，hook 拿不到响应，只有 webRequest/DOM 兜底通道 | 设计如此 |
| 10 | 轮播内层元素的 `code`/`caption`/`user` 为 `null`（2026-12-05 实测 41/41）：标题与组键只能继承父 media。若站点今后给内层补上这些键，现有声明仍然成立（内层有值时优先用内层），无需改引擎 | 记录 |

---

## 6. 验证方法

### 手工（**需要登录态 Cookie 才能核对**）

Instagram 未登录只会返回登录墙/JS 外壳，下列步骤必须在**已登录的浏览器**（或带登录态 Cookie 的会话）里做；匿名复跑只能验证降级路径。

1. **首页信息流**：登录后打开 `https://www.instagram.com/`，滚动 2–3 屏 → 候选应出现**多组**，每组来自不同 media（groupKey 为短码或 `pk`），每组 4 档视频（360p/540p/720p/1080p）+ 1 条音频；默认选择应为「合并下载」（`tracks` 模式），下载产物 `ffprobe` 有视频轨与音轨。
2. **Reels 流**：打开 `https://www.instagram.com/reels/` 滚动几条 → 同上，groupKey 不重复、不串台（首页 hook 与 clips hook 各认各的 `connections` 路径）。
3. **单条帖子**：打开 `https://www.instagram.com/p/<真实短码>/` → 候选 ≥ 1；页面播放器正常时标题为 `caption.text`、封面为 `scontent*.cdninstagram.com` 图片。
4. **负例**：`/stories/<用户名>/<数字>/`、`/explore/`、个人主页 → 不产生带短码的候选；直链候选由通用路径给出。
5. **匿名复跑第 1/2 步** → 预期**没有 pageData 候选**（hook 拿不到响应），只剩 webRequest/DOM 兜底；此时不应报错误码，只是候选变少。
6. **核对字段**：DevTools → Network 过滤 `graphql/query` 与 `api/graphql`，在响应 JSON 里核对 `edges[].node.media` 的 `code`/`pk`/`video_duration`/`caption.text`/`image_versions2.candidates[].url`/`carousel_media[]`/`video_dash_manifest`，与 `fixtures/` 脱敏副本对比；若站点改版，先更新夹具再改 `adapter.json`。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/feed-timeline.json` | 首页信息流响应（`data.xdt_api__v1__feed__timeline__connection.edges`）：3 条直接视频 + 1 条轮播容器（轮播里 2 个视频元素 + 1 个图片元素，内层 `code`/`caption`/`user` 为 `null`）；含 4 档 DASH MPD 字符串（BaseURL 已脱敏） | `tests/js/test_adapter_instagram.js`（逐条成组 / 4 档 + 音频 / 轮播 itemsPath 与父 media 继承 / 回退 / 幂等） |
| `fixtures/feed-clips.json` | Reels 流响应（`data.xdt_api__v1__clips__home__connection_v2.edges`）：3 条直接视频 | `tests/js/test_adapter_instagram.js`（clips hook 不串台） |
| `fixtures/identity.json` | 页面地址/信号 → 短码（`/p/`、`/embed/`、`/reel/`、`/reels/`、`/tv/`、短码字符集、分享参数、`?__a=1`；负例：stories、个人主页、`/explore/`、`/explore/tags/`、首页、短码过短） | `tests/js/test_adapter_instagram.js`（A2 身份组） |

夹具来自 2026-12-05 登录态实测响应的**脱敏副本**（结构、字段名与 MPD 属性取自真实响应，域名/账号/文案替换；MPD 只改 BaseURL 与清单标识符，Body 里没有签名参数）：假地址统一是 `https://example.cdn/...`（不带 `oh=`/`_nc_`/`efg=`/`scontent-lax`/`cdninstagram.com/o1` 等真实参数），账号 `example_user`、文案「示例文案」。入库前用测试里的 forbidden 正则自查过（A-107）。**没有** `errors.json`（不声明 `errors`）。

`go test ./internal/adapter/` 会用真实加载器扫 `adapters/` 树校验本目录声明（`TestLoad_RealAdapters` 断言适配器数量与顺序，里面也断言了本目录的 5 条 hooks 与双轨声明）；新增/删除适配器目录或改 `pageData` 结构时要同步那里的断言。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-10-08 | 建立适配器：`identity`（`/p\|reel\|reels\|tv/<短码>` 路径规则 + 文本兜底）、`capture`（current-player、允许直连流、不声明 containers）、`metadata`（og:title/og:description/description + og:image）、**不写 `pageData`**；`updatedFor: null`；一个夹具 | 2026-10-08 匿名抓取 `https://www.instagram.com/p/CqLM8bIrQzN/` 与 `/embed/captioned/` 均为登录墙/JS 外壳（meta 8 个、og:image 0 次、无 canonical）→ og 选择器未核对；[14 §5.5](../../docs/14-SITE-ADAPTERS.md)、§11；契约 A-101/A-107/A-110/A-111/A-112/A-121/A-122 |
| 2026-12-04 | 新增 `pageData.hooks`（5 条：feed/clips × 顶层 media/`carousel_media[]`）：`itemsPath` 逐条成组、`groupKeyPaths: ["code","pk"]`、`dashPath: "video_dash_manifest"` 拆 video/audio 双轨、`video_versions[]` 兜底；新增 `feed-timeline.json` / `feed-clips.json` 脱敏夹具与 `tests/js/test_adapter_instagram.js`；README 状态改为「部分核对」 | 2026-12-04 登录态实测：首页 `GET graphql/query`（媒体列表 `…feed__timeline__connection.edges[].node.media`）、Reels `POST api/graphql`（`…clips__home__connection_v2.edges[].node.media`）；媒体字段 `code`/`pk`/`video_duration`/`caption.text`/`image_versions2.candidates[].url`/`carousel_media[]`/`video_dash_manifest`（DASH MPD 字符串：视频 360p/540p/720p/1080p + 音频各一条 BaseURL）；[14 §5.5](../../docs/14-SITE-ADAPTERS.md)；契约 A-101/A-104/A-107/A-112/A-121/A-122 |
| 2026-12-05 | 5 条 hooks 新增 `titleTemplate: "@{user.username} · {caption.text}"`（轮播内层继承父 media 的作者与文案）；轮播 2 条 hooks 的 `groupKeyPaths` 收窄为 `["code"]`（内层 code 为 null → 继承父 code，同一轮播的内层元素归父帖一组）；夹具按真实响应重新生成（`example.cdn`、轮播内层 `code`/`caption`/`user` 为 null、无 `video_duration`）；README 补作者字段与轮播内层实测结论 | 2026-12-05 登录态再抓 3 份首页 GraphQL 响应：作者只在 `media.user.username`（无 `owner`），轮播内层 `code`/`caption`/`user` 41/41 为 null；真实响应无 `video_duration`；[14 §5.5](../../docs/14-SITE-ADAPTERS.md)（titleTemplate）；契约 A-101/A-104/A-107/A-112/A-121/A-122 |
