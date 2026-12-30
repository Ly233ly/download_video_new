# 抖音

| | |
| --- | --- |
| ID | `douyin` |
| 层 | **L1（纯声明）**——捕获用声明（`capture`/`identity`/`pageData.hooks`），不做站点专用注入脚本 |
| 状态 | **已落地并真机验证**：扩展页面 hook 通道 2026-12-01 落地；分轨默认合并 2026-12-02 修复并真机 PASS（见 [docs/17 §3.7](../../docs/17-VERIFICATION.md)） |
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

**第二条采集通道：页面 hook（2026-12-01 落地）**。抖音的 `aweme/v1/web/aweme/detail` 响应由页面自己发出、带 `a_bogus` 等浏览器生成的签名（纯 HTTP 复现 403，见 [liudi-verification skill](../../.dsh/skills/liudi-verification/SKILL.md)）。因此声明 `pageData.hooks`，由 `extension/js/page-hook.js` 在 MAIN world 拦截页面自身的 XHR/fetch 响应，`streams` **必须同时声明视频轨与音频轨**：

- 视频轨：`aweme_detail.video.play_addr.url_list[0]`（`idPath=play_addr.height`、`sizePath=play_addr.data_size`）；
- 音频轨：`aweme_detail.video.bit_rate_audio[]` 的 `audio_meta.url_list.main_url`/`backup_url`（`idPath=audio_meta.bitrate`、`sizePath=audio_meta.size`、`ext=m4a`）——抖音的声音**不在** `play_addr` 里，只声明视频轨会让产物无声（见 §5 第 6 条）。

hook 只在 `/video/<id>` 详情页有 detail 响应；`jingxuan?modal_id=` 推荐流页不发该接口，由 webRequest 裸流通道兜底：`capture.allowUnboundStream: true` + `unboundStreamRoles`（`media-video`→video、`media-audio`→audio）。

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
| 2 | 页面解析（yt-dlp）需要 `a_bogus` 签名的 detail 接口；纯 HTTP 即使带 Cookie 也 403（2026-12-09 实测 yt-dlp 2026.06.09），刷新页面**不解决**；随包解析器已升到 `2026.12.12`（2026-12-26），**该条未按新版本复测** | 已知限制；直链请走 `page_hook` / `web/module/feed` 通道 |
| 3 | `?modal_id=` 形态未在真实页面复验 | **已验证（2026-12-01）**：产品 canonicalize 为 `/video/<id>` 后 yt-dlp/浏览器链路可解析 |
| 4 | 直播间地址会被匹配到但不可下载 | 待确认是否应直接排除（目前直播内容不产生有效候选） |
| 5 | hook 通道曾只在 `/video/<id>` 详情页有 `aweme_detail` 响应；推荐流页不发该接口 | **已补 hook（2026-12-09）**：推荐流页发 `aweme/v2/web/module/feed`，已加 `web/module/feed` hook（两种 `itemsPath`），精选页一屏可出 50+ 直链；**但直链下载仍被跨源 302 阻断**（`download_redirect_cross_origin`），见 [17 K36](../../docs/17-VERIFICATION.md) |
| 6 | 分轨站点默认选择曾只提交单条视频轨，产物**无声但不报错** | **已修复并真机 PASS（2026-12-02，T14）**：`createDefaultSelection` 同组有音频即合并 + 编码偏好 H.264；证据见 [17 §3.7](../../docs/17-VERIFICATION.md) |

---

## 6. 验证方法

### 手工

1. 打开抖音某视频详情页 → 扩展候选数 ≥ 1，标题为「昵称 - 描述」形态。
2. 打开抖音首页信息流，滚动若干条 → **只上报当前播放的那一条**。
3. ~~刷新页面后立即下载 → 不出现 `douyin_session_expired`~~：**2026-12-25 定论——精选页的页面占位这条路径当前做不到**。页面占位走桌面端 yt-dlp 解析，适配器把 yt-dlp 的 `Fresh cookies` 映射成 `douyin_session_expired`；带齐 `Cookie` / `Origin` / `Referer` 仍然 `site_error`、刷新页面无效（「缺的是请求签名不是 Cookie」来自外部资料，本机未复核；见 §5 第 2 条与 [17 K61](../../docs/17-VERIFICATION.md)）。要下精选页的视频请走信息流卡片的直链。
4. 点击"下载" → 桌面端完成下载，文件名与标题一致。
5. **hook 通道**（2026-12-01 起）：打开 `https://www.douyin.com/video/<id>` 并播放 → 候选出现「1080P」视频 + 「音频」条目（`qualitySource=page_hook`）→ 默认选择为合并（`tracks`）→ 下载完成后 `ffprobe` 同时有 video 与 audio 流。
6. **推荐流页兜底**：打开 `https://www.douyin.com/jingxuan?modal_id=<id>` 播放 → 裸流通道出候选（视频/音频分轨各一条，role 由 `unboundStreamRoles` 声明）→ 合并下载产物有声音。**2026-12-25 实测**：精选页实际出的是 52 条直链（26 个 `groupKey`，属于 feed 里另外 26 条视频）+ 4 条页面占位，5 条直链计划全部 `completed`（ffprobe h264 1920×1080 + aac）；**正在播放的那条没有任何直链候选**，只有页面占位，提交必 `douyin_session_expired`（[17 K61 / K64](../../docs/17-VERIFICATION.md)）。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址 → 视频 ID（路径规则、`modal_id` 查询规则、文本规则、取不到 ID 的负例） | `internal/adapter/adapter_test.go` 的 `TestResolveID_DouyinFixtures` |
| `fixtures/errors.json` | yt-dlp 错误原文 → 错误码映射（含"未声明的原文不翻译"负例） | `internal/adapter/adapter_test.go` 的 `TestMapError_DouyinFixtures` |
| `tests/js/fixtures/douyin-aweme-detail.json` | 真实 `aweme/v1/web/aweme/detail` 响应（含 `play_addr_h264` 与 2 档 `bit_rate_audio`），用于验证 hook 声明解析出 1 视频 + 2 音频候选 | `tests/js/test_page_hook.js` |

扩展侧（L1 的声明式行为）由 `tests/js/test_adapter_douyin.js` 覆盖：它用 `extension/js/eagle-bridge-candidate-logic.js` 的通用引擎加本目录的声明，跑匹配、ID、页面地址规范化、标题、主播放器选取与源约束八组断言；其中一组会扫描公共发现代码（剥掉注释后）确认**不含任何站点名**（A-102、`T-ADP-01`）。这些测试全部离线，不访问抖音。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-09-27 | 建立适配器目录，从旧实现还原声明 | 旧项目 `chrome-extension/js/content-script.js`、`src/idm_eagle_bridge/media.py`；**未按新架构验证** |
| 2026-10-02 | **层次由 L2 改为 L1**：`primarySelection: current-player` 就是选主播放器的声明式表达，按 A-101 不得写 L2；删除 `codeReason` 与 `extension.js`。补第三条 `identity.urlRules`（文本规则，覆盖旧实现里"从类名抽 ID"的形态），`identity.domSignals` 增加 `[class*="video_"]`。落地两个夹具与离线测试，并给扩展侧通用声明式引擎补上 `adapter*` 函数 | [14 §5.1](../../docs/14-SITE-ADAPTERS.md)、§5.4、§10；契约 A-101/A-102/A-112/A-113 |
| 2026-12-01 | 新增 `pageData.hooks` 页面 hook 通道（`page-hook.js` 拦截 `aweme/v1/web/aweme/detail` 响应）；新增 `tests/js/test_page_hook.js` 与真实响应夹具；补 `capture.allowUnboundStream` + `unboundStreamRoles`（推荐流页裸流兜底） | [14 §5.5](../../docs/14-SITE-ADAPTERS.md)、[17 §3.7](../../docs/17-VERIFICATION.md)、[liudi-verification skill](../../.dsh/skills/liudi-verification/SKILL.md)；契约 A-120/A-121/A-122 |
| 2026-12-02 | 分轨默认合并修复（T14）：`pageData.hooks[0].streams` 补音频轨声明（`bit_rate_audio[]`→`audio_meta.url_list.main_url`/`backup_url`，m4a）；扩展默认选择改为同组有音频即合并、同分辨率优先 H.264 | [17 §3.7/§3.8 K10](../../docs/17-VERIFICATION.md)；真机 PASS（219,927,039 B，h264 1920×1080 + aac 192 kbps） |
| 2026-12-25 | **仅文档**：§5 第 2 条与 §6 手工步骤 3 / 6 补 2026-12-25 真机结论——精选页直链批量通过、页面占位未通过（本轮未改 `adapter.json`） | [17 §3.7 / K61 / K62 / K64](../../docs/17-VERIFICATION.md) |
