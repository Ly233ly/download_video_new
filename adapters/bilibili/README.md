# 哔哩哔哩

| | |
| --- | --- |
| ID | `bilibili` |
| 层 | **L1（纯声明）**——选主播放器、ID 规则、标题/封面、DASH 流清单全部由 `adapter.json` 表达，按 A-101 不得写 L2 |
| 状态 | **已核对**——2026-10-08 按匿名抓取的真实视频页核对（流清单与内联 JSON 实测命中；`data.durl` 与 DRM 两项**未核对**） |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`bilibili.com` 与其全部子域（含 `m.bilibili.com`、`www.bilibili.com`）。

覆盖：`/video/BV…`（`BV[0-9A-Za-z]{10}`）与旧形态 `/video/av<数字>`；`?p=` 分 P 参数、站内埋点参数、`/list/watchlater?bvid=…` 这类带 bvid 的站内地址由第三条文本规则兜底。取不到 ID 的页面**不产生候选**（`requireId: true`）。

**不覆盖**：直播间（`live.bilibili.com/<房间号>`，分片是 `live-bvc` 形态，见「已知问题」3）、番剧/影视播放页 `/bangumi/play/ep…`、课程与互动视频页、专栏/动态等非视频页。

---

## 2. 抓取方法

B 站播放器是 MSE：服务端 HTML 里**没有** `<video>` 标签（2026-10-08 实测 `https://www.bilibili.com/video/BV1GJ411x7h7` 全文 `<video` 出现 0 次），播放器由脚本注入，注入后的 `currentSrc` 是 `blob:`。**页面 DOM 里没有任何可下载地址**，真正的 DASH 清单写在页面内联脚本的 `window.__playinfo__` 里，标题/封面/bvid 则在另一个内联脚本的 `window.__INITIAL_STATE__` 里（两段分离，实测分别是页面第 7、第 8 个内联脚本）。

链路：

1. **选主播放器**——`primarySelection: current-player`，容器提示 `#playerWrap` → `.player-wrap` → `.bpx-player-container`（前两个在服务端 HTML 里真实存在）。
2. **解析身份**——按页面地址跑 `identity.urlRules`：`/video/BV…` → `$1`，`/video/av…` → `$1`；都没有则由第三条文本规则从任意信号里抓 `BV…`。**本适配器不声明 `identity.domSignals`**：列表页会同时挂多个播放器，domSignals 会抢先命中别的视频。
3. **规范化地址**为 `https://www.bilibili.com/video/<id>`（`canonicalizePageUrl: true`）。
4. **通用 `<video>` 通道**——`allowDirectStream: false` + `requireBlobSource: false` 表示"只认 blob 源"；这一步只用于确认页面在放视频（blob 源命中即准入），取到的 blob 地址本身不可下载。
5. **pageData 通道（本适配器的主要来源）**——读 `window.__playinfo__` 与 `window.__INITIAL_STATE__`，按 `pageData.streams` 产出候选：
   - `__playinfo__.data.dash.video[]` → **video** 候选，地址取 `baseUrl` → `base_url` → `backupUrl[0]`，画质取 `id` 过 `qualityMap`，扩展名 `m4s`；
   - `__playinfo__.data.dash.audio[]` → **audio** 候选（同上，`id` 是 30216/30232/30280/30250/30251）；
   - `__playinfo__.data.durl[]` → **video** 兜底候选（老页面没有 dash 时给整段 FLV，扩展名 `flv`）。
6. 标题取 `__INITIAL_STATE__.videoData.title`、封面取 `videoData.pic`、归组键取 `videoData.bvid`；`metadata` 段（`.up-name` / `h1.video-title` / `og:image`）是给候选列表之外的地方兜底用的。

**2026-10-16 真机实测补充：`__playinfo__` 在该站已不再内联。** 实测页面 HTML 共 **149,396 字符**，`__playinfo__` **只出现 2 次、且都是引用**（`if (window.__playinfo__) {`、`playUrl: window.__playinfo__`），**没有任何 JSON 赋值**——它已改由播放器 JS 在运行时填充。因此第 5 步的 pageData 通道在这类页面上**取不到 dash 清单**（离线回放：喂给 `pageDataStreamCandidates` 的数据里没有 `__playinfo__` ⇒ **0 个候选**），而网络层抓到的裸 `.m4s` 请求此前被 B-205 当作"无法归属到播放器的裸媒体请求"隐藏成技术资源 ⇒ 界面上是「已捕获 0 个内容 · 已隐藏 1 个技术资源」。

`capture.allowUnboundStream: true`（见 `adapter.json`）放行这些裸请求：网络层的裸媒体请求被补上最小轨道身份（`role`、`groupKey = network:<tabId>:<hostname>`）后进候选列表，同标签页的音/视频轨落进同一组按 DASH 分轨下载。规范正文见 [14 §5.6](../../docs/14-SITE-ADAPTERS.md)。

**2026-10-17 CDP 真机实测定位到 `output_no_video` 的根因**：B 站裸流的**响应 MIME 不能用来分轨**——PCDN 节点把**音频轨**也回成 `video/mp4`，主 CDN 回 `application/octet-stream`。扩展按 MIME 补 `role` 时把音频当视频提交，桌面端拿到的计划只含一条 video 轨（`mergeMode = single`），下载产物自然没有视频流（计划 `p_2dcefe44365ddd73340133a24b4bdf04`，2,072,404 字节，与音频全长同量级）。**修复**：声明 `capture.unboundStreamRoles`，按媒体地址 pathname 里的 q 码分轨——`-302xx.m4s` → `audio`，`-300xx` / `-1xxxxx.m4s` → `video`；未命中才回退 MIME 推断。该声明必须与 `allowUnboundStream` 配套（契约 A-119）。Go 侧加载期校验与断言在 `internal/adapter/adapter_test.go`，扩展侧同一组用例在 `tests/js/test_adapter_runtime.js` K 段。**真机复验待用户执行**：重载扩展 → 重新打开播放页 → 候选应分为 video 与 audio 两组。

第 5 步产出的是**分离的音视频轨**（DASH）：同一次上报里既有 video 又有 audio 候选，`separateAv` 由"存在 audio 候选"自动为真，桌面端需要合轨。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 标题 | `__INITIAL_STATE__.videoData.title`（pageData）；最终标题模板 `{nickname} - {description}`，nickname 取 `.up-name`，取不到时退化为 `哔哩哔哩视频 <id>` |
| 页面地址 | 规范化后的 `https://www.bilibili.com/video/<id>`（`{id}` 原样填 bvid/av 号） |
| 清晰度 | DASH 流的 `id` 过 `qualityMap`：6→240P、16→360P、32→480P、64→720P、74→720P60、80→1080P、112→1080P+、116→1080P60、120→4K、125→HDR、126→杜比视界、127→8K；音频 30216→64K、30232→132K、30280→192K、30250→杜比全景声、30251→Hi-Res |
| 音轨 | `__playinfo__.data.dash.audio[]` 独立音轨（`separateAv: true`，**需合并**）；`durl` 兜底流是合轨 |
| 归组键 | `__INITIAL_STATE__.videoData.bvid`（同一视频的音视频轨 + 备用 CDN 归到一组） |
| 封面 | `__INITIAL_STATE__.videoData.pic`；`metadata.cover` 的 `og:image` / `og:image:secure_url` 作为页面级兜底（实测 `og:image` 是 `i1.hdslb.com/bfs/archive/…`，`element` 里没有 `meta[itemprop=image]`） |

---

## 4. 与通用路径的差异

| 项 | 通用 | 哔哩哔哩 | 原因 |
| --- | --- | --- | --- |
| 上报前提 | 必须有 blob 源 | **仍然只认 blob 源**（`allowDirectStream: false`、`requireBlobSource: false`），但下载地址来自 pageData，不受该门槛限制 | 页面上只有 blob，放宽直连只会放进广告/预览流 |
| 播放器 | 全部上报 | **只上报主播放器** | 首页/列表页挂着多个 `<video>` 与直播预览 |
| 身份 ID | 可选 | **必需**（`requireId: true`） | 无 bvid 无法归组，也无法规范化地址 |
| 流来源 | `<video>` 的 `src`/`<source>` | **页面内联 JSON 的 DASH 清单** | 页面 DOM 里没有可下载地址（实测 `<video>` 0 个） |
| 音轨 | 通常是合轨 | **独立音轨，需合并** | B 站全量 DASH 分离 |

**为什么必须靠 pageData**：通用路径读的是 `videoSources()`（`currentSrc`/`src`/`<source>`），在 B 站只能读到 `blob:`；把 `allowDirectStream` 放宽到 `true` 也不会多出任何可下载地址，反而会把页面上的直连素材当候选。所以本适配器的下载能力来自第 5 步的内联 JSON，`capture` 段只负责"确认这是播放页"。

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | `__playinfo__.data.durl[]` 兜底流**未核对**：2026-10-08 抓的测试页 `data.durl` 是 `undefined`（只有 dash）。该条声明按旧页面形态写，夹具 `fixtures/page-data-durl.json` 也标注为未核对 | 待验证 |
| 2 | **DRM 未声明**：实测页面里 `pssh`/`contentProtection`/`widevine` 出现 0 次，没有可引用的路径；且引擎的 `pagePathFlag` 只把 `true`/非空字符串/非零数字/非空数组算命中，`request.drm` 这类对象**永远判不出**，硬写会误报 | 设计如此 |
| 3 | 直播间分片（`live-bvc`）**不声明为可下载候选**：直播流是 FLV/fMP4 分片且随会话变化，只能靠通用后缀规则碰运气；`live.bilibili.com/<房间号>` 也解析不出 bvid，会直接丢弃 | 设计如此 |
| 4 | 付费/番剧内容需要登录：匿名抓取时 `__playinfo__` 仍返回 6 条 video + 3 条 audio，但**高码率档位与付费内容是否要新鲜 Cookie 未核对**（`requiresFreshCookies: true` 是保守取值） | 待验证 |
| 5 | `pageData.globals`/`scriptMarkers` 用**裸名**（`__playinfo__`、`__INITIAL_STATE__`），与规范示例 `window.__playinfo__=` 不同：扩展侧按标记原文取键，含 `.`/`=` 的键无法被路径寻址（`parsePagePath` 只接受标识符段） | 设计如此 |
| 6 | 声明里的路径**带声明名前缀**（`__playinfo__.data.dash.video[]`），与 [14 §5.5](../../docs/14-SITE-ADAPTERS.md) 示例（`video.title`）不一致：实际 pageData 的根是包装对象 `{<声明的全局名>: <JSON>}`。已为每条流额外声明一条**去掉前缀的孪生流**做兜底（按地址去重，不会重复出候选） | 待主代理统一规范 |
| 7 | 分 P 视频不区分 `?p=`：`identity` 只看 bvid，多 P 视频的候选归到同一个归组键 | 未解决 |
| 8 | 封面/标题依赖 `__INITIAL_STATE__`；若 B 站改版删掉该全局量，只有 `og:image`+`og:title` 兜底，标题会退化成 `哔哩哔哩视频 <id>` | 兜底已就位 |
| 9 | 页面数据有**总字节上限**（扩展侧 `PAGE_DATA_BYTE_LIMIT = 1 << 20`，超限时整份 pageData 被丢弃，连 DASH 清单一起丢）。实测两段内联 JSON 合计约 142 KB（`__playinfo__` 45187 + `__INITIAL_STATE__` 96386 字符），余量约 7 倍；若某些重页面超限，处置办法是**从 `globals`/`scriptMarkers` 里去掉 `__INITIAL_STATE__`**（此时标题/封面/UP 主仍由 `metadata` 的 DOM 选择器给出，只是 pageData 候选的归组键退化为空） | 待观察 |
| 10 | **裸流 MIME 不可靠**：PCDN 节点把音频轨也回成 `video/mp4`（主 CDN 回 `application/octet-stream`），靠 MIME 推断角色会把音频当视频提交，产物 `output_no_video`。现由 `capture.unboundStreamRoles` 按地址里的 q 码分轨（`-302xx.m4s` → audio，`-300xx`/`-1xxxxx.m4s` → video），未命中回退 MIME | 已修复并**真机复验 PASS（2026-11-30）**：计划 `p_f2da91fb0357eb617d29b8d83b29ccfd` 与 `p_5553743e3a599f19cf12a3440512d000` 双流合并 completed，产物 9,442,982 B、ffprobe 90 s 1 video + 1 audio |

---

## 6. 验证方法

### 手工

1. 打开 `https://www.bilibili.com/video/BV1GJ411x7h7` → 扩展候选数 ≥ 2（video 与 audio 各若干），标题形如「<UP 主> - <视频标题>」。
2. 检查候选画质标签：DASH 的 `id=80` 应显示 `1080P`，音频 `30280` 应显示 `192K`，扩展名 `m4s`。
3. 播放页刷新后立刻点"下载" → 桌面端应分别取到视频轨与音频轨并合轨（`separateAv`）。
4. 打开任意**老视频**（只有 `durl` 的页面）→ 应出现 `flv` 兜底候选，标签为空。
5. 打开 `https://live.bilibili.com/1` → **不产生** bilibili 适配器候选（直播间不在范围内）。
6. 若页面要求登录/大会员：用已登录的浏览器会话重试；仍缺失则记录该页面的 `__playinfo__` 形态（问题 4）。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址/信号 → bvid/av（路径规则、文本规则、尾斜杠、`?p=`、m 站；负例：BV 位不足、直播间、番剧、空间、首页） | `tests/js/test_adapter_bilibili.js`（主代理落地的离线引擎级测试） |
| `fixtures/page-data.json` | 真实页面形态（`__playinfo__` + `__INITIAL_STATE__`）→ 5 条候选：3 条 video（1080P/720P/480P，分别覆盖 `baseUrl`/`base_url`/`backupUrl[0]` 三条地址候选）+ 2 条 audio（192K/64K）；另校验 title/cover/groupKey/separateAv=true | 同上 |
| `fixtures/page-data-durl.json` | **未核对**的老页面兜底形态（只有 `data.durl[]`）→ 2 条 `flv` 候选、`separateAv=false` | 同上 |

夹具全部离线、不访问站点；顶层键是扩展侧采到的**包装对象**（键名＝声明的全局名），与引擎实际消费的形状一致。

`go test ./internal/adapter/` 会用真实加载器扫 `adapters/` 树，校验本目录声明的字段与路径方言（A-116/A-119）。旧实现留下的断言仍在 `tests/js/test_bilibili.js`（SKIP 桩），按 07 §8 应**全部迁移**到 `tests/js/test_adapter_bilibili.js`，尤其是：封面 `meta[property="og:image"]` 的 `content` 取值与协议相对地址绝对化、`__playinfo__` 赋值后紧跟别的语句时括号配平仍要成功。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-10-08 | 建立适配器：`identity`（BV/av 两种路径形态 + BV 文本规则）、`capture`（current-player + 只认 blob）、`metadata`（`.up-name` / `h1.video-title` / `og:image`）、`pageData`（`__playinfo__` 的 dash video/audio + `durl` 兜底，`__INITIAL_STATE__` 的标题/封面/bvid）与三个夹具 | 2026-10-08 匿名抓取 `https://www.bilibili.com/video/BV1GJ411x7h7`（240271 字节）实测：`__playinfo__`/`__INITIAL_STATE__` 两段内联 JSON 可解析、dash 有 6 video + 3 audio、`data.durl` 为 undefined、`h1.video-title`/`.up-name`/`#playerWrap` 命中、`og:image` 存在；[14 §5.5](../../docs/14-SITE-ADAPTERS.md)、§11；契约 A-101/A-107/A-110/A-111/A-112/A-119/A-122 |
| 2026-10-16 | `capture` 增加 `allowUnboundStream: true`（网络层的裸媒体请求补最小轨道身份后进候选）；§2 补充"`__playinfo__` 已不再内联"的实测 | 2026-10-16 真机实测 `https://www.bilibili.com/video/BV1n6Hr6kEU4/`（149,396 字符）：`__playinfo__` 只有 2 处引用、**无 JSON 赋值** ⇒ pageData 通道 0 候选、网络层 `.m4s` 被 B-205 隐藏；[14 §5.6](../../docs/14-SITE-ADAPTERS.md)；契约 A-110/A-116/A-119 |
| 2026-10-17 | `capture` 增加 `unboundStreamRoles`（`-302xx.m4s` → audio、`-300xx`/`-1xxxxx.m4s` → video），修复裸流 MIME 把音频当视频导致的 `output_no_video`；§2 与 §5 同步 | 2026-10-17 CDP 真机实测：同一播放页里音频与视频的捕获 MIME 都是 `video/mp4`（PCDN）或 `application/octet-stream`（主 CDN）；[14 §5.6](../../docs/14-SITE-ADAPTERS.md)；契约 A-119 |
