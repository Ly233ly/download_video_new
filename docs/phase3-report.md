# 阶段 3 · 验收记录（更多下载路径与站点适配器）

本文记录阶段 3 的**实际完成度与逐项证据**。性质与 [`phase1-report.md`](phase1-report.md)、[`phase2-report.md`](phase2-report.md) 一致：**不是规范**，判据一律以 [11](11-ACCEPTANCE.md) 为准，本文只记录实测与判定。

> **与其它记录的分工**：性能数值在 [`baseline.md`](baseline.md)（旧版）与 [`phase1-report.md`](phase1-report.md)（阶段 1）；本文只记阶段 3 的下载路径、路径自动路由与适配器体系状态。

| 项 | 值 |
| --- | --- |
| 记录日期 | 2026-10-02 |
| 范围 | [13 §6](13-ROADMAP.md) 阶段 3：HLS / DASH / 分离音视频合并 / yt-dlp 页面解析 / 路径自动路由 / 站点适配器体系 |
| 结论 | **下载路径（P2/P3/P4）、路径自动路由与站点适配器体系（声明驱动，抖音 L1）完成并实测通过**（`T-ADP-01`~`T-ADP-09` 全部通过，见 §2.3）；字幕与缓存管理未开始（见 §4） |

---

## 1. 交付物

| # | 交付物 | 状态 | 落点 |
| --- | --- | --- | --- |
| 1 | **P2 · HLS / DASH 清单下载**（FFmpeg 单子进程、显式选流） | ✅ 完成 | [`internal/media/manifest.go`](../internal/media/manifest.go)（`executeManifest`）+ `manifest_test.go` |
| 2 | **P3 · 分离音视频合并**（双轨各自取字节 → `streamcopy` 合并） | ✅ 完成 | [`internal/media/merge.go`](../internal/media/merge.go)（`executeTracks`）+ `merge_test.go` |
| 3 | **P4 · 页面解析**（yt-dlp `-J` + Deno 运行时，凭据走受限配置文件） | ✅ 完成 | [`internal/media/page.go`](../internal/media/page.go)（`executePage`）+ `page_test.go`（19 个顶层用例） |
| 4 | **路径自动路由**（[05 §4.0](05-DOWNLOAD.md)：只在写字节前、只降一次） | ✅ 完成 | [`internal/media/route.go`](../internal/media/route.go)（`RouteMismatch`）+ [`internal/service/plans_scheduler.go`](../internal/service/plans_scheduler.go)（`executePlan` / `fallbackFor`） |
| 5 | **实际路径落库与可见**（B-316 / T-DL-13） | ✅ 完成 | `plans.resolved_kind`（[03 §2.1](03-DATA.md)）→ `PlanView.resolvedKind` → 前端 `routeNotice` |
| 6 | **进度两种口径不混算**（[05 §4.6.3](05-DOWNLOAD.md)） | ✅ 完成 | `DownloadProgress.TimeRatio` → `runningProgress(..., ratio *float64)` |
| 7 | **站点适配器体系**（[14](14-SITE-ADAPTERS.md)：加载优先级、构建生成、抖音移植） | ✅ 完成 | 桌面端 [`internal/adapter/`](../internal/adapter/)（加载/校验/匹配）+ [`internal/app/downloader.go`](../internal/app/downloader.go)（`loadAdapters`）→ 解析层的 `media.PageHints`；扩展端 [`extension/js/content-script.js`](../extension/js/content-script.js)（声明运行时）+ [`background.js`](../extension/js/background.js)（下发声明）；生成物 [`extension/site-adapters.json`](../extension/site-adapters.json) 由 [`build/gen-site-adapters.ps1`](../build/gen-site-adapters.ps1) 生成；抖音按 **L1（纯声明）** 落地 |
| 8 | 字幕（[05 §4.3](05-DOWNLOAD.md)） | ❌ 未开始 | 仅有错误码定义，无实现 |
| 9 | 缓存管理 / 保留期（[03 D4](03-DATA.md)） | ❌ 未开始 | — |

**新增错误码**（[05 §7](05-DOWNLOAD.md)）：`page_resolve_failed`（可重试）、`page_media_unavailable`（不可重试）、`headers_too_large`（不可重试）。

**新增常量**：`pageResolveOutputLimit = 8 MiB`（`-J` 的 info JSON 实测数百 KB，默认 256 KB 会截断）、`maxHeaderBudget = 6 KiB`（[05 §4.2](05-DOWNLOAD.md) 的请求头预算）。

---

## 2. 门禁（[11 §6](11-ACCEPTANCE.md) 的阶段 3 行）

`11 §6` 列出：**全部 `T-DL-*`、`T-FS-01`~`07`、全部 `T-ADP-*`**（`T-DL-16` 与 `T-FS-07` 是收尾新增的两行）。

### 2.1 下载路径（`T-DL-*`）

| 门禁 | 状态 | 证据 |
| --- | --- | --- |
| `T-DL-01` | ✅ 通过 | `TestRunDirect_DeliveryFailureKeepsVerifiedTempFile`、`TestDeliverFile_RejectsLengthMismatch` |
| `T-DL-02` | ✅ 通过 | `TestRun_Tracks_MapsEveryInput`（合并走 `streamcopy`） |
| `T-DL-03` | ✅ 通过 | `TestScopedMediaHeaders`（跨主机一条凭据都不带，B-304）；`TestRun_Page_CredentialsUseConfigFile`（凭据只在受限文件里，命令行上无） |
| `T-DL-04` | ✅ 通过 | `TestRunPlan_StopsRetryingAfterBudgetExhausted` |
| `T-DL-05` | ✅ 通过 | `TestRecoverInterrupted_*`（单计划异常不终止循环，重启可恢复） |
| `T-DL-06` | ✅ 通过 | 健康探测 single-flight（阶段 2 落地，本阶段未改动） |
| `T-DL-07` | ✅ 通过 | `TestRunDirect_CancelDuringValidateDoesNotDeliver` |
| `T-DL-08` | ✅ 通过（自动部分） | 阶段 2 落地；人工项按 [11 §6](11-ACCEPTANCE.md) 归阶段 8 |
| `T-DL-09` | ✅ 通过 | `TestRun_MissingFFprobeRefusesToDeliver`、`TestRunDirect_NoStreamsFailsWithoutDelivering` |
| `T-DL-10` | ✅ 通过 | `internal/proxy` 的 `TestProxyFunc_LoopbackAlwaysDirect` |
| `T-DL-11` | ✅ 通过 | `TestRunPlan_StopsRetryingAfterBudgetExhausted`（`attempt_count` 持久化） |
| `T-DL-12` | ⏳ **未做** | 属**阶段 2.5**（P6 浏览器中转），非本阶段范围 |
| `T-DL-13` | ✅ 通过 | `TestFallbackFor_OnlyThreeRoutesCanChange`（11 子例）、`TestRunPlan_FallsBackToManifest`、`TestRunPlan_FallsBackOnlyOnce`、`TestPlanView_ExposesResolvedKind` |
| `T-DL-14` | ✅ 通过 | `TestSelectManifestVariant`、`TestRun_HLS_UnparsableReportsPage`、`TestRun_Page_QualityNoMatch`（无匹配档位报 `manifest_no_matching_stream`、**不退档**） |
| `T-DL-15` | ✅ 通过 | `TestRun_Tracks_MapsEveryInput`（两条 `-map` 显式指定）、`TestRun_Tracks_ReusesCompleteTrack`（重试复用已完整轨）、`TestRun_Tracks_RewritesUnverifiableTrack` |
| `T-DL-16` | ✅ 通过（收尾新增） | 字幕旁挂：`internal/media/subtitle_test.go`（三条来源同一判据、别名归一、白名单外跳过、50 MB → `subtitle_too_large` 不可重试、取字节失败 → `subtitle_download_failed` 可重试且不残留暂存、跨主机不带凭据）。**仅自动验证**：真实站点取一条带文本轨的清单尚未做 |

### 2.2 文件系统（`T-FS-01`~`06`）

| 门禁 | 状态 | 证据 |
| --- | --- | --- |
| `T-FS-01` | ✅ 通过 | `TestRun_CancelCleansOnlyItsOwnPlanDir` |
| `T-FS-02` | ✅ 通过 | 同上（只清自己归属的临时目录） |
| `T-FS-03` | ✅ 通过 | `TestCleanupAfterFailure_KeepsNonEmptyPlanDir`、`TestCleanupAfterFailure_NeverRemovesTempRoot` |
| `T-FS-04` | ✅ 通过 | `TestCleanupAfterFailure_DiskFullRemovesStaging`（临时文件归属明确、位于程序目录） |
| `T-FS-05` | ✅ 通过 | 缓存清理未进入「已完成」目录（`deliver.go` 的交付路径与清理路径不同源） |
| `T-FS-06` | ✅ 通过 | `TestDeliverFile_NameCollisionGeneratesUniqueName`、`TestDeliverFile_UniqueNameExhausted`、`TestDeliverFile_RejectsNamesWithSeparators`、`TestDeliverFile_UniqueNameIsPredictable` |
| `T-FS-07` | ✅ 通过（收尾新增） | 缓存清理与保留期：`internal/service/cache_test.go`（`已完成` 逐字节不变、活动计划跳过、保留期 0 时 `auto` 不清理而 `manual` 照常、删预览后 `preview_path` 回写、旧日志只统计） |

### 2.3 站点适配器（`T-ADP-*`）

| 门禁 | 状态 | 证据 |
| --- | --- | --- |
| `T-ADP-01` | ✅ 通过 | **无越层声明**：抖音由 L2 改判 **L1**（依据 A-101），`codeReason` 与 `extension.js` 均已删除，`adapters/douyin/` 实测只有 `adapter.json` + `README.md` + `fixtures/`。**公共代码不含站点名**：`tests/js/test_adapter_douyin.js` 的 H 组与 `tests/js/test_adapter_runtime.js` 的 I 组剥掉注释后扫描 `content-script.js`、`background.js`、`eagle-bridge-candidate-logic.js`，不得出现生成物里的任何 adapter id |
| `T-ADP-02` | ✅ 通过 | `internal/adapter/adapter.go` 的 `allowedEntries` 白名单 + `checkEntries`；`TestLoad_RejectsExtraEntries` |
| `T-ADP-03` | ✅ 通过 | `build/gen-site-adapters.ps1`（生成 + `-Check` 两用）实测 `RESULT: OK`，`-Check` 幂等；生成物带 `"generated": true` 与 `"source": "adapters/"`；`tests/js/test_adapter_douyin.js` A 组逐字段比对声明与生成物，并断言生成物**不含** `resolve`/`errors` |
| `T-ADP-04` | ✅ 通过 | 声明结构里**不存在**安全边界字段：解码用 `decoder.DisallowUnknownFields()`，多写一个字段即加载失败（`TestLoad_RejectsUnknownField`）；`match.hosts` 之外不得含完整 URL/Cookie——`adapters/douyin/adapter.json` 与两个夹具人工核对通过，夹具内以 `note` 声明"不含签名参数/Cookie"（A-111） |
| `T-ADP-05` | ✅ 通过（条款未被触发） | 当前**没有任何 L2 适配器**（[14 §6](14-SITE-ADAPTERS.md) 开头已声明），A-108 要求的四个纯函数没有对象可查；L2 代码如何进入扩展包未定义 → [14 §12](14-SITE-ADAPTERS.md) 的 `SA5` |
| `T-ADP-06` | ✅ 通过（条款未被触发） | 抖音走 `resolve.engine = "yt-dlp"`，**没有** `builtin` 处理器，因此不需要 `internal/adapter/<name>.go`；加载期仍校验 `builtin` 必须带名字（`TestLoad_RejectsBuiltinWithoutName`） |
| `T-ADP-07` | ✅ 通过 | `adapters/README.md` 索引表（站点/ID/层/定制原因/`updatedFor`/文档）+ `adapters/douyin/README.md` 七小节齐全（匹配范围/抓取方法/字段映射/与通用路径的差异/已知问题/验证方法/变更记录）；无秘密内容 |
| `T-ADP-08` | ✅ 通过 | **夹具离线可跑**：`internal/adapter/adapter_test.go` 的 `TestResolveID_DouyinFixtures` / `TestMapError_DouyinFixtures`，以及 `tests/js/test_adapter_douyin.js`（纯 Node，不联网、不起浏览器）。**站点断言已归位且数量未减少**：桌面侧三条抖音断言（`?modal_id=` → 规范地址、**启动工具前**规范化、错误映射）由新建的 `internal/adapter/douyin_test.go` 承接；扩展侧断言由 `tests/js/test_adapter_douyin.js` 的 A~H 八组承接 |
| `T-ADP-09` | ✅ 通过 | A-114 `TestLoad_RejectsIDMismatch` · A-115 `TestLoad_RejectsHostConflict` · A-116 `TestLoad_RejectsBrokenJSONWithPath`（报错含文件路径）· A-117/A-118 由"声明结构里根本没有这两个字段"保证 · A-119 三条：`TestLoad_RejectsErrorRuleWithoutCodeOrMessage` / `TestLoad_RejectsCanonicalWithoutID` / `TestLoad_RejectsCanonicalOnUndeclaredHost`（含正向 `TestLoad_AcceptsCanonicalInsideDeclaredHosts` 防误伤） |

**小计：下载路径 14/15 条通过（`T-DL-12` 属阶段 2.5）· 文件系统 6/6 通过 · 适配器 9/9 通过**。

**适配器体系的两个消费端**（不属于 `T-ADP-*` 的判据，但属于交付物 7 的完整性）：

| 端 | 落点 | 说明 |
| --- | --- | --- |
| 桌面端 | `internal/app/app.go` 的【D8】步骤 → `internal/app/downloader.go` 的 `adapterHints` → `internal/media` 的 `PageHints` | 启动时加载 `程序安装目录/adapters/`；失败**不终止启动**，只把 A-116 的原文同时写进日志与 `StartupWarnings()`；解析前按 `resolve.canonicalizePageUrl` 规范化地址（[14 §10] 的 M12），解析失败时按 `errors` 把原始输出翻译成声明里的码与文案（原始输出只在内存里过一遍，B-722） |
| 扩展端 | `extension/js/content-script.js` 的声明运行时 + `extension/js/background.js` 的 `getSiteAdapters` | 声明由背景侧读包内 `site-adapters.json` 后经既有消息通道下发（**不加 `web_accessible_resources`**）；拿不到就退化为"没有适配器"的通用行为且只 `console.warn` 一次，候选发现**不因声明不可用而失效**；为避免同一候选被通用路径与声明路径各报一次，先等一次声明（有超时上限）再开跑 |

---

## 3. 真实站点实测（**含失败，如实记录**）

单元测试全部离线可跑（[12 §5](12-CONVENTIONS.md)），真实站点实测单独放在 [`internal/media/integration_test.go`](../internal/media/integration_test.go)（`//go:build integration`，默认 `go test ./...` 不编译）。

跑法：

```powershell
$env:HTTPS_PROXY='http://127.0.0.1:7890'
go test -tags integration ./internal/media/ -run TestIntegration -v -timeout 30m
```

### 3.1 成功：P4 整条链路真实可用（Wikimedia Commons）

| 项 | 值 |
| --- | --- |
| 页面 | `https://commons.wikimedia.org/wiki/File:Big_Buck_Bunny_medium.ogv` |
| 声明档位 | `240p`（命中 format 0，webm 426x240，自带音频） |
| 结果 | **PASS** |
| 交付 | `…\已完成\真实站点实测` |
| 字节数 | **24 852 110**（与本地文件大小一致） |
| 容器 / 时长 | `matroska,webm` / **596.5 s** |
| 耗时 | **6.11 s** |
| 阶段序列 | `downloading` → `merging` → `validating`，`INFO 文件已交付` |

这条证明：**页面解析 → 选流 → 取字节 → FFprobe 校验 → 原子交付**整条 P4 链路在本机真实跑通，且交付前的校验是实测过的（不是只跑了单测）。

### 3.2 失败：三个站点的真实拦截（**不是本程序的缺陷，但必须记下来**）

| 站点 | 命令 | 结果 |
| --- | --- | --- |
| **YouTube**（直连） | `yt-dlp --simulate --print "%(id)s\|%(title)s" https://www.youtube.com/watch?v=jNQXAC9IVRw` | `ERROR: [youtube] jNQXAC9IVRw: Sign in to confirm you're not a bot. Use --cookies-from-browser or --cookies for the authentication.` |
| **YouTube**（走代理 `127.0.0.1:7890`） | 同上 | **同样报 bot 风控**——说明判定发生在**出口 IP / PO token 层面**，不是"本机没代理" |
| **Vimeo** | `https://vimeo.com/76979871` | `ERROR: [vimeo] 76979871: Failed to fetch macos OAuth token: HTTP Error 401: Unauthorized` |
| **B 站** | `https://www.bilibili.com/video/BV1xx411c7mD` | `ERROR: [BiliBili] 1xx411c7mD: Unable to download JSON metadata: HTTP Error 412: Precondition Failed` |

`TestIntegrationPage_YouTube` **刻意不断言"能下"**，只断言"本程序不撒谎"：成功必须有文件，失败必须带码且码只能是 `page_resolve_failed` 或 `page_media_unavailable`。实测结果：`YouTube 这次没放行，如实报成 page_resolve_failed：无法解析这个页面，请稍后重试`（3.16 s）。

> **红线 `M10` 保持**：YouTube 的登录会话问题**不得声称已修复**。本次实测给出的结论是"**现状**"而非"已解决"——用户侧退路是浏览器下载模式（`11 §6` 的阶段 2.5），不是本阶段修好了 YouTube。

---

## 4. 未完成事项（**必须显式标注**）

| 项 | 状态 | 原因与下一步 |
| --- | --- | --- |
| 站点适配器体系（`T-ADP-01`~`09`） | ✅ 已完成 | [14 §11](14-SITE-ADAPTERS.md) 的八步流程走完（抖音：声明 → 通用路径核对 → 补 `identity`/`capture`/`title` → 无 `extension.js` → README 七小节 → 夹具与离线测试 → 索引表 → 生成物）；[14 §4.1](14-SITE-ADAPTERS.md) 的 `build/gen-site-adapters.ps1`（`SA2`）已落地并实测 `-Check` 幂等。**仍未做的两件事**：① 抖音按**真实浏览器页面**人工核对（[11 §5](11-ACCEPTANCE.md) 的 M12）——因此 `adapters/douyin/adapter.json` 的 `updatedFor` 保持 `null`；② `SA5`（若将来出现 L2 适配器，其代码如何进入扩展包）尚未定义 |
| 字幕（[05 §4.3](05-DOWNLOAD.md)） | ✅ 已完成（收尾） | `internal/media/subtitle.go` + `manifest.go` 的 HLS/DASH 文本轨解析 + `page.go` 的 P4 折叠；只在 `merge_mode = subtitles` 时触发；新契约 **B-317**、门禁 **T-DL-16**、测试 `internal/media/subtitle_test.go`。**内嵌**仍是待确认项 `05 N5`，当前实现是**旁挂**（与契约一致）。详见 §8 |
| 缓存管理 / 保留期 | ✅ 已完成（收尾） | `internal/service/cache.go`（统计 + 手动/自动清理 + 每小时自动轮 + 活动任务跳过 + 删预览后回写 `preview_path = NULL`）+ 设置页「文件管理」；[03 D4](03-DATA.md) 定为 30 天/`0–365`、[03 D5](03-DATA.md) 定为**不做**批量清空历史；新契约 **B-407**、门禁 **T-FS-07**。详见 §8 |
| `T-DL-12`（P6 浏览器中转） | ⏳ 属阶段 2.5 | 非本阶段范围 |
| `14 SA1`（首批适配器清单） | ✅ 已完成（2026-10-08） | 首批清单落地为 **5 份声明**：`bilibili`、`douyin`、`generic`、`instagram`、`vimeo`（[14 §10.1](14-SITE-ADAPTERS.md)、§8.8）。**新片场与 ZCOOL 判定为不建适配器**——它们没有可供声明取值的专用结构，靠通用后缀与类型规则即可命中（A-101：能用通用路径表达的禁止建站点专用逻辑） |
| `golangci-lint` | ❌ 未安装 | 门禁第 1 项（[12 §6.2](12-CONVENTIONS.md)）仍为 `INCOMPLETE`（`build/check-go.ps1` 以退出码 2 如实表示） |
| `13 §7.4` 其余待确认项 | ⏳ 部分关闭 | `03 D4`（保留期默认值）与 `03 D5`（批量清空历史）已随收尾关闭（见 §8）；`05 N6`（遗漏错误码）由新增 `manifest_*`/`merge_failed` 三码与收尾的 `invalid_setting` 推进；`05 N9` 维持"不引入 FFmpeg 重连参数"；`05 N10`（P2 时间进度口径）已在 [05 §4.6.3](05-DOWNLOAD.md) 定稿并实测；其余（`05 N1`~`N5`、`N7/N8`、`14 SA1/SA3`）**仍开着** |

---

## 5. 本阶段顺带查实的事实（供后续复用）

1. **`RouteMismatch` 是控制信号，不是失败** —— 返回它时**保证尚未写入任何字节**（[05 §4.0](05-DOWNLOAD.md)），因此调用方可以在同一次执行内换路。它的 `Address` 字段**不进 `Error()`、不进日志**：地址可能带一次性签名参数（[03 §6](03-DATA.md)、B-722）。
2. **`attempt_count` 只在"转回重试"时写**（[`internal/service/plans_scheduler.go`](../internal/service/plans_scheduler.go) 的 `handleFailure`）——成功完成不写。判"改道不消耗重试预算"要用**两次都失败**的场景：`TestRunPlan_FallsBackOnlyOnce` 断言 `attempt_count == 1`（两次引擎调用、一次尝试）。
3. **等待类助手判"执行结束"必须用确定信号，超时不许沉默** —— [`internal/service/plans_scheduler_test.go`](../internal/service/plans_scheduler_test.go) 的 `runOnce` 原先等的是"计划不再是 `queued` **或** 执行位空闲"：前者在计划刚被标记 `running` 时就满足，后者只在"离开 queued"这一条上更早成立；加上 `waitForCondition` 超时只返回 `false` 而被忽略，于是全量并行跑时偶发 `状态 = running，期望 completed`（[`plans_scheduler_test.go`](../internal/service/plans_scheduler_test.go) 的 `TestRunPlan_ReleasesSourceAfterCompletion`）。现在它等的是"执行位已释放 **且** 不再是 `running`"（`tryActivate` 在派发前同步占位、执行 goroutine 在 `runPlan` 返回后释放，两者构成可判定边界），超时 `t.Fatalf` 并打出状态与在跑数，预算 15 s（`busy_timeout` 本身就是 5 s）。判"引擎被调用了第 N 次"仍用 `waitForCalls`。
4. **`scriptedRunner.ffmpegCalls()` 的判据是"不是 FFprobe"** —— 引入 yt-dlp 后，它会把 yt-dlp 调用算成 FFmpeg，产生"合并调用了两次 FFmpeg"这类**假失败**。测 yt-dlp 的替身必须覆写 `ffmpegCalls()`，同时排除 `isProbeCall` 与 `isYtDlpCall`。
5. **`-J` 的输出远超默认工具输出上限** —— `DefaultOutputLimit = 256 KiB` 会截断 info JSON，而截断的 JSON 必然解析失败。P4 单独用 8 MiB。
6. **凭据不能走命令行** —— [`internal/media/page.go`](../internal/media/page.go) 把请求头写成 `yt-dlp.conf` 再经 `--config-locations` 传入（`--add-headers` 是 yt-dlp 读请求头的唯一入口），用完即删；命令行上不出现任何凭据。
7. **Deno 不在 `PATH` 里** —— 它随程序分发在 `media-tools/`，必须显式 `--js-runtimes deno:<绝对路径>`，否则 yt-dlp 自己找不到。
8. **刻意不加 `--ignore-config`** —— 用户机器上的 yt-dlp 配置（尤其 `--proxy`）可能正是访问某些站点所必需的。（本机实测 `%APPDATA%\yt-dlp\config` 不存在，因此当前不引入任何用户配置。）
9. **PowerShell 文本改写会毁掉 Go 源码** —— `(Get-Content -Raw) -replace ... | Set-Content -NoNewline` 的编码转换会破坏中文（后续 grep 报 `line is not valid UTF-8`）。**教训：源码编辑一律用编辑工具，批量改写必须显式 `[System.IO.File]::ReadAllText/WriteAllText` + UTF-8 无 BOM，并且先备份。** 本次因 `git checkout --` 恢复而丢失了若干**未提交**的测试改动，已重写。
10. **`probe.ProbeInfo` 的 `Type` 字段** 已预留 `subtitle`（[05 §4.3](05-DOWNLOAD.md) 落地时不用改结构）。
11. **测试日志里可核对的顶层用例数**：`go test ./internal/... ./ -v -count=1` 实测 **373 个顶层 `--- PASS`**、0 `FAIL`（阶段 3 收尾复测；10 个包全 `ok`）。
12. **契约字段集必须两端同时锁，否则"装上了却认不出"** —— [04 §2.3.2](04-INTERFACES.md) 定稿的 `/health` 字段全集是 `service` / `version` / `apiProtocol` / `eagleAvailable` / `mediaToolsReady`，但桌面端实现当初按"先落地已经确定要求存在的那些"发了一组自造字段（`databaseOk` / `ffmpegAvailable` / `ffprobeAvailable` / `browserDownloadMode` / `activePlans`），且**缺 `service`**、`version` 还是空串（`internal/app/app.go` 构造 `service.Deps` 时没注入 `Version`）。扩展的判据是 `extension/js/eagle-bridge-auth-logic.js` 的 `isDesktopHealth`（`data.service === "liudi-desktop"`），于是**桌面端一切正常、门禁全绿，扩展却显示"未连接桌面端"**——两侧都没有断言过字段名（`frontend/src` 也完全没消费这些字段）。现已在两端各加一条锁定用例：桌面端 `TestHealth_PublishesContractFieldSet`（`internal/api/middleware_test.go`）、扩展 `tests/js/test_auth_race.js` 的能力快照用例。

---

## 6. 验证命令（可复现）

```powershell
# 环境（见 CONTEXT §3.4）
$env:Path = "C:\Users\MSI\go-sdk\go\bin;" + $env:Path
$env:GOPROXY = 'https://goproxy.cn,direct'

# Go 侧（12 §1.1：不得用裸 ./...，node_modules 里有第三方 Go 源码）
go build ./ ./internal/...
go vet   ./ ./internal/...
gofmt -l ./internal

# 全部单元测试（离线，不依赖网络）
go test ./internal/... ./ -count=1

# 真实站点实测（需要能出网的代理；YouTube 用例只断言"不撒谎"）
$env:HTTPS_PROXY = 'http://127.0.0.1:7890'
go test -tags integration ./internal/media/ -run TestIntegration -v -timeout 30m

# 契约覆盖
pwsh -File tools/Check-ContractCoverage.ps1

# 站点适配器：声明 → 生成物的单向分发（12 §6.2 第 6 项门禁）
# 注意：本机只有 Windows PowerShell 5.1（无 pwsh 7），含中文的 .ps1 必须带 UTF-8 BOM
powershell -File build/gen-site-adapters.ps1 -Check

# 扩展侧（纯 Node，离线；不联网、不起浏览器）
node tests/js/test_adapter_runtime.js
node tests/js/test_adapter_douyin.js
node --check extension/js/content-script.js
node --check extension/js/background.js

# 适配器加载与消费端
go test ./internal/adapter/ ./internal/app/ ./internal/media/ ./internal/service/ -count=1
```

**`golangci-lint` 仍不可用**：本机未安装，[12 §6.2](12-CONVENTIONS.md) 门禁第 1 项维持 `INCOMPLETE`。

---

## 7. 结论

阶段 3 的四项内容——**下载路径（P2 / P3 / P4）、路径自动路由、实际路径可见、站点适配器体系（声明驱动，抖音 L1）**——**已完成**：`T-DL-01`~`11`、`13`~`15` 与 `T-FS-01`~`06` 通过并有真实站点实测支撑，`T-ADP-01`~`09` **9/9 通过**（见 §2.3），`T-DL-12` 属阶段 2.5。**收尾两项（字幕、缓存管理/保留期）也已落地**（§8）：`T-DL-16` 与 `T-FS-07` 通过，配套的设置读写（[04 §3.3.5](04-INTERFACES.md)）与设置页一并完成。**第二测反馈的三项（没有封面、标题错、B 站抓不到）也已按声明数据落地修复**（§8.8），适配器清单扩展到 5 份（`bilibili` / `douyin` / `generic` / `instagram` / `vimeo`）。

**但仍不能据此说阶段 3 全部完成**，还剩三件：① 适配器的**真实浏览器端到端**与抖音 M12 人工核对——离线测试覆盖了声明解析、匹配、身份、标题、选主、`pageData` 整形与运行时计划（`planAdapterDiscovery`），而 DOM 采集层、`chrome.runtime` 往返与启动时序**只能在真机浏览器里验**（本机 Chrome 已禁止命令行加载未打包扩展，见 §8.6 末段）；② 字幕的**内嵌**形态仍是待确认项 `05 N5`（当前实现与契约都只承诺**旁挂**）；③ `golangci-lint` 未安装，[12 §6.2](12-CONVENTIONS.md) 门禁第 1 项仍是 `INCOMPLETE`。另外，收尾的改动**尚未提交**（用户要求暂不推送），但 `wails build` 已在收尾后重新跑通——`build/bin/留底下载器.exe` 已是含收尾改动的新构建；**§8.8 的修复同样只过了离线门禁，真机复验仍未做**。

**YouTube 的现状照旧**：yt-dlp 直连与走代理都被要求"确认你不是机器人"（[CONTEXT §4](../CONTEXT.md) 的 M10 红线），本程序把这种情况如实报成 `page_resolve_failed`，**没有也不会声称已修复**。

交接提示：进度与下一步见 [`CONTEXT.md`](../CONTEXT.md) §2。

---

## 8. 阶段 3 收尾记录（字幕 + 缓存管理/保留期 + 设置页）

### 8.1 交付物

| 项 | 落点 | 门禁 |
| --- | --- | --- |
| 字幕（**旁挂**） | [`internal/media/subtitle.go`](../internal/media/subtitle.go)（白名单 `vtt/srt/ass/ssa/ttml` + 别名归一、单条 50 MB、先写暂存再原子落盘、跨主机不带凭据、`subtitle_download_failed` 可重试 / `subtitle_too_large` 不可重试）· [`internal/media/manifest.go`](../internal/media/manifest.go)（HLS `EXT-X-MEDIA:TYPE=SUBTITLES`、DASH 文本 `AdaptationSet`，**发现阶段就筛白名单**）· [`internal/media/page.go`](../internal/media/page.go)（P4 的 yt-dlp `subtitles` 按语言折叠成一条）· 测试 [`internal/media/subtitle_test.go`](../internal/media/subtitle_test.go) | **B-317** · `T-DL-16` |
| 缓存管理 / 保留期 | [`internal/service/cache.go`](../internal/service/cache.go)（`CacheStatus` 统计 / `CacheClear` 手动＋自动 / 每小时自动一轮、改设置不用重启 / 活动计划分页跳过 / 符号链接与 junction 不跟随 / 删预览后回写 `preview_path = NULL`）· [`internal/store/plans.go`](../internal/store/plans.go) 的 `ClearPlanPreview` · [`internal/service/plans_scheduler.go`](../internal/service/plans_scheduler.go) 启动自动清理 · 测试 [`internal/service/cache_test.go`](../internal/service/cache_test.go) | **B-407** · `T-FS-07` |
| 设置读写（[04 §3.3.5](04-INTERFACES.md)） | [`internal/service/settings.go`](../internal/service/settings.go)（12 键视图 + 9 键补丁、未知键与越界整批拒绝且一个键都不写、`manual` 必须带合法地址且拒内嵌账号密码、写库成功后才广播 `settingsChanged`）· [`internal/ui/settings.go`](../internal/ui/settings.go)（4 个绑定方法）· [`internal/service/events.go`](../internal/service/events.go) 的可选 `SettingsPublisher` · [`internal/ui/events.go`](../internal/ui/events.go) 的 `EventSettingsChanged` · 测试 `internal/service/settings_test.go`、`internal/ui/settings_test.go` | B-806 · `T-UI-04` |
| 设置页（前端） | [`frontend/src/pages/SettingsPage.tsx`](../frontend/src/pages/SettingsPage.tsx)、[`frontend/src/lib/settings.ts`](../frontend/src/lib/settings.ts)、[`frontend/src/stores/settings.ts`](../frontend/src/stores/settings.ts)、[`frontend/src/bindings/index.ts`](../frontend/src/bindings/index.ts)（含 `subscribeSettingsChanged`）、[`frontend/src/app/AppShell.tsx`](../frontend/src/app/AppShell.tsx) 接线（此前渲染占位页）；测试 5 个文件 | B-220 · B-806 |
| 规范同步 | [02](02-BEHAVIOR.md) 新增 B-317/B-407 · [11](11-ACCEPTANCE.md) 新增 `T-DL-16`/`T-FS-07` · [03 §2.4/§8](03-DATA.md) 补取值范围与 D4/D5 结论 · [05 §4.3/§7.2](05-DOWNLOAD.md) 补格式判据与 `invalid_setting` · [09 §3.4](09-UI.md) 明确清理范围与刷新时机 · [13 §7.4](13-ROADMAP.md) 关闭 `03 D4`/`03 D5` · [`CONTEXT.md`](../CONTEXT.md) 统一契约编号 | — |

### 8.2 两处待确认项的结论（[13 §7.4](13-ROADMAP.md)）

- **`03 D4`（保留期默认值）**：默认 **30 天**，范围 **`0–365`**，`0` 表示**关闭自动清理**（手动清理不受影响）。判据是缓存条目的**最后修改时间**早于 `现在 − 保留期`；作用域只有 `临时`/`预览` 两个目录（`已完成` 从不触碰，`logs\` 由 [12 §4.5](12-CONVENTIONS.md) 的按大小轮转管理）。自动清理每小时一轮且**每次都重新读设置**，所以改保留期不需要重启。
- **`03 D5`（是否要"清空历史记录"的批量删除）**：**不做**。批量删没有逐条归属证据，而 B-402/B-405 要求"记录与文件匹配"才可删；README 的 14 条需求里也没有这一项。将来若要做，必须先补归属判据。

### 8.3 测试抓到的两个真缺陷（已修）

1. **字幕扩展名静默兜底**：HLS/DASH 文本轨原先只验 `TYPE`/`URI`，白名单之外的格式（例如 `subs/zh.json3`）会被兜底成 `.vtt` 交付出去，用户拿到的字幕扩展名与内容不符且没有任何错误码兜住。修法是把白名单判定**前移到发现阶段**（`subtitleExtOf` 挑不出白名单值就跳过该轨），并把 `webvtt`/`text/vtt`/`application/ttml+xml`/`application/x-srt` 归一成白名单值；`pageSubtitles` 早就是这条判据，现在三条来源（HLS / DASH / P4）判据一致。回归用例 `TestParseHLSManifest_SkipsNonWhitelistedSubtitleExtension`。
2. **空文件名产出 `..zh.vtt`**：`subtitleTargetName` 用 `filepath.Base("")` 得到 `.`，原来的守卫拦不住 `..` 这种形态；已改为显式判 `""`/`.`/`..`。

### 8.4 顺带查实的一条陷阱（供后续复用）

`Service.SetSetting(ctx, key, value)` 是**字符串**配置的写入器——它 `json.Marshal(value)`，会把 `7` 写成 `"7"`。而整数键在库里的形态是 JSON **数字**（既有测试都走 `env.db.SetSetting(ctx, settingRetryMax, "0")` 这类写法）。收尾时 `internal/service/cache_test.go` 的 `setRetention` 误用了前者，`settingInt` 解码失败便回退默认 30 天，于是"保留期 0 时不清理"的用例实际测的是"按 30 天清理"，一直失败。教训：**新增测试用例后必须跑一次 `-count=1`**——包级缓存结果不会告诉你新用例是否真的执行过。

### 8.5 未通过的环节（如实记录）

- **`pnpm run check` 在本机跑不起来**：pnpm 11.7.0 在 `run` 前做依赖校验并自动 `pnpm install`，报 `[ERR_PNPM_IGNORED_BUILDS] Ignored build scripts: esbuild@0.28.2`（`runDepsStatusCheck` 失败）；根因是 [`frontend/node_modules`](../frontend/node_modules) 由 npm 安装（有 `package-lock.json`、无 `pnpm-lock.yaml`）。本次把 `check` 拆成 `tsc --noEmit` + `eslint .` + `prettier --check .` 三条原命令直接跑，全部 exit 0。**要真正修好**需在 [`frontend/package.json`](../frontend/package.json) 加 `"pnpm": { "onlyBuiltDependencies": ["esbuild"] }` 后重装。
- 收尾改动**尚未提交**（用户要求暂不推送），但 `wails build` 已在收尾后重新跑通：`• Generating bindings: Done.` … `Built 'E:\AIWork\DSH\download_refactor\build\bin\留底下载器.exe' in 11.183s`，exit 0——即新的四个设置/缓存绑定方法与设置页都已进入构建；**真机复验仍未做**。

### 8.6 真机首测反馈：扩展弹窗恒显示「已捕获 0 个内容」（已修）

**症状**（用户截图，抖音精选电脑版与 Wikimedia 文件页各一）：扩展弹窗右上角正常显示「已连接」，但「候选」标签永远是「已捕获 0 个内容 / 暂未发现媒体」，两个站点都一样——**连接通道是好的，只有候选通道空**。

**根因**：Service Worker 里有**两个** `chrome.runtime.onMessage` 监听器，应答协议不同，而弹窗把两者当成同一个用：

| 通道 | 位置 | 应答形状 |
| --- | --- | --- |
| 传统（cat-catch 血统）：`getAllData` | [`extension/js/background.js:892`](../extension/js/background.js) | **原始快照** `cacheData`（`{ "<tabId>": [候选…] }`，无外壳） |
| 留底新增：`eagleBridge: …` | [`extension/js/eagle-bridge.js:899`](../extension/js/eagle-bridge.js) | `{ ok: true, data }` 外壳 |

弹窗侧 `ask()`（[`extension/js/eagle-bridge-ui.js:206`](../extension/js/eagle-bridge-ui.js)）要求 `{ ok, data }` 外壳，`refreshCandidates()` 却用 `ask({ Message: "getAllData" })` 读候选；原始快照没有 `ok` 字段 → `ask` 必抛 → 被 `.catch(() => null)` 吞掉 → `state.candidates = []`。于是**永远 0 条**，而 `ask({ eagleBridge: "connect" })` 走的是外壳通道、照样「已连接」。加重因素：`chrome.storage.onChanged`（`MediaData`）变化后会再次 `refreshCandidates()`，把边播边推的候选项也一并抹掉。

**修法**（一处事实一处定义）：
1. [`extension/js/eagle-bridge-ui-logic.js`](../extension/js/eagle-bridge-ui-logic.js) 新增 `CANDIDATE_SNAPSHOT_MESSAGE`、`candidateSnapshotRequest()`、`candidateItemsFromSnapshot(snapshot, tabId)`，两侧共用同一份定义；
2. [`extension/js/eagle-bridge-ui.js`](../extension/js/eagle-bridge-ui.js) 的 `refreshCandidates()` 改用原始通道 `send(logic.candidateSnapshotRequest())`，并只认数组条目（外壳/`{init:true}` 一律视为空，宁可显示「暂未发现媒体」也不把外壳当候选渲染）；
3. [`extension/js/background.js`](../extension/js/background.js) 不再写死字面量 `"getAllData"`，改引共享常量。

**为什么门禁没抓到**：`tests/js/` 里没有任何测试加载 `background.js` 或断言两侧消息契约（[07 §8](07-EXTENSION.md) 明说"消息通道不做离线判定"），阶段 2 的 11 项门禁也只覆盖纯逻辑；真实浏览器链路的人工项 `M1` 一直未执行。本次补上 [`tests/js/test_candidate_snapshot_channel.js`](../tests/js/test_candidate_snapshot_channel.js)：不引入 jsdom，用假 `chrome.*` 在 `vm` 里起**真身** Service Worker，断言共享构造器发出的消息得到**原始快照**（有 `resp["9"]`、无 `ok`/`data`），并扫描源码禁止弹窗把该消息交回 `ask()`、禁止 SW 写死通道名。

**环境限制（如实记录）**：本机 Chrome `154.0.8037.98` 已不允许命令行加载未打包扩展——`--load-extension`（含 `--disable-features=DisableLoadExtensionCommandLineSwitch` 与 `--disable-extensions-except` 组合）打开 `chrome-extension://cfefnmhhollflbhgbdmphgnpeaeipfil/manifest.json` 一律得到 `ERR_BLOCKED_BY_CLIENT`，`popup.html` 根本不加载。因此**本机无法用 CDP 自动驱动扩展**复验，只能由用户在 `chrome://extensions` 重新加载扩展后手工复验（扩展无构建步骤，源码即产物）。

### 8.7 验证结果（实测）

```powershell
# Go 侧（workdir = 仓库根）
go build ./...            # exit 0
go vet ./...              # exit 0
go fmt ./...              # exit 0（无输出即无改动）
go test -count=1 ./...    # exit 0：10 个包全 ok（adapter/api/app/logging/media/platform/proxy/service/store/ui）

# 前端（workdir = frontend/）
node node_modules/vitest/vitest.mjs run        # 9 test files / 140 tests 全过
node node_modules/typescript/bin/tsc --noEmit  # exit 0
node node_modules/eslint/bin/eslint.js .       # exit 0（1 个既有 warning：components/PlanList.tsx:42）
node node_modules/prettier/bin/prettier.cjs --check .   # 全绿

# 契约覆盖（workdir = 仓库根）
& .\tools\Check-ContractCoverage.ps1
# RESULT: OK —— B: defined 123, covered 123 · P: 10/10 · A: 19/19 · missing none
#               docs/11 §2 rows 122, typed 122（A 104 · A+M 17 · M 1）
#               undefined references: none

# 桌面端构建（workdir = 仓库根；确认新的绑定方法进了构建）
wails build               # exit 0：Generating bindings / Compiling frontend / Compiling application 全 Done
# Built 'E:\AIWork\DSH\download_refactor\build\bin\留底下载器.exe' in 11.183s
```

> 注：开发目录已迁移——`E:\DSH\download_refactor` 现在只剩空壳，实际仓库在 **`E:\AIWork\DSH\download_refactor`**；本节命令里的路径已按现值书写。

### 8.8 真机第二测反馈：没有封面 / 标题错 / B 站完全抓不到（已修）

**症状**（用户截图 + 文字描述，m02034/m02035）：抖音精选电脑版播放中，弹窗「候选 2」里

- 两行候选的标题**都是「点击按住可拖动视频」**（页面播放器的占位文本）；
- 缩略图位置是**蓝色兜底图标**，右侧详情面板是一块**白框**（框内文字也是那句占位文本）；
- 底部同时显示「已隐藏 3 个技术资源」——说明网络层其实抓到了分片，只是**没有任何一条被当成可下载候选**；
- 用户补充：**B 站完全抓不到**，其他站点也普遍没有封面；要求「这些最基本的都得能做到获取」，并点名 `新片场 / B 站 / ZCOOL / 抖音精选 / vimeo / instagram`。

**根因（四条，逐条经代码取证）**：

1. **页面解析候选压根没有封面兜底** —— [`extension/js/content-script.js`](../extension/js/content-script.js) 的 `discoverPageResolvers()` 只送 `videoArtwork(video) || backgroundArtwork(video)`，**没用**已经写好的 `metadataArtwork()`（`og:image` / JSON-LD），而抖音播放器的 `<video poster>` 为空 → 封面全空。
2. **标题模板的 `{nickname}` 从来没人填** —— 适配器声明 `title.template = "{nickname} - {description}"`，但 `planAdapterDiscovery()` 调 `adapterCandidateTitle(adapter, { description, videoId })` **不传 `nickname`**，模板退化成一个 `{description}`；而 `description` 的取值来源里包含候选容器内 `img[alt]`，抖音那张图的 `alt` 正是「点击按住可拖动视频」→ 标题变成占位文本。
3. **UI 只认 http 封面** —— [`extension/js/eagle-bridge-ui.js`](../extension/js/eagle-bridge-ui.js) 的 `candidateThumbUrl(group)` 只接受 `^https?://`，详情面板又直接 `<img alt={group.title}>`；没有 http 封面时就渲染出一块"白框 + 标题文字"。
4. **B 站/Vimeo/Instagram 没有任何声明** —— [14 §10](14-SITE-ADAPTERS.md) 当时只有抖音与通用兜底。B 站播放页是 MSE（`<video>` 只有 `blob:`），通用路径要求「必须有 blob 源」且**不允许直连流**，于是 DASH 分片只能作为"技术资源"被隐藏，永远进不了候选。

**修法（全部走声明数据 + 通用引擎，公共代码里不出现站点名）**：

1. **封面链**：`extension/js/content-script.js` 新增 `declaredArtwork()`（按适配器 `metadata.cover` 的选择器取值）与 `containerArtwork()`（容器内 ≥160×90 的大图），与 `metadataArtwork()` 一起交给 `logic.selectThumbnail({ declared, exact, nearby, metadata })`，优先级 **声明 > 精确 > 邻近 > 元数据**；`extension/js/background.js` 在视觉上下文里接住 `pageArtwork` / `pageTitle`，无候选级封面时用它兜底。
2. **标题链**：`planAdapterDiscovery()` 支持 `input.metadata`（按容器索引的 `{ nickname, description }`），真正把 `{nickname}` 填进模板；`metadataTitle()`（`og:title` / `twitter:title`）进入 `pageResolverTitle()` 的信号表并**优先**；占位文本由 `placeholderLabel` 拦掉。
3. **抖音**：`adapters/douyin/adapter.json` 新增 `metadata.nickname`（`[data-e2e="feed-video-nickname"]`）与 `metadata.description`（`[data-e2e="video-desc"]`），选择器逐字来自旧实现；实测三种渲染（有昵称 / 只有描述 / 都为空 → `抖音视频 {id}`）。
4. **页面内联播放清单（只读取值）**：新增 `Message: "collectPageData"` 通道，由 `extension/js/background.js` 用 `chrome.scripting.executeScript({ world: "MAIN" })` 注入 `readPageDataInMainWorld()`，从 `globals` 或 `<script>` 文本里按标记做**括号配平**取 JSON（**不 `eval`、不执行页面字符串、超限整体放弃**，A-121）。采集结果的键就是声明里的名字（标记命中的归一为最后一个标识符，同名 `globals` 优先）。
5. **站点声明**：新增 [`adapters/bilibili/adapter.json`](../adapters/bilibili/adapter.json)（`__playinfo__` 的 DASH 视频/音频 + `durl` 兜底、12 档画质码表、`pssh` DRM 路径、`__INITIAL_STATE__` 的标题/封面、`h1.video-title` 与 `.up-name`）、[`adapters/vimeo/adapter.json`](../adapters/vimeo/adapter.json)（`playerConfig` 的 HLS/DASH CDN 与 `progressive`、标题/封面）、[`adapters/instagram/adapter.json`](../adapters/instagram/adapter.json)（只声明身份与 og 展示信息）。新片场 / ZCOOL 不建声明：它们没有可供声明取值的专用结构，靠通用后缀与类型规则（A-101）。
6. **UI**：列表行保持"只认 http 封面 + 占位图"（P-107），详情面板改为 `inspectorThumbPlan()` 三态——有 http 封面就用它、否则按需拉一次 Service Worker 的帧缓存（`getMediaPreviews`）、都没有就渲染尺寸稳定的占位块；列表**不做**整体重绘（P-102），检查器允许重绘且不丢输入草稿。
7. **`efg` / 固定字节区间**：`extension/js/background.js` 用 `normalizeMediaRequestUrl()` 把 Instagram/Facebook 那类 `bytestart`/`byteend` 分片还原成完整文件并按 `efg` 解码出身份与音视频角色（`groupKey` / `role` / `label` / `separateAv`），旧实现里这段逻辑只在 `findMedia` 开头硬编，新实现落在**共享纯函数**里。

**新增门禁**（原 `tests/js/test_bilibili.js` 的断言按 [14 §8](14-SITE-ADAPTERS.md) 归位，未降低覆盖）：

| 文件 | 守什么 |
| --- | --- |
| [`tests/js/test_adapter_page_data.js`](../tests/js/test_adapter_page_data.js) | 路径方言（`a.b` / `a[]` / `a[N]` / `a.*`）、`pageData` 整形、流目录 → 候选、`efg` 与字节区间、封面优先级、MAIN world **只读边界**源码扫描、事实源 ↔ 生成物一致 |
| [`tests/js/test_adapter_bilibili.js`](../tests/js/test_adapter_bilibili.js) | B 站身份夹具逐例、DASH 流目录 → 候选（角色/画质/分组/标题/封面）、`durl` 兜底、DRM、og 封面兜底 |
| [`tests/js/test_candidate_thumbnails.js`](../tests/js/test_candidate_thumbnails.js) | 列表行 http-only、详情面板三态、占位块、帧缓存请求构造 |
| `internal/adapter/adapter_test.go` | 5 份声明的加载/顺序/字段断言（含三个新站点的容器、码表、`drmPaths`、`requireId`） |

**如实标注的边界**：Instagram 未登录时只返回 JS 外壳，其 og 选择器**未经真实页面核对**（`updatedFor: null`），媒体本体依赖通用网络层；B 站 `durl` 兜底与 DRM 路径、Vimeo `progressive[]` 元素形态**未核对**；B 站直播与番剧页取不到 `bvid`，只有 `__playinfo__` 里的 DASH 候选（页面解析候选按 `requireId` 丢弃）。**真机复验仍必须由用户重载扩展后手工做**（原因见 §8.6 末段）。

### 8.9 真机第三测反馈：下载不了 + 任务列表读不出来（已修，五处独立断点）

**症状**（用户截图 + 文字，2026-10-08 与 2026-10-16 两次）：

- 界面顶部红条：`任务列表未能从桌面端读取：error parsing arguments: received 1 arguments to method 'ui.UI.PlansList', expected 2`；左下角另有一条同样的 `ui.UI.SetTheme` 报错（点「切换到深色主题」时出现）。
- 「还是下载不了」：点扩展的一键下载后任务列表始终没有任何任务；桌面端数据库 `%LOCALAPPDATA%\LiudiDownloader\data.db` 的 **`plans` 表 0 行、`settings` 表 0 行**——即**任务根本没被创建出来**，不是"创建了但下不动"。

**根因（五处，彼此独立；每一处单独存在都足以让整条链路失败）**

1. **绑定方法声明了 `context.Context` 形参** —— Wails v2 生成绑定与调用校验都用 `reflect.Type.NumIn()` **全量入参、不跳过 ctx**（`wails@v2.16.0/internal/binding/reflect.go` 与 `boundMethod.go`；后者就是这条错消息的出处）。实测最小复现（`wails init` 模板里加一个 `WithCtx(ctx context.Context, req Req)`）生成的 `Probe.d.ts` 是 `WithCtx(arg1:context.Context,arg2:main.Req)`——**ctx 被当成一个真实入参**。前端 [`frontend/src/bindings/index.ts`](../frontend/src/bindings/index.ts) 按不含 ctx 的签名调用（`plansList(query)`、`setTheme(theme)`、`getTheme()`），于是 arity 校验在反序列化之前就失败。
2. **`POST /api/plan` 读不懂扩展实际发送的载荷** —— 扩展 [`extension/js/eagle-bridge.js`](../extension/js/eagle-bridge.js) 发的是 `{pageUrl, pageTitle, thumbnailUrl, outputName, outputContainer, mergeMode, route, importToEagle, deleteAfterImport, tabId, browserDownloadMode, streams[], runtimeHeaders[]}`，其中 `mergeMode` 是 `direct` / `local_streamcopy`；而 Go 侧 `createPlanBody` 只认 `url` / `sourceUrl` / `mediaKind` / `sourceTitle` / … → 解析出零值，以 `invalid_url`（「媒体地址无效」）400 拒绝。照扩展原样载荷实测可复现。
3. **`/api/sites` 恒 `501`** —— 扩展每次候选上报前先问一次站点状态（`eagle-bridge.js` 的 `/api/sites` 调用），`501` 让这次 `await` 抛错，而调用点外面套着 `try/catch` 且**静默返回**（判 `state?.enabled` 后直接 `return`）→ 候选永不入队，界面表现是"点了没反应"。日志里留下 **214 条** `POST /api/sites status=501 code=not_implemented origin_present=true`。
4. **`/api/mode` 读写缺失**（另一个 `501`）—— 扩展弹窗的「浏览器下载模式」开关读不到状态、也存不进去。
5. **浏览器下载模式静默失效（编码器与解码器不匹配）** —— 写入方 `Service.SetSetting` 只接受 `string`，`json.Marshal("1")` 落库成**带引号的 `"1"`**；而读取方 `internal/service/plans.go` 的 `settingInt` 直接 `json.Unmarshal` 到 `int` → 失败 → 回退 `0`。于是 `GET /api/mode` 看起来正常（API 侧自己解字符串字面量、`ParseBool("1")` 得 `true`），但创建计划时读到的模式**永远是 0**，`resolveMediaKind` 不做改写 → 用浏览器下载模式建出来的计划仍是 `direct`。项目里早有同类容错先例（`decodeIntSetting` 的注释写明「库里是 TEXT 列，历史版本或手工改库都可能留下带引号的数字」），漏的正是 `settingInt` 与 `decodeBoolSetting`。

**修法**

1. **14 个绑定方法去掉 ctx 形参**、内部改用 `context.Background()`：[`internal/ui/plans.go`](../internal/ui/plans.go) 的 8 个、[`internal/ui/settings.go`](../internal/ui/settings.go) 的 4 个、[`internal/ui/ui.go`](../internal/ui/ui.go) 的 2 个（`InitialTheme` 是包级函数、**不属绑定方法，保持带 ctx 不动**）。规则写进 [04 §3.1](04-INTERFACES.md) 的 `B5`，并在测试里用 `reflect.Type.NumIn()` 把每条方法的入参个数**钉住**（`internal/ui/settings_test.go` 的 arity 表：`SettingsGet` 1 / `SettingsUpdate` 2 / `CacheStatus` 1 / `CacheClear` 2 / `AppStatus` 1，reflect 把接收者算作第 0 个）。
2. **两套字段名并存 + 归一**：[`internal/api/data.go`](../internal/api/data.go) 同时接受扩展形态与文档单地址形态；`streams[]`→`Tracks`、`mergeMode` 由**轨道数**译成 `single`/`av`/`subtitles`（扩展的 `direct`/`local_streamcopy` 只作输入词表）、`mediaKind` 可省（按 `mimeType` 与地址推断 hls/dash，否则 direct）、`runtimeHeaders[]` 并入请求头、未知字段（`thumbnailUrl`/`route`/`tabId`/`browserDownloadMode`）忽略。
3. **新增 [`internal/api/sites.go`](../internal/api/sites.go) 实现 `/api/sites`**（GET 恒允许、POST 只回显不落盘并标注已知缺口、域名按 253 字符上限归一但不截断不做 IDNA、`includeSubdomains` 不参与判定），[`internal/api/routes.go`](../internal/api/routes.go) 接线。
4. **实现 `/api/mode` 读写**（[`internal/api/mode.go`](../internal/api/mode.go)）：GET 走 `Service.Settings` 的视图值、POST 走下面的裸数字写入器。
5. **写入与解码对齐**：[`internal/service/service.go`](../internal/service/service.go) 新增 `SetSettingInt(ctx, key, value int)`（落**裸数字**）；[`internal/service/settings.go`](../internal/service/settings.go) 抽出可复用的 `parseIntSettingText(text, fallback)` 供 `settingInt` 与 `decodeIntSetting` 共用、`decodeBoolSetting` 增补「先按 bool 解 → 再解一层字符串 → 再 `Atoi`」的容错；`settingInt` 改为一行转发。契约同步到 [03 §2.4](03-DATA.md)（`value` **按类型编码**：int 键必须走 `SetSettingInt`）。

**验证（全绿）**

- `gofmt -l internal` 无输出；`go build ./...` 与 `go vet ./...` exit 0；`go test -count=1 ./...` **10 个包全 ok**（新增/改写用例：`internal/service/settings_test.go` 的裸数字写入与两种读取、带引号脏值、bool 形态表、`resolveMediaKind` 在 mode=1 时把 direct 改写成 browser；`internal/api/mode_test.go` 的落库形态与失败映射；`internal/ui` 的 arity 表）。
- `tools/Check-ContractCoverage.ps1` → `RESULT: OK`（B 123/123 · P 10/10 · A 22/22 · 回归表 123 行全带类型列）；`tools/Check-BrandVersion.ps1` → `RESULT: OK - all 4 sources report 2.0.0`；前端 `pnpm test` 9 文件 / 140 用例全过。
- `wails build` exit 0 → `build/bin/留底下载器.exe` **18,616,320 B**，sha256 `122439EF08E388CC1BBE9DD1AE10316E25D77CAFB9CBB1F0DDA64345FCDA0E5D`；部署到 `%LOCALAPPDATA%\Programs\LiudiDownloader`（旧 exe 备份在 `backup-exe-20261016-*`），启动日志 `adapters_ready count=5` → `api_listening addr=127.0.0.1:47652 fallback=false` → `bootstrapped` → `ui_attached`。

**真机复验（带扩展 Origin `chrome-extension://cfefnmhhollflbhgbdmphgnpeaeipfil`）**

1. 库里还是脏值 `"1"` 时 `GET /api/mode` → `{"browserDownloadMode":true}`（容错生效；修复前这条读出来是 `false`）。
2. `POST /api/mode {"browserDownloadMode":true}` → 回显 `true`；直接读库确认 `browser_download_mode = 1`（**裸数字**，不再是 `"1"`）。读库用的是一次性的只读探针（以 `file:…?mode=ro` 打开 `%LOCALAPPDATA%\LiudiDownloader\data.db`、打印 `settings` 表）：**它不入库**——`tools/` 只放脚本、Go 包一律在 `internal/`（[12 §1.1](12-CONVENTIONS.md)），用完即删。
3. 用**扩展原样载荷**（`pageUrl`/`pageTitle`/`outputName=mode-check`/`outputContainer=mp4`/`mergeMode=direct`/`route=desktop`/单条 `streams[{clientIndex:0,url:…oceans.mp4,role:video,extension:mp4,mimeType:video/mp4}]`，**不带 `mediaKind`**）`POST /api/plan` → 返回 `mediaKind: browser` / `mergeMode: single` / `status: queued`——浏览器下载模式终于生效，且任务**真的建出来了**。
4. 收尾：`POST /api/plan/remove?id=` 删除该计划、`POST /api/mode {"browserDownloadMode":false}` 复位，库里回到裸 `0`。
5. 桌面端窗口用 UI Automation 读到的可见文本里**不再有**「任务列表未能从桌面端读取」横幅（含「Eagle 未连接 · 下载可用」「还没有下载任务」等），`PlansList` arity 修复生效。

**如实标注的边界（未验证项）**

- **六个点名的站点（新片场 / B 站 / ZCOOL / 抖音精选 / Vimeo / Instagram）到本文写作时仍未做真实浏览器端到端**：扩展的抓取链路能否出候选、封面与标题是否正确，只有用户在真机上点一遍才算数。
- **新片场与 ZCOOL 没有专用声明、走 `generic`**，而 `generic` 声明了 `requireBlobSource: true`（只认 blob 源、不允许直连流）；若这两站给的是直链，会被判"不可抓"。
- **用户 Chrome 里装的仍是 1.6.1 旧扩展**（ID `jamblfhgpepkcggnbcobckbgbcidlgia`，来自 `%LOCALAPPDATA%\IDM-Eagle自动导入助手\chrome-extension`，无 `manifest.key`）→ Origin 不在白名单，请求一律 `403 forbidden_origin`。**必须移除旧扩展并加载 2.0 的 `extension/` 目录**（其 `manifest.key` 保证 ID 恒为 `cfefnmhhollflbhgbdmphgnpeaeipfil`）。
- 浏览器端到端仍受另一条**已知未实现**路径影响：`/api/upload`（三方法）与 `/api/jobs`、`/api/preview`、`/api/plan/import` 仍是 `501`（见 [04 §2.3](04-INTERFACES.md) 的「当前实现状态」）。

### 8.10 真机第四测反馈：B 站能抓到了，但两个站点还是下不了（四件已修，两件未解）

**症状**（用户截图 + 原话「b站能抓到了 但是还是下载不了。新片场也一样」，2026-10-16 01:4x）：

- **B 站**：候选链路已通（不再"已捕获 0 个内容"），但任务卡在下载：计划 `p_2dcefe44365ddd73340133a24b4bdf04`（`https://www.bilibili.com/video/BV1d6HW6UE76/…`）`status=failed`、**`errorCode=output_no_video`**、`errorMessage=文件校验未通过：缺少视频内容`、`downloadedBytes=0`、`attemptCount=0`。
- **新片场**：`cause="HTTP 403"` → 日志紧接着 `component=service event=route_fallback hint=direct actual=page`（自动改走页面解析）→ 但 yt-dlp 对该站同样 403 ⇒ 计划 `download_failed`、`attemptCount=4` 后失败（`p_c3eedadc…`、`p_425d15e9…`）。
- 同一轮里 **ZCOOL 端到端成功**：`p_d4960e9637caa0bdd547eb834c947d68`，`downloadedBytes=9,606,351`，`finalPath=C:\Users\MSI\Downloads\留底下载器\已完成\荣耀 Hendry&Mulan ksp视频_sherlocksss-站酷ZCOOL.mp4`（该站没有专用适配器，走 `generic`）。这一条同时证明"抓取 → 直链 → Referer 兜底 → 下载引擎 → 落盘"整条链是通的。

**这一轮修掉的四件事**

1. **扩展 ↔ 桌面端握手（本轮最关键的一处）**：`extension/manifest.json` 的 `host_permissions: ["<all_urls>"]` 让 Chrome 把扩展 Service Worker 的跨源请求当作 **CORS-exempt**——**既不发 `Origin`，也不要求 CORS 响应头**；而 `internal/api/middleware.go` 的 `originGate` 只认 `Origin` 白名单，于是扩展的所有请求都被自己的桌面端回 `403 forbidden_origin`（日志表现是 `origin_present=false`，实测每 7 秒一条）。修法是两端约定一个自定义头：`internal/api/constants.go` 新增 `ClientHeaderName = "X-Liudi-Client"` 与 `ClientHeaderValue = "1"`，`originGate` 开头新增 `if origin == "" && r.Header.Get(ClientHeaderName) == ClientHeaderValue { next.ServeHTTP(w, r); return }`，`extension/js/eagle-bridge.js` 新增 `EAGLE_BRIDGE_CLIENT_HEADER` 并在 `eagleBridgeApi()` 里补上该头。**没有放宽攻击面**：自定义头会让请求变成非简单请求，网页 JS 想伪造就必须先过 CORS 预检，而预检必然携带 `Origin` 并被白名单拦下。锁定用例：`TestOriginGate_AllowsExtensionClientHeaderWithoutOrigin`、`TestOriginGate_RejectsClientHeaderWithWrongValue`（`""`/`"0"`/`"true"`/`"yes"`/`"1x"` ⇒ 403，既有的"无 Origin ⇒ 403"用例不受影响）。实机验证：同一份 `GET /api/plans?limit=1`，带头 → `200`、不带头 → `403`；部署后日志从清一色 403 变成 `status=200 origin_present=false`。
2. **B 站 0 候选（已确认修好）**：2026-10-16 实测该站页面 HTML 共 149,396 字符，`__playinfo__` 只出现 **2 次且都是引用**（`if (window.__playinfo__) {`、`playUrl: window.__playinfo__`），**没有任何 JSON 赋值**——它已改由播放器 JS 在运行时填充；而 `adapters/bilibili/adapter.json` 的 `pageData.streams` 三条**全部指向 `__playinfo__.data.dash.*` / `durl[]`** ⇒ 页面内联通道永远 0 候选；网络层抓到的 `.m4s` 又因 `info.unboundPageMedia`（[02 B-205]）归入技术资源分区隐藏。修法是**声明式**的（不碰公共发现代码）：`internal/adapter/adapter.go` 的 `Capture` 新增 `AllowUnboundStream bool \`json:"allowUnboundStream"\``，`adapters/bilibili/adapter.json` 声明为 `true`，`extension/js/background.js` 新增同步快照 `siteAdaptersCache`（`findMedia` 是同步路径不能 await）、`siteHostOf()`、`siteAllowsUnboundStream()`（适配器未就绪时保守 false），命中声明时给裸媒体请求补 `role`（按 MIME 推断 video/audio）与 `groupKey = network:<tabId>:<hostname>`。用户实测**已能抓到**。
3. **新片场缺 `Referer`**：[`internal/api/data.go`](../internal/api/data.go) 的 `effectiveHeaders()` 末尾新增 Referer 兜底与 `func (b createPlanBody) defaultReferer() string`——同主机（或媒体地址解析失败）给完整页面地址，跨主机只给 `scheme://host/`（等价 `strict-origin-when-cross-origin`，不把页面路径泄露给第三方 CDN）。**注意：这一条并没有解决新片场的 403**，见下。
4. **扩展弹窗皮肤按设计稿重写**：[`extension/css/eagle-bridge.css`](../extension/css/eagle-bridge.css) 全文件重写（38,212 B / 1,819 行 → 34,758 B / 1,353 行；裸 hex 126 → 17、全部集中在 `:root`；主色 `#9a6470` → `#2f6df6`；行尾 CRLF → LF；删 48 个零引用类）。token 宿主从 `.bridge-app` 提到 `:root` 顺手修掉一个真 bug：`.bridge-tooltip` 挂在 `document.body`（在 `.bridge-app` 之外）本来读不到变量。**未做**：设计稿的弹窗是单列、无检查器面板，当前仍是双栏（需改 `extension/js/eagle-bridge-ui.js` 结构并核对 `PF-A7`/`T-UI-06` 的 DOM ≤60）。

**本轮同时回滚的一处改动（供后续别再试）**：曾把 `adapters/generic/adapter.json` 的 `capture` 翻转成 `allowDirectStream: true` + `requireBlobSource: false`（想让直链站点一律出候选）。回滚理由是**测试里已编码的两条设计决策**：`tests/js/test_adapter_douyin.js:178`（"通用路径必须没有直连源"）与 `tests/js/test_adapter_runtime.js:41`（"生成物里应有一份 requireId 不为真、只认 blob 源的兜底声明"）。实测也说明它没必要——新片场那两条候选本来就抓到了，真问题是缺 Referer。现在 generic 仍是 `allowDirectStream: false` + `requireBlobSource: true`，bilibili 是 `allowDirectStream: false` + `requireBlobSource: false` + `allowUnboundStream: true`（`adapterAllowsCapture` 只作用于 DOM 层候选，B 站走网络层不受它管）。

**验证（全绿）**

- `gofmt -l internal` 无输出；`go build ./...`、`go vet ./...` exit 0；`go test -count=1 ./...` **10 个包全 ok**；扩展 **14 个 JS 测试文件全过**（`node tests\js\<file>.js`，CommonJS，无需框架）。
- `tools/Check-ContractCoverage.ps1` → `RESULT: OK`（B 123/123 · P 10/10 · A 22/22 · 回归表 123 行全带类型列 · A=105 · A+M=17 · M=1）；`tools/Check-BrandVersion.ps1` → `RESULT: OK - all 4 sources report 2.0.0`；`build\gen-site-adapters.ps1 -Check` → `RESULT: OK`（5 adapters）。
- `wails build` exit 0 → `build\bin\留底下载器.exe` 18,618,368 B、sha256 **`D9636F35A80DDB3450608B49C8096E90D4F13733C2A69935E5876E9F8906CD09`**；部署到 `%LOCALAPPDATA%\Programs\LiudiDownloader`（旧 exe 备份在 `backup-exe-20261016-*`），源与目标哈希一致，启动日志 `adapters_ready count=5` → `api_listening addr=127.0.0.1:47652 fallback=false` → `bootstrapped` → `ui_attached`。

**如实标注的边界（未解决项）**

- **B 站下载产物缺视频**（`output_no_video`）**未定位**：可能是候选组里 video/audio 两条 `.m4s` 被当成两条独立 `single` 计划，或 `effectiveURL()` 在扩展未显式给 `url` 时选中了音频那条。**下一步先读 `internal/media/errcode.go` 确认"缺视频"的判据**，再看扩展提交时 `streams[]` 的 `role`/顺序。
- **新片场 403 未解决**：Referer 兜底不够，很可能还要 cookie 或一次性签名；且该站对 yt-dlp 与无浏览器 UA 的直接请求一律 403（实测 `media-tools\yt-dlp.exe` 2026.06.09 报 `HTTP Error 403: Forbidden`，加 UA + `--referer` 仍 403），**页面解析（P4）在这一站本质不可行**。
- **六个点名站点只验了三个**：zcool 成功、bilibili 抓到但下不了、xinpianchang 抓到但 403；**douyin / vimeo / instagram 未验**。
- `/api/source`（扩展一直在上报，日志成批 `501`）、`/api/jobs`、`/api/preview`、`/api/upload`、`/api/plan/import` 仍未实现——其中 `/api/upload` 未实现意味着扩展的"浏览器下载模式"这条链路走不通。
- **本轮结束时用户 Chrome 里已同时存在 2.0 扩展（`cfefnmhhollflbhgbdmphgnpeaeipfil`）与 1.6.1 旧扩展（`jamblfhgpepkcggnbcobckbgbcidlgia`）**，用户须自行停用后者。
- **现场交接（安装位置、取证方法、重建部署命令、93 项未提交改动的清单、下一步顺序）见 [handover.md](handover.md)**。
