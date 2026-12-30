# 07 · 浏览器扩展

本文定义扩展的处置策略、必须固化的行为，以及相对新桌面端的适配。

**旧实现基线**：`chrome-extension/`，28 个文件、7,789 行 JS。

---

## 1. 处置策略：复用

扩展是**纯 JavaScript + Manifest V3**，与桌面端语言无关。重写**不改变扩展的实现语言与用户可见行为**，只做接口适配。

| 项 | 处置 |
| --- | --- |
| 扩展源码 | **复用**，迁入新仓库 `extension/` |
| 用户可见行为 | **不变**（B-2xx 全部继续成立） |
| 与桌面端通信 | **适配**：Origin 白名单下的端点调用 |
| 站点专用脚本 | **迁移**到 `adapters/<site>/`，见 [14](14-SITE-ADAPTERS.md) |
| 构建方式 | 保持"源码即产物"，无打包器 |

**扩展 ID 必须稳定**：manifest 中固定 `key` 字段，使 ID 在开发者模式与打包后保持一致。桌面端以编译常量内置该 ID 作为 Origin 白名单（见 [01 §2.1](01-ARCHITECTURE.md)）。这是"装完即用、无需配对"的技术前提。

### 1.1 固定身份（`E1` 已定 · 2026-10-02）

| 项 | 值 |
| --- | --- |
| 扩展 ID | `cfefnmhhollflbhgbdmphgnpeaeipfil` |
| 桌面端白名单 Origin | `chrome-extension://cfefnmhhollflbhgbdmphgnpeaeipfil` |
| `manifest.json` 的 `key` | 见下方代码块（公钥，非秘密） |
| 私钥存档 | `build/secrets/extension-key.pem`（RSA-2048 / PKCS#8，**已 gitignore，永不入库**） |

```text
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA2KfHArZr5gmCNknE98sDpRBmOscV5ObEsBF9OWVHp1SRhDWsKu9SXtoPJM56Bn7Iv4JbimOma92PIh4sT32oZ98XCI7QIp+HovG0gipirJC4ZZ7DtiNH2EAKlMeIhUcdLEMnyDn8XKNeofpP60PtPPSLI7+bzidAQ2xY7SG5W3B9PhPZezfXW5ZzuJAmpz5V2df9R/Q/bpVxXEPYYfXkmitMJLtK46R+ToAIv4lO6OaiXZs5zsHF0YISw8qUJb9Kj3y8wGstp62USc2r9zNDaUC9gfaWpZ3erozhsT0XFekqTkAl64MhlgAo0lubA8OUpucVO1uB8/sAaL3TJ/jj5wIDAQAB
```

**ID 的由来**：`SHA-256(公钥 SPKI DER)` 取**前 16 字节**，每个半字节映射到 `a`~`p`（Chrome 官方机制，无需任何工具即可复算）。**换 `key` 就换 ID**——因此 `docs` 里这个值、`extension/manifest.json` 的 `key`、Go 侧白名单常量是**同一事实的三处落点**，改一处必须同步另两处。

> **为什么不由旧版继承**：旧版 `chrome-extension/manifest.json` **没有 `key` 字段**（已核对），开发者模式下的 ID 随路径变化，不存在需要保留的历史 ID。

**私钥的用途与保管**：仅用于打包 `.crx` 或发布到商店。当前发行方式是"用户手动加载已解压的扩展"（[10 §1](10-DISTRIBUTION.md)），**不需要私钥**；但一旦丢失就无法再产出同一 ID 的签名包，故必须保管。

**理由**：扩展不受旧实现的三个性能根因影响，且它的复杂度集中在**时序与竞态**——这类逻辑重写极易重新引入已修复的缺陷。19 条契约与 7 个测试文件是已投入的资产。

---

## 2. 文件结构

| 文件 | 职责 |
| --- | --- |
| `manifest.json` | 清单（**第一版唯一的清单**；固定 `key` 见 §1.1） |
| `manifest.firefox.json` | Firefox 清单——**第一版不提供**，仅为将来支持预留位置（§10 `E3`） |
| `js/background.js` | Service Worker：导航边界、代次、发现、任务轮询 |
| `js/content-script.js` | 页面内发现与上报 |
| `js/page-hook.js` | **页面 hook 通道**（MAIN world、`document_start`）：按 `site-adapters.json` 的 `pageData.hooks[].urlPattern` 只读拦截页面自身 XHR/fetch 响应，postMessage 交给 content-script 解析候选（见 [14 §5.5](14-SITE-ADAPTERS.md)） |
| `js/eagle-bridge-candidate-logic.js` | 候选组归组与选择 |
| `js/eagle-bridge-ui.js` / `-ui-logic.js` | 弹窗界面 |
| `js/eagle-bridge-auth-logic.js` | 连接状态机（**简化后只判断可达性**） |
| `js/eagle-bridge.js` | 与桌面端通信 |
| `catch-script/` | **已取消**。站点专用脚本迁往 `adapters/<site>/extension.js`（[14](14-SITE-ADAPTERS.md)） |
| `site-adapters.json` | **构建生成**的站点适配器副本（来源 `adapters/`，禁止手工编辑） |
| `css/` · `popup.html` | 样式与入口 |

**站点专用逻辑不在扩展包内维护**：注入脚本与站点判定一律放 `adapters/<site>/`，构建时抽取。扩展源码里**禁止**出现站点名判断。

**页面 hook 通道**（2026-12-01 增补）：`page-hook.js` 以 `world: "MAIN"`、`run_at: "document_start"` 注入所有帧，本身**不含站点名**——它只按 `site-adapters.json` 里 `pageData.hooks[].urlPattern` 匹配已发生的页面请求响应，`postMessage({type:"liudi-page-hook-data"})` 回 content-script；声明为空时 hook 完全静默（零额外网络行为）。只读、不重发请求、不执行页面字符串、响应超 1 MiB 整体放弃（[14 §5.5](14-SITE-ADAPTERS.md)、[17 §3.8 K10](17-VERIFICATION.md)）。

**页面数据通道**（2026-11-30 起，2026-12-05 增补）：`pageData` 是声明式的「页面内联数据」通道，按 `site-adapters.json` 的四条来源取 JSON，再按 `streams[]` 产出候选——`globals`（只读全局量）、`scriptMarkers`（内联脚本标记 + 括号配平）、`jsonScripts`（带 id 的 `type="application/json"` 脚本）、`request`（由背景代为发一次只读 GET，不受页面 CORS 限制）。`request` 在 2026-12-05 增加三个字段：`html`（响应是 HTML 而非 JSON）、`scriptMarkers`（要从 HTML 里抽的内联标记）、`credentials`（`omit` 默认 / `include` 带该站会话 Cookie，供登录态才返回配置的播放器页）；URL 模板可用内建占位 `{videoId}`（由 `identity.urlRules` 从页面地址解析）。取不到、解析失败、超限一律静默降级，不产出候选也不改下载行为（[14 §5.5](14-SITE-ADAPTERS.md)、[17 §3.8 K14](17-VERIFICATION.md)）。

**pageData 主世界注入限流（2026-12-19 增补）**：内容脚本随 DOM 变动（250 ms 去抖）会反复请求 `collectPageData`，而后台每收到一次就要 `executeScript` 进主世界读全量数据。两侧各收一道闸门，**消息名与字段不变**（`{ Message: "collectPageData", globals, scriptMarkers, jsonScripts }` → `{ ok, data }` / `{ ok: false, reason }`）：

| 侧 | 闸门 | 判据 |
| --- | --- | --- |
| 后台（按 tab，状态只在内存） | 在飞 | 上一条未应答 → `{ ok: false, reason: "in_flight" }` |
| 后台 | 最小间隔 | 距上次注入 < **1000 ms** → `throttled` |
| 后台 | 熔断 | 连续 **3** 次失败 → 熔断 **30 s**（期间 `circuit_open`）；成功一次即清零；`empty_declaration` 根本没进主世界，**不计失败** |
| 内容脚本 | 单飞 + 自适应退避 | 同一时刻只允许一个在飞，排队者共用同一次应答；间隔初始 **1000 ms**，应答失败（含上面三种 `reason`）或这次**没有新增候选**时 ×2、上限 **30000 ms**；有新增候选、页面地址变化、声明（`globals` / `scriptMarkers` / `jsonScripts`）变化时打回 1000 ms；应答 **60 s** 不到按失败收尾 |

间隔下限恒为 1000 ms——无论 DOM 怎么抖，**绝不超过每秒一次**。后台的按 tab 条目在标签关闭与上下文失效（`invalidateCapturedTabContext`）时清掉，迟到的回调不会把状态写回来。落点：`extension/js/background.js` 的 `pageDataInjectionGate` / `pageDataInjectionSettled`、`extension/js/content-script.js` 的 `requestPageDataCollect` / `flushPageDataCollect`；门禁 `tests/js/test_background_capture_state.js`。

---

## 3. Service Worker 生命周期

MV3 Worker 会被浏览器强制终止，扩展必须自行保活并在冷启动后恢复状态。

| 要求 | 规定 |
| --- | --- |
| 保活 | 维持心跳 Port 与周期性活动 |
| 冷启动 | 必须**先恢复设置与媒体快照**，再处理候选（B-209） |
| 状态存储 | 跨 Worker 生命周期的**非敏感**状态放 `chrome.storage.session`（内存）；确需持久化的放 `local` |
| 内存态禁止假设 | 任何变量都可能在任意时刻丢失，不得作为权威状态 |

**存储区域选择**：

| 数据 | 区域 | 理由 |
| --- | --- | --- |
| 候选快照 | `session` | 扩展级内存，**不随单个标签关闭自动清除**；必须在关标签或清空候选时主动移除 |
| 捕获开关的本地副本（`captureOptions`） | `local` | 需要持久。**合并写**（`mergeCaptureOptions`：只改本次的键，不覆盖 `Ext` / `Type` / `Regex` / `blockUrl` / `sidePanel`），**不再写 `storage.sync`**——`init.js` 只从 `local` 读这一份 |
| 浏览器下载模式的本地缓存 | `session` | **只作显示缓存，权威在桌面端**（B-220）；弹窗打开时重新读取 |
| 未完成的中转上传任务 | `session` | Worker 被回收后据此恢复上传；**只存进度与偏移，不存媒体地址与字节**（B-223） |
| 连接状态 | `session` | 可重建 |
| 桌面端地址与能力 | `session` | 可重建 |
| 重载护栏（`eagleBridgeReloadGuard`） | `local` | 必须跨 `chrome.runtime.reload()` 存活：`session` 是内存区、重载即丢，护栏记录一丢就会"桌面端比扩展新 → 再判一次 → 再重载一次"循环重载（AD-6） |

**不得**把 Cookie、Authorization 或签名 URL 写入任何 storage 区域。

**捕获开关与侧边栏（2026-12-19 增补）**：开关只写 `chrome.storage.local` 的 `captureOptions`（合并写，见上表），**不再写 `storage.sync`**。消息面：

| 消息 | 请求 | 应答 |
| --- | --- | --- |
| `enable` | `{ Message: "enable" }` | 裸布尔（**仍是切换语义**） |
| `setCaptureEnabled` | `{ Message, enabled }`（必须布尔） | `{ ok: true, enable }`；非布尔 → `{ ok: false, reason: "bad_request" }`（不写盘、不改已有值） |
| `setSidePanel` | `{ Message, enabled }`（必须布尔） | `{ ok: true, sidePanel }`；非布尔 → `{ ok: false, reason: "bad_request" }` |
| `getButtonState` | `{ Message }` | `{ enable, sidePanel }` |

侧边栏默认仍为**关闭**（`G.OptionLists.sidePanel: false`）；`init.js` 的 `storage.onChanged` 读到 `captureOptions.sidePanel` 后调 `chrome.sidePanel.setPanelBehavior` 并同步 `G.sidePanel`。落点：`extension/js/background.js`，门禁 `tests/js/test_background_capture_state.js`。弹窗入口（2026-12-19）：设置抽屉新增「捕获与窗口」分组——「捕获媒体」开关（`data-setting="captureEnabled"`；暂停时左列顶部显示提示条 `#bridgeCaptureNotice`）、「侧边栏」开关（`data-setting="sidePanel"`，默认关）与「在侧边栏打开」按钮（`data-action="open-sidepanel"`，`chrome.sidePanel.open` 必须在用户手势内调用）；启动时用 `getButtonState` 读初值，界面规范见 [09 §4.8](09-UI.md)。

**关标签必须立刻落盘（2026-12-19 增补）**：`tabs.onRemoved` 清完内存（`clearCapturedTab(tabId, true)`）后**立即** `saveMediaData(cacheData)`，不再依赖 1 秒后的 `nowClear` 闹钟——`clearRedundant()` 只在"有陈旧 key"时才写 `session`，否则已关闭标签的候选会留在 `chrome.storage.session` 里被 Worker 重启复活（与上表"候选快照必须主动移除"的约定一致）。

---

## 4. 代次模型

用 `captureGenerationByTab` 使在途异步发现失效。

**契约**：用户清空标签候选时，已发出的异步发现结果**不得**把刚被清掉的条目重新追加回来（B-215）。

1. 每个标签维护单调递增代次；异步发现开始时记录当前代次，回调提交前比对，不一致则**丢弃结果**。
2. 清空候选、导航、标签关闭都必须递增代次。

同样的模式适用于**任务轮询、健康探测、站点状态**三类异步请求（B-215、B-216）。

---

## 5. 导航边界模型

| 事件 | 性质 | 处置 |
| --- | --- | --- |
| `onBeforeNavigate`（顶层） | 文档边界开始 | 清空该标签的第一方请求上下文；按暂存规则处理候选清理 |
| `onCommitted`（顶层） | 文档边界确立 | 按用户自动清理设置清空旧候选 |
| `onHistoryStateUpdated` / `onReferenceFragmentUpdated` | 仅位置变化 | 只重置发现上下文，**继续累积**候选（B-207） |

**核心区别**：单页应用换视频 ≠ 换文档。只有完整文档导航才允许清空候选。

### 5.1 冷启动暂存

Worker 可能在设置与媒体快照尚未恢复时先收到导航事件。此时：

1. 把边界（`loading` / `committed`）**暂存**；在接收第一个新候选之前、弹窗读取权威快照之前**必须冲洗**；冲洗后，旧候选清理必须**先于**新文档媒体入库完成（B-208）。

### 5.2 清理时机

| 模式 | 触发点 |
| --- | --- |
| 高频模式 | 顶层 `onBeforeNavigate` **同步**执行 |
| 默认模式 | 顶层 `onCommitted` **同步**执行 |

**禁止**把完整文档清理排进异步闹钟——会引入迟到删除（B-208）。

---

## 6. 候选组模型

| 要求 | 契约 |
| --- | --- |
| 归组 | 同一内容的画面、音轨、不同质量归入**一个**候选组（B-201） |
| 必显信息 | 标题、预览、类型、清晰度、音轨、预计输出（B-202） |
| 技术 URL | 只能作为**展开后**的信息（B-203） |
| 默认隐藏 | 固定字节分片、预加载资源、**结构上不完整**的未归属请求（B-205，2026-12-19 修订见下） |
| 滚动位置 | 切换质量、点击底部候选、批量选择**不得**回滚到顶部（B-206） |
| 更新粒度 | 只原位更新行状态，集合真正变化才重绘并保留滚动（B-219） |

> **一帖多视频（轮播）的帖子内拆分（2026-12-05 增补）**：Instagram 首页一类流式 feed 里，一个帖子（候选组）内部可能含多个视频。**候选仍以帖子为单位**（一帖一行，归组规则与 B-201 不变），组内条目用 `mediaIndex` / `mediaCount`（1 起）区分：`pageData` hook 候选由 `extension/js/eagle-bridge-candidate-logic.js` 的 `pageDataItemsWithOwner` 写入，经 `content-script.js` → `background.js` 的候选信息白名单透传（只接受正整数、1..100、`index ≤ count`，否则整对丢弃），弹窗用 `groupMediaEntries` 拆成「视频 i/N」列表并支持逐条/全部下载。**只有 `mediaCount > 1` 时才出现该列表**，单条媒体的界面与此前一致；行标题由适配器的 `pageData.hooks[].titleTemplate` 渲染（如 `@{user.username} · {caption.text}`，[14 §5.5](14-SITE-ADAPTERS.md)），不再退化成页面标题。渲染与滚动规格见 [09 §4.8](09-UI.md)，两个隐形截断（单 hook 40 上限、轮播内层字段全 `null`）的实测与判据见 [17 §3.8 K15](17-VERIFICATION.md)。
>
> **页面解析占位的默认选择（2026-10-17 增补）**：`resolver: page` 候选的 URL 是**页面地址本身**（不是直链，直链另有候选）。同组存在真实媒体（视频/音频/清单/文件附件）时，它**不得成为默认选中项**——否则桌面端会把页面地址当直链请求（新片场实测 403）；默认激活组也优先含真实媒体的组；只有页面解析占位的冗余组在有真实媒体的同批次被隐藏（技术资源展开时仍可见）。实现：`extension/js/eagle-bridge-ui-logic.js` 的 `defaultActiveGroupId` / `createDefaultSelection` / `partitionGroups`，用例 `tests/js/test_popup_logic.js`（T-EXT-27 的相关部分）。
>
> **B-205 有一个声明式的例外**（2026-10-16）：站点在 `adapters/<id>/adapter.json` 里声明 `capture.allowUnboundStream: true` 时，**无法归属到页面播放器**的裸媒体请求不再隐藏，而是补上最小轨道身份后作为候选提交（扩展侧由 `extension/js/background.js` 的 `siteAllowsUnboundStream` 判定，未声明时行为一字不变）。机制、落点与实测依据见 [14 §5.6](14-SITE-ADAPTERS.md)；这条**不改** B-205 的语义——默认仍是隐藏，例外只对**显式声明**的站点生效（**2026-12-19 起默认判据已修订，见下一段**）。
>
> **B-205 的判据修订（2026-12-19）**：此前「无法归属到页面播放器的裸媒体请求」整类按技术资源隐藏且不可提交，于是**未适配站点永远是 0 候选**——现代站点多为 MSE / blob 播放，媒体请求不会与 `<video src>` 一一对应。现在按**结构**判定（`extension/js/eagle-bridge-ui-logic.js` 的 `isTransportSegment` → `isUnboundTransportFragment`）：清单（m3u8 / mpd）、完整容器扩展名（mp4 / webm / m4a / mp3 等）、带时长的请求是**候选**，默认可见且可提交；固定字节区间、`.m4s` / `.ts`、无扩展名且无时长、无时长的小文件（< 128 KB）仍是分片，默认隐藏且 `validateSelection` 拒绝。整组都未归属的候选带 `unboundOnly`，弹窗行摘要标注「未归属播放器」——它可下载，但不保证是页面正在播放的那个视频。**已适配站点行为一字不变**：`allowUnboundStream` / `ignoreUnboundStream` / `unboundStreamRoles` 的语义未动（[14 §5.6](14-SITE-ADAPTERS.md)）。用例：`tests/js/test_generic_capture.js`、`tests/js/test_popup_logic.js`。
>
> **页面占位的内容页判据同步放宽（2026-12-19）**：`isSupportedPageResolverCandidate` 此前只认「路径末段 6~30 位纯数字」，YouTube `/shorts/QCZrgDgM6Ic`、Instagram `/p/Da9rBuVjAGK` 这类字母数字 ID 一律被 `filterCandidates` 丢掉（本机 2026-12-19 采集实测：YouTube 页 `candidates.total = 1`，且那一条正是这种占位）。现在接受末段不透明 ID（纯数字或字母数字混合，6~64 位）与常见 ID 查询参数（`v` / `id` / `bvid` / `item_id` 等，值 ≥ 8）；纯字母路径段（`/feed`、`/explore`、`/user/profile`）与首页、搜索页仍然拒绝。占位卡交给桌面端 yt-dlp 解析，站点不在其支持列表时必然失败——这是放宽的已知代价。

**查重与清空（2026-12-19 增补）**：

- **查重不再按候选条数关闭**：旧实现是"候选 ≤ 500 条才查重、指纹满 500 条整体清空"，长页面上同一地址会被反复入列。现在查重始终生效（仍受用户选项 `checkDuplicates` 约束），每个标签的指纹集合改成**上限 5000 的 LRU**——`Map` 的插入序即 LRU 序，命中即刷新顺序，超限删最旧的一条，不再整体清空（`extension/js/background.js` 的 `isDuplicateMediaUrl` / `DEDUPE_FINGERPRINT_LIMIT`）。
- **显式清空当前页要重置去重**：`clearData` 的当前标签分支（`type` 为真）现在带 `resetDedupe = true`，清空后同一地址能重新抓到；其它标签分支不变。

**字幕流与 DRM 透传（2026-12-19 增补）**：

- **字幕流**：`pageData` 声明的 `streams[].role` 现在接受 `subtitle`（与 `video` / `audio` 同形状）；扩展名取声明的 `ext` 或地址后缀（`.srt` / `.vtt` / `.ass` / `.ssa` / `.ttml`），没有画质标签时兜底标签为"字幕"。内容脚本按 role 推导候选 MIME（`declaredCandidateMime`）：字幕**不得**带 `video/*`（否则会被当成视频轨参与分轨合并），按扩展名给 `text/vtt` / `application/x-subrip` / `text/x-ssa`，判断不了给 `text/plain`。
- **清单字幕轨**：清单候选新增**只增字段** `subtitleTracks: [{ url, label, language, ext }]`——HLS `#EXT-X-MEDIA:TYPE=SUBTITLES` 与 DASH 字幕 AdaptationSet，上限 **20** 条，按地址去重，地址必须是 http(s) 绝对地址（相对地址按清单地址解析，解析不出即丢弃）。`parseManifestQualities` 的返回形状与既有 `qualities` 语义**未变**；非清单候选不带该字段。**该字段只在扩展侧候选逻辑里产出，不透传给弹窗**（内容脚本的 `mediaMeta` 与后台 `mediaMeta → info` 白名单都不带它），也不参与提交：清单里的字幕仍由桌面端自己解析并旁挂交付（P2 走 `internal/media/manifest.go` 的 `acquireSubtitles`，见 [05 §5.3](05-DOWNLOAD.md)）——它不是已接线的字幕选择入口。
- **DRM 透传**：`page_api` 与 `page_hook` 两个通道现在按声明的 `drmPaths`（`pageData.request.drmPaths` / `pageData.hooks[i].drmPaths`，可选）**加**数据自带信号求值（只认 `drm` / `pssh` / `keySystem` 三个字段，判据与 `pagePathFlag` 同一套：`true` / 非空（trim 后）字符串 / 非零数字 / 非空数组，**对象值不算命中**——复杂结构一律交给声明的 `drmPaths` 表达）；`pageData` 内联数据通道只按声明的 `drmPaths` + `context.drm` 求值。声明没写 `drmPaths` 时不改变既有候选。
- **网络请求通道**：读到清单文本时识别 DRM 标记（`extension/js/background.js` 的 `manifestDeclaresDrm`）——HLS `#EXT-X-KEY` 且 `METHOD=SAMPLE-AES`，或 `KEYFORMAT` 指向 Widevine / PlayReady；DASH 出现 `<ContentProtection` 且带 `cenc:pssh` 或上述 scheme。普通 `#EXT-X-KEY:METHOD=AES-128`（整段 AES 加密）**不算** DRM。命中只把 `info.drm` 置真，不覆盖已有值。

门禁：`tests/js/test_subtitle_drm_candidates.js`（字幕 role / 扩展名 / 清单字幕轨 / `drmPaths` 与数据自带信号 / 对象值不算命中）。

### 6.1 有界资源

一切对候选有影响的远程资源读取（清单、目录、探测响应）都必须有**字节上限与超时**，超限必须取消而非截断使用。

| 项 | 值 |
| --- | --- |
| 单次资源读取字节上限 | **2 MB**（沿用旧实现实测值） |
| 单次资源读取超时 | **10 s** |

截断使用是错的：截断后的清单会被当成完整清单解析，产出错误候选——宁可取消并提示。

### 6.2 列表渲染性能

**这是重写必须解决的首要问题。** 旧扩展的列表卡顿有明确实测根因（`js/eagle-bridge-ui.js`，1,598 行 / 107 KB）：

| 证据 | 实测值 |
| --- | --- |
| 整体 `innerHTML` 字符串重建 | **9 处** |
| `createElement` / `appendChild` | **0 次**——完全没有增量更新 |
| 任务轮询间隔（有活动任务时） | **1.2 秒**一轮 → `refreshPlans()` → `renderTasks()` 全量重建 |
| 弹窗打开时的并发请求 | **6 个**（含全量候选 + 全量预览图） |
| 预览图载体 | base64 data URL 常驻内存 |
| 行事件 | 逐行挂监听，每次重绘即重挂 |

**结论**：卡顿不是数据量问题，是**每次更新都重建整个 DOM**。候选只有几十条也会卡。

契约（`P-1xx`）：

| # | 契约 | 要求 |
| --- | --- | --- |
| P-101 | 集合不变不重绘 | 只有候选**集合**真正变化才允许增删行；状态变化只改该行文本与属性 |
| P-102 | 禁止整体重建 | **禁止**对列表容器或其祖先赋 `innerHTML` |
| P-103 | 节点复用 | 以稳定 ID（候选组 ID）建立节点索引并复用；**禁止**逐行 `createElement` 重建 |
| P-104 | 事件委托 | 监听只挂在列表容器上，行内不挂监听 |
| P-105 | 虚拟滚动 | 行数超过 **50** 时只渲染可见窗口与上下缓冲。**参数必须是固定值**：候选行行高 **80px**、任务行行高 **104px**（v2 双栏布局：候选行两行文本 + 右上角条数 pill；任务行三列 grid 放标题/进度/路径与行内动作）、可见 **12 行**、上方缓冲 **3** 行、下方缓冲 **5** 行。两种行高各自固定，**不得在运行时测量**——只有固定行高才算得出起始索引（§10 `E6` 已因此关闭） |
| P-106 | 帧预算 | 同一帧内的多次更新必须合并，每帧最多渲染一次；超出预算时切片处理 |
| P-107 | 缩略图用 URL | 缩略图必须用**图片 URL** 交给浏览器缓存；**禁止**以 base64 常驻内存，**禁止**为列表项逐条截图。无可用图片时用占位图。**加载时机**：只对**视口 ± 上下缓冲**内的行赋 `src`（**虚拟与非虚拟两种模式同一条规则**）；已经加载成功的图**不重复请求**（行滚出窗口再滚回来直接复用）；图片请求并发上限 **4** |
| P-108 | 轮询受限 | **禁止**常驻轮询与全量数据轮询。任务列表在弹窗打开期间按**固定 3000 ms** 一轮做轻量轮询（**不得低于 2000 ms**），弹窗关闭立即停止（与 §7 AD-7 一致；取值依据见 §10 `E7`） |
| P-109 | 关闭即停 | 弹窗关闭后不得有任何渲染或定时任务残留。**例外**：中转上传循环（§6.3）必须继续到该文件传完 |
| P-110 | 上传不阻塞渲染 | 浏览器下载模式的上传循环必须与列表渲染解耦：上传分片**不得**进入渲染帧预算，进度只按节流更新该行文本 |

**B-219 与 P-101 的关系**：B-219 要求"只原位更新行状态"，P-101/P-102 把它变成可检查的约束——**出现一次整体重建即视为违反**。

**非虚拟模式的 DOM 顺序（2026-12-19 增补）**：非虚拟模式（≤ 50 行）仍渲染全部行，但**按数据顺序重排 DOM**——用 `insertBefore` 增量校正（行一律排在 `spacer` 之后），不重建节点（`P-101` / `P-103` 仍成立）：弹窗把新候选 / 新任务插到数组头部时，追加节点会让新条目落到末尾。虚拟模式保持绝对定位，DOM 顺序无关。缩略图加载区间由 `visibleWindow` 的 `loadStart` / `loadEnd` 给出（两种模式同一条规则；旧窗口对象没有这两个字段时退回 `start` / `end`）。落点：`extension/js/virtual-list.js`。

> **桌面端的等价约束在 [16 §4](16-FRONTEND.md)**：桌面端用 React，其默认行为就是重渲染子树，**这些契约不会自动成立**。本文的 `P-101`~`P-110` 是**扩展侧**（原生 JS、手写 DOM）的契约定义，桌面侧只做语义映射，**契约编号不复制过去**（设计原则 3）。改一侧必须同步另一侧。

### 6.3 浏览器下载模式

**开关只在弹窗内**（B-220），默认关闭。开启时的链路：

```text
弹窗内切换开关 → POST /api/mode（写入桌面端，唯一权威）
→ 用户点下载 → 扩展 fetch(媒体地址, { credentials: 'include' })（浏览器自己的会话；续传时带 `Range`，并带上该候选的运行时请求头）
→ PUT /api/upload（声明 track 与 declaredBytes，取回已接收偏移）
→ POST /api/upload?offset=...（顺序分片，裸字节，带身份头 `X-Liudi-Client: 1`）
→ DELETE /api/upload complete（结束并交给桌面端合并、校验、落盘）
→ 任何失败：DELETE /api/upload aborted（带脱敏 reason；桌面端立即失败并写日志，不静默等超时）
```

| 要求 | 规定 |
| --- | --- |
| 开关位置 | **只在弹窗的「设置」标签页内**；桌面端设置页不设（B-220、[09 §4.8](09-UI.md)） |
| 状态权威 | 桌面端 `settings.browser_download_mode`；扩展本地只在弹窗打开期间缓存，**不作为权威** |
| 预检 | `PUT` 前按 [03 §4.6](03-DATA.md) 上限检查 `declaredBytes`；超限**不发字节**，直接提示改用软件下载（B-224） |
| 续传 | 必须使用 `PUT` 返回的 `received` 作为首个分片偏移（B-225），并据此向源站要 `Range: bytes=<received>-`；源站应答与越界处理见下方说明 |
| 生命周期 | 上传循环绑定**该次下载**而非弹窗；弹窗关闭、切标签、Worker 被回收后必须能恢复（B-222） |
| 失败恢复 | Worker 冷启动后从 `storage.session` 恢复未完成的上传任务并继续 |
| Worker 回收风险 | 长时间大文件上传期间必须主动保活；无法保活时如实提示「请保持浏览器打开」 |
| 地址保密 | 媒体地址只驻留内存，**不得**上传给桌面端做展示以外的用途，**不得**写入 storage（B-223） |
| 视频号 | 此模式下视频号入口**不走**中转，保持原捕获逻辑并提示（B-226） |
| 不得改的 | 候选发现、归组、导航边界、代次（§4、§5、§6.1）**不受**本模式影响 |
| 身份头 | 分片 `POST /api/upload` 必须带 `X-Liudi-Client: 1`（与 `eagleBridgeApi` 同一个身份头，见 §7.2）。扩展 Service Worker 的请求是 CORS-exempt、**不带 `Origin`**，不带这个头每个分片都会被桌面端 `originGate` 判 `403` |
| 运行时请求头 | 拉源站时带上该候选的运行时请求头（白名单与预算见下方说明）；`credentials: "include"` 带 Cookie |
| 轨道键 | `main`（单流）/ `video` / `audio` / **`subtitle`**（多流按 `role`）——与桌面端 `internal/api/data.go` 的 `trackRole(kind, multi)` 同一规则。字幕与音频撞同一个 `planId:track` 键时会被覆盖，或被当成"已复用的同一条轨"丢掉 |
| 偏移失配 | 失败时若错误对象带回有限的 `received`（桌面端 `upload_offset_mismatch` 就是这样回带的），按**服务端偏移**落盘进度，下次 `PUT` 才能从正确偏移续传 |
| 失败上报 | **任何**上传失败（取源站非 2xx、地址失效、续传越界、分片报错、用户取消）都必须**立刻**向桌面端发 `DELETE /api/upload { state: "aborted", reason }`，**不得**静默等桌面端 5 分钟超时（2026-12-24）。`reason` 由 `eagleBridgeUploadReason` 脱敏：地址替换为 `<url>`、压空白、限长 200 字符（B-223 / B-303）；上报本身失败不掩盖原错误 |
| 发起形状 | 弹窗只发一条 `runUpload` 消息带 `task.items`，轨道键由 Service Worker 的 `eagleBridgeTrackOf` 统一算；Worker 发起全部上传后**立即应答** `{ ok: true, started: n }`。旧形状（只有 `task.track`）仍兼容——Worker 冷启动的恢复路径依赖它 |

**续传与源站应答（2026-12-19 增补）**：`received > 0` 时拉源站必须带 `Range: bytes=<received>-`——源站永远从字节 0 开始，而分片按 `offset` 追加，不带 Range 会把文件写坏。

| 源站应答 | 处置 |
| --- | --- |
| `206` | 源站已按 Range 从 `offset` 开始，直接用 |
| `200`（忽略 Range） | 丢弃流里前 `offset` 字节，**绝不**把源站第 0 字节写到 `offset > 0` 的位置 |
| `416` 且 `declaredBytes > 0 && offset >= declaredBytes` | 已到齐：不推任何字节，直接 `DELETE /api/upload complete` 收尾 |
| 源站内容比已收字节短 | 报 `upload_resume_out_of_range` 且**不推任何字节**（宁可报错也不写坏文件） |

**拉源站的请求头**（`eagleBridgeFetchSource`）：白名单头走 `headers`；`Referer` 走 `referrer` 选项 + `referrerPolicy: "no-referrer-when-downgrade"`，且**只有带主机名的绝对 http(s) 地址才设**（相对地址 / `about:blank` / 空串会让 `fetch` 直接抛 `TypeError`、整单失败）；`credentials: "include"` 带 Cookie。**如实说明**：`fetch` 禁止直接设置 `Referer` / `Cookie` / `User-Agent` / `Origin` 请求头——Cookie 靠 `credentials` 带，**User-Agent 无法设置**（浏览器用默认值），代码里如实跳过而不是假装能设。

**请求头白名单与预算**（`eagleBridgePrivateHeaders`；建计划的 `runtimeHeaders` 与拉源站共用）：白名单 = 5 个固定头（`referer` / `origin` / `authorization` / `cookie` / `user-agent`）+ 全部 `x-` 前缀 + 常见签名/令牌头（`token` / `api-key` / `apikey` / `access-token` / `refresh-token` / `auth` / `sign` / `signature` / `client-id` / `client-version` / `device-id` / `platform` / `version` / `session` / `sessionid` / `csrf-token` / `accept` / `accept-language`）；头名统一小写、值必须是字符串。总量预算 **≤ 6144 字节**（按 `name + ": " + value + CRLF` 的 UTF-8 字节数合计），按保留优先级 `referer > origin > authorization > cookie > user-agent > x-* > 其余` 排序后累加，遇到第一个放不下的就丢弃该头及其后所有更低优先级的头。发往桌面端时，5 个固定头之外的进 `runtimeHeaders[i].extra`（键名小写），**为空则不发该字段**（既有请求体形状不变）。门禁：`tests/js/test_browser_upload_chain.js`。

---

## 7. 相对新桌面端的适配

这是本文中**唯一需要改动扩展**的部分。

| # | 适配项 | 说明 |
| --- | --- | --- |
| AD-1 | 认证 | **删除配对码与令牌逻辑**，改为直接调用（桌面端按 Origin 放行；**受控例外**：扩展 Service Worker 的跨源请求因 `host_permissions` 是 CORS-exempt、根本不带 `Origin`，此时以自定义头 `X-Liudi-Client: 1` 当身份标记放行——见 §7.2）。**白名单只认一个 ID**：`cfefnmhhollflbhgbdmphgnpeaeipfil`（见 §1.1 与 `E1`）；指纹不匹配一律 `403 forbidden_origin`，而**界面上的表现只是"点了没反应"**——排查第一步永远是看 `logs/liudi.log` 里有没有 `forbidden_origin origin_present=true/false`。实机踩过：`%LOCALAPPDATA%\IDM-Eagle自动导入助手\chrome-extension` 里那份 **1.6.1 旧扩展**（ID `jamblfhgpepkcggnbcobckbgbcidlgia`，清单**没有** `manifest.key`）被装着并加载，而 2.0 的 `extension/` 目录从未进过 Chrome |
| AD-2 | 连接流程 | 找不到桌面端 → 显示启动引导；不再有"恢复令牌"概念 |
| AD-3 | 端点路径 | 按 [04 §2.3](04-INTERFACES.md) 同步；**2026-10-17 增补** `POST /api/debug/capture`（开发者调试采集，见 [04 §2.7](04-INTERFACES.md)）与 `/api/upload` 三端点（P6 浏览器中转，见 [04 §2.5](04-INTERFACES.md)） |
| AD-4 | 能力字段 | 健康接口返回的字段 |
| AD-5 | 端口发现 | 桌面端换备用端口时的发现机制（B-214） |
| AD-6 | 清单版本号 | 随产品版本同步（B-104）。**2026-12-19 增补**：版本读 `/health` 的 `result.data.version`（兼容旧壳的 `result.version`）；判定"桌面端更新"后还要过**重载护栏**——状态放 `chrome.storage.local` 的 `eagleBridgeReloadGuard`（`{ manifestVersion, at }`），**同一清单版本 24 小时内只重载一次**；`storage.local` 不可用或读写抛错时**不重载**（宁可不重载，也不要循环重载）。`storage.session` 是内存区、不跨 `chrome.runtime.reload()` 存活，不能用来存这道护栏（§3） |
| AD-7 | 任务列表接口 | 仅任务状态、按 P-108 的**固定间隔**轮询、弹窗关闭即停（间隔取值只在 P-108 定义，本文不重复）；桌面端将来若提供推送，可替换 |
| AD-8 | 浏览器下载模式 | **新增**：弹窗内开关（`/api/mode`）与中转上传（`/api/upload`），见 §6.3（身份头、续传、请求头预算与轨道键的落地细则都在 §6.3）。这是本次唯一**新增功能**的适配项，不是既有逻辑的改写 |
| AD-9 | 视觉 | 弹窗与桌面端共用同一套设计 token（[09 §4](09-UI.md)），但**保留浏览器弹窗的原生约束**（宽度上限、无自定义标题栏） |

**约束：§4、§5、§6 是冻结区。** 适配改动**不得**触碰它们承载的任何逻辑——三类导航事件的处置差异、冷启动暂存与冲洗顺序、代次失效语义、候选组归组规则、滚动位置保持（B-206）、默认隐藏技术资源（B-205）、Eagle 不可用时的按钮降级（B-211）。这些是回归高风险区，由 §4/§5/§6 的正文与 B-201 ~ B-219 定义，已有 7 个测试文件覆盖。

### 7.1 实机陷阱：浏览器里到底装着哪一份扩展（2026-10-16 查实）

用户报"下载不了"时，真因**不在代码**：Chrome 里加载的是 1.6.1 旧扩展，它的 Origin 不在白名单里，请求被桌面端 403 掉，而扩展侧把失败吞进 `try/catch`，界面上只表现为"点了没反应"。**排查顺序**（三步，全部只读）：

1. **看桌面端日志**：`%LOCALAPPDATA%\LiudiDownloader\logs\liudi.log` 里搜 `forbidden_origin`。实测旧扩展留下 **43 条** `GET /api/plans 403 forbidden_origin origin_present=false` 与 **28 条** `GET /api/mode 403`——**`origin_present=false` 是关键**：它说明请求连 Origin 头都没有，通常是别的进程/旧扩展在打这个端口，而不是我们的扩展。
2. **看 Chrome 的扩展记录**：扩展条目**只在 `Secure Preferences` 里**（`Preferences` 里是空的），路径形如 `%LOCALAPPDATA%\Google\Chrome\User Data\<profile>\Secure Preferences`；查之前**必须先关掉 Chrome**，否则读到的可能是旧镜像，判据是记录里的扩展 ID。**对着 ID 收口**：`cfefnmhhollflbhgbdmphgnpeaeipfil` = 2.0（`extension/` 目录，含 `manifest.key`，ID 恒定）；`jamblfhgpepkcggnbcobckbgbcidlgia` = 1.6.1 旧版（`%LOCALAPPDATA%\IDM-Eagle自动导入助手\chrome-extension`）。**只留前者**：在 `chrome://extensions` 里移除/停用旧的那份，再用"加载已解压的扩展程序"指到安装目录下的 `extension/`。

**别把「装错扩展」误判成功能缺陷**：这条链路的失败模式是静默的（扩展吞异常 + 界面无反馈），而桌面端侧一切正常（`/health` 通、`/api/plan` 能建任务）。判定特征：**桌面端日志里只有 403、没有 `/api/plan` 记录**。

### 7.2 为什么还要给请求加一个自定义头 `X-Liudi-Client`（2026-10-16 增补）

上面那条排查链有一个前提：**扩展的请求本来会带 `Origin`**，这个前提**不成立**。**现象**：桌面端日志里是**清一色的** `403 forbidden_origin`、且每条都是 `origin_present=false`，实测每 **7 秒**一条（周期轮询）——看上去像 §7.1 的"装错了扩展"，其实不是：扩展在跑、请求路径也对。

**根因**：`extension/manifest.json` 声明了 `host_permissions: ["<all_urls>"]`，Chrome 因此把扩展 Service Worker 的跨源请求当作 **CORS-exempt** 处理——它**不发 `Origin`**，也**不要求**响应端给 CORS 头。而桌面端的 `originGate`（`internal/api/middleware.go`）**只认 `Origin` 白名单**，于是扩展的所有请求都被自己的桌面端回 `403 forbidden_origin`。**修法**：给请求加一个自定义头，让身份**由扩展显式声明**，而不是指望浏览器代填。

| 端 | 落点 | 内容 |
| --- | --- | --- |
| 扩展 | `extension/js/eagle-bridge.js` | 常量 `EAGLE_BRIDGE_CLIENT_HEADER = "X-Liudi-Client"`；`eagleBridgeApi()` 给**所有**发往本机 API 的请求补上 `X-Liudi-Client: 1`（调用方已给同名头时**不覆盖**） |
| 桌面端 | `internal/api/constants.go` | `ClientHeaderName = "X-Liudi-Client"`、`ClientHeaderValue = "1"`（两端逐字一致） |
| 桌面端 | `internal/api/middleware.go` 的 `originGate` | 开头新增放行分支：`if origin == "" && r.Header.Get(ClientHeaderName) == ClientHeaderValue { next.ServeHTTP(w, r); return }`——即"**没有 `Origin`、但带了正确的身份标记**"才放行；带 `Origin` 时仍以白名单为准 |

**为什么这不会放宽攻击面**：自定义头会让请求变成**非简单请求**，网页 JS 想伪造它就必须先过 CORS 预检，而**预检必然携带 `Origin`** 并被白名单拦下；`<img>` / `<form>` 这类标签也设不了自定义头。所以"无 `Origin` + 带本头"只可能是扩展或本机进程。

> **这段论证只针对「网页能不能伪造」，别把因果推广到扩展身上**：扩展这条路上 CORS-exempt 是请求级豁免，**连预检都不会发生**，所以这个头**不会**让扩展的请求开始带 `Origin`——放行后的日志仍然是 `origin_present=false` + `status=200`（2026-10-16 实测）。代码里的三处注释（`internal/api/constants.go`、`internal/api/middleware.go`、`extension/js/eagle-bridge.js`）与本节表述一致。

**测试**：`internal/api/middleware_test.go` 新增 `TestOriginGate_AllowsExtensionClientHeaderWithoutOrigin`（无 `Origin` + 正确头 → 放行）与 `TestOriginGate_RejectsClientHeaderWithWrongValue`（值取 `""` / `"0"` / `"true"` / `"yes"` / `"1x"` 一律 `403`）。

**手测提示**：用 `Invoke-WebRequest` / `curl` 直接打本机 API 时，最省事的办法就是带上这个头——`-Headers @{'X-Liudi-Client'='1'}`；`GET /health` 本来就不校验来源，不带也能通。

> **与 §7.1 的关系**：若在当前版本上仍看到 `origin_present=false` 配 `403`，先查**扩展有没有带上这个自定义头**（或头值不是 `1`），而不是先怀疑装错了扩展——`origin_present=true` 的 `403` 才回到 §7.1 的第一步（对着扩展 ID 收口）。

---

## 8. 测试

现有 JS 测试（`tests/js/` 现有 **34** 个文件）继续作为回归门禁：

`test_wechat_channels_bridge.js` · `test_candidate_presentation.js` · `test_popup_logic.js` · `test_youtube.js` · `test_youtube_session.js` · `test_bilibili.js`（历史占位，见下） · `test_auth_race.js` · `test_list_rendering.js` · `test_adapter_douyin.js` · `test_adapter_runtime.js` · `test_adapter_page_data.js` · **`test_adapter_bilibili.js`** · **`test_adapter_xinpianchang.js`** · **`test_candidate_snapshot_channel.js`** · **`test_candidate_thumbnails.js`** · **`test_debug_capture.js`** · `test_page_hook.js` · `test_quality_selection.js` · `test_page_placeholder_contract.js` · `test_multimedia_ui.js` · `test_media_index_wire.js` · `test_hook_limits.js` · `test_frame_pagedata.js` · `test_declared_media_kind.js` · `test_adapter_wechat_channels.js` · `test_adapter_vimeo.js` · `test_adapter_instagram.js` · `test_adapter_ccv.js` · `test_adapter_behance.js` · **`test_background_capture_state.js`** · **`test_browser_upload_chain.js`** · **`test_subtitle_drm_candidates.js`** · **`test_popup_ui_controls.js`** · **`test_generic_capture.js`**

**本轮新增的五条门禁（2026-12-19）**：`test_background_capture_state.js` 用假 `chrome.*` 起真身 Service Worker，钉住捕获开关只合并写 `storage.local.captureOptions`（不覆盖 `blockUrl` / `enable` 等既有键、非布尔 `enabled` 不写盘并回 `bad_request`）、`getButtonState` 回 `{ enable, sidePanel }`、去重 LRU（上限 5000、命中刷新顺序、候选再多也照常查重）、`clearData` 当前标签分支重置去重而其它标签分支不重置、pageData 主世界注入的三重闸门（在飞 / 1 s 最小间隔 / 3 次失败熔断 30 s、关标签清状态）与清单 DRM 识别；`test_browser_upload_chain.js` 钉住中转上传链路（分片带 `X-Liudi-Client`、续传的 `Range` / 206 / 200 / 416 处置、源站比已收字节短时报错不写坏文件、失败路径落盘真实进度与真实错误、`upload_offset_mismatch` 记录服务端 `received`、拉源站带凭据、请求头白名单与 6 KiB 预算、`runtimeHeaders[].extra`、版本检查读 `{ ok, data }` 包络且重载有 24 小时护栏、`runUpload` 只传 `items` 并立即应答、轨道键与桌面端 `trackRole` 对齐）；`test_subtitle_drm_candidates.js` 钉住字幕流（`role: "subtitle"` 的扩展名与兜底标签）、清单字幕轨 `subtitleTracks`（只收 SUBTITLES、非 http(s) 丢弃、上限 20、只有清单候选带、`parseManifestQualities` 形状不变）与 page_api / page_hook 的 `drmPaths` + 数据自带信号透传（对象值不算命中）；`test_popup_ui_controls.js` 钉住弹窗新增的搜索过滤纯函数（`matchesTextQuery` / `groupMatchesTextQuery`：条目级与组级子串命中、大小写不敏感、空查询不过滤、不改动组）；`test_generic_capture.js` 钉住未适配站点的通用捕获契约（[17 K51](17-VERIFICATION.md)）——未归属但**结构完整**的媒体（完整容器 / 清单 / 有时长）是候选、可提交，结构上不完整的裸请求（`.m4s` / `.ts`、固定字节区间、无扩展名、无时长小文件）仍是分片，已绑定播放器的候选行为一字不变，页面占位的末段不透明 ID 与 ID 查询参数放行而纯字母路径段与列表页仍拒绝。

**调试采集契约（2026-10-17 修订）**：`test_debug_capture.js` 钉住"调试模式完整采集"——用户**显式开启**调试开关后，快照按原值包含完整 URL（含签名 query）、请求头 / 响应头值（Cookie、`Authorization`、Referer、Origin、UA、Range、Accept、Set-Cookie、Content-Range、ETag 等）、`document.cookie`、localStorage / sessionStorage、页面 HTML、meta content、video 全字段与 performance resource；测试必须构造真实敏感值并断言它们**出现在** `buildSnapshot` 输出里（[04 §2.7](04-INTERFACES.md)）。

**但落盘文件是敏感文件**：`debug/capture-*.jsonl` 含完整 Cookie / Authorization / 签名 URL，只能本地排障使用——不要分享、不要提交仓库、不要贴到 issue。同时保留三条边界：默认关闭、开关关闭时不采集；快照只走内存 + 本机 POST，**不写 `chrome.storage`**；Service Worker 休眠后内存网络环丢失（重新加载页面再采集）。开关值归一化（`true` 与 `{enabled:true}`）与 `MAX_SNAPSHOT_BYTES`（960 KB）仍由同一测试覆盖（[12 §4.3](12-CONVENTIONS.md)）。**缓存归属**：2026-10-17 起 `debug\capture-*.jsonl` 算进程序缓存的统计与按保留期清理（[05 §11](05-DOWNLOAD.md)）；非本包命名的文件不统计、不删除。

**要求**：适配改动后这些测试必须全部通过（资产未落地的 SKIP 项不计），并执行全量 JS 语法检查与两份清单 JSON 解析。

**候选快照通道必须钉住**：`test_candidate_snapshot_channel.js` 不引入 jsdom，用假 `chrome.*` 在 `vm` 里起**真身** Service Worker，断言「弹窗用共享构造器发出的快照请求得到**原始 `cacheData`**（无 `{ ok, data }` 外壳）」并扫描源码禁止弹窗把它交回 `ask()`、禁止 SW 写死通道名。依据是 B-201/T-EXT-01：阶段 3 收尾实测的"已连接却恒显示 0 个内容"正是两侧协议不一致（详见 git 历史中的 `phase3-report.md` §8.6）。

**站点断言必须归位**：抖音、B 站、YouTube 的站点专用断言按 [14 §8](14-SITE-ADAPTERS.md) 迁到 `test_adapter_<id>.js`，**不得降低覆盖**——原断言数量全部保留。归位后本清单只保留跨站点的通用回归。

- 抖音：已归位到 `test_adapter_douyin.js`；哔哩哔哩：原 `test_bilibili.js` 断言 `catch-script/bilibili.js`（该目录已按 §2 取消），长期以 SKIP 结束，适配器落地后已归位到 **`test_adapter_bilibili.js`** 并恢复为真实门禁（逐条对应表与三项无法等值迁移的原因都在该文件头部），`test_bilibili.js` 保留为历史占位、SKIP 文案指向迁移目标；封面/占位图：`test_candidate_thumbnails.js` 钉住"列表行只认 http 封面（P-107）、详情面板可退到 SW 帧缓存、无封面时用占位块"这三条规则（依据是阶段 3 实测的"没有图片 / 白框"）。

**新增性能测试**：必须有一条针对 P-101/P-102 的自动化检查——对候选列表触发状态更新后，断言列表容器未被整体重建。这条是防止卡顿回归的唯一可执行手段。

> `test_auth_race.js` 覆盖的认证竞态在简化后语义变化，需改写为"连接可达性竞态"。

---

## 10. 待确认

| # | 项 | 何时确认 |
| --- | --- | --- |
| ~~E1~~ | ~~扩展固定 Origin（用于桌面端白名单）~~ **已定**：ID `cfefnmhhollflbhgbdmphgnpeaeipfil`、`manifest.key` 与生成方式见 §1.1 | 已解决 |
| ~~E2~~ | ~~清单权限是否可精简（当前含 `*://*/*`）~~ **已定**：`host_permissions` 删除冗余的 `*://*/*`（`<all_urls>` 已完全包含它），只留 `<all_urls>`；`permissions` 七项（`tabs` / `webRequest` / `storage` / `webNavigation` / `alarms` / `scripting` / `sidePanel`）逐项有用途，**不裁剪**——进一步收缩会改变 §1 冻结的用户可见行为。**同时修正** `minimum_chrome_version`：`93` → **`114`**（`sidePanel` 权限与 `side_panel` 清单字段自 Chrome 114 起可用，写 93 会让侧边栏形态在旧版上静默不可用；阶段 2 由人工项 `M1` 复核） | 已解决 |
| ~~E3~~ | ~~是否必须支持 Firefox~~ **已定（2026-10-02 用户裁决）**：**第一版只支持 Chromium 系（Chrome / Edge）**。`extension/` 目录**结构上预留第二个清单的位置**（`manifest.firefox.json`、`js/polyfill.js` 等需要时补入），但**不实现、不测试、不随发行包提供**。这与旧版能力有差距——旧版真实维护过 Firefox（`polyfill` + 独立 `background.scripts` 集合 + `gecko.id`），属**功能回退**，发行说明须**如实标注**；将来若要做，按 [12 §7](12-CONVENTIONS.md) 走 ADR | 已解决 |
| E4 | ~~任务列表由推送还是低频轮询驱动~~ **已定**：仅任务状态、≥ 2 秒、弹窗关闭即停的轻量轮询（P-108） | 已解决 |
| E5 | 弹窗是否随新版桌面端统一视觉 | 阶段 6 |
| ~~E6~~ | ~~虚拟滚动的行高策略~~ **已定**：固定行高（v2：候选 80px / 任务 104px，见 P-105）——测量式算不出稳定起始索引，且会引入滚动抖动 | 已解决 |
| ~~E7~~ | ~~弹窗任务列表的轮询间隔取值~~ **已定：固定 3000 ms（3 秒）**，下限 2000 ms。**取值定义在 P-108**，本行只给依据：① 2000 ms 是 P-108 的**下限**，即"不得更快"的边界——贴着边界取值等于按契约允许的最快节奏请求，与"轻量"的意图相反，故取 3 s 留出余量；② 旧实现是 **1.2 秒**一轮（§6.2 实测根因表），3 s 把请求频次降到它的 **40%**（每 60 s：50 次 → 20 次），而卡顿的真因是每轮**全量重建 DOM**（已由 P-101~P-103 禁止），间隔只需不再过密；③ 新鲜度够用：弹窗只显示**任务状态**（`E4`），下载以分钟计，而桌面端自带 UI 的进度推送是 200 ms、进度落库节流 500 ms（[04 §4.2](04-INTERFACES.md)、[03 §2.4](03-DATA.md)）——两条链路不必同频；④ **固定值**，不引入自适应或退避，便于按 T-EXT-19 检查"无常驻轮询、弹窗关闭后无残留定时器" | 已解决 |
| E8 | MV3 Worker 在上传期间的保活方案与失败提示文案（**本表此前漏登记**，[13 §7.2](13-ROADMAP.md) 已登记为阶段 2.5 的待确认项；方案的落点约束见 §3「保活」与 §6.3 的「Worker 回收风险」） | 阶段 2.5（**未解决**） |
| E9 | 扩展对**尚未实现端点**的失败处置：`/api/sites` 此前恒 `501`，而调用点把它包在 `try/catch` 里**静默 `return`** → 候选永不入队（日志实测 214 条 `status=501`）；已实现清单见 [04 §2.3](04-INTERFACES.md) 的「当前实现状态」。桌面端已补齐 `/api/sites` 与 `/api/mode`，但扩展对"端点缺失/不可用"应给**可诊断**的降级（记一次日志或一次性提示），**不得静默丢弃候选** | 随 `/api/upload` 落地一并定（阶段 4） |
