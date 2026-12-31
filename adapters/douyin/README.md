# 抖音

| | |
| --- | --- |
| ID | `douyin` |
| 层 | **L1（纯声明）**——捕获用声明（`capture`/`identity`/`pageData.hooks`），不做站点专用注入脚本 |
| 状态 | **已落地并真机验证**——详情页、推荐流页、聊天界面三种形态都能出直链并下载成功 |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`douyin.com` 与其全部子域。

**不覆盖**：直播间地址、图文（非视频）内容页、分享短链落地页之外的中间页。

---

## 2. 抓取方法

抖音页面同时存在多个 `<video>` 元素，且地址栏随信息流滚动而变（`modal_id`）。因此**既不能靠"当前地址"、也不能靠"第一个 video"**确定目标。

链路：

1. **选主播放器**——在页面所有 `<video>` 中选出当前正在播放的那一个。
2. **收集身份信号**（按优先级）：`data-aweme-id` → `data-video-id` → 容器 `className` → 当前地址。
3. **拼视频 ID**；取不到就**丢弃该候选**，不上报。
4. **规范化地址**为 `https://www.douyin.com/video/<id>`。
5. **分流**：若主播放器已有直连媒体地址（非 blob），直接用直连流下载；否则把规范化地址交给桌面端走 yt-dlp 页面解析。

第 5 步的分流决定了后续是否需要合并音视频：直连流通常是合轨，页面解析返回独立音轨。

**第二条采集通道：页面 hook**。抖音的 `aweme/v1/web/aweme/detail` 响应由页面自己发出、带 `a_bogus` 等浏览器生成的签名，纯 HTTP 拿不到。因此声明 `pageData.hooks`，由 `extension/js/page-hook.js` 在 MAIN world 拦截页面自身的 XHR/fetch 响应，`streams` **必须同时声明视频轨与音频轨**：

- 视频轨：`aweme_detail.video.play_addr.url_list[0]`（`idPath=play_addr.height`、`sizePath=play_addr.data_size`）；
- 音频轨：`aweme_detail.video.bit_rate_audio[]` 的 `audio_meta.url_list.main_url`/`backup_url`（`idPath=audio_meta.bitrate`、`sizePath=audio_meta.size`、`ext=m4a`）——抖音的声音**不在** `play_addr` 里，只声明视频轨会让产物无声（见 §5 第 6 条）。

hook 只在 `/video/<id>` 详情页有 detail 响应；`jingxuan?modal_id=` 推荐流页不发该接口。裸流（webRequest 看到的 CDN 分片）按 `capture.ignoreUnboundStream: true` **一律不产候选**——抖音裸流没有视频身份，多个视频的音/视频轨会混成一张卡；推荐流页的直链来自 `web/module/feed` hook。

**第三种形态：聊天界面上下滑动（补第 7 条 hook）**。用户在聊天界面里上下滑动时，页面只发 `aweme/v1/web/multi/aweme/detail`（一次返回多条，条目在 `aweme_details` 里），既不发 `aweme/v1/web/aweme/detail` 也不发 `web/module/feed`，所以要单独声明一条 hook。声明要点：

- `itemsPath: "aweme_details.*"`——**必须用 wildcard（`*`）而不是 `[]`**：`[]` 会让扩展把轮播序号并进 `streamId`，与既有 feed hook 的 `streamId` 不同形，同一视频会出两张卡；
- 视频轨取 `video.play_addr_h264`（`idPath=height`、`sizePath=data_size`、`urlPaths=url_list[0]` / `url_list[1]`）：图文作品的 `video.play_addr` 指向背景音乐 mp3，按 `play_addr` 声明会把 mp3 当成视频候选；`play_addr_h264` 与 `play_addr` 给的是同一个地址，画质无损失；
- 音频轨与既有 hook 一致（`video.bit_rate_audio[]` → `audio_meta.url_list.main_url` / `backup_url`）。

**真机已验（用户确认成功）**：重载扩展后从聊天界面提交即可下载，产物带视频轨与音轨；仍成立的限制见 [17 K70](../../docs/17-VERIFICATION.md)。

**默认选择必须合并**：同组同时有视频轨与音频轨时，扩展默认选择走 `tracks` 合并下载；同分辨率视频轨优先 H.264（`avc1 > av01 > hevc/hvc1`）。这条是通用规则（`extension/js/eagle-bridge-ui-logic.js` 的 `createDefaultSelection`/`qualityScore`），站点声明不重复表达。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 标题 | hook：`aweme_detail.desc`；页面候选：DOM `昵称 - 描述`；缺任一时退化为 `抖音视频 <id>` |
| 页面地址 | 规范化后的 `https://www.douyin.com/video/<id>` |
| 清晰度 | hook：视频轨取 `play_addr.height`、音频轨取 `bit_rate_audio[].audio_meta.bitrate`；直连流取播放器 `videoHeight`；页面解析取 yt-dlp 结果 |
| 音轨 | hook 通道由 `bit_rate_audio[]` 单独出候选（`role=audio`，m4a），**视频轨 + 音频轨必须合并下载**；直连流为合轨；页面解析为独立音轨 |
| 归组键 | `douyin:<id>`（hook 通道取 `aweme_detail.aweme_id`） |

---

## 4. 与通用路径的差异

| 项 | 通用 | 抖音 | 原因 |
| --- | --- | --- | --- |
| 上报前提 | 必须有 blob 源 | **允许直连流** | 抖音部分内容直接给出可下载地址，没有 blob |
| 播放器 | 全部上报 | **只上报主播放器** | 信息流页面同时挂着多个 video，全报会产生大量错误候选 |
| 身份 ID | 可选 | **必需** | 无 ID 无法归组，也无法规范化地址 |
| 页面约束 | 无 | 必须能取出 10–30 位数字 ID | 详情页只有这一种形态 |

**放宽 blob 约束是有代价的**：通用路径靠 blob 源排除广告与预加载资源，抖音放宽后必须靠"必须有 ID"兜底。**这两条不能同时去掉**。

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | 信息流滚动时地址栏频繁变化，若用户滚动与候选上报竞争，可能上报到相邻视频 | 未解决 |
| 2 | 页面解析（yt-dlp）需要 `a_bogus` 签名的 detail 接口；纯 HTTP 即使带 Cookie 也 403，刷新页面**不解决**（随包解析器升级后未复测） | 已知限制；直链请走 `page_hook` / `web/module/feed` 通道 |
| 3 | `?modal_id=` 形态未在真实页面复验 | **已验证**：产品 canonicalize 为 `/video/<id>` 后 yt-dlp/浏览器链路可解析 |
| 4 | 直播间地址会被匹配到但不可下载 | 待确认是否应直接排除（目前直播内容不产生有效候选） |
| 5 | hook 通道曾只在 `/video/<id>` 详情页有 `aweme_detail` 响应；推荐流页不发该接口 | **已补 hook**：推荐流页发 `aweme/v2/web/module/feed`，已加 `web/module/feed` hook（两种 `itemsPath`），精选页一屏可出 50+ 直链 |
| 6 | 分轨站点默认选择曾只提交单条视频轨，产物**无声但不报错** | **已修复并真机 PASS**：`createDefaultSelection` 同组有音频即合并 + 编码偏好 H.264 |
| 7 | 聊天界面上下滑动时页面只发 `multi/aweme/detail` | **已补第 7 条 hook 并真机通过**（[17 K70](../../docs/17-VERIFICATION.md)）。图文作品（`aweme_type 68`）本来就没有视频轨，不产候选；落到页面占位时仍会提示「需要新鲜会话」（文案未改） |

---

## 6. 验证方法

### 手工

1. 打开抖音某视频详情页 → 扩展候选数 ≥ 1，标题为「昵称 - 描述」形态。
2. 打开抖音首页信息流，滚动若干条 → **只上报当前播放的那一条**。
3. **页面占位路径不可用**：页面占位走桌面端 yt-dlp 解析，纯 HTTP 拿不到 detail 接口，适配器把 yt-dlp 的 `Fresh cookies` 映射成 `douyin_session_expired`，刷新页面无效（见 §5 第 2 条）。要下精选页的视频请走信息流卡片的直链。
4. 点击"下载" → 桌面端完成下载，文件名与标题一致。
5. **hook 通道**：打开 `https://www.douyin.com/video/<id>` 并播放 → 候选出现「1080P」视频 + 「音频」条目（`qualitySource=page_hook`）→ 默认选择为合并（`tracks`）→ 下载完成后 `ffprobe` 同时有 video 与 audio 流。
6. **推荐流页**：打开 `https://www.douyin.com/jingxuan?modal_id=<id>` 播放 → 直链来自 `web/module/feed` hook（裸流按 `ignoreUnboundStream` 一律不产候选）→ 合并下载产物有声音。
7. **聊天界面（已验）**：重载扩展 + F5 后在聊天界面上下滑动 → 弹窗里正在播放的那条出现真实媒体候选、页面占位被折叠 → 下载成功，产物带视频轨与音轨。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址 → 视频 ID（路径规则、`modal_id` 查询规则、文本规则、取不到 ID 的负例） | `internal/adapter/adapter_test.go` 的 `TestResolveID_DouyinFixtures` |
| `fixtures/errors.json` | yt-dlp 错误原文 → 错误码映射（含"未声明的原文不翻译"负例） | `internal/adapter/adapter_test.go` 的 `TestMapError_DouyinFixtures` |
| `tests/js/fixtures/douyin-aweme-detail.json` | 真实 `aweme/v1/web/aweme/detail` 响应（含 `play_addr_h264` 与 2 档 `bit_rate_audio`），用于验证 hook 声明解析出 1 视频 + 2 音频候选 | `tests/js/test_page_hook.js` |

扩展侧（L1 的声明式行为）由 `tests/js/test_adapter_douyin.js` 覆盖：它用 `extension/js/eagle-bridge-candidate-logic.js` 的通用引擎加本目录的声明，跑匹配、ID、页面地址规范化、标题、主播放器选取与源约束八组断言；其中一组会扫描公共发现代码（剥掉注释后）确认**不含任何站点名**（A-102、`T-ADP-01`）。这些测试全部离线，不访问抖音。
