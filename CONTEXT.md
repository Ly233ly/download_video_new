# 项目上下文 · 从零重写「留底下载器」

> **这份文档是给新的对话窗口的起点，也是唯一的交接文档。它不是规范。**
> 规范是 `docs/01` ~ `docs/18` 与 `docs/adr/`——**规格内容只在那里定义**（设计原则 3）。
> 本文只回答四件事：现在在哪、下一步做什么、什么绝对不能碰、东西都在哪（外加 §3.4 本机环境基线）。
>
> **维护规则**：每轮对话结束时更新——已解决的从"待办"移除，未解决的继续留在待办；重要里程碑压成一行记到 §2。
>
> 最后更新：2026-12-14（本轮：**视频号捕获真机复验未通——新版程序已能构建并启动捕获（系统代理=127.0.0.1:3927、已注入页面 1、已插桩脚本 9），但微信 4.2.1.11 的流量**完全不进**捕获代理：`WeChatAppEx`/`Weixin` 的连接全是 IPv6 直连腾讯，`candidateCount` 恒为 0。已按参考项目 issue #604 的社区方案把微信两份 `engineConfig.json` 的 `featureSwitch.handleFinder` 改为 `false`（备份 `%TEMP%\dsh-bak\engineConfig-*-20261213-224016.json`），微信重启后未被覆盖；但旧实验顺序反了（先重启微信、后开捕获），「先开捕获、再打开视频号」的顺序尚未验证。参考项目已实现 LiteApp 注入（`liteapp.go` 687 行 + `runtime.js` 366 行：拦 `res.wx.qq.com` 的 libpag 脚本、bootstrap 走 `/__assets/wxchannels/liteapp/`），可作下一方案；白屏原因未定论。问题未解决，按用户要求先记录文档，见 [docs/17 §3.8 K43](docs/17-VERIFICATION.md) 与 [docs/handover §11.8](docs/handover.md)**）。2026-12-13（本轮续：**视频号捕获「代理被抢占」的现场检测 + 手动重新接管 + 代理十项计数——规范、后端与前端全部实现，自动门禁全绿，真机未验**；提示规则补了阶段守卫；未验前**不得**宣称视频号捕获已修复，见 [docs/17](docs/17-VERIFICATION.md) §3.8 K42）。同日早先（本轮：**视频号捕获「系统代理被其他软件抢占」的检测与手动重新接管——规范先行（纯文档，代码 / 前端 / 扩展未动）**：`CaptureState` 11→14 字段（`proxyLost` / `proxyNotice` / `proxyStats`）+ 新增 `CaptureProxyStats` 十项只计数统计、绑定方法 `CaptureReacquire`、父→子方法 4→5（`set_upstream`）、[06 §7.6] 现场检测（2 秒轮询 / `state` 1 秒超时、**只告知不自动抢**）与重新接管七步、视频号页系统代理卡三态 + 次按钮「重新接管流量」+ 只读代理诊断区、B-724 / T-WX-21~23 / T-UI-15、ADR-005 决策 8、K42（真机 FlClash 抢占现场）；**实现已于同日完成，见本行开头的「本轮续」**。同日早先（本轮：**阶段 5 视频号捕获 + 「导出诊断信息」集成装配完成（代码 + 单测 + 门禁全绿，真机未验）**——装配层接上捕获协调者与诊断导出器（新增 `internal/app/{capture,diagnostics}.go`，`Core` 增 `startedAt`/`adapterSet`/`capture`，`newPlanRunner` 改回 `runnerWiring`）；补齐两处此前**只登记未实现**的绑定：`MediaHealth`（含系统代理三字段 `systemProxyEnabled`/`fetchProxyMode`/`fetchRedirectPolicy`）与 `SitesList`（核对阈值定为 **12 个月**，[14 §12] SA4 已关闭）；补上两个后端缺口：①证据冲突信号——bridge 上报 `current_video_ambiguous` 时父进程写 `lastErrorCode`/`lastErrorMessage` 并**拒绝一切提交**（B-707，界面此前永远只显示「未绑定」）；②导出结果带回 `truncated`/`truncations`（界面此前拿不到截断事实）。另修掉门禁抓到的 A-102 违规：`internal/proxy/upstream_test.go` 夹具里的真实站点域名换成 RFC 2606 保留域（`internal/proxy/` 下三个捕获域名出现次数现为 0）。**未验边界见 [docs/17](docs/17-VERIFICATION.md) §3.8 K39–K41**（真机 M2–M9、真实 WinHTTP 从未执行、便携包/zip 不含 `liudi-capture.exe`）；**M5 视频号高清仍未通过**（W12 无定论，原画 feature-gate 默认关闭）。同日早先（本轮：**文档漂移清理（纯文档，无代码改动）**——修正三处会误导下一个窗口的过期事实：`docs/handover.md` 的 git 状态/门禁计数/下一步、`CONTEXT.md` §2 的 git 行、代码与适配器计数、K36 待办行的「本机无 Go」；核对确认两项**不是**缺口：`/api/source` 已随 K37 整体删除、弹窗 0 候选已有空态「暂未发现媒体」；并写明 **K36 不是纯代码小修**（`docs/05 §4.1`/B-304 只允许同源、A-118 禁止适配器影响下载路径，两个候选修法都需先改规范与契约）。前一轮 2026-12-10（本轮：**用户硬性要求第 3 条「下载完成后系统通知」落地**——Windows 原生 toast（AUMID `LiudiDownloader.Desktop`，库 `git.sr.ht/~jackmordaunt/go-toast/v2 v2.0.3`，Unlicense OR MIT）；B-810~B-812 已实现，改动与验证见 §2 补13 与 [17 §3.8](docs/17-VERIFICATION.md) K38。同日早先：**产品范围收敛为下载与 Eagle 导入**——`/api/plan/import` 为补导入口（`handlePlanImport` → `Service.RetryEagleImport`）；记录见 §2 补12。同日早先：**本机拉取 12-09 远端并构建替换本地安装**——`git pull`（a66d038→2958ff8）后 go1.27.1 + wails v2.16.0 构建成功（`build/bin/留底下载器.exe`，18,816,512 B）；替换 `%LOCALAPPDATA%\Programs\LiudiDownloader` 的 exe + extension + adapters，启动 `/health` → ok、eagleAvailable/mediaToolsReady 均 true；构建时发现远端 2958ff8 漏改 `TestLoad_RealAdapters`（douyin hooks 4→6、tab/feed 不再下标 1），已修，见 §2 补11。**替换后需在 `chrome://extensions` 重载扩展**；抖音直链 `download_redirect_cross_origin`（K36）仍未修）。同日早先 2026-12-09：**抖音下载链路第一性修复**——精选页一页捕获 14 条候选、弹窗 10 张卡只有 1 张能下：①`ignoreUnboundStream` 声明了但 `background.js` 仍把无身份裸流全量上报；②`partitionGroups` 的 `catalogItem !== true` 门槛让"同视频直链卡 + 占位卡"永远折不掉；③页面占位提交 `mediaKind` 为空、且从不带 Cookie。4 处修复：裸流按站点声明直接丢弃、`partitionGroups` 改按内容 ID 去重（同 ID 才折）、页面计划显式 `mediaKind:"page"` + `chrome.cookies.getAll` 取当前 Cookie 走 `runtimeHeaders`、`resolveMediaKind` 对 `page` 豁免浏览器下载模式；见 §3.8 K35；同轮续（K36）：补 `module/feed` hook 声明 + hook 响应上限 1→8 MiB + `urlPattern` 放宽后，`module/feed` 解析生效（60 条候选 / 58 条直链 / 28~31 个视频 ID），但直链下载撞 `download_redirect_cross_origin`（`*.douyinvod.com` 子域 302 被 `sameHostRedirectOnly` 拒绝），修它需改 Go 并编译（本机无 Go）。**验证**：新增 `tests/js/test_page_placeholder_contract.js`，扩展 28 个测试文件 0 失败；真实采集离线回放 line0/1 `visible 10→9 / hiddenResolver 0→1`（折掉与直链同 ID 的重复占位），直链双轨组原样保留。**未验边界**：裸流拦截、Cookie 实效、`mediaKind=page` 落库、`resolveMediaKind` 的 Go 改动（本机无 Go 工具链）均待运行时/编译复核；同日早先：**关闭/退出链路第一性修复 + 托盘交互重定**——①托盘左键直接显示主窗口、右键菜单只留「退出」；②退出卡住根治：`Core.Quit()` 先置 `quitting` 标志、`beforeClose` 放行，不再被「关闭即隐藏」吞掉 `runtime.Quit`（Wails v2.16 的 `Quit` 在 `OnBeforeClose` 返回 true 时直接 return）；③顶栏关闭键 hover 改用已定义的 `err` token（原 `danger-soft` 不存在，Tailwind 不生成）；消息级真机实测：WM_CLOSE→窗口隐藏且进程存活、托盘 WM_LBUTTONUP→窗口重现、菜单「退出」→进程 exit 0（<1s）；`go test` 全绿、前端 153 tests 全绿、扩展 27 文件全 PASS）；2026-12-06（本轮续：**发布 2.0.0 正式版**——GitHub Release [`v2.0.0`](https://github.com/Ly233ly/download_video_new/releases/tag/v2.0.0) 三个资产，见 §2 补10；同日：**安装器换 Inno Setup 6（方案 B）**——见 §2 补9；2026-12-05（保留）：**`--removedata` 本质修复**——火绒行为监控把卸载器的「重命名自身 exe」判为 `ADV:Trojan/SelfRemove.BA`（自删除木马），致卸载 exit -1、数据目录残留；移除 `detachSelf`/`scheduleDelete`，`--removedata` 只清空数据目录内容、保留轻量卸载器本体（约 3.2 MB）与目录本身，真机两轮（无进程/运行中）exit 0、只剩 `uninstall.exe`、火绒日志零新增（K31）；同日早先内容：①弹窗顶栏改**自绘标题栏**——`main.go` 开 `Frameless: true`，`TopBar.tsx` 内置置顶/最小化/最大化·还原/关闭四个窗口键（`--wails-draggable` 拖拽区 + `no-drag` 按钮区、双击最大化），系统标题栏不再出现；②抖音精选弹层：结构化 meta 通道加证据门槛（无 `og:video` 且无时长时不产占位候选）、新增 `selectAuthorHandle`（从容器文本行首 `@作者 · 日期` 取昵称）与容器标题回退，适配器补 `[class*="modalPlayer"]`/`[class*="slider-video"]` 容器；③开发者采集新增 `domIndex`（全部 `data-e2e`）、每个 `<video>` 的祖先链/容器文本/附近图片、`bodyHtml`（整页截断在 `<head>` 时仍能拿到播放器结构），并用 `environment.captureBuild` 标记采集代码版本；④抖音精选改**信息流列表模式**——适配器新增 `capture.catalog` / `catalogContainer` / `ignoreUnboundStream`（`Capture.Catalog` + `validateCatalog`，A-119），采集侧逐卡上报、绕过 `primarySelection` 过滤，滚动/切换视频持续新增候选；⑤修**详情页回退**——`catalog` 是页面形态而非站点属性，容器内没有播放器时（`/video/<id>`）自动 `catalogEffective=false` 回到主播放器语义（否则"正在看的视频"整条丢失），并由 `applyTabLocationChange` 在 pathname 变化时清空旧页候选（同列表切 `?modal_id=` 仍累积）；⑥修**封面只在首屏出现**——`containerArtwork` 的尺寸过滤把懒加载封面（`src` 空、真实地址在 `data-src`/`srcset`、`naturalWidth=0`）全部丢掉，改为"已解码尺寸 / 布局尺寸 / 懒加载属性"三者择一，并在容器无大图时向父节点再找一层；⑦抖音精选信息流卡片封面/标题：真机仍占位，根因定位为 `absoluteImageUrl("")` 把空封面退化成页面地址（弹窗 `<img src=页面地址>` 加载失败），已修，**2026-12-05 20:56 真机 PASS**（9 帖封面/标题正确，见 [docs/17](docs/17-VERIFICATION.md) §3.8 K27）；本轮已清理调试采集/日志/临时缓存 ⑧**软件图标换成用户提供的蓝色下箭头**（`build/appicon.png` + 重新生成 `build/windows/icon.ico`，7 档 16–256）；⑨设置页新增**开机自启**（写 HKCU 的 Run 键，不落库；失败返回 `autostart_unavailable`），真机读写往返 PASS；⑩ 顶栏 Eagle 状态改读**真实健康探测**（新增 `frontend/src/stores/health.ts`，三态：已连接/未连接·下载可用/正在检测；启动、窗口重新聚焦、页面可见性恢复与点击 pill 时各读一次，不轮询），修掉「Eagle 开着也显示未连接」；⑪ 打出 **2.0.0 免安装发布包**（`dist/release/留底下载器-2.0.0-win-x64/` + 同名 zip 135.5 MB，含 exe、media-tools、adapters、extension、licenses、LICENSE、SOURCE.txt、SHA256SUMS、使用说明与发布说明；发布目录启动冒烟 `/health` 全 true）；补 `LICENSE` 与 `licenses/`（GPL-3.0 / FFmpeg / yt-dlp / Deno）；⑫ **安装器方案 A 开工并定案**（不依赖 NSIS）：Go 自研 `cmd/setup`（`//go:embed payload.zip`），`tools/Build-Installer.ps1` 打包（三处版本校验 → staging → `manifest.json`/`SHA256SUMS.txt` → `payload.zip` → `LiudiDownloader-Setup-2.0.0.exe`），CLI 契约、覆盖安装=升级、§3.2「保留数据=只保留数据目录」语义写入 [docs/10](docs/10-DISTRIBUTION.md) §9；DryRun 自检 OK（75 个载荷、327.3 MB）

---

## 1. 一句话

把一个 Windows 本机媒体下载与归档工具，从 **Python/Tkinter + C#** 全量重写为 **Go + Wails**。

| 项 | 值 |
| --- | --- |
| **开发目录** | `E:\AIWork\DSH\download_refactor`（唯一）。旧文档里的 `E:\DSH\download_refactor` 是迁移前路径，已不存在 |
| **远程仓库** | <https://github.com/Ly233ly/download_video_new>（`origin`，分支 `main`） |
| **旧项目** | `E:\Users\MSI\Desktop\codex_download`（**只读，永不修改**） |
| **开发方式** | 全 AI 开发，**文档是权威**，实现服从文档 |
| **当前状态** | 阶段 3 完成并部署；**阶段 5（视频号捕获）与「导出诊断信息」已完成代码、单测与门禁，但真机复验未通过**（K39–K43）：新版程序能启动捕获、系统代理=3927、页面已注入（已注入页面 1 / 已插桩脚本 9），**微信 4.2.1.11 的流量却完全不进代理**（连接全 IPv6 直连腾讯），候选恒 0；视频号捕获的「系统代理被抢占」检测与手动重新接管已实现（B-724、`CaptureReacquire`，K42），检测层已通、核心取流仍未打通；扩展↔桌面端链路已打通；点名站点中 **站酷 / B 站 / 新片场 / 抖音 / Vimeo / Behance / Instagram 均已真机出候选并可下载**；弹窗 v2（主从双栏 + 自绘标题栏 + 逐卡上报）已交付；「打开所在文件夹」、Eagle 自动导入/补导已实现并经真机 E2E |

---

## 2. 现在在哪

| 项 | 状态 |
| --- | --- |
| 规范 | **18 份 + 6 个 ADR**（2026-12-13 新增 [ADR-005](docs/adr/ADR-005-wechat-capture.md) 视频号捕获、[ADR-006](docs/adr/ADR-006-diagnostics-export.md) 诊断导出）；站点验证与攻克流程已沉淀为项目级 skill `.dsh/skills/liudi-verification/SKILL.md`；文档治理手册见 `docs/18` |
| 契约编号 | `B-xxx` 120 条 · `P-1xx` 10 条 · `A-1xx` 23 条，**全部有验收覆盖**（`tools/Check-ContractCoverage.ps1` → `RESULT: OK`，回归表 56 行全部带类型列：A 43 · A+M 12 · M 1）。**这是唯一权威值**（2026-12-13 实测，含本轮新增 B-724） |
| 设计稿 | [`design/mockup.html`](design/mockup.html)（桌面端，已定稿）· 弹窗 v2 参考图集 [`design/popup-v2.html`](design/popup-v2.html) + `design/screens/v2-*.png`（六态，600×574@2×）· 尺寸基线 [`design/spec-v2.json`](design/spec-v2.json) · 独立验收工具 [`design/preview/shoot.py`](design/preview/shoot.py)（真实 CSS/JS + chrome 桩 + 夹具，六态几何 124 项 + 行为 59 项） |
| 自检 | 文档：`tools/Check-Docs.ps1`（8 项：断链/孤儿/README 索引/最后更新/重复标题/编号连续/API 一致性/目录结构）与 `tools/Check-All.ps1`（统一门禁入口）；跨文档章节引用全有效、设计稿自检脚本 `exit=0` |
| 文档生命周期 | **AGENTS.md §5 硬规则**：更新优先于新增、替代优先于叠加、删除优先于无意义归档；任务过程文档不永久化；收尾动作见 skill `liudi-verification` §8。阶段 1–3 过程报告（`phase1/2/3-report.md`）已删除，历史查 git |
| 环境 | **Go 1.27.1**（`C:\Users\MSI\go-sdk\go`）· **Wails CLI v2.16.0**（`C:\Users\MSI\go\bin`）· WebView2 Runtime · **`wails build` 实测通过，不需要 C 编译器**（见 §3.4） |
| 代码 | Go **16 个 internal 包**（adapter · api · app · capture · cert · debug · diagnostics · eagle · logging · media · platform · proxy · service · store · ui · wechat，另 `cmd/liudi-capture` 子进程入口）· 前端 **37 个 ts/tsx**（另 18 个测试文件）· **扩展 29 个 JS 测试文件**（2026-12-13 实测计数）；阶段 3 新增 `internal/adapter/`、`internal/media/{manifest,merge,page,route}.go`、扩展 `adapter*` 引擎、`build/gen-site-adapters.ps1`；阶段 5 新增 `internal/{capture,cert,wechat,diagnostics,proxy/upstream*}` 与 `internal/app/{capture,diagnostics}.go`。门禁（2026-12-13 实测）：`go vet ./...`、`go build ./...`、`go test -count=1 ./...` 全绿；`gofmt -l internal` 只剩 **8 个既有 CRLF 文件**（`internal/adapter/{adapter,adapter_test}.go`、`internal/app/{app,tray}.go`、`internal/service/{plans_errors,plans_validate,upload,upload_test}.go`），本轮新增文件一律 LF 且 gofmt 干净；golangci-lint 本轮**未跑** |
| git | 本地仓已建；`main` 与 `origin/main` 同步，HEAD = `d708692`（2026-12-10「下载完成系统通知 + 扩展死代码清理」，K38）；**工作区未提交**——阶段 5 与诊断导出的全部改动按用户要求留在工作区，由用户决定何时提交；`docs/handover.md` **已跟踪**（此前「待提交 / 未跟踪」的说法已过期） |
| 抖音精选（信息流卡片） | **抓取/逐卡上报/滚动累积/封面/标题已验证（2026-12-05 20:56）**；2026-12-09 增补 `web/module/feed` hook 后一屏可达 60 候选、28+ 个视频直链（K36），但**跨源重定向尚未打通**（`download_redirect_cross_origin`，需改 Go）。根因记录见 [docs/17](docs/17-VERIFICATION.md) §3.8 **K27/K36** |

### 已完成的关键事项（不需要重做）

| 事项 | 结果 |
| --- | --- |
| 规范与验收体系 | 四轮审阅修掉结构性矛盾；契约 B/P/A 全部有门禁覆盖；验收阈值全部可机械执行（硬数值 / 相对判据 / 流程判据三分类）。详见 `docs/11`、`docs/13` |
| 上游考古与边界 | `docs/15-UPSTREAM.md`：yt-dlp **已支持抖音**等 934 站点、**不支持视频号**；`ltaoo/wx_channels_download` 只读研究，原画教训见 `docs/06 §6.6` |
| 工具链与构建 | Go 1.27.1 + Wails CLI 就位；`wails build` 无 C 编译器可用；单实例、托盘、SQLite 建库、日志、代理恢复、媒体工具、Service 层全部实测 |
| 前端与 UI | React 19 + Vite 8 + Tailwind v4 + zustand + react-virtual + React Compiler；按 `design/mockup.html` 修正 8 处；主题首帧注入；16 项扩展 UI 问题已修（T11） |
| 下载链路 | 路径判定与降级（`docs/05 §4.0`）、P1/P2/P3 实现、流选择、错误码、B-316 自动路由、P6 浏览器中转、字幕与缓存管理/保留期、设置页 —— 全部落地并测试 |
| 适配器体系 | `adapters/` 声明式 **9** 个适配器目录（behance / bilibili / ccv / douyin / generic / instagram / vimeo / xinpianchang，2026-12-13 实测）+ **wechat-channels（2026-12-13 新增：`surface: "capture"` 桌面端 `builtin`，只服务捕获子系统、不进 `extension/site-adapters.json`，A-123）**；`build/gen-site-adapters.ps1` 生成 `extension/site-adapters.json`（仍 8 条）；新片场 `pageData.request`、抖音 `pageData.hooks` 通道落地 |
| 扩展候选快照通道修复 | 弹窗改走原始快照通道（`candidateSnapshotRequest`/`candidateItemsFromSnapshot`），补门禁 `test_candidate_snapshot_channel.js` |
| 真机第二测/第三测修复 | 封面/标题/站点抓取、Wails 绑定 ctx、扩展载荷兼容、`/api/sites`、`/api/mode`、浏览器模式整型写入——全部修复并复验 |
| 环境修复（2026-11-30） | `GOPROXY` 修正（`goproxy.cn`）、golangci-lint v2.15.0 安装并 0 issues、清理调试残留、接入 CodeGraph v1.6.6 |

### 本轮进展（已提交；HEAD `d708692`，工作区干净）

| 轮次 | 内容 |
| --- | --- |
| 2026-11-30 | ① 验证协议与可观测性（T1–T5）：新增 `docs/17-VERIFICATION.md`，`tools/verify/verify-link.ps1` 入仓并真实 e2e PASS；新错误码 `download_redirect_cross_origin` + 日志 `redirect_policy`/`proxy_mode`；修复 B 站「下载完成后写终态 context 超时 → 计划卡 running/界面卡 90%」。② 新片场扩展支持（T8–T10）：`pageData.jsonScripts` + `pageData.request` 通道。③ 扩展 UI 16 项修复（T11）。④ 用户真机复验 PASS：新片场 1080P 43,928,309 B（h264+aac）。 |
| 2026-12-01 | ① 抖音扩展支持（T12）：`page-hook.js`（MAIN world document_start 拦页面 XHR/fetch）+ `pageData.hooks` + 产品端 `Hooks` 字段。② 采集攻克流程沉淀为项目级 skill `liudi-verification`（Cookie 解密 + Scrapling + 半人工调试采集）。抖音登录态全链路验证：解密 cookie → Scrapling 抓 `aweme detail` → 1080p 直链 → 产品下载完成。 |
| 2026-12-02 | 抖音分轨默认合并（T14）：修复「产物只有单条 HEVC 视频轨、没有声音」。根因：`createDefaultSelection` 同组有音频仍可能走单轨、`qualityScore` 不区分编码、hook 只声明视频轨。修复：同组有音频一律 `tracks` 合并、`codecTier`（同分辨率 avc1 > av01 > hevc）、抖音 hooks 补音频轨（`bit_rate_audio[]`）。验证：真实响应 3 候选 → `tracks`/`merge=true`；17 个 tests/js + Go 11 包全绿；**真机 PASS**（计划 `p_5180a7386b4543a6f670c5cb066de00b`，219,927,039 B，h264 1920×1080 + aac 192 kbps，1269.23 s）。 |

| 2026-12-05 | ① **Behance 两种视频来源打通**：自有视频是 Adobe CCV 播放器（`www-ccv.adobe.io/v1/player/ccv/<ID>/embed` 内联 `ccv$serverData`，含 `m3u8URL`/`mp4URL`），新增 `adapters/ccv` 并移除 behance 的 `allowUnboundStream`（裸分片不再冒充完整视频）；扩展改为**所有帧**上报 `pageData`（Vimeo 内嵌播放器在 iframe 里）。② **清单链路**：相对变体继承主清单 query（Vimeo/CCV 的 `hdnts`/`pathsig` 签名），HLS `#EXT-X-MEDIA:TYPE=AUDIO` 独立音轨合并；下载链路接系统代理（ffmpeg `-http_proxy`）与 DNS 预检代理放行。③ **清晰度选择**：扩展清单模式读主清单真实档位、提交 `qualityLabel`，后端 `selectManifestVariant` 按高度选流。④ 修复「页面声明候选被判成页面占位」而被内容页规则过滤（popup 零候选的真因，`test_declared_media_kind.js` 锁住）。真机：用户实测 Behance 页两种视频均可下；后端 E2E：Vimeo 240p（36 MB，h264+aac 778 s）、CCV 1080p（h264 1920×1080+aac）、扩展采集地址 720p 直接下成功 |
| 2026-12-05 补 | **Vimeo 独立观看页打通**：观看页播放器在顶层用 `<video src="blob:...">` + MSE 直连 DASH，页面无 `window.playerConfig`、无播放器 iframe（只剩 `player.vimeo.com/static/proxy.html` 通信桥），pageData 永远取不到数据。修复：`pageData.request` 增加声明式 `html`/`scriptMarkers`/`credentials` 三个字段与内建 `{videoId}` 占位；观看页无内联数据时扩展后台（`<all_urls>` 权限、不受页面 CORS 限制）代发 `GET https://player.vimeo.com/video/<id>`（`credentials:"include"`），从 HTML 里按 `playerConfig` 标记抽内联 JSON，再按 `request.streams` 产出 HLS 候选。后端用同一播放器页清单验证 1080p：`p_4a0dc877d0a03a428a6c305eb466f13a` completed，h264 1920×1080 778.53 s + aac 778.58 s；**用户真机实测通过**（重载扩展后 Vimeo 观看页出多档清单候选、可下载） |
| 2026-12-05 补2 | **弹窗 v2 交付后用户四条反馈的修复**：① IG **帖子页/弹窗**抓不到当前帖——帖子页是 SSR，数据只在首屏 HTML 的 `<script type="application/json" data-sjs>`（`adp_PolarisPostRootQueryRelayPreloader_*` → `xdt_api__v1__media__shortcode__web_info.items[]`），`pageData.hooks` 看不到、`pageData.request` 又受 1 MiB 上限；改法：`adapters/instagram` 增加 `pageData.request`（`html: true` + `scriptMarkers` + `credentials: "include"` + `{videoId}` + 标记键前缀路径 + `titleTemplate`），扩展新增 `request.titleTemplate`、后台 HTML 模式上限 3 MiB（`PAGE_API_HTML_BYTE_LIMIT`），Go 侧同步校验；夹具 `fixtures/post-page.html` + `test_adapter_instagram.js` F 段。② 设置浮层改 `height:auto`（贴合内容、超长才滚动），遮罩空白处可关闭（旧代码判断的是改名前的 `#bridgePanel-settings`）。③ 「技术信息」块只在有字幕轨时渲染，复制链接移到文件名标签右侧。验收：六态 124 几何 + 59 行为 PASS、27 扩展测试、`go test ./internal/...` 全绿 |
| 2026-12-05 补3 | **抖音精选信息流逐卡上报 + 卡片封面/标题收口**：① `capture.catalog`/`catalogContainer`（A-119）让列表页每张卡成为独立候选，详情页容器为空时回退主播放器；② SPA 换页按 pathname 清空旧页候选；③ 封面根因 `absoluteImageUrl("")` 把空值退化成页面地址（`new URL('', location.href)`）→ 改为挡空值并排除 `location.href`；④ 半成品候选压住不发、补到封面后 `update: true` 补发。真机 2026-12-05 20:56 **PASS**（9 帖封面/标题正确）。K27 |
| 2026-12-05 补4 | **图标与开机自启**：① `build/appicon.png` 换成用户给的蓝色下箭头（1024×1024），用 7 档（16/24/32/48/64/128/256）重新生成 `build/windows/icon.ico`（`main.go` 里 `//go:embed` 用它做窗口/任务栏图标）；② 设置页新增「启动 · 开机自启」（开启/关闭）：`internal/platform/autostart_{windows,other}.go` 读写 HKCU 的 Run 键，`SettingsView.autostart` 是**现场查询的系统状态**（不落 `settings` 表），`SettingsPatch.autostart` 只写注册表；失败返回新码 `autostart_unavailable` 且同一补丁的其他键也不写。验证：真机 `TestAutostartRegistryRoundTrip`（`LIUDI_AUTOSTART_E2E=1`）PASS、服务层 3 个用例、前端 145 tests（含 2 个开机自启用例） |
| 2026-12-05 补5 | **顶栏 Eagle 状态写死「未连接」**（用户实测：Eagle 在跑、`/health` 的 `eagleAvailable:true`，界面仍是未连接）：根因是 `frontend/src/app/TopBar.tsx` 的 pill 为硬编码文案，从未读 `AppStatus`。新增 `frontend/src/stores/health.ts`（三态 + 读失败保留上一轮结论），pill 改读真实状态并支持点击重探；`docs/09` 连接状态行、`docs/17` K28 同步。验证：tsc 干净、`stores/health.test.ts` 3 例、真机绿点「Eagle 已连接」。 |
| 2026-12-05 补6 | **2.0.0 绿色版发布包**：`wails build -clean -trimpath -ldflags "-s -w"` 产出 exe；`dist/release/留底下载器-2.0.0-win-x64/` 含 exe + media-tools + adapters + extension + licenses + LICENSE + 使用说明 + SOURCE.txt + RELEASE-NOTES + SHA256SUMS（75 个文件、327.3 MB），压成 zip 135.5 MB 并给 sha256；发布目录直接启动冒烟：`/health` → `eagleAvailable:true`、`mediaToolsReady:true`。**未做**（当时）：单文件安装器、代码签名、exe 版本资源（Wails 本次未注入，程序内版本仍为 2.0.0）。**2026-12-05 晚更新**：单文件安装器已按方案 A 落地（Go 自研 `cmd/setup`，不依赖 NSIS），见 [docs/10](docs/10-DISTRIBUTION.md) §9；代码签名与 exe 版本资源仍缺。 |
| 2026-12-05 补7 | **安装器方案 A 落地 + 两个用户可见 bug**：①`internal/setup`（解包校验/归属标记/停进程/注册表快照与回滚/COM 快捷方式/升级换目录/卸载保留数据）与 `cmd/setup`（单文件内嵌 payload、MessageBox+SHBrowseForFolder+IProgressDialog 向导、`/S /dir= /nolaunch --uninstall --test-*`）；②关闭键失效——`window.runtime.WindowClose` 在当前 Wails 不存在，改走 `WindowHide`（K29）；③自定义目录静默卸载失败——`opts.Dir` 为空时改读注册表/自身目录（K30）；④卸载项落到 Windows 标准 `Uninstall` 键、`/dir=` 已安装时以注册表为准；⑤参数错误不再弹模态框（只写 stderr + 非零退出）。验证：`internal/setup` 31 测试、`TopBar.test.tsx` 3 例、`Check-All` 待重跑（详见 [17 §3.8](docs/17-VERIFICATION.md) K29/K30 与 [10 §9](docs/10-DISTRIBUTION.md)） |
| 2026-12-05 补8 | **`--removedata` 卸载失败的本质修复（火绒自删除误报）**：真机实验复现 `uninstall.exe --uninstall --removedata --quiet` → exit -1、安装目录删了但数据目录原样残留；同一时刻火绒弹「发现风险 / `ADV:Trojan/SelfRemove.BA`」。读火绒 `log.db`（`HrLogV3_60` 表）确认 4 条 behavior 记录的触发行为都是 **`detachSelf` 把运行中的卸载器 exe 重命名到 `%TEMP%`**——行为规则而非静态特征。修法：删除 `detachSelf`/`scheduleDelete`（及 `cleanup_windows.go`），`--removedata` 改为 `wipeDataDirKeep`：跳过自身 exe、清空其余内容，`DataRetained` 记录保留条目，`DataKept` 仅 >1 时为 true；卸载器仍常驻数据目录但绝不碰自身。验证：真机两轮（无进程 / 客户端运行中）均 exit 0、`dataRetained:1`、安装目录与注册表清空、数据目录只剩 `uninstall.exe`；两轮后火绒日志 `behavior` 仍为修复前 4 条、无新增。单测 +1，`go test ./...`/gofmt/vet/build 全绿。K31 |
| 2026-12-06 补9 | **安装器换 Inno Setup 6（方案 B）**：用户嫌 Go 自研 MessageBox 向导「太垃圾」，要「正常装软件的安装器」（参考 Arduino MSI）。定案 B 并删旧：`cmd/setup`、`cmd/uninstall`、`internal/setup` 全删（备份 `%TEMP%\dsh-bak\go-installer-20261206-0004`，25 文件）；装 Inno Setup 6.7.4（标准路径 ISCC）、下官方简中语言包 `installer/ChineseSimplified.isl`；`installer/setup.iss`（AppId 固定、`PrivilegesRequiredOverridesAllowed=dialog` 恢复「仅为我/所有用户」第一个界面、`AppVersion={#AppVersion}`、modern wizard、CloseApplications、快捷方式/桌面图标任务、旧版迁移调 `%LOCALAPPDATA%\LiudiDownloader\uninstall.exe --uninstall --quiet`、`/S /dir= /nolaunch /noshortcut /REMOVEDATA` 参数层）与 `tools/Build-Installer.ps1`（wails 构建 → 适配器校验 → staging → ISCC → sha256 校验）重写。产物 `dist/release/LiudiDownloader-Setup-2.0.0.exe` 101.8 MB sha256 `c4607f9d…`（dialog 版，首个界面为「选择安装模式」）；installer-dev 真机矩阵全过、verify-inno 独立验证**全矩阵 PASS**（0 阻断，火绒日志零新增；唯一待人工一次：「所有用户安装」的 UAC 安全桌面）；[docs/10](docs/10-DISTRIBUTION.md) §9 整节重写、[docs/17](docs/17-VERIFICATION.md) K32、docs/01/02/11/12/13/15 与使用说明同步。**未做**：代码签名（V5）、exe 版本资源（R5）、干净机器静默首装需显式 `/CURRENTUSER`/`/ALLUSERS`。 |
| 2026-12-06 补10 | **发布 2.0.0 正式版**：GitHub Release [`v2.0.0`](https://github.com/Ly233ly/download_video_new/releases/tag/v2.0.0) 上传三个资产——`LiudiDownloader-Setup-2.0.0.exe`（Inno 安装器，106,752,906 B，sha256 `c4607f9d…`）、`LiudiDownloader-2.0.0-win-x64.zip`（绿色包，141,361,321 B，sha256 `947530d4…`）、`SHA256SUMS-2.0.0.txt`；tag `v2.0.0` 移到发布提交 `05d3892` 并推送，`main` 已 push。绿色包重建时修正了旧 zip 的中文文件名编码（旧包解压后中文目录名乱码），并更新 exe / 使用说明 / RELEASE-NOTES / SOURCE.txt（对应提交 `05d3892`）。发布规范见 [docs/10](docs/10-DISTRIBUTION.md) §4。 |
| 2026-12-10 补11 | **本机拉取 12-09 远端并构建替换本地安装**：`git pull`（a66d038→2958ff8）后 go1.27.1 + wails v2.16.0 构建成功（`build/bin/留底下载器.exe`，18,816,512 B）；旧安装内容备份到 `%TEMP%\dsh-bak\install-backup-20261210-0005`，替换 `%LOCALAPPDATA%\Programs\LiudiDownloader` 的 exe + extension + adapters，启动 `/health` → ok、eagleAvailable/mediaToolsReady 均 true、version 2.0.0。构建时发现远端 2958ff8 漏改 `TestLoad_RealAdapters`（douyin hooks 已 4→6、tab/feed 不再下标 1），已修为按 URLPattern 查找，详见 [docs/17](docs/17-VERIFICATION.md) K36。**待用户操作**：替换后需在 `chrome://extensions` 重载「留底下载器」扩展，扩展侧修复才生效；抖音直链 `download_redirect_cross_origin`（K36）仍未修。验证：Go 全量 + 扩展 28 + 前端 153 全绿；`Check-All` 仅 gofmt 报 CRLF（既有环境现象，`core.autocrlf=true`）。 |
| 2026-12-10 补12 | 产品范围收敛为下载与 Eagle 导入；改动与验证见 [17 §3.8](docs/17-VERIFICATION.md) K37。 |
| 2026-12-10 补13 | **下载完成系统通知落地（用户硬性要求第 3 条，此前完全未实现）**：平台层新增 `internal/platform/notify.go` + `notify_windows.go` + `notify_other.go`（`Notify(title, message, folder string) error`，Windows 原生 toast，AUMID `LiudiDownloader.Desktop`，点击用 `file://` URI 由 Windows 直接打开文件夹）；业务层新增 `internal/service/plans_notify.go`（`Deps.Notifier`、2 秒合并窗口、只在写库成功后入队、退出不弹、失败只记 `slog.Warn`）；装配层 `internal/app/app.go` 注入 `platform.Notify`，并删除两处死代码（原 `tray.notify`、`Core.NotifyPlanTerminal`）；依赖 `go-toast/v2 v2.0.3`（Unlicense OR MIT）由 indirect 提为直接依赖，未新增其它第三方库。另清理扩展死代码 `patchSidebarSelection`（连同其测试，共 60 行），批量选择行为不变。验证：Go 全量绿（12 包）、platform 20 个顶层用例 + 6 个子测试全 PASS / 2 个 SKIP、真机门控 `TestNotifyE2E` PASS、service 新增 11 例全 PASS（包内 152 个顶层用例 + 85 个子测试 0 失败）、扩展 28 个测试文件全 exit 0。**未验边界**：toast 真机可见性与点击打开文件夹需用户目视确认（详见 [17 §3.8](docs/17-VERIFICATION.md) K38）。 |
| 2026-12-10 补14 | **本机部署（本轮构建替换本地安装）**：`build/bin/留底下载器.exe`（18,882,048 B，sha256 `4FF14C6B…9FFAE`）覆盖 `%LOCALAPPDATA%\Programs\LiudiDownloader` 的 exe，仓库 `extension/` 整目录覆盖安装目录（25 个文件哈希全部一致，唯一差异是删掉死代码的 `js/eagle-bridge-ui-logic.js`）；旧安装的 exe + extension + adapters 备份在 `%TEMP%\dsh-bak\install-backup-20261210-1157`；启动后 `/health` → ok、version 2.0.0、eagleAvailable / mediaToolsReady 均 true。另把 `HKCU\SOFTWARE\Classes\AppUserModelId\LiudiDownloader.Desktop` 的 `IconUri` 从已删除的测试二进制改回安装目录 exe（`DisplayName` 保持「留底下载器」）。**待用户目视确认**：toast 可见性与点击打开文件夹；扩展侧只删了死代码，不重载也不影响行为。 |
| 2026-12-13 补15 | **文档漂移清理（纯文档，无代码改动）**：①`docs/handover.md` 的 git 状态（「100+ 脏改动未提交」「本地领先若干提交」）、门禁计数（扩展 17 个文件 / vitest 142）与 §10 下一步更新为现状；②本文件 §2 的 git 行改为「与 `origin/main` 同步、HEAD `d708692`、`handover.md` 已跟踪」，代码计数改为实测值，本节标题去掉「工作区未提交」；③§3.1 的 K36 行删除「本机无 Go」错误前提，并写明两个候选修法都需先改规范/契约。核对确认两项**不是**缺口：`/api/source` 已随 K37（移除 IDM 集成）整体删除；弹窗 0 候选已有空态「暂未发现媒体」（`extension/js/eagle-bridge-ui.js` 的 `renderCandidateEmpty`）。④适配器计数同步为 8（`adapters/` 现有 8 个目录；本文件「六站点」「count=6」与 `docs/handover.md` 的 `count=6` / `6 adapters` 一并更新）。验证：`tools/Run-Finish-Task.ps1` → 文档卫生 `RESULT: OK`（1 条既有 WARN：`tools/Build-Installer.ps1` 命名）、markdownlint 0 issues、契约覆盖/品牌版本/适配器生成物（8 adapters）/前端 153 tests/扩展 28 个测试文件全绿；**唯一 FAIL 是 `gofmt`**——8 个 Go 文件行尾为 CRLF（`core.autocrlf=true` 的既有环境现象，见 §2 补11），与本次纯文档改动无关，**未处理** |
| 2026-12-13 补16 | **视频号捕获「系统代理被其他软件抢占」的规范补齐（纯文档；`internal/`、`frontend/`、`adapters/`、`tests/`、`build/`、`tools/` 一律未动）**：真机现场是捕获启动写入端点后被 FlClash 改回它自己的端点、界面仍显示「已应用」（K42）。本轮只写规范：①[04 §3.3.6] `CaptureState` 11→14（`proxyLost` / `proxyNotice` / `proxyStats`）+ 新增 §3.3.6.1 十项统计、§3.2 绑定 `CaptureReacquire`、§3.3.9 捕获分组补两项、§5.2 父→子 4→5（`set_upstream`）与 §5.3 的 `state` 结果；②[06 §7.6] 归属判据 + 逐字告知文案 + 检测时机（每次取视图现读、运行期 2 秒轮询、`state` 1 秒超时且超时不视为崩溃、推送去重）+ 重新接管七步 + 停止归属（把抢占者设置原样还回），§7.5 子进程边界句同步；③[09 §3.2] 系统代理卡三态 + 「重新接管流量」次按钮 + 数据驱动提示 + 只读「代理诊断」区，§3.5 的 `capture` 分组补 `proxyLost` / `proxyStats`；④B-724 与 T-WX-21~23、T-UI-15；⑤[12 §4.6] 允许项与 §5.2 的 T7；⑥ADR-005 决策 8（检测 + 手动重新接管、不自动抢）与替代方案两行。验证：`tools/Check-Docs.ps1` → `RESULT: OK`、`tools/Check-ContractCoverage.ps1` → `RESULT: OK`（B 120 条、回归表 56 行）、markdownlint 0 issues；代码门禁**未跑**（本轮无代码改动）。**未验边界**：K42 的五项待验；**不得**宣称视频号捕获或 M5 已修复 |
| 2026-12-13 补17 | **视频号捕获「代理被抢占」的检测 + 手动重新接管 + 代理十项计数——规范、后端、前端全部实现（自动门禁全绿，真机未验）**：①子进程 `internal/wechat`：新增 `set_upstream`（上游热替换，原子指针、只影响替换后新建的连接）、`ProxyStats` 十项只计数统计、`state.result.proxyStats`；②父进程 `internal/capture`：`State` 增 `proxyLost` / `proxyNotice` / `proxyStats`（14 字段）、`snapshot()` **每次现读注册表**判归属、运行期 2 秒轮询（`state` 1 秒超时、超时只跳过本轮、不视为崩溃）、推送按内容去重、`Reacquire` 七步（未运行 `capture_bad_request`、已归属幂等、上游不可解析时**不改任何东西**、凭据 `original` 记成抢占者的值、停止时原样还回 B-719）；③`internal/service` + `internal/ui` 的 `CaptureReacquire`（无入参）、`internal/diagnostics` 导出投影（十项整数，对地址/路径零命中）；④前端（`bindings` / `lib/wechat` / `stores/wechat` / `pages/WechatPage`）：现场三态、仅 `proxyLost` 出现的次按钮「重新接管流量」、只读代理诊断区、带**阶段守卫**的数据驱动提示（仅 `waiting_wechat` / `capturing` 显示）。**真机未验**（K42 五项待验），**不得**宣称视频号捕获或 M5 已修复 |

| 2026-12-14 补18 | **视频号捕获真机复验受阻（未解决，先记录）**：2026-12-13 22:32 新构建真机，捕获能启动、系统代理=3927、页面已注入（统计：已处理 17 / TLS 已解析 13 / 识别脚本投递 1 / 已注入页面 1 / 已插桩脚本 9），但微信 4.2.1.11 的连接全是 IPv6 直连腾讯、无一条进 3927，候选恒 0；系统代理在捕获期间被外部反复改写（FlClash 未运行）。按参考项目 issue #604 把两份 `engineConfig.json` 的 `featureSwitch.handleFinder` 改为 `false`（备份 `%TEMP%\dsh-bak\engineConfig-*-20261213-224016.json`）并重启微信，配置未被覆盖；但旧实验顺序反了（先重启微信、后开捕获），新顺序未验证。另查清参考项目已实现 LiteApp 注入（`liteapp.go` 687 行 + `runtime.js` 366 行：拦 `res.wx.qq.com` 的 libpag 脚本、bootstrap 走 `/__assets/wxchannels/liteapp/`），是下一备选方案。白屏原因未定论（`decodeBody` 只解 gzip/deflate、`InstrumentJS` 字节级改写两个待查点）。本轮只记文档、未改代码；详见 [17 §3.8 K43](docs/17-VERIFICATION.md) 与 [handover §11.8](docs/handover.md)。 |

---

## 3. 下一步做什么

### 3.1 待办（按优先顺序）

| 优先 | 事项 | 为什么是这个位置 |
| --- | --- | --- |
| **0** | **视频号捕获：微信流量完全不进代理**（K43）：微信 4.2.1.11 的 LiteApp 流量完全不进系统代理（连接全为 IPv6 直连腾讯），候选恒 0；`featureSwitch.handleFinder=false` 已改但「先开捕获、再开视频号」顺序未验；若顺序无效则按参考项目 `liteapp.go`/`runtime.js` 补 LiteApp 注入 | 用户核心功能「视频号捕获」在真机上完全不可用；K42 的检测/接管只是信息层，不能解决取流 |
| **1** | **抖音 CDN 跨源重定向**（K36）：`sameHostRedirectOnly` 拒绝 `v11-weba.douyinvod.com → v26-web.douyinvod.com` 的 302；**本机 Go 可用**（go1.27.1 + wails v2.16.0，2026-12-13 实测），但**不是纯代码小修**：[05 §4.1](docs/05-DOWNLOAD.md) 与 B-304 规定「只允许同源跟随（scheme + host + port 全等）」，A-118 又禁止适配器影响下载路径——因此「同注册域子域放行」要先改规范与契约，「适配器声明可跳转主机白名单」要先改 A-118，**两者都需用户裁决** | 2026-12-09 三处扩展修复生效后，这是抖音详情页/精选页下载的唯一剩余阻断 |
| **2** | **P6 浏览器下载模式真机验证 + Instagram 扩展侧补验**（先读 [`docs/handover.md`](docs/handover.md) §4.4 与 §10）：P6 真机路径（打开浏览器下载模式 → 弹窗点下载 → 上传 → 合并）与 Instagram 扩展候选未经真机（其后端 DASH 双轨合并已 E2E 通过）。真机验证需用户配合（Chrome 154 禁止命令行加载扩展） | P6 已实现并部署（`/api/upload` 三种方法 + 通用 `openMedia` Range 修复）；之后按反馈决定：弹窗皮肤剩余项 |
| **3** | 阶段 1 门禁遗留（**已按用户要求暂缓**） | `PF-A4` 冷启动 n ≥ 20 · `PF-A3`/`T-STB-05` 的 10 分钟稳定段（内存按私有工作集、句柄分两类）；结果写入当时的 `phase1-report.md`（已按文档生命周期删除，查 git 历史）；`V4` 杀软验证留到阶段 7 |
| **4** | 阶段 0.5 剩余项 | `B-3`~`B-8` 六项未测 + 空闲采样时长不足；不阻塞阶段 1 |
| **5** | 阶段 2.5 浏览器下载模式 | 解决用户最初提的 YouTube 链接问题（`04 I6`、`07 E8` 等协议项仍未解决） |
| **6** | **阶段 8 应用内更新**：必须复用 Setup 的 `/S /dir=<原目录> /nolaunch` 契约（[docs/10](docs/10-DISTRIBUTION.md) §9.2，**不得随意改**） | 安装器已换 Inno Setup 6（方案 B，见 [docs/10](docs/10-DISTRIBUTION.md) §9）：更新链路＝「下载 Setup → 校验来源/大小/SHA-256 → `/S /dir=<原目录> /nolaunch` 静默升级」；依赖 0/非 0 退出码与固定安装器文件名规则；干净机器首次静默安装需带 `/CURRENTUSER`（或 `/ALLUSERS`） |

阶段划分、门禁、待确认项总清单在 [`docs/13-ROADMAP.md`](docs/13-ROADMAP.md)。

### 3.2 待办 A：阶段 0.5 基线（已部分完成，缺口在 `docs/baseline.md` §3）

被测对象是官方 1.6.3 冻结发行版（后端 SHA-256 与官方验证页一致）。`B-1` 冷启动 p50 **1136.3 ms**、`B-2` 空闲 CPU 0.06 % / 64 MB / 444 句柄；`B-3`~`B-8` 未测（原因见 baseline §3）。两个口径缺口：空闲采样仅 2 分钟、部分项需人工/真实流量。

### 3.3 待办 C：视频号高清（M5）

**已知未解决，可能是外部阻塞。** 证据：yt-dlp 不支持视频号（941 个提取器无 wechat/weixin/channels/finder/sph，[15 §4.2](docs/15-UPSTREAM.md)）；真实抓包 `spec[]` 六档全是 720 级或更低（[06 §6.6](docs/06-WECHAT.md)）；平行项目 `ltaoo/wx_channels_download` 的"原画"是合成且源码注释显示被禁用；旧实现实测选"原视频"仍是 720p。

**结论**：已固化三条硬要求（禁止声明式原画档位、必须实测、字节数与分辨率双重比对）。可选验证：实跑 `ltaoo/wx_channels_download`——下不出即确认外部阻塞。

### 3.4 本机环境基线（换机器要复核）

> 所有者机器（`PC-20250918XZTS`）状态，2026-10-02 建立、2026-11-30 复核更新；`GOPROXY`/`golangci-lint`/`CodeGraph` 三行是 11-30 变动，最后三行是跨机器通用注意点。

| 事实 | 影响 |
| --- | --- |
| **Windows 11 23H2**，账户 `MSI` 在 Administrators 组内，但会话默认 UAC 过滤令牌 | 需要管理员时 `Start-Process powershell.exe -Verb RunAs`（实测可用、无弹窗） |
| **Go 1.27.1** 在 `C:\Users\MSI\go-sdk\go`（ZIP 免管理员）；`GOROOT`/`GOPATH`/用户 `Path` 已持久化 | 新 shell 才生效；当前会话内需手动前置 `Path` |
| **Wails CLI v2.16.0** 在 `C:\Users\MSI\go\bin\wails.exe` | 随 `GOPATH` 走 |
| **WebView2 Runtime 已装**（154.x） | Wails 运行时前置满足，安装器不必承担部署 |
| **`GOPROXY` 已修正**：生效值 `https://goproxy.cn,direct` | 不要再给 User/Machine 级设 `GOPROXY`（`go env -w` 会被 OS 变量压制）；换机器先 `go env GOPROXY` 确认 |
| **`golangci-lint` v2.15.0**（`C:\Users\MSI\go\bin`） | `build/check-go.ps1` 第 1 项真跑；配置按 v2 语法（`version: "2"` + `default: none`） |
| **CodeGraph v1.6.6**（`%LOCALAPPDATA%\codegraph\current`） | MCP 配置在 `~/.dsh/cordis.patch.yml`：command 必须写绝对 `node.exe` + `lib\dist\bin\codegraph.js`（PATH 不刷新会 disconnected）；改完代码 `codegraph sync`，别只依赖 watcher |
| **Python 3.15.2 + Scrapling 0.5.2**（`%LOCALAPPDATA%\Programs\Python\Python315`） | 登录态/反爬站点浏览器侧测试；Chrome v20/ABE Cookie 解密已验证（flag 0x03/0x04）；流程见 skill `liudi-verification`。pip/Scrapling 走代理需显式 `HTTPS_PROXY` |
| **Go 官方 MSI 无提权装不上**（Error 1925） | 不要重试 MSI；用官方 ZIP + 核对 SHA-256 |
| **没有 `pwsh`（PowerShell 7）**，只有 Windows PowerShell 5.1 | 提权用 `powershell.exe`；`pwsh` 会报找不到文件 |
| **没有 C 编译器但构建不受影响**：`wails build` 实测成功（WebView2Loader 纯 Go） | 不要为 Wails 装 MinGW；SQLite 用纯 Go `modernc.org/sqlite` |
| GPU 有 3 个虚拟适配器（MuMu/ToDesk/GameViewer）+ NVIDIA 3090 + Intel UHD | 做帧率实测量时确认渲染落在哪个适配器 |
| **git push 直连 GitHub 超时**：代理 `127.0.0.1:7890`，git 不读系统代理 | 已配 `http.https://github.com.proxy`；推送失败先确认 FlClash 在运行 |

### 3.5 真机安装与首测（怎么重做一次）

> 程序目录与数据目录分开：程序 `%LOCALAPPDATA%\Programs\LiudiDownloader`，数据与日志 `%LOCALAPPDATA%\LiudiDownloader`。

| 步 | 做什么 | 判据 |
| --- | --- | --- |
| 1 | 仓库根 `wails build`（`$env:Path` 含 Go 与 wails.exe） | `build/bin/留底下载器.exe`（18.6 MB 量级） |
| 2 | 组装安装目录：exe + `media-tools/`（7 文件约 308 MB）+ `adapters/` + `extension/` + `dist/使用说明.txt` | 合计约 326 MB |
| 3 | 杀旧进程再启动（进程名中文：`Get-Process \| Where-Object { $_.ProcessName -like '*留底*' }`） | 日志依次 `restore_checked outcome=no_file` → `tools_ready` → `站点适配器已就绪 count=8` → `本地 API 已监听 addr=127.0.0.1:47652` → `bootstrapped` → `ui_attached` |
| 4 | 装扩展：`chrome://extensions` → 开发者模式 → 加载已解压 → 选安装目录 `extension/` | ID 必须是 `cfefnmhhollflhbgbdmphgnpeaeipfil`（与 `internal/api/constants.go` 白名单一致）；**ID 不对 = 403 `forbidden_origin`**（界面表现为点了没反应），同时移除旧 1.6.1 扩展 |
| 4b | **每次改过 `extension/` 代码：先点「重新加载」（⟳），再 F5 被测页面** | 只 F5 跑的还是旧代码；弹窗主色 `#2f6df6` 蓝色即新皮肤生效 |
| 5 | 弹窗显示"已连接" | 判据是 `GET /health` 的 `data.service === "liudi-desktop"` |
| 6 | 三条建议首测 | ① Wikimedia 直链应成功；② 抖音视频页验适配器；③ **YouTube 预期失败且不是 bug**（M10 风控） |
| 7 | 六个站点都要能出候选、封面与标题正确 | 新片场 · B 站 · 站酷 · 抖音 · Vimeo · Instagram。当前状态：站酷/B 站/新片场/抖音已真机成功；Vimeo/Instagram 已验（2026-12-05 真机） |
| 8 | 桌面与开始菜单入口 | 都指向安装目录 exe；**旧的「打开留底桌面端」指向 1.6.1，不要点** |

⚠️ 装的是**已解压目录**不是 crx；测试期间程序要常开（扩展靠 `127.0.0.1:47652` 找它）。

---

## 4. 绝对不能碰的（红线）

### 用户提出的硬性要求

逐条列在 [`README.md`](README.md) 的「用户需求（不可违背）」表，共 14 条，每条都标了规范落点。**任何时候都不得违反。**

### 两条"不得声称已修复"

| 编号 | 问题 | 状态 |
| --- | --- | --- |
| **M5** | 视频号高清命中 | 旧版未通过；架构改进解决不了（见 §3.3） |
| **M10** | YouTube 登录会话下载 | 旧版未通过；同上 |

**发行说明中绝对不得宣称这两项已修复。** 豁免规则见 [`docs/11-ACCEPTANCE.md`](docs/11-ACCEPTANCE.md) §5。「浏览器下载模式」是针对 M10 的用户侧退路，不是修复。

### 其它硬约束

1. **旧项目只读**：`E:\Users\MSI\Desktop\codex_download` 永不修改
2. **不得重新引入已删除的机制**：见 [`docs/01-ARCHITECTURE.md`](docs/01-ARCHITECTURE.md) §9 的 `N12`（配对码、令牌、租约、单写者队列、迁移链等）；除非能回答"它解决了用户实际遇到的什么问题"
3. **不加本地 API 令牌**：本机其他进程能访问端口不在威胁范围（[ADR-003](docs/adr/ADR-003-simplified-security.md)）
4. **不要臆断性能数据**：说性能就去旧源码量，现有结论全部是可复现计数
5. **加站点先读 [`docs/14`](docs/14-SITE-ADAPTERS.md) §11 八步**，不为单站点改公共发现代码
6. **视觉方向已否决 macOS 方案**：浅色主调 + 白卡片 + 单一蓝 `#2f6df6`（[`docs/09-UI.md`](docs/09-UI.md) §4.1），不得重新引入
7. **上游三类边界**（[`docs/15`](docs/15-UPSTREAM.md)）：复用类履行 GPL；行为研究类一行代码不进；二进制类钉版本 + SHA-256 + 许可证
8. **不得复制 `ltaoo/wx_channels_download` 代码**：只读行为与原理，结论以"事实"写入 [06](docs/06-WECHAT.md)（与"不出售"无关）
9. **语言策略**：同语言能复用就复用，跨语言则重写；**后端必须保持单一语言（Go）**

---

## 5. 东西都在哪

| 想找什么 | 去哪 |
| --- | --- |
| 用户要求、设计原则、技术栈、环境前置 | [`README.md`](README.md) |
| 进程模型、通信、目录、启动关闭时序、禁止事项 | [`docs/01-ARCHITECTURE.md`](docs/01-ARCHITECTURE.md) |
| 行为契约 `B-xxx`（123 条，权威值见 §2） | [`docs/02-BEHAVIOR.md`](docs/02-BEHAVIOR.md) |
| 数据库 schema、取值域、输入校验、配置键 | [`docs/03-DATA.md`](docs/03-DATA.md) |
| 扩展 API、Wails 绑定、事件、进程协议 | [`docs/04-INTERFACES.md`](docs/04-INTERFACES.md) |
| 下载状态机、6 条下载路径（含 P6 浏览器中转） | [`docs/05-DOWNLOAD.md`](docs/05-DOWNLOAD.md) |
| 视频号捕获（最难、已知未解决） | [`docs/06-WECHAT.md`](docs/06-WECHAT.md) |
| 扩展复用策略、列表渲染契约 `P-1xx` | [`docs/07-EXTENSION.md`](docs/07-EXTENSION.md) |
| Eagle 导入、补导、文件所有权 | [`docs/08-EAGLE-IDM.md`](docs/08-EAGLE-IDM.md) |
| 设计系统、页面规格、交互与性能要求 | [`docs/09-UI.md`](docs/09-UI.md) |
| 安装、升级、回滚、卸载、自动更新 | [`docs/10-DISTRIBUTION.md`](docs/10-DISTRIBUTION.md) |
| 回归矩阵 `T-*`、性能 `PF-A*`、稳定性 `ST-*`、人工 `M*` | [`docs/11-ACCEPTANCE.md`](docs/11-ACCEPTANCE.md) |
| 目录结构、命名、错误、日志、测试、生成物 | [`docs/12-CONVENTIONS.md`](docs/12-CONVENTIONS.md) |
| 分阶段计划、门禁、待确认总清单、风险 | [`docs/13-ROADMAP.md`](docs/13-ROADMAP.md) |
| 站点适配器规范 `A-1xx` | [`docs/14-SITE-ADAPTERS.md`](docs/14-SITE-ADAPTERS.md) |
| 上游来源、许可证义务、第三方库、参考项目 | [`docs/15-UPSTREAM.md`](docs/15-UPSTREAM.md) |
| 前端框架规范（React 19 / React Compiler / 虚拟列表 / 渲染约束） | [`docs/16-FRONTEND.md`](docs/16-FRONTEND.md) |
| 单链接端到端自证协议 `A`、下载失败诊断 `B` | [`docs/17-VERIFICATION.md`](docs/17-VERIFICATION.md) |
| 文档治理、验证自动化、目录规范、skill 沉淀（agent 执行手册） | [`docs/18-DOC-GOVERNANCE.md`](docs/18-DOC-GOVERNANCE.md) |
| **站点验证与攻克流程（全自动 Cookie+Scrapling / 半人工调试采集）** | [`.dsh/skills/liudi-verification/SKILL.md`](.dsh/skills/liudi-verification/SKILL.md)（项目级 skill） |
| **任务收尾与文档治理（判断流 / 一键收尾 / 检查清单）** | [`.dsh/skills/doc-governance/SKILL.md`](.dsh/skills/doc-governance/SKILL.md)（项目级 skill；规范全文 `docs/18`） |
| 旧版性能基线数值（阶段 0.5 实测 + 未测项） | [`docs/baseline.md`](docs/baseline.md) |
| 为什么这么决定 | [`docs/adr/`](docs/adr/) |
| 界面设计稿（双击浏览器打开） | [`design/mockup.html`](design/mockup.html) |
| 设计稿自检 | `node design/_check.mjs` |
| 站点适配器声明 | [`adapters/`](adapters/README.md) |

### 外部参考项目速查（详见 [15](docs/15-UPSTREAM.md)）

| 项目 | 类型 | 要点 |
| --- | --- | --- |
| `xifangczy/cat-catch` | **复用**（GPL-3.0） | 媒体发现来源；固定 2.7.1 / 提交 `7a77612b` |
| `yt-dlp` | **随包二进制** | 934 个站点提取器 = 全网覆盖；固定 `2026.06.09` |
| `FFmpeg` / `Deno` | **随包二进制** | 固定版本 + SHA-256 |
| `ltaoo/wx_channels_download` | **行为研究** | 视频号平行实现；原画教训已固化 |
| `Evil0ctal/WeChat-Channels-Video-File-Decryption` | **行为研究** | 解密方向参考 |
| `Hanson/WechatSphDecrypt` | **行为研究** | 同上 |

---

## 6. 几条给新窗口的方法论提醒

1. **文档是权威。** 实现与文档冲突时先改文档；行为或架构边界变更必须同步文档（[`docs/12`](docs/12-CONVENTIONS.md)）
2. **一处事实，一处定义。** 同一个值只允许一个权威位置。四轮审阅最大的问题就是这条被违反（常量抄三份、M 编号两套）——新增内容前先搜是否已有定义
3. **改动后跑自检**：文档断链与章节引用、`node design/_check.mjs`、契约编号覆盖
4. **不要为了"看起来更详细"复制既有内容**：重复副本必然漂移（`14 §10` 与 `adapter.json` 已漂过一次）
5. **验证优先于假设**：本项目多次证明"看起来对的做法"是错的（`IsGlobalUnicast()` 漏内网、合成原画被弃用、M 编号错位会放过红线项）——动手前核对源码或实测
6. **交接文档要克制**：只记状态、待办、红线、导航；规格一律指向 `docs/`

### 四类记录位置（把"一处事实，一处定义"落到操作层面）

| 记录类型 | 权威位置 |
| --- | --- |
| 已测得的**性能数值** | [`docs/baseline.md`](docs/baseline.md)（未测项在 §3） |
| 阈值公式与判据 | [`docs/11-ACCEPTANCE.md`](docs/11-ACCEPTANCE.md) |
| 运行时长/端口/上限等**常量** | 按其归属文档（如 [01 §5.3](docs/01-ARCHITECTURE.md) 超时、[03](docs/03-DATA.md) 配置），其余只引用 |
| 决策理由 | [`docs/adr/`](docs/adr/) |
