# 17 · 验证与可观测性

本文定义两件事：

- **方案 A · 最小会话自证协议**：用外部脚本把「构建/启动 → 建计划 → 下载 → 产物校验 → 清理」固化成**可重复执行、能给出 PASS/FAIL 证据**的一次会话，每来一条新链接就跑一遍。
- **方案 B · 最小可观测性改动**：给下载失败增加**稳定错误分型**（重点：跨源重定向被安全策略拦下时，不能再被压成"网络错误"），并给下载日志增加**代理模式 / 重定向策略**字段。

两者都**不改变产品安全策略**，尤其不改变"只允许同源重定向"（B-304，[05 §4.1](05-DOWNLOAD.md)）（2026-12-24 起改为同注册域，见 ADR-007 / K55）。

> **文档状态**：A 已用 v0 脚本实测通过（证据见 §3.7）；B 已于 **2026-11-30 实施**（证据与落点见 §1.3、§4.4/§4.5 状态列、§7.1 实施记录）。§4 的契约文本仍是权威描述，但**不再有"未实施的目标契约"**；行为/错误码/日志字段的最终权威值在 [05 §7](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md)。

**本文档不是保证，是可重复证据 + 已知边界。** 协议的 PASS 只证明"那一次、那条链接、那个构建"能下载成功；它不替代 [11](11-ACCEPTANCE.md) 的回归矩阵，也不承诺外网素材永远可下载（见 §3.8）。

## 1. 目的与边界

### 1.1 目的

| # | 目的 | 落地 |
| --- | --- | --- |
| A | 用户给一条新链接，能**当场证明**这次下载真的走完了整条链路（建计划 → 下载 → 产物校验 → 清理），而不是"看起来成功" | 外部 PowerShell 协议脚本，站点无关，每链接跑一次 |
| B | 下载失败时能**看出失败类别**（尤其"跨源重定向被安全策略拒绝"与"普通网络失败"的区分），日志能看出本次的代理模式与重定向策略 | 新稳定错误码 + 下载失败日志字段；不改安全策略 |

### 1.2 边界

| 不做 | 原因 |
| --- | --- |
| 不定义下载行为、状态机、六条下载路径 | 权威在 [05](05-DOWNLOAD.md) |
| 不定义验收矩阵与人工验收项 | 权威在 [11](11-ACCEPTANCE.md)；本文只给"单链接自证"这一种证据 |
| 不重新定义错误码全集 | 权威在 [05 §7](05-DOWNLOAD.md)、[08 §9](08-EAGLE-IDM.md)；B 只**新增登记**一个码 |
| 不改变重定向安全策略（B-304），不放宽请求头/凭据转发（2026-12-24 起改为同注册域，见 ADR-007 / K55） | B 只改错误表达、可重试判定与日志可观测性（§4.6） |
| 不覆盖扩展发现链路、UI、Eagle 导入、视频号 | 这些走 [11](11-ACCEPTANCE.md) 矩阵与人工项；协议只验证桌面端 API 下载链路 |
| 不把外网素材当作稳定依赖 | 外网会漂移（§3.8 K1）；证据只对当次执行有效 |

### 1.3 现状

| 项 | 状态 |
| --- | --- |
| A 协议脚本 v0 | **已实测通过**；**T3（2026-11-30）已移入仓库** `tools/verify/verify-link.ps1`（UTF-8 with BOM，294 行；默认 `-ProjectRoot` 由脚本位置推导；摘要打印 `protocol=v0`；退出码 0/1/2）。v0 实测时位于临时路径（275 行），证据见 §3.7 |
| B 错误分型 / 日志字段 | **已实施（2026-11-30）**：新码 `download_redirect_cross_origin`（`internal/media/errcode.go` 与 `internal/service/plans_errors.go` 两处码字符串一致）＋失败日志 `redirect_policy`/`proxy_mode`（`logFailure`；观测值由 `internal/app/downloader.go` 的 `systemProxyClient` 注入）；单测 `internal/media/redirect_observability_test.go`、`internal/service/redirect_code_test.go`；契约同步 [05 §7.2](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md) |
| 扩展侧与站点（T10–T14） | **均已实施并真机验证（2026-11-30 ~ 2026-12-02）**：T10 新片场页面 API 二次请求通道；T11 扩展 UI 16 个问题修复；T13 站点采集攻克流程（项目级 skill [`liudi-verification`](../.dsh/skills/liudi-verification/SKILL.md)：Cookie 解密 + Scrapling / 半人工调试采集）；T14 抖音 DASH 分轨默认合并；抖音登录态全链路实测 1080p 直链 132,729,034 B、ffprobe 1920×1080+aac（1148 s）。证据与数字见 §3.7 |

## 2. 术语

| 术语 | 含义 |
| --- | --- |
| 会话（session） | 一次完整的「构建或复用桌面端 → 建计划 → 下载 → 产物校验 → 清理」执行 |
| 自证（self-evidence） | 不靠人工声明，靠脚本断言 + 退出码 + 产物元数据组成的证据链 |
| 协议脚本 | `tools/verify/verify-link.ps1`，方案 A 的唯一实现载体 |
| 终态 | 计划的 `status ∈ {completed, failed, canceled}`（[05 §2](05-DOWNLOAD.md)） |
| 产物（artifact） | 计划完成后 `finalPath` 指向的文件 |
| 同源（same-origin） | scheme + host + **port** 三者全等（Go 的 `URL.Host` 含端口）。2026-12-24 起它**不再是**重定向跟随边界——边界改为同注册域，见下一行与 [ADR-007](adr/ADR-007-redirect-same-registrable-domain.md) |
| 同注册域（eTLD+1） | 2026-12-24 起的重定向跟随边界：scheme 相同 + 端口相同 + 可注册域相同；主机名不同时必须剥离 `Cookie` / `Authorization` / `Proxy-Authorization`；IP 字面量主机仍要求主机完全相同（[ADR-007](adr/ADR-007-redirect-same-registrable-domain.md)） |
| 跨源重定向 | HTTP 重定向链中任一跳与首跳不同源。2026-12-24 起只有**跨注册域 / 换 scheme / 换端口**会被 `sameHostRedirectOnly` 拒绝并报 `download_redirect_cross_origin`；同注册域内会跟随（跨主机剥离凭据） |
| 错误分型 | 用稳定错误码把"失败原因类别"与"是否可重试"分开表达（[05 §7](05-DOWNLOAD.md)） |
| `LIUDI_TOOLS_DIR` | **包含** `media-tools\` 的目录（例如项目根），**不是** `media-tools` 目录本身 |
| 边界证据 | 协议对已知不可能成功的场景（如跨注册域 301）给出的"安全中止"证据；它不是 PASS，也不是缺陷 |

## 3. 方案 A：最小会话自证协议

### 3.1 目标与不做什么

**目标**：一次执行同时给出 ① 过程证据（8 步逐项 PASS/FAIL/SKIP）；② 结果证据（计划 id、状态序列、产物路径与字节数、ffprobe 时长/轨道）；③ 机器可读结论（退出码，§3.5）；④ 可清理性（验证结束不留本次计划与产物）。

**不做**：不改产品源码/schema/配置；不模拟浏览器扩展（不构造扩展形态的 `pageUrl`/`streams`，只用官方 API 的直链形态）；不替代单测/契约测试/回归矩阵（它是**运行期证据生成器**，不是测试框架）；不做站点分支（链接只是参数，任意链接走同一流程，§3.9）。

### 3.2 前置条件

| # | 前置 | 说明 / 判据 |
| --- | --- | --- |
| 1 | Windows + PowerShell 5.1 | 脚本含中文，必须 UTF-8 **with BOM**（[12 §1.1](12-CONVENTIONS.md)）；用 `-ExecutionPolicy Bypass` 运行 |
| 2 | 项目根 | 默认由脚本位置推导（`$PSScriptRoot` 上两级 = 仓库根）；`-ProjectRoot` 可覆盖 |
| 3 | 桌面端可执行文件 | `build\bin\留底下载器.exe`（`-Exe` 可覆盖）；必须已由构建产出 |
| 4 | 构建方式（实测） | `wails build -s`，实测约 8 s；`-Build` 开关当前只做编译检查（`go build ./...`），**不产出 exe** |
| 5 | 媒体工具 | `%LIUDI_TOOLS_DIR%\media-tools\ffprobe.exe` 存在；`LIUDI_TOOLS_DIR` 未设时脚本默认取项目根，并写回**本次进程**环境变量（只影响本次启动的桌面端） |
| 6 | 回环 API | 端口只从 `%LOCALAPPDATA%\LiudiDownloader\api-port.json` 读取（`port`/`pid`）；不硬编码端口 |
| 7 | 系统代理（可选） | 本机实测 `127.0.0.1:7890`（FlClash）；协议只**记录**注册表 `ProxyEnable`/`ProxyServer`，不断言（素材是否可达依赖它） |
| 8 | 磁盘与权限 | 产物大小 + 余量；允许启动进程、读写 `%LOCALAPPDATA%` |
| 9 | 串行执行 | 脚本一次只验证一条链接；不要与其他会话/手动操作并发（端口文件与产物命名会互相干扰） |

### 3.3 协议的 8 步

| 步 | 名称 | 动作 | 断言 / 判据 | 失败分型 |
| --- | --- | --- | --- | --- |
| 1 | 环境检查 | 校验项目根、Go 工具链（仅 `-Build` 需要）、exe 存在；`-Build` 时执行 `go build ./...` | 前置齐全；`-Build` 退出码 0 | 前置缺失 → **BLOCKED(2)**；构建失败 → **FAIL(1)** |
| 2 | 媒体工具检查 | 解析 `LIUDI_TOOLS_DIR`（含 `media-tools\` 的目录）；校验 `media-tools\ffprobe.exe` 存在；桌面端实际就绪状态在步骤 5 由 health 断言 | `ffprobe.exe` 存在；步骤 5 的 `mediaToolsReady=true` | 缺失/未就绪 → **BLOCKED(2)** |
| 3 | 系统代理检查 | 读 `HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings` 的 `ProxyEnable`/`ProxyServer`，写入会话摘要 | 仅记录，不断言 | 读取失败 → 摘要记 WARN，不改变退出码 |
| 4 | 启动 / 复用桌面端 | 读 `api-port.json`：`pid` 活着则**复用**（不重启、结束时也不杀）；`pid` 已死则清理端口文件，由脚本启动 exe，轮询端口文件（上限约 20 s） | 拿到可用端口；进程不崩溃 | 启动失败或端口不上报 → **FAIL(1)** |
| 5 | health 断言 | `GET /health`；断言 `ok=true`、`data.mediaToolsReady=true`；记录 `data.version`、`data.apiProtocol`（桌面端标识字段见 [04](04-INTERFACES.md)，v0 未断言，T3 建议补） | 关键字段存在且 `mediaToolsReady=true` | 断言不符 → **FAIL(1)** |
| 6 | 创建计划 | `POST /api/plan`，**必须带** `X-Liudi-Client: 1`；直链形态：`{"url": 链接, "mediaKind": "direct", "outputName": 自动名, "outputContainer": "mp4", "mergeMode": "single", "streams": []}`（`sourceUrl` 可空；完整字段见 [04](04-INTERFACES.md) 与 `internal/api/data.go` 的 `createPlanBody`） | 响应 `ok=true` 且 `data.id` 非空 | 被拒：命中 §3.8 已知边界 → 边界证据（BLOCKED(2)）；否则 **FAIL(1)** |
| 7 | 轮询到终态 | `GET /api/plans?limit=50`，每 2 s 一次，默认 300 s 上限，直到该 id 进入终态；列表取 `data.items`（脚本兼容 `data` 数组 / `data.plans` / `data.items`） | 终态出现且未超时 | 超时 → **FAIL(1)**；`failed`/`canceled` → 记录 `errorCode`/`errorMessage`；命中已知边界改记边界证据，否则 **FAIL(1)** |
| 8 | 产物校验 + 清理 + 汇总 | 校验 `finalPath` 存在、字节 > 0、与 `totalBytes`/`downloadedBytes` 一致；可选 ffprobe（`duration>0`、video/audio 轨道数）。清理：`POST /api/plan/stop`、`POST /api/plan/remove`（body `{"id":"..."}`），删除本次产物（`-KeepArtifact` 保留），只杀本次启动的进程；输出步骤汇总表 | 校验全过；清理后无本次计划/产物残留（`-KeepArtifact`/`-NoCleanup` 是显式排障例外） | 产物校验失败 → **FAIL(1)**；清理失败 → **FAIL(1)**（显式跳过的项除外）；退出码见 §3.5 |

### 3.4 API 调用约定（协议使用，不新增契约）

| 约定 | 说明 |
| --- | --- |
| 基址 | `http://127.0.0.1:<port>`，端口**只**来自 `api-port.json` |
| 客户端头 | 所有 `/api/*` 请求带 `X-Liudi-Client: 1`；缺头会被桌面端拒绝 |
| 超时 | 单请求 30 s；轮询间隔 2 s（可调但必须在摘要中记录实际值） |
| 带 id 的接口 | body `{"id":"..."}` 或 query `?id=` 二选一 |
| 响应信封 | `{ok, data}`；失败附稳定错误码与安全中文文案（[05 §7.4](05-DOWNLOAD.md)） |
| 计划列表 | 读 `data.items`；脚本对 `data`/`data.plans` 做兼容，不假设单一形状 |
| 断言原则 | 只断言本文列出的字段；字段含义以 [04](04-INTERFACES.md) 为准，协议不扩大契约 |

### 3.5 退出码约定

| 退出码 | 名称 | 含义 | 使用方动作 |
| --- | --- | --- | --- |
| 0 | PASS | 8 步断言全部通过（显式 SKIP 的步骤必须有理由，且不影响"下载成功 + 产物校验"的结论） | 可信证据 |
| 1 | FAIL | 协议已开始，但**产品行为**与断言不符（启动、health、建计划、轮询、产物校验、清理） | 缺陷证据，附摘要 |
| 2 | BLOCKED | 前置条件不满足，协议无法开始/无法继续（项目根、exe、ffprobe 缺失、构建产物缺失等环境问题） | **不得视为通过**；修环境后重跑 |

规则：以**首个失败步骤**决定退出码，后续步骤记 SKIP；汇总表必须完整打印后才退出。退出码语义与 `tools/Check-BrandVersion.ps1` 的 0/1/2 一致：2 表示"无法评判"，不是"通过"，也不是"产品失败"。

**T3 现状（2026-11-30）**：仓库版已实现 0/1/2——前置缺失（项目根/exe/ffprobe/`-Build` 需要的 Go 工具链）走 `Fail-Blocked` → **2**；产品断言不符走 `Fail` → **1**；摘要打印 `protocol=v0`。§3.7 的 v0 证据取自只实现 0/1 的临时脚本（T4 终检已补仓库版复跑证据），PASS 路径结论不受影响。

### 3.6 使用方式

脚本位置：`tools/verify/verify-link.ps1`（T3 已从临时路径 `%TEMP%\liudi-verify\verify-link.ps1` 移入仓库；默认 `-ProjectRoot` 由脚本位置推导）。

```powershell
# 标准：复用已运行的桌面端；下载 → 校验 → 清理
powershell -NoProfile -ExecutionPolicy Bypass -File tools\verify\verify-link.ps1 -Url '<链接>'
# 全量（从零会话）：-Build 先编译检查再启动/复用、验证、清理；排障：-KeepArtifact -NoCleanup
powershell -NoProfile -ExecutionPolicy Bypass -File tools\verify\verify-link.ps1 -Build -Url '<链接>' -WaitSeconds 300
```

| 参数/开关 | 默认 | 说明 |
| --- | --- | --- |
| `-Url` | 必填 | 要验证的链接；站点无关 |
| `-MediaKind` | `direct` | 直链验证用 `direct` |
| `-MergeMode` | `single` | 单文件输出 |
| `-OutputName` | 自动 `verify-<文件名>-<HHmmss>` | 避免与用户产物重名 |
| `-OutputContainer` | `mp4` | 输出容器 |
| `-ProjectRoot` / `-Exe` | 仓库根 / `build\bin\留底下载器.exe` | 覆盖默认位置 |
| `-WaitSeconds` | 300 | 轮询上限 |
| `-Build` | 关 | 编译检查（`go build ./...`），不产出 exe |
| `-KeepArtifact` / `-NoCleanup` | 关 | **排障专用**；带这些开关的运行不构成"已清理"证据 |

### 3.7 已实测证据（v0，2026-11-30）

| 项 | 结果 |
| --- | --- |
| 基准 v0 | `wails build -s` 约 8 s；链接 `https://media.w3.org/2010/05/sintel/trailer.mp4`；计划 `p_b1be0277e9cffb94b4257b000f60e47b`；`queued`→`running`→`completed`；产物 **4,372,373 字节**；ffprobe `52.2 s`/`video=1`/`audio=1`；清理成功；退出码 **0（PASS）** |
| 仓库版 / 交付构建复跑（T4，2026-11-30） | 计划 `p_af1498d4ad232cd843b5f73ab6b5336d`、`p_49d47cc7bbf51c75521dbfea644258fa`；同样 **4,372,373 字节**、`duration=52.2 s`、`video=1`、`audio=1`、退出码 **0**；本次启动（非复用）；复跑后 `/api/plans` 无该计划、无产物残留 |
| B 真机验证（跨源 301，2026-11-30） | `https://download.samplelib.com/mp4/sample-5s.mp4`；计划 `p_9708ba920adc8cd99b758f1dd67dbdea`；终态 `failed`、`errorCode=download_redirect_cross_origin`、文案不含 URL、`attemptCount=0`（自动重试未发生，符合 [05 §7.2](05-DOWNLOAD.md) 不可重试）；清理成功无残留 |
| B 站页面回归（mark_completed_failed 修复） | `https://www.bilibili.com/video/BV1NN11ziEb3/`（`-MediaKind page`）；计划 `p_f2da91fb0357eb617d29b8d83b29ccfd`；双流 **7,120,123 + 2,296,789** 字节；交付 **9,442,982 字节**；ffprobe `90.0 s`/`video=1`/`audio=1`；修复后 `mark_completed_failed` 新增 0 行；退出码 **0** |
| 站点验证：新片场（T6/T7） | 页面链接模式 FAIL：计划 `p_b9a08c62956b06cc48094fda39455fe6`，WAF 按**客户端 TLS 指纹**拦截（curl 真页 388,027 B，Go 客户端 25,361 B 挑战页或 403；改 UA 无效）→ 产品 page 模式必然 `page_resolve_failed`；直链模式 PASS：计划 `p_fa8354a3a17eeb2389b48ff244b500b5`，**23,305,581 字节**（h264 1280×720 + aac，`331.5 s`；CDN 无 Range→403，已由 `internal/media/downloader.go:750-782` 补 `Range: bytes=0-` 重试覆盖）；匿名仅 720p/360p，1080p/4K 需登录 |
| 新片场扩展页面 API 通道（T10，2026-11-30） | `pageData.jsonScripts` + `request` 声明驱动；mod-api 实网 200，产出 **720P 23,305,581 B / 360P 6,917,696 B** 候选；门禁 `tests/js` 16 个全过、`gen-site-adapters.ps1 -Check` exit 0、无站点名硬编码；用户真机复验：720P 候选 → 计划 `p_792805bd5ea0bfa0150ba694d6ee0fac` completed，产物 **43,928,309 字节**（1080P 档），ffprobe h264 1920×1080 + aac、`331.50 s` |
| 扩展 UI 修复（T11，2026-11-30） | 16 个 UI 问题（U1–U16，5 high）修复（含候选行两行化：每行仍 2 个 DOM 节点、`PF-A7` 不破坏），只改 3 个 UI 文件；真实 Chrome + CDP 在 396×574 / 320×420 实测；`tests/js` 16 个全过；用户真机复验 PASS（新片场 1080P 43,928,309 B，见上行） |
| 抖音音视频分轨默认合并（T14，2026-12-02） | 根因：`createDefaultSelection` 对无 role 裸视频走 `direct` 单轨、`qualityScore` 不区分编码；2026-12-01 用户实测产物 24,273,851 B 仅 HEVC 视频轨（无声）；修复：同组有音频一律走 `tracks` 合并 + `codecTier`（avc1 > av01 > hevc）+ 抖音 `pageData.hooks[0].streams` 增补音频轨。真实响应验证：3 候选 / `mode=tracks` / `merge=true`，选中 video **132,729,034 B** + audio **8,791,419 B**；真机计划 `p_5180a7386b4543a6f670c5cb066de00b`（13.4 s）completed，产物 **219,927,039 字节**，ffprobe h264 1920×1080（1,185,569 bps）+ aac 192 kbps（均 1269.23 s）；`tests/js` 17 个全过、Go 全量全绿 |

| 真实双轨合并（P3 + FFmpeg，2026-12-24 最终构建） | 计划 `p_f1946ff8b723d63816f05bed72ded4f5`（`mediaKind=direct`、`mergeMode=local_streamcopy`、容器 `mkv`）；视频轨 `commons.wikimedia.org/wiki/Special:FilePath/Big_Buck_Bunny_first_23_seconds_1080p.ogv`（走同注册域重定向）、音频轨 `upload.wikimedia.org/…/Für-Elise-Audio-Sample-measures-1-4.ogg`（**另一条**真实音频，专作判别用）。日志两条 `direct_downloaded` 分别是 **32,574,093** 与 **222,643** 字节，与两个源文件字节数逐一对上；交付 `acc3-dual-track.mkv` **31,949,323 字节**、matroska、ffprobe `video=theora 1920×1080` + `audio=vorbis`、容器时长 `23.128 s`。**判别性核对**：交付文件音轨末包 `pts=5.978 s`，原始音频源实测 `6.001 s`；视频轨末包 `23.086 s`。若 `-map 1:a:0` 写错成从第一条输入取音频，音轨会是 23 s——所以这条证据能真正区分「合并正确」与「静默用错轨」，不是「合并没报错就算过」 |
| 抖音精选直链批量真机（2026-12-25，已装 2.0.0 + 已装扩展） | 同一精选页连下 5 条 `direct/direct`、`mergeMode=av` 计划，全部 `completed`：`p_ad9ac1ed…`（37,320,551 B / 428.5 s）、`p_9768a2b8…`（41,797,595 B / 344.9 s）、`p_1a184fb6…`（326,946,868 B / 1643.3 s）、`p_cf005c52…`（9,982,133 B / 152.8 s）、`p_8e2c13fa…`（326,946,868 B，与 `p_1a184fb6…` 同一条重复提交，落盘为 `… (1).mp4`）。每条日志两条 `direct_downloaded`（视频轨 + 独立音频轨）后 `delivered`；`ffprobe` 全部 h264 1920×1080 + aac、1 路视频 1 路音频（K10 判据）。**不构成 K55 的验证**：对真正下载的 4 个 `groupKey`（`7717144657238642339` / `7719435382835662118` / `7702537197290884371` / `7722830575085604105`）各发一次不跟随重定向的 `Range: bytes=0-0` 探测，4 条全部 `206`、`content-type: video/mp4`、**无 `Location`**——这批地址本身不重定向（见 K62） |

> 该证据只对**当次构建、当次链接**有效。复跑结果不同时先按 §3.8 的边界排查，不要直接判定为产品缺陷。

### 3.8 已知边界

| # | 边界 | 表现 | 协议处置 |
| --- | --- | --- | --- |
| K1 | **外网素材会漂移** | 站点反爬、签名过期、404、内容被替换是常态；同链接不同时间 PASS/FAIL 都正常 | 结论只对当次执行有效；换素材或稍后重跑；**不据此改协议断言** |
| K2 | **本地 HTTP 服务器测不了端到端** | 反 SSRF 会拦本机/内网目标，计划失败码 `blocked_local_target`（[05 §3.2](05-DOWNLOAD.md)） | 这是安全策略的正确行为，不是缺陷；协议素材不要用 localhost/内网地址；该码记**边界证据** |
| K3 | **跨源 301 会被安全策略拦下** | 如 samplelib 直链跨域 301；B 已实施（2026-11-30）后计划错误码为 `download_redirect_cross_origin`（不可重试，日志含 `redirect_policy=same_origin_only`（当时口径；2026-12-24 起为 `same_registrable_domain`，见 [ADR-007](adr/ADR-007-redirect-same-registrable-domain.md)）与 `proxy_mode`）；实施前的构建会被 `scrubURLError` 压成"网络错误"、落成可重试的 `download_failed` | 该链接的**预期结果是"安全中止"而不是下载成功**；用其错误码作为 B 的诊断证据，不记 FAIL |
| K4 | **PowerShell 5.1 编码坑** | 无 BOM 的 UTF-8 `.ps1` 被按 ANSI 解码，中文变乱码后可能报假语法错误（如 `MissingEndCurlyBrace`） | 脚本必须 UTF-8 **with BOM**（[12 §1.1](12-CONVENTIONS.md)） |
| K5 | **复用已有实例** | 脚本不重启、也不杀复用实例；该实例的设置/媒体工具目录可能与本会话不同 | 证据摘要必须写明"复用"还是"本次启动"；要"从零"会话就加 `-Build` 并先退出桌面端 |
| K6 | **覆盖范围只有桌面端 API 下载链路** | 不覆盖扩展发现、UI、Eagle 导入、视频号、自动更新 | 这些走 [11](11-ACCEPTANCE.md) 矩阵与人工项 |
| K7 | **单实例、串行** | 并发运行会互相干扰端口文件与产物命名 | 一次只跑一个会话 |
| K8 | **WAF 站点页面链接模式不可用** | 站点按客户端 TLS 指纹拦截（如新片场：curl 真页、Go 客户端挑战页/阻断页），产品 page 模式必然 `page_resolve_failed` | 这是对抗性防御，不是产品缺陷；这类站点用直链模式（外部提供直链 + 可选 Referer 头）或浏览器扩展链路；不要据此改协议断言，也不要用「改 UA」作为修复（实测无效） |
| K9 | **扩展侧页面 API 通道依赖站点 API 结构** | 站点改版（`__NEXT_DATA__` 路径、mod-api 字段或画质档变化）会让扩展候选消失或只剩低画质 | 不是产品缺陷；声明驱动，改 `adapters/<id>/adapter.json` 的 `pageData` 并重跑 `gen-site-adapters.ps1` 即可，扩展 JS 不需要动；改声明前先按真实响应夹具更新 `tests/js/test_adapter_<id>.js`。匿名只有 720p/360p、1080p/4K 需登录属站点侧权限，不是产品缺陷 |
| K10 | **分轨站点的默认选择必须合并** | 抖音等 DASH 站点把音视频分开下发（`play_addr` 只有视频轨、声音在 `bit_rate_audio[]`）；若默认只提交单轨，产物无声但不报错（文件合法、只是没音轨），用户看到的是"下载的视频不对" | 不是产品缺陷；默认选择规则在扩展 `eagle-bridge-ui-logic.js`（同组有音频必须走 `tracks` 合并），站点适配器的 `pageData.hooks[].streams` 必须把音频轨一并声明。验收方式：产物 `ffprobe` 必须同时有 video 与 audio 流 |
| K11 | **清单变体的相对地址必须继承主清单 query** | 站点把签名放在主清单 query 里、变体用相对 URI（实测 Adobe CCV：`…/master.m3u8?hdnts=st%3D…~exp%3D…~hmac%3D…` + `hls_720/index.m3u8`；Vimeo：`playlist.m3u8?pathsig=…` + 相对音频清单）。按 RFC 3986 解析相对引用会丢掉 base 的 query，FFmpeg 一启动就非零退出（日志只有退出码，临时目录里连输出文件都没有） | 已修：`internal/media/manifest.go` 的 `resolveManifestURL` 在相对引用自身无 query 时继承 base query（`manifest_url_test.go` 7 例覆盖）。排查时用 `-http_proxy` 手工照抄 FFmpeg 命令行补 query 可复现"补上就成功"，这是最快判据 |
| K12 | **页面声明候选 ≠ 页面地址占位** | `pageData.streams` / `pageData.hooks` 产出的候选也带 `resolver: "page"`（[07](07-EXTENSION.md) 声明通道），但地址是媒体本体。UI 曾按 resolver 抢先判成 `resolver`，再被「内容页路径必须带数字 ID」规则整条过滤——2026-12-05 实测 Behance 页内嵌 Vimeo 与 Adobe CCV 的清单候选全部消失、popup 只剩被隐藏的分片（用户表现为"什么都抓不到"），而采集文件里候选其实都在 | 不是站点问题；判型看 `qualitySource`（`page_*`）或地址后缀，不看 `resolver` 标记。回归测试 `tests/js/test_declared_media_kind.js` 锁住四点：声明清单可见、回放无 `qualitySource` 时按后缀可见、页面占位仍收敛、首页仍拒绝 |
| K13 | **内嵌播放器要"所有帧上报 + 不放开裸流"** | Behance 自有视频是 Adobe CCV 播放器 iframe，内嵌 Vimeo 也在 iframe；`pageData` 只在顶层帧执行过，帧内永远读不到 `ccv$serverData` / `playerConfig`。反过来用 `capture.allowUnboundStream: true` 兜底会放行 `.ts`/range 分片，用户点下载被后端 `fixed_range_fragment` 拒收（"这是一段固定字节分片"） | 已修：`content-script.js` 增加所有帧的帧内 pageData 上报（`startFramePageDataReporting`，只在命中适配器且读成功时上报，DOM 扫描仍限顶层）；behance 移除 `allowUnboundStream`，CCV 走 `adapters/ccv` 声明。判据：popup 出现「清单」候选（带清晰度档位），而不是「视频 · N 个资源」 |
| K14 | **观看页播放器不等于播放器页** | Vimeo 独立观看页（`https://vimeo.com/<id>`）把播放器渲染在顶层（`<video src="blob:…">` + MSE 直连 DASH），页面 HTML 里没有 `window.playerConfig`、也没有播放器 iframe，`playerConfig` 只在 `https://player.vimeo.com/video/<id>` 播放器页——「页面内联数据」通道在观看页永远空转，popup 只剩被隐藏的 DASH 分片 | 已修：`pageData.request` 增加声明式 `html`/`scriptMarkers`/`credentials` 三字段与内建 `{videoId}` 占位；观看页无内联数据时由扩展后台（`<all_urls>` 权限、不受页面 CORS 限制）代发 `GET player.vimeo.com/video/<id>`（带会话 Cookie，部分视频匿名 401），按标记抽内联 JSON 再走 `request.streams`。判据：观看页 popup 出现多档清单候选；适配器声明的仍是 `*.vimeo.com` 内地址，未引入站点专用代码 |
| K15 | **声明式 hook 的两个隐形截断** | Instagram 首页真机采集 454 条候选，home feed 的 hook 候选只有约 40 条（8 帖 × 5 流），第 9 个帖子起及所有轮播帖都没有 hook 候选，popup 只剩 `scontent-*.cdninstagram.com` 的 DASH 分片（用户点下载拿到 2 秒、420 KB 的「视频」）。根因两条：①`PAGE_DATA_STREAM_LIMIT=40` 在单个 hook 内累积、到 40 直接 `return`，后位的轮播 hook 永远执行不到；②轮播 `carousel_media[]` 内层元素的 `code`/`caption`/`user` 键存在但值全为 `null`（真机 41/41），标题退化成页面标题「Instagram」 | 已修：限流改为每个 hook 独立 40 条 + 整次调用总上限 200（`PAGE_DATA_HOOK_TOTAL_LIMIT`）；`pageDataItemsWithOwner` 让轮播内层从父 media 继承短码/文案/作者/封面/时长；hook 新增 `titleTemplate`（空段丢弃、60 字截断）；候选新增 `mediaIndex`/`mediaCount` 并透传到弹窗。判据：popup 行标题是 `@作者 · 文案`，轮播帖详情出现「视频 1/N」，下载产物时长与页面一致 |
| K16 | **UI 验收别拿设计稿的类名去量实现** | v2 弹窗验收工具第一版按参考样张的类名写断言，实测 124 项里 48 项 MISSING、21 项超差——不是布局坏，而是实现用的是另一套类名/结构；另用 PowerShell 拼接改动曾把 `eagle-bridge-ui.js` 压成一行（`-NoNewline` + `//` 注释吞掉后续代码），只能靠 `git checkout` + 重放恢复 | 已定规矩：①验收断言只认实现里的真实 DOM（`design/spec-v2.json` 由实测生成，`design/preview/shoot.py` 按同一套选择器量），几何容差 2px，六态 124 项全 PASS 才算过；②改源码只用编辑工具（`read`/`edit`/`write`），禁止 PowerShell 读写；③布局改动先在 `design/preview/popup-preview.html`（真实 CSS/JS + `chrome` 桩 + 夹具，`file://` 直开、网络全 abort）里复现，再改产品文件，最后 `python design/preview/shoot.py` 出六张 2× 截图与 `report.json` |
| K17 | **帖子页是 SSR：数据不在 XHR 里，且整页 HTML 超过接口上限** | 用户在 IG 里点开某个帖子后，当前这条始终不进候选（列表只有之前 feed 抓到的旧帖）：数据只在首屏 HTML 的 `<script type="application/json" data-sjs>` SSR 块里（`adp_PolarisPostRootQueryRelayPreloader_*` → `result.data.xdt_api__v1__media__shortcode__web_info.items[]`），页面不发对应 XHR，`pageData.hooks` 永远看不到；而 `pageData.request` 的 HTML 响应上限当时统一 1 MiB，这类页面约 1.9 MB 会被判 `too_large` | 已修：①适配器用 `pageData.request`（`html: true` + `scriptMarkers` + `credentials: "include"` + `{videoId}` 模板）由后台取整页，按标记括号配平抽内联 JSON；②`request` 新增 `titleTemplate`（拼 `@作者 · 文案`）；③后台只给 HTML 模式把上限放宽到 3 MiB（`PAGE_API_HTML_BYTE_LIMIT`），JSON 接口仍 1 MiB。判据：帖子页/弹窗点开后 popup 顶部出现当前帖的 `@作者 · 文案` 行，详情有多档清晰度与音频轨；`tests/js/test_adapter_instagram.js` F 段用脱敏夹具 `fixtures/post-page.html` 覆盖 |
| K18 | **无限流刷新会把详情列表滚回顶部** | IG 首页持续加载时 `rebuildGroups` 每收到一次候选快照就整块重绘详情（`renderInspector` 无条件 `clearChildren`），轮播帖的「视频 1/N」列表每次被重建、`scrollTop` 归零——用户实测「往下滑就回到最上面」，没法挑第 3 个之后的视频 | 已修：①`renderInspector` 先算内容签名（组 ID/标题/选择/文件名/媒体条目及各自 selection/档位/投递能力/校验结果/连接态），签名相同直接返回；②重绘前后保存并恢复 `#bridgeInspector` 与 `.bridge-media-list` 的 `scrollTop`；③设置从全屏浮层改成只覆盖右列的抽屉（左列候选保持可见），点左侧或 Esc 关闭；④ⓘ 气泡改模块变量持有 + 全局 `pointerover`，重绘/切换/失焦/点击时统一收起（原删除用 `root.querySelector` 永远匹配不到）。判据：`shoot.py` 两条行为断言「候选增长后轮播列表滚动不回顶」「点设置外面即关闭」，六态 124 项几何 + 59 项行为全 PASS |
| K19 | **「打开所在文件夹」三处都坏：接口 501、explorer 被文件名切碎、没有归属校验** | 插件点「打开所在文件夹」恒报错：`POST /api/plan/open` 在 `handlePlanOpen` 里是 `writeNotImplemented`（501）；桌面端走 `explorer.exe "/select,<绝对路径>"`，产物名带空格与「·」被 explorer 按空格再切一刀；路径来自库里的 `final_path`，不校验是否在「已完成」内，也不区分文件被外部删掉。契约（[04 §2.3.2](04-INTERFACES.md)）要求 `target` 必填、先校验归属、不改计划状态、文件缺失给 `plan_file_missing` | 已修：①平台层 `OpenFolder` 改为打开目录本身（去掉 `/select,`），新增 `OpenFile` 走 `rundll32 url.dll,FileProtocolHandler`（不闪控制台、不被引号/空格切碎）；②`service.PlanOpen` 统一做归属校验（`filepath.Rel`，`已完成2` 不算子目录）+ 存在性检查，错误码 `plan_file_missing`/`plan_file_not_owned`/`open_folder_unavailable`；③HTTP 层实现 `/api/plan/open`（body `{id,target}`，非法 400、未知 id 404），桌面端 `PlanOpenOutput` 委托同一方法；④单测 8 个服务层 + 6 个平台层 + 3 个 HTTP 用例。判据：真机 `{"target":"folder"}` 返回 `{"opened":true,"target":"folder"}` 并弹出「已完成」目录 |
| K20 | **Eagle 自动导入整条链路在桌面端不存在，界面却按「已支持」画** | 用户要求「自动导入 Eagle 做好」时仓库里只有空接口：`EagleProbe` 是空接口、`eagleAvailable()` 读一个永远为 false 的缓存、补导判据 `ImportToEagle && eagleAvailable()` 恒假；`frontend/src/app/TopBar.tsx` 把「Eagle 未连接」写死；全仓没有 Eagle 端口调用，`jobs` 表只被读来展示。单独加一个开关只会让开关控制一段不存在的代码 | 已补：①`internal/eagle`（回环 `Client`：`Available`/`AddFromPath`/`UpdateSource`，v2 端点缺失回落旧端点）；②`internal/store` 的 `jobs` 仓储 + `internal/service/eagle_import.go`（完成即入队、后台 drain、`queued/waiting/running/imported/failed/skipped` 状态机、`plan_id` UNIQUE、退避 5s→5min 上限 8 次，Eagle 未启动退避、4xx 终态）；③设置项 `eagle_auto_import`（默认开；后于 K23 删除——自动导入恒定生效，改由任务行「补导到 Eagle」）；④`POST /api/plan/import-eagle` 补导、`PlanView.eagleImport` 供任务行展示。判据：Eagle 未启动时导入失败且能「补导」重试；Eagle 启动后一次「重试」成功、作品出现在 Eagle「已完成」目录 |
| K21 | **抖音只声明详情接口 → 信息流往下滑一次都不出新候选** | 旧 `adapters/douyin/adapter.json` 的 `pageData.hooks` 只有 `aweme/v1/web/aweme/detail`，而推荐/关注流是分页接口（`tab/feed`、`aweme/post`、`general/search/single`），条目在 `aweme_list[]`（搜索是 `data[].aweme_info`）里；通用嗅探只认 URL 后缀与响应 MIME、不解析响应体，单靠嗅探补不齐 | 已修（纯声明）：补三条容器 hook（`itemsPath: aweme_list[]`、`groupKeyPaths: aweme_id`、条目级 `desc`/`video.cover`/`video.duration`/`play_addr` + `bit_rate_audio[]`）；回归 `test_adapter_douyin.js` I 段、`test_page_hook.js` A 段、`TestLoad_RealAdapters`。限制：信息流条目若没有 `bit_rate_audio`，该条只有视频轨（可能无声）——站点侧不提供音频轨，需真机确认 |
| K22 | **删除已完成计划报 500：`jobs.plan_id` 外键没有级联** | `POST /api/plan/remove` 删除已完成计划返回 `internal_error`。根因：`jobs` 表 `FOREIGN KEY(plan_id) REFERENCES plans(id)` 没有 `ON DELETE CASCADE`，而导入任务在计划完成后永久保留该行（`plan_id` UNIQUE），`RemovePlan` 直接 `DELETE FROM plans` 撞外键；历史库上 `CREATE TABLE IF NOT EXISTS` 不会改已有 DDL，所以只改声明字符串不够 | 已修：①`RemovePlan` 改为事务内先 `DELETE FROM jobs WHERE plan_id = ?` 再删计划（新旧表结构都成立）；②`schema.go` 的 DDL 补 `ON DELETE CASCADE`（新建库）；③回归 `internal/store/jobs_test.go` 的 `TestRemovePlan_DeletesDependentJobs`。真机：重建 exe 后删除已完成计划返回 `{"ok":true}`，取消中的计划先 stop 再删也成功 |
| K23 | **同一 URL 原地换视频不产生新候选（抖音精选 / IG 无限流）** | 抖音精选页每次刷新换一个视频，弹窗始终只有一条旧候选、标题是页面标题；根因是 `extension/js/content-script.js` 两条页面解析路径都拿 **`pageUrl` 去重**（`_pageResolverSent.has(pageUrl)`），而这类页面地址不变、内容在变 | 已修：去重键改为内容身份 `groupKey`（`page:stableVisualKey(pageUrl,0,duration)`），同页换视频可产生新候选；同轮还删掉设置页「Eagle 导入」卡片与 `eagle_auto_import` 键（自动导入恒定生效，避免与任务行「补导到 Eagle」重复）、任务行固定行高 200→104、缓存块改 FlClash 卡片。抖音精选的标题/封面当时未验（页面是 JS 壳，无头浏览器拿不到 aweme 数据），已由 K24–K27 收口 |
| K24 | **抖音精选：候选标题=页面标题、封面为空、网络分片混成一组** | 真机采集显示 `pageData.ok=false/not_declared`、`network` 为空（页面数据钩子在该页没命中）；候选里有一条 `url == 页面地址`、`duration=0/size=0` 的「页面视频 · 最佳可用」占位（结构化 meta 通道无证据也放行），另有一组 `network:<tab>:www.douyin.com` 把多个视频的音/视频分片混在一张卡里；标题回退 `document.title`、封面为空 | 已修：①结构化 meta 通道加证据门槛（必须 `og:video` 或时长>0），不再产出占位候选；②适配器 `capture.containers` 补精选弹层真实容器（`[data-e2e="modal-video-container"]`、`slideList`、`feed-item`、`feed-active-video`、`feed-video`、`video-info` 与 class 兜底，`feed-item` 排最前）；③新增 `selectAuthorHandle`（容器文本行首 `@作者 · 日期` 取昵称）与容器标题回退；④新增 `capture.ignoreUnboundStream: true`——抖音走 yt-dlp 页面解析，裸 `douyinvod` 分片无视频身份，不再进候选。验证：`test_adapter_douyin.js` J/K 段、扩展测试全绿、`tools/verify/verify-link.ps1` 对采集里的抖音直链真机下载 PASS。未验：网络分片仍按 `network:<tab>:<host>` 归组，同组可能混多个视频 |
| K25 | **信息流列表页只上报「当前播放器」，滚动/切换视频不再新增候选** | `capture.primarySelection: "current-player"` 每轮只允许一个播放器进入 `planAdapterDiscovery`，列表页二十多张卡片被裁成一张 | 已修：新增声明 `capture.catalog` / `catalogContainer`（信息流列表模式）——采集侧只收卡片容器内的播放器并绕过主播放器过滤，每张卡各自成为候选；配套 `ignoreUnboundStream` 让同标签页 CDN 分片不再挤占卡片（`Capture.Catalog` + `validateCatalog`，A-119）。**同日的坑**：`catalog` 被当成站点属性后，`/video/<id>` 详情页没有卡片容器、正在播放的视频被整条丢掉 → 改为「容器内一个播放器都没有 → `catalogEffective = false` 回退主播放器」，`applyTabLocationChange` 只在 pathname 变化时清候选。验证：`test_adapter_runtime.js` H 段、`Check-All` OK |
| K26 | **信息流卡片只有第一张有封面，其余全是占位图** | `containerArtwork` 用 `naturalWidth/width >= 96` 过滤图片，而信息流封面是**懒加载**的（未进视口时 `src` 为空、真实地址在 `data-src`/`srcset`，两个尺寸都是 0），除首屏外全被过滤；容器里没有大图时也不再向上找一层 | 已修（三次修正）：①尺寸判定改为「已解码尺寸 / `getBoundingClientRect` 布局尺寸 / 懒加载属性」三者择一，保留 96×54 下限挡头像；②排除近正方形且长边 <200 的头像，封面链固定为「声明封面 → `<video poster>` → 播放器自身向上的 `background-image` → 容器最大图 → `og:image`」；③容器取不到再向父节点找一层。**仍占位的真因不在选图侧**：候选在卡片 DOM 渲染完成前就被发送、随后被 `_pageResolverSent` 与后台按 URL 去重锁死，最终根因见 K27 |
| K27 | **抖音精选信息流卡片封面/标题（已修复并真机验证）** | 前四次修正方向对但都不是根因；真根因是 `extension/js/content-script.js` 的 `absoluteImageUrl("")` 里 `new URL("", location.href)` 返回**页面地址本身**——「没有声明封面」因此变成一个合法但打不开的 URL，弹窗拿它当 `<img src>` 加载失败，于是显示占位图 | **已修并真机验证（2026-12-05 20:56）**：`absoluteImageUrl` 先挡空值/`#`，并显式排除等于 `location.href` 的退化值；配套「半成品候选（既无封面、标题也仍等于 `document.title`）先不发、不记去重，补到封面后用 `update: true` 补发一次」（`background.js` 的 `addMedia` 合并进已有候选）。真机：信息流 9 个帖子全部显示封面与正确标题，逐卡上报、滚动累积、详情页单卡均正常。本条关闭 |
| K28 | **顶栏 Eagle 状态写死「未连接」，Eagle 实际已连接** | Eagle 正在运行（`/health` 返回 `eagleAvailable:true`），桌面端顶栏却一直显示「Eagle 未连接 · 下载可用」；根因是 `frontend/src/app/TopBar.tsx` 那段 pill 是**硬编码文案**，从未读 `AppStatus.eagleAvailable`——健康接口早就在真实探测，界面没用 | 已修：新增 `frontend/src/stores/health.ts`（`eagle: unknown/connected/disconnected` 三态，读 `appStatus()`；读失败保留上一轮结论，一次超时不得把「已连接」翻成「未连接」），顶栏 pill 改为读它并支持点击重探；刷新时机＝启动、窗口重新聚焦、页面可见性恢复（遵守 PF-1，不轮询）。验证：`stores/health.test.ts` 3 例、`tsc --noEmit` 干净、真机顶栏显示绿点「Eagle 已连接」 |
| K29 | **自绘标题栏的关闭键点了没反应** | `WindowControls` 的 `close()` 调 `window.runtime.WindowClose()`，但当前 Wails 版本的 `frontend/wailsjs/runtime/runtime.d.ts` **只导出 `WindowHide`/`WindowMinimise`/`WindowToggleMaximise` 等，没有 `WindowClose`**；可选链 `?.()` 把缺失方法静默吞掉，按钮永远无效（最小化/最大化走的是存在的原生方法，所以没露馅） | 已修：关闭键优先 `WindowHide()`（B-813 语义：关闭＝隐藏到托盘），仅在它缺失时退回 `WindowClose()`；`frontend/src/app/TopBar.test.tsx` 3 例锁定。教训：给运行时绑定写 `?.()` 之前先确认 `runtime.d.ts` 里真有这个方法——可选链会把「方法不存在」伪装成「点了没效果」 |
| K30 | **自定义目录静默卸载失败（`uninstall.exe --uninstall /S` 不带 `/dir`）** | 自定义目录安装后执行 `<dir>\uninstall.exe --uninstall /S` → exit 2，目录与注册表都残留；根因是 `Uninstall` 在 `opts.Dir` 为空时直接走 `resolveDir` → `DefaultDir()`，忽略了注册表登记的 `InstallDirectory` | 已修（对象已随 K32 移除）：`opts.Dir` 为空时**先读注册表 `InstallDirectory`、再退到卸载程序自身所在目录**，两者都拿不到才报错；`TestUninstallRootSelection` 锁定该回退顺序 |
| K31 | **`--removedata` 静默卸载 exit -1、数据目录清不掉（火绒 `ADV:Trojan/SelfRemove.BA` 自删除误报）** | 安装到临时目录后执行数据目录里的 `uninstall.exe --uninstall --removedata --quiet` → **exit -1**，安装目录与注册表删干净、数据目录内容原样残留；同一时刻火绒弹「恶意行为监控 / `ADV:Trojan/SelfRemove.BA`」。根因：卸载时 `detachSelf` 把**正在运行的自身 exe 重命名**到 `%TEMP%`，火绒行为监控把「重命名/删除自身可执行文件、删除自身所在目录」判为自删除型木马并击杀进程 → 后续清理全部中断。这是**行为规则而非静态特征**，改文件名/加签名解决不了 | 已修（第一性原理：卸载器永不碰自己）：删除 `detachSelf` 与 `scheduleDelete`；`--removedata` 改为 `wipeDataDirKeep`（`os.Executable()` 定位自身、`ReadDir` 跳过自身 exe，其余逐个 `removeAllRetry`，`Result.DataRetained` 记录保留条目数）；`DataKept` 仅在保留条目 >1 时为 true。**真机两轮**（无进程 / 客户端运行中）均 exit 0、只剩 `uninstall.exe`、火绒日志无新增。已知边界：残留约 3.2 MB 卸载器本体是刻意设计；客户端从非安装目录启动并锁着数据库时 `stopRunning` 匹配不到，数据库会删不掉（提示手工清理）。**修复对象已随 K32 整体移除**，教训保留 |
| K32 | **安装器整体换为 Inno Setup 6（方案 B），旧 Go 安装器移除** | 用户反馈自研 Go 安装器「太垃圾」，要「正常装软件的那种安装器」（参考 Arduino MSI）；决策为完整替代——删除 `cmd/setup`、`cmd/uninstall`、`internal/setup`，新增 `installer/setup.iss`（Inno Setup 6.7.4 编译，UTF-8 BOM）与重写的 `tools/Build-Installer.ps1`（三源版本校验 → staging → ISCC → 产物 + sha256） | 能力与契约见 [10 §9](10-DISTRIBUTION.md)。**真机矩阵全 PASS**（installer-dev + 独立 verify-inno，报告 `dist\verify-shots\REPORT.md`）：A 产物/版本资源、B 静默安装矩阵（干净 `/S /CURRENTUSER`、已安装裸 `/S`、`/dir=` 忽略、原生 `/VERYSILENT`、未知参数非 0 无模态）、C 卸载矩阵（默认保留数据、`/REMOVEDATA` 与 `--removedata` 别名、装→卸→重装→卸往返）、D 交互向导与卸载确认框、E 旧 Go 安装器迁移（假旧卸载器被调用、缺失时 exit 1 不装）、F 火绒日志零新增、G 清理与数据恢复；**唯一需人工一次**：「为所有用户安装」的 UAC 安全桌面无法无人值守自动化。**已知问题（不阻断发布）**：①程序运行中卸载会残留主程序 exe 并提示「有部分内容未能被删除」（Wails 未注册 Restart Manager/AppMutex，Inno 的 `CloseApplications` 关不掉占用文件）；②`/REMOVEDATA` 测试注意 Inno `{localappdata}` 是真实 Known Folder、不跟随 `LOCALAPPDATA` 环境变量；③卸载器未知参数被 Inno 忽略（原生行为）；④`/?` 帮助为英文。遗留：干净机器 `/S` 静默首装须显式 `/CURRENTUSER` 或 `/ALLUSERS`（见 [10 §9.2](10-DISTRIBUTION.md)）；安装包未签名（V5） |
| K33 | **顶栏 Eagle 状态假阴性：一次探测 `false` 就翻「未连接」** | Eagle 正在运行、`/health` 返回 `eagleAvailable:true`，但顶栏 pill 偶发翻成「Eagle 未连接 · 下载可用」并一直挂着；根因是 `/health` 对 Eagle 的探测是「报告能力」语义——Eagle 读自己的大索引超时也会如实报 `false`（HTTP 200，不报错），而 `frontend/src/stores/health.ts` 直接采信一次 `false` | 已修：`refresh()` 在上一轮为 `connected` 时把一次 `false` 只当可疑，`RECHECK_DELAY_MS = 1200` ms 后复探，两次都 `false` 才翻转；读失败（`state = null`）仍保留上一轮结论。验证：`stores/health.test.ts` 两例（一次 false 复探仍连接 → 保持已连接；复探也 false → 翻未连接） |
| K34 | **退出卡住不退出 + 托盘交互与关闭键 hover** | 三条独立根因：①Wails v2.16.0 的 `Frontend.Quit()` 先调用 `OnBeforeClose`，返回 true 就直接 return，首版「关闭即隐藏」把退出请求一起吞了；②systray v1.12.2 的 Windows 实现里 `WM_LBUTTONUP`/`WM_RBUTTONUP` 默认都弹菜单，需显式 `systray.SetOnTapped`；③`TopBar.tsx` 的 `hover:bg-danger-soft hover:text-danger` 引用的 `--color-danger*` 在 `tokens.css` 里不存在，Tailwind v4 不生成该类 | 已修：`Core` 增加 `quitting atomic.Bool`，`Quit()` 先置位再 `runtime.Quit`，`beforeClose` 见 `Quitting()` 立即 `return false` 放行；`startTray` 在 `systray.Run` 之前 `systray.SetOnTapped(c.ShowWindow)`，菜单只留「退出」；关闭键改 `hover:bg-err/15 hover:text-err`。消息级真机验证：`WM_CLOSE`→窗口隐藏且进程存活、`WM_LBUTTONUP`→窗口重新可见、`WM_COMMAND id=1`→进程 exit 0（<1 s） |
| K35 | **抖音精选页「10 张卡 9 张不可用」：页面占位被当媒体、无身份裸流全量上报、页面计划不带会话** | 精选页一次捕获 14 条候选、弹窗可见 10 张，逐条点验只有 1 张能下：3 张是 `resolver=page` 的页面占位（建计划后由 `route_fallback` 从 direct 改路 page，yt-dlp 无会话 → `douyin_session_expired`），6 张是无 `role`、无 `groupKey` 的 CDN 分片。根因：①`ignoreUnboundStream` 声明了但 `background.js` 只标记 `unboundPageMedia` 后继续上报；②`partitionGroups` 用 `catalogItem !== true` 作折叠门槛，抖音每张卡都是 `catalogItem: true`，「同视频直链卡 + 占位卡」永远折不掉；③页面占位提交时 `mediaKind` 为空被推成 `direct`，且不传 Cookie | 已修（4 处）：裸流按站点声明直接丢弃；`partitionGroups` 改按内容身份去重（从 `streamId`/`groupKey`/页面 pathname 抽 8~30 位数字 ID，同 ID 才折）；页面计划显式 `mediaKind: "page"` 并经 `chrome.cookies.getAll` 把当前 Cookie 放进 `runtimeHeaders.cookie`（只进内存）；`resolveMediaKind` 对 `page` 与 `wechat` 一并豁免浏览器下载模式。验证：`tests/js/test_page_placeholder_contract.js` A~G 七组、真实采集离线回放 `visible 10→9 / hiddenResolver 1`。**结论（2026-12-09 复测 + 手动复现）：带齐 Cookie 仍 `douyin_session_expired`、0 字节；手动用随包 yt-dlp 复现 `Failed to download web detail JSON: HTTP Error 403` → 抖音 web detail API 需要 `a_bogus` 请求签名，yt-dlp 生成不了，Cookie 不是充分条件**——页面占位走 yt-dlp 这条路当前不可用（K61 的根因）。Cookie 传递链路保留（对其他站点的页面解析仍有用）；弹窗 0 候选已有空态「暂未发现媒体」 |
| K36 | **抖音「信息流其他卡片无直链」：`module/feed` 未声明、hook 响应 1 MiB 上限、URL 模式过窄** | 采集的 network 段证明抖音每屏都发 `POST /aweme/v2/web/module/feed/`（200），但候选里只有当前播放视频 1 条直链：`page-hook.js` 的 `MAX_RESPONSE_CHARS = 1 << 20` 会把一屏多条 aweme 的完整 `play_addr` 整段丢弃，适配器 `pageData.hooks` 漏了 `module/feed`，`urlPattern` 又写死 `aweme/v2/...`（v1 不匹配） | 已修（纯声明 + 常量）：补 2 条 `module/feed` hook（`itemsPath` 分别 `aweme_list[]` 与 `data[].aweme_list[]`）、`urlPattern` 放宽为 `web/module/feed`、`page-hook.js` 上限提到 `8 << 20` 并对「hook 命中但解析为空」打 `console.warn`。验证：重载扩展后同一页面候选从 4~10 条涨到 **60 条**（58 条 `douyinvod.com` 直链、28~31 个不同 aweme_id）。**但「候选能发现」不等于「能下载」**：同轮点这些直链 3 次全部 `download_redirect_cross_origin`——抖音 CDN 在 `*.douyinvod.com` 子域间 302，被 `internal/media/downloader.go` 的 `sameHostRedirectOnly` 按跨源拒绝。**2026-12-24 已裁决并实施**为「scheme 相同 + 端口相同 + 可注册域（eTLD+1）相同」（[ADR-007](adr/ADR-007-redirect-same-registrable-domain.md)），判据见 K55；状态：**已实施，真机待验**（K62），未验前不得宣称抖音直链下载已修复 |
| K37 | **产品范围收敛为下载与 Eagle 导入（IDM 集成整体移除）** | 用户决定（m00321「IDM 我都不做了 那个就删掉吧」、m00433「eagle 要做啊 eagle 别删了」） | 已删：Go 的 `/api/source`·`/api/jobs`·`/api/preview` 与 `notImplemented`/`writeNotImplemented`/`handleSource`，`/api/plan/import` 改调 `Service.RetryEagleImport`（`handlePlanImport`，`TestPlanImport_ForwardsToService` 覆盖 200/404）；扩展删 `content.js`、`eagle-bridge.js` 的 `pendingEvents`/重试 alarm/`/api/source` 501 消费与 manifest 项；前端删 IDM 导航与 `PAGE_STAGE.idm`；文档原地删除引用。验证：`go build` + `go test -count=1 ./...` 全绿、扩展 28 个测试 0 失败、前端 153 全过、契约覆盖/文档卫生/markdownlint OK |
| K38 | **「下载完成后弹系统通知」（用户硬性要求第 3 条）此前完全未实现** | 全仓没有任何通知发送代码；原 `tray.notify` 只记 `slog.Warn`、`Core.NotifyPlanTerminal` 全仓无调用者，两处都是死代码。根因：`fyne.io/systray@v1.12.2` **没有任何通知 API**（无 `ShowMessage`/`Notify`/`NIF_INFO`，`Shell_NotifyIcon` 的 `nid` 与窗口句柄也未导出），托盘库这条路走不通，只能另接 Windows 原生 toast。已实现：①平台层 `internal/platform/notify.go`（`Notify(title, message, folder) error`，Windows 原生 toast，AUMID 固定 `LiudiDownloader.Desktop`，首次通知时惰性写 HKCU 注册；点击通知用 `protocol` 激活 + `file://` URI 由 Windows 直接打开文件夹、**不经过本进程**；推送钉在 `runtime.LockOSThread()` 常驻线程串行执行、单条 15 秒超时；非 Windows 返回明确错误）；②业务层 `internal/service/plans_notify.go`（`Deps.Notifier` 为 nil 时整套通知关闭；只在 `MarkPlanCompleted` / `MarkPlanFailed` **写库成功之后**入队，重试/用户停止/启动恢复都不通知；2 秒合并窗口；退出时不弹；失败只记 `slog.Warn`）；③装配层注入 `platform.Notify` 并删除两处死代码。依赖 `git.sr.ht/~jackmordaunt/go-toast/v2 v2.0.3`（Unlicense OR MIT）由 indirect 提为直接依赖，未新增其它第三方库。**未验边界**：①toast 的**真机可见性**与「点击通知打开文件夹」需要用户目视确认——自动化只证明 `Notify` 返回 nil；②PowerShell 回退路径未实测（真机走的是 COM）；③失败通知没有可打开的文件夹（设计取舍）；④`-race` 竞态检测不可用（本机无 gcc）；⑤非 Windows 桩只在单文件层面交叉编译通过，整包 `GOOS=linux` 因**既有**的 `internal/platform/single_instance.go` 没有构建标签而失败（与本轮无关）；⑥`design/preview/shoot.py` 在本机跑不起来（Playwright 首屏加载超时；已用干净 HEAD 的 worktree 做 A/B，证明是改动前既有问题）；⑦生产路径 `patchCandidateRow` 的「选中状态更新」没有任何测试断言覆盖（既有缺口） | **协议处置**：自动化只证明 `Notify` 返回 nil；toast 真机可见性与「点击打开文件夹」经用户目视确认前，[11](11-ACCEPTANCE.md) T-UI-09/10 的**人工项不算通过**，也不据此改协议断言 |
| K39 | **视频号捕获与诊断导出整条链路未经真机验证** | 阶段 5 的捕获子系统（证书安装 → 代理接管 → bridge 注入 → 候选 → 页内/桌面下载 → 停止恢复）与诊断导出（`DiagnosticsExport` / `DiagnosticsOpenDir`）本轮只到「代码 + 单测 + 全仓门禁」：M2 证书确认、M3 捕获期间微信播放、M4 页内与桌面下载（含页内「源文件升级」拒绝判定）、M6 连续切换 ≥5 条不串片、M7 秘密不落盘、M8 停止后代理恢复、M9 换出口对照**全部待用户真机配合**；M5（高清）仍**未通过**——W12 高清资产签发接口与完整参数无定论，原画 feature-gate 默认关闭，**不得宣称视频号高清已修复**；`04 I8`（就绪超时，现写死 10 s）与 `I9`（download 回执 10 s）待真机校核 | 自动化只证明状态机与投影结构正确（`internal/capture`、`internal/diagnostics`、`internal/service`、`internal/ui` 全绿）。真机项按 [11](11-ACCEPTANCE.md) 的人工项逐条确认后才算通过；未验之前**不得**对外宣称「视频号可用」，也不得据此改协议断言 |
| K40 | **真实 WinHTTP 调用从未执行；诊断页「复制摘要」的剪贴板路径未验证** | 上游解析（`internal/proxy/upstream.go` + `upstream_winhttp.go`）的 `readIEProxyConfigWinHTTP` / `winHTTPProxyForURL`、结构体布局、`GlobalFree`、`WinHttpCloseHandle` 与 CONFIG_URL / AUTO_DETECT 两个分支**只经静态审阅与假实现**（`upstream_test.go` 全部替换包级函数变量），真机一次都没跑过；WPAD 自动检测的耗时未测（app 侧已加 5 s 预算兜底）。诊断页「复制摘要」在 Wails WebView2 下 `navigator.clipboard` 的可用性同样未验证（已要求实现降级路径） | 在**真实配了 PAC / WPAD 的机器**上跑一次「开始捕获」，确认上游解析的来源与耗时；复制摘要在真机上点一次，未走通就按降级路径呈现。两者都不影响其它功能，但**不得**据未验结果宣称「上游解析已验证」 |
| K41 | **便携包 / zip 没有对应构建脚本，现有产物不含 `liudi-capture.exe`** | 捕获子进程已接入 `wails build` 的 `postBuildHooks` 与 `tools/Build-Installer.ps1`（安装包实测 `RESULT: OK`，载荷 77 文件 / 334.7 MB），但**免安装目录与 zip 没有构建脚本**——`dist/release/` 下现有的便携目录与 zip 是本轮之前打的，不含 `liudi-capture.exe`，从它们启动会在「开始捕获」时报 `capture_spawn_failed` | 发布前必须用带 capture 的构建重新打便携包；在此之前**不得**把现有便携包当作「支持视频号」的版本分发。启动警告与诊断页会如实报出缺失，不静默降级 |
| K42 | **捕获期间系统代理被其他软件抢占（2026-12-13 真机现场）** | 现场：19:41:59 捕获启动写入 `ProxyEnable=1` / `ProxyServer=127.0.0.1:7184` / `ProxyOverride` 追加 `finder.video.qq.com;*.finder.video.qq.com`，`proxy-restore.json` 记 `original = {enable:0, server:127.0.0.1:7890}`；随后 FlClash（进程 `iKuuuVPNCore`，`C:\Program Files\FlClash\app\iKuuuVPNCore.exe`，监听 `127.0.0.1:7890`）把系统代理改回 `enable=1` / `server=127.0.0.1:7890`，绕过列表里没有视频号条目，微信 `WeChatAppEx` 的 3 条连接指向 7890。现象：视频号页「候选 0 / 观察 0」，界面却显示「系统代理=已应用」。根因两处：① `capture.State.ProxyApplied` 是启动时写死的快照，捕获期间从不回读注册表；② 视频号页面在捕获开始前就已加载，bridge 只在页面重新加载时注入（参考项目 `docs/WECHAT_CHANNELS.md` 要求「退出当前视频并重新进入播放」）。捕获链路本身已实测正常：curl 经 7184 访问 `channels.weixin.qq.com` 返回 200 且已注入 `bridge.js?token=…` 脚本标签；`finder.video.qq.com` 走隧道不终止 TLS；`example.com` 走隧道 200。子进程 stderr 仍由 `internal/capture/pipe.go` 的 `drainStderr` 丢弃（E3/B-722 既定决策），本轮**不改透传** | 规范与实现均已落地（后端 `internal/{wechat,capture,service,ui,diagnostics}` + 前端视频号页，**自动门禁全绿、真机未验**；提示规则另补了阶段守卫——只有 `waiting_wechat` / `capturing` 才显示）：[04 §3.3.6](04-INTERFACES.md) 的 `CaptureState` 增 `proxyLost` / `proxyNotice` / `proxyStats`（11→14 字段）并新增 §3.3.6.1 十项计数、§3.2 新增绑定 `CaptureReacquire`、§5.2 父→子 4→5 方法（`set_upstream`）；[06 §7.6](06-WECHAT.md) 现场检测（2 秒轮询 / `state` 1 秒超时、**只告知不自动抢**）与重新接管七步；[09 §3.2](09-UI.md) 系统代理卡三态 + 次按钮「重新接管流量」+ 只读代理诊断区；B-724、T-WX-21~23、T-UI-15。**修复后待验（全部未验）**：① 重新接管后 `proxyLost=false` 且系统代理等于本次 applied；② **重新进入视频号页面后候选是否增长**（`bridgeServed` 是否由 0 变正、`candidateCount` 是否随之增长）；③ 停止后系统代理等于抢占者的值；④ 2 秒轮询对微信播放与下载吞吐的影响（对照 PF-A5）；⑤ 真实 Clash 内核类软件写回频率下的翻转与恢复稳定性。在此之前**不得**宣称「视频号捕获已修复」，也不得据此改协议断言 |
| K43 | **视频号捕获「微信流量完全不进捕获代理」（2026-12-13 深夜真机，未解决）** | 2026-12-13 22:32 重新构建后真机复验：视频号页点「开始捕获」，界面「系统代理=已应用」（`127.0.0.1:3927`），代理诊断在清零后随微信播放增长到「已处理请求 17 / 当前连接 4 / 峰值 9 / TLS 已解析 13 / 识别脚本投递 1 / 已注入页面 1 / 已插桩脚本 9」，但 **`candidateCount` 恒为 0**；同一时刻微信 4.2.1.11 的 `WeChatAppEx` / `Weixin` 全部连接是 **IPv6 直连腾讯**（`2409:...:443`、`:8080`），没有一条连到 `127.0.0.1:3927`。系统代理在捕获期间被外部反复改写（`ProxyEnable` 1↔0、`ProxyServer` 回 `127.0.0.1:7890` 或残留），而 FlClash 进程当时并未运行（改写来源未定）。微信每次打开视频号都会**新起 `WeChatAppEx` 容器进程**（22:44 / 22:46 / 22:47 均新增）。已按参考项目 issue #604 的社区方案把两份 `engineConfig.json` 的 `featureSwitch.handleFinder` 由 `true` 改为 `false`（备份 `%TEMP%\dsh-bak\engineConfig-*-20261213-224016.json`，现场与恢复方法见 [handover §11.8](handover.md)），微信重启后配置未被覆盖回 `true`；但旧实验的失败顺序是「先重启微信（22:41）、后开捕获（22:42）」——容器启动时系统代理仍是关闭的，**「先开捕获、再打开视频号」的顺序尚未验证**。用户反馈「只要开启代理就白屏」；白屏是否由注入导致未证实，两个待查点：`internal/wechat/proxy.go` 的 `decodeBody` 只解 gzip/deflate（上游若回 `br`/`zstd`，压缩体会被原样输出且删除编码头，浏览器渲染必然失败）、`internal/wechat/inject.go` 的 `InstrumentJS` 对大型 bundle 做字节级括号计数改写（可能误改）。 | 先按「开始捕获（系统代理先变 3927）→ 微信退出视频号页面 → 重新打开视频号（新建容器读代理）→ 播放」顺序复验；**2026-12-13 深夜未及执行**（用户要求先记录文档）。若仍无任何 3927 连接：说明 4.2.1.11 的 LiteApp 连页面资源都不走系统代理，需按参考项目 `pkg/scraper/wxchannels/liteapp.go`（687 行）与 `inject/runtime.js`（366 行 / 13,157 B）的方案补 LiteApp 注入——拦 `res.wx.qq.com` 的 `libpag` SDK 脚本（`^/t/wx_fed/cdn_libs/res/libpag/[^/]+/libpag(?:\.min)?\.js$`）注入 runtime、新增 `/__assets/wxchannels/liteapp/bootstrap` 端点（用 `channels.weixin.qq.com/web/pages/feed` 注入资产拼 bootstrap、把 `"assets_base_url":"/__assets"` 替换为 `https://res.wx.qq.com/__assets`，仅 `location.origin === "https://liteapp.weixin.qq.com"` 生效）。**本条未解决**：不得宣称视频号捕获已修复，也不得据此改协议断言；M5 高清同样仍未通过。 |
| K44 | **2026-12-19 这一轮扩展与桌面端改动全部未经真机验证** | 浏览器下载模式上传链路（身份头 / 续传 `Range` / 请求头白名单与预算）、后台捕获状态（关标签落盘、去重 LRU、pageData 注入三重闸门、清单 DRM 识别、捕获与侧边栏开关）、字幕识别与 DRM 透传、列表排序与虚拟列表、弹窗性能与新功能（搜索 / 排序 / 清空 / 其它标签页 / 捕获与侧边栏开关）、桌面端字幕轨与请求头 `extra`、适配器 `drmPaths` 与字幕 role 校验——**证据只有单元测试（`tests/js` 33 个文件）+ `go test` + 门禁 + 代码审阅**，没有在真实 Chrome 里重载扩展跑过一次 | 按 §3.10 复验（重载扩展 → 弹窗「已连接」→ 出候选 → 下载到电脑 → 计划 `completed` + ffprobe）。**P6 要单独验一次**：开浏览器下载模式 → 点下载 → 桌面端出现计划并 `completed`（这是本轮修掉分片 403 的那条链路）。未验前不得对外宣称这些修复已生效 |
| K45 | **字幕轨的两端兼容与一处既有行为变更** | ①库里旧计划把字幕记成 `track = audio` + `kind = subtitle`，桌面端按 `kind` 识别（`isSubtitleTrack`），但中转会话键仍按**轨道名**——旧计划仍等 `audio` 会话，新扩展传 `subtitle` 时那条字幕不会被采用（**未做双键兼容**）。②为让 P6 与 P3 一致，本轮**改动了 P3 的既有行为**：此前落在 `req.Tracks` 的字幕轨会被位置推断当音频映射进 FFmpeg，现在统一旁挂交付（`splitSubtitleTracks` + `attachTrackSubtitles`，`internal/media/subtitle_track_test.go` 覆盖）。③扩展侧字幕 MIME（`declaredCandidateMime`）与 `unboundStreamRoleOf` 的字幕扩展名护栏**没有专门的新测试**；无扩展名的字幕地址保守不判成字幕 | 旧计划重下时字幕可能缺失——重新建计划即可，不据此判下载失败。P3 的行为变更是有意收敛；若某站点依赖「字幕被并进合并」，按本表记录而不是回退 |
| K46 | **6 KB 请求头预算只在 P2 清单路径执行；扩展侧预算是另一套** | 桌面端 `maxHeaderBudget = 6 << 10` 只在 `internal/media/manifest.go` 的 P2 清单路径执行（超限 `headers_too_large`，一个字节都不写）；P1/P3/P6 取字节路径本就没有这道检查，本轮**既没新增也没放宽**。扩展侧 `eagleBridgePrivateHeaders` 的 6144 字节预算是**另一套**：按 `name + ": " + value + CRLF` 的 UTF-8 字节数计量、按优先级丢弃低优先级头（不报错） | 排查「请求头丢失 / 请求头过大」时先分清是哪一侧：扩展侧丢头**不报错**，桌面端 P2 超限**整单失败** |
| K47 | **清单字幕轨在扩展侧只识别、不接线** | `subtitleTracks`（HLS `TYPE=SUBTITLES` / DASH 字幕 AdaptationSet，上限 20）只在 `extension/js/eagle-bridge-candidate-logic.js` 产出，**不透传给弹窗**（内容脚本 `mediaMeta` 与后台 `mediaMeta → info` 白名单都不带它），也没有任何消费者；弹窗的字幕选择吃的是**组内 `kind === "subtitle"` 的独立候选**，清单模式下 `selectedCandidates` 明确把字幕置空。清单里的字幕仍由桌面端 P2 自己解析并下载（`internal/media/manifest.go` 的 `acquireSubtitles`，[05 §5.3](05-DOWNLOAD.md)） | 不要把 `subtitleTracks` 当成已接线的字幕入口。「清单字幕轨在弹窗可见 / 可选」是**另一个未做的能力**，且不能简单把 rendition 地址当文本轨提交——HLS 字幕 rendition 指向的是 m3u8 播放列表，直接当字幕轨下载会交付一个改名成 `.vtt` 的 m3u8 |
| K48 | **深度搜索 / MSE 缓存捕捉本轮未做（用户决定）** | `deepSearch` 选项仍无人消费、`Message: "script"` 仍恒 `error no exists`；纯 MSE/blob 播放页仍可能零候选。2026-12-19 用户选择「这一轮不做，先落地其余全部」 | 这是**已接受的回退**，不是缺陷；这类页面按 §3.10 复验时预期候选为 0，不据此判定扩展回归 |
| K49 | **「其它标签页的媒体」是标签页列表 + 跳转，不是候选聚合** | 后台按 tab 存候选、弹窗只取当前 tab；本轮新增的是**标签页列表（标题 / 域名 / 条数，最多 10 个、按条数降序）+ 一键跳转**（`data-action="jump-tab"`），**没有**把别的标签页候选混进当前列表——跨标签页 `groupKey` 合并会串组 | 需要「跨标签页聚合视图」是另一个产品能力，未做；不要按「其它标签页的媒体没聚合」判缺陷 |
| K50 | **清空当前页候选不再弹确认框** | `clearCurrentMedia` 原有的 `window.confirm` 已移除（唯一调用点 `data-action="clear-media"`），清空后重拉全量快照并重置去重集合（`clearData` 当前标签分支 `resetDedupe=true`） | 误点会清掉当前页候选（重新播放页面即可抓回，因为去重已重置）；要恢复确认就回退 `extension/js/eagle-bridge-ui.js` 的 `clearCurrentMedia` 与 `clearConfirm` 文案两处 |
| K51 | **未适配站点「抓不到」的根因修复（未做真机验证）** | 2026-12-19：分组层不再把「无播放器归属」整类当分片——`isTransportSegment` 先问 `isUnboundTransportFragment`（清单 / 完整容器扩展名 / 有时长 = 候选；固定字节区间、`.m4s` / `.ts`、无扩展名且无时长、无时长小文件 = 分片），整组未归属的候选带 `unboundOnly` 并在行摘要标注「未归属播放器」；页面占位判据从「末段 6~30 位纯数字」放宽到不透明 ID 与 ID 查询参数（值 ≥ 8）。已适配站点行为不变（`allowUnboundStream` / `ignoreUnboundStream` / `unboundStreamRoles` 语义未动）。验证：新增 `tests/js/test_generic_capture.js`，扩展 **34 个测试文件 0 失败** | **真机未验**。未适配站点可能出现不完整或重复的卡片（K35 的教训）：把 DASH 分轨当完整 mp4 提交时桌面端会明确报错而不是静默下错；页面占位卡依赖 yt-dlp，站点不在其支持列表时必然失败。深度搜索与 MSE 缓存捕捉仍未做（K48），纯 MSE 且无清单的站点仍可能零候选 |
| K52 | **任务列表单条任务被顶到正中、卡片被撑成大空白（2026-12-19 用户截图）** | `.bridge-task-list` 是 `display: grid` + `min-height: 100%`（`extension/css/eagle-bridge.css`），虚拟列表的占位 `spacer` 是它的第一个子节点、也占一条自动轨道；网格默认 `align-content: stretch` 把两条轨道一起撑满容器高度，行本身也被拉高，于是单条任务孤零零居中在一张大空白卡片里 | 已修：容器加 `align-content: start`（单行改动，不动 DOM 结构、不破坏虚拟模式）；`.bridge-group-list` 不是 grid，不受影响。**未真机验证**：自动化门禁不覆盖 CSS，需在 `chrome://extensions` 重新加载扩展后目视确认「行从顶部排、不再出现大空白卡片」 |
| K53 | **YouTube「通用下载」`page_resolve_failed`：不是网络，是扩展带过来的浏览器会话头** | 带 `mediaKind=page` 的 YouTube 地址 4 次尝试全部 `page_resolve_failed`；已排除网络与代理、yt-dlp / deno 副本、地址改写、输出体积与超时、`parsePageInfo` 与 `selectPageChoices`（进程内用真实 JSON 走通）；进程内用真实 yt-dlp 跑 6 种头组合**全部成功**，用桌面端 API 建**不带任何请求头**的同地址计划则**解析通过**。可诊断性缺口：桌面端按 B-722 不记录 yt-dlp 的 stderr，失败日志连退出码都没有，无法从日志判定是哪个头、哪类拒绝 | 判据：同一地址不带 `runtimeHeaders` 建计划能过解析，即证明问题在会话头而不在网络、工具或地址。**修法已于 2026-12-24 裁决并实施**为「带运行时请求头解析失败 → 去掉全部运行时请求头再试一次」（口径与判据见 K56），状态：**已实施，真机待验**。**仍不构成 M10（YouTube 登录会话下载）的修复**——对照实验只证明「不带会话凭据时该地址可解析」，不得据此宣称 M10 已解决 |
| K54 | **gofmt 门禁长期 FAIL：8 个 CRLF 基线文件（与功能无关）** | `gofmt -l internal` 恒列出 `internal/adapter/adapter.go`、`internal/adapter/adapter_test.go`、`internal/app/app.go`、`internal/app/tray.go`、`internal/service/plans_errors.go`、`internal/service/plans_validate.go`、`internal/service/upload.go`、`internal/service/upload_test.go`；实测这 8 个文件**全部是 CRLF 行尾、无 BOM**（gofmt 期望 LF），`Check-All` 因此恒为 `RESULT: FAIL（1 项失败）`，其余 10 步全绿 | **已处理（2026-12-24）**：8 个文件已收口为 LF，`.gitattributes` 加 `*.go text eol=lf` 防回退；`gofmt -l internal` 现无输出。判据：`gofmt -l internal` 无输出即门禁第 1 项通过；新增文件必须 gofmt 干净 |
| K55 | **媒体取字节的重定向边界从「同源」放宽为「同注册域」（2026-12-24 裁决并实施，真机待验）** | 判据：scheme 相同 + 端口相同 + **可注册域（eTLD+1，`golang.org/x/net/publicsuffix`）相同**；主机名不同时**必须剥离** `Cookie` / `Authorization` / `Proxy-Authorization`；**IP 字面量主机仍要求主机完全相同**；跨注册域、换 scheme、换端口一律中止并报 `download_redirect_cross_origin`（不可重试）。抖音 `v11-weba.douyinvod.com → v26-web.douyinvod.com` 的 302 属同注册域，此前被同源规则拒绝（K36） | 规范落点 [05 §4.1](05-DOWNLOAD.md) 与 [ADR-007](adr/ADR-007-redirect-same-registrable-domain.md)；B-304 正文不变（页面解析凭据不得转发给不同主机的媒体 CDN），`blocked_local_target` 不受影响。**已实施，真机待验**：判据是同一抖音直链计划终态不再是 `download_redirect_cross_origin`、产物通过 §3 的 ffprobe 校验；未验前不得宣称抖音直链下载已修复。**2026-12-26 补充**：拒绝分支第一次在真实跨注册域跳转上生效——B 站 1080p 的地址 302 跳到 `yirujs.com` 被正确拦下（见 K68），说明「拦」这一侧按设计工作；「跟随」那一侧仍只有合成用例与本身不重定向的真实地址 |
| K56 | **P4 带运行时请求头解析失败 → 去掉全部运行时请求头重试一次（2026-12-24 裁决并实施，真机待验）** | 只在这两类失败时重试：①yt-dlp 非零退出且适配器**没有**翻译出站点错误码；②解析输出**无法理解**。**不重试**：调用方取消、工具超时或启动失败、输出超限被截断、适配器已翻译出站点错误、本来就没有请求头。两次都失败时返回**第一次**的错误并注明两次退出码。扩展侧不改（抖音依赖会话 Cookie） | 规范落点 [05 §4.2](05-DOWNLOAD.md)；判据是 K53 那条 YouTube 地址（带 `runtimeHeaders`）不再恒 `page_resolve_failed`。**已实施，真机待验**；**这不构成 M10（YouTube 登录会话下载）的修复**，不得据此宣称 M10 已解决 |
| K57 | **206 续传的截断判据失效：残缺分片会被静默交付并标记为已完成（2026-12-24 修复）** | `downloadDirect` 拿引擎返回的**累计落盘长度**（含续传起点 `resumeAt`）去比**本次响应的 `Content-Length`**，两者不同口径：只有短读超过 `resumeAt` 字节才会被发现，`resumeAt` 越大漏检窗口越大。残缺分片随后进入结构校验，而校验拦不住 moov 在前的残缺 MP4，于是残缺文件被标记为 `completed` | 已修：判据改为同口径 `expected`——追加分支用「续传起点 + 本次 `Content-Length`」，`Content-Range` 给了文件总长就**优先用文件总长**；非追加分支（200，或 `bytes=0-` 的 206）直接用 `Content-Length`；`Content-Length < 0`（长度未知）时**不凭长度判截断**，只能靠连接错误 / EOF。读短时**保留分片**（它就是下次续传的起点）并失败，不交付。回归 `internal/media/resume_truncation_test.go`（206 短读小于续传起点必须失败且不交付 / 206 完整成功 / 200 短读仍失败 / chunked 不误判）；反向验证：旧判据确实会交付 3,172 字节的残缺文件，新判据能抓住。规范落点 [05 §4.1](05-DOWNLOAD.md)。**已知取舍**：对「返回有界子段而非到文件尾」的 CDN，本判据会判截断并失败——宁可失败也不静默交付残缺文件。**真机待验**（需要一个真实的续传场景） |
| K58 | **P6 轨道键两端规则不对称，同类轨会撞键并静默交付错文件（2026-12-24 修复）** | 桌面端 `uploadTrackKeys` 与扩展 `eagleBridgeTrackKeys` 本应互为镜像，实际并不对称：扩展对未知 role 的兜底是「首条 `video`、其余 `audio`」，桌面端 api 侧 `streamKind` 却把非 audio/subtitle 一律归 `video`；而且桌面端**不保证键唯一**。两条同类轨（如 `[video, file]`、`[image, image]`、`[hls, hls]`）于是算出同一个会话键：桌面端 `uploadRegistry.state` 对同一个会话查两次、一条上传完就判 `done`，`toEngineTracks` 让两条引擎轨指向同一个 `.bin`——K45 同类的静默损坏 | 已修：两端统一为「**基名 + 出现顺序编号 + 一次调用内两两不同**」。基名：字幕恒 `subtitle`；其余轨道**只有一条时恒 `main`**（与 api 侧 `trackRole(kind, multi=false)` 一致，单条 audio 也是 `main`），多条时 `audio` 归 `audio`、**其余（含未知 role）一律 `video`**。编号：第 1 次出现就是基名本身，第 n 次是 `基名 + n`（`video2`、`audio2`、`subtitle2`……）。扩展侧白名单同步放宽为四个基名各自带**可选数字后缀**。**现有可达路径（最多一路视频 + 一路音频 + N 条字幕）的键完全没变**——被改的只有未知 role 兜底与重复基名两条不可达分支。回归：桌面端 `TestUploadTrackKeys_MirrorsExtensionRule`（11 个子用例，含 `toEngineTracks` 每条轨 `LocalPath` 各不相同）、扩展 `tests/js/test_browser_upload_chain.js`（`[{},{}]` 由 `["video","audio"]` 改为 `["video","video2"]`，并新增撞键组合与白名单用例）。规范落点 [05 §4.4.5](05-DOWNLOAD.md)。**真机待验**（P6 整条链路仍无真机） |
| K59 | **YouTube 媒体 CDN 403：2026-12-24 定的「本机出口环境」结论已被 2026-12-26 实测推翻，根因是随包解析器过期半年** | 计划 `p_eb3e803f40338b06ff2461f157207103`（K53 那条地址、无毒头）在最终构建上**解析与选轨都成功**，但取字节 4 次尝试全部 `HTTP 403`（`target_host=rr4---sn-a5msenl7.googlevideo.com`、`target_path=/videoplayback`、`downloadedBytes=0`）。八条证据：①解析出的地址带 `ip=`（绑定出口 IP）；②用 yt-dlp **自己**给出的 `http_headers`（`Accept` / `Accept-Language` / `Sec-Fetch-Mode` / `User-Agent`）经同一系统代理请求同一地址 → 403；③直连超时（代理是唯一通路）；④让 **yt-dlp 自己下载**（`-f worst`、`--retries 0`）→ `unable to download video data: HTTP Error 403: Forbidden`；⑤同一地址连取 5 次全 403（不是偶发）；⑥换一条普通公开视频同样 403；⑦逐个 player client 试：`android_vr` / `tv_embedded` / `android_sdkless` 能解析但下载 403，`tv` 报「页面需要重新加载」，`web` / `web_safari` / `ios` / `mweb` / `android` / `web_embedded` 直接拿不到格式；⑧403 来自 Google 自己的媒体服务器（响应 `Server: gvs 1.0`，裸路径回 404），说明代理正常转发、不是代理拦的。仓库里**没有**任何传 `player_client` / `extractor-args` 的通道（全仓零命中），站点差异按红线只能进 `adapters/*/adapter.json`。**这八条只证明了「旧版解析器产出的地址在这个出口下取不到字节」，没有证明是出口的问题**——当时缺的关键对照是「同一出口换新版解析器」，2026-12-26 补上后结论反转 | **定论已推翻并改写（2026-12-26）**：同一台机器、同一条代理、同一出口，把随包 yt-dlp 从 `2026.06.09` 换成 `2026.12.12` 后，`Me at the zoo` 的 360p 与 240p 两条格式**都 100% 下载成功**（629,172 B 与 117,066 B）；`Big Buck Bunny` 的 1080p 视频轨与音频轨直取均为 `HTTP 206`。旧版产出的地址**缺 `n` 参数**、带 `rqh=1`，新版地址含 `n` / `ns` / `ratebypass` / `cnr`——YouTube 在这半年里升级了地址校验规则，旧版解析器不知道新规则。**因此根因是随包解析器过期，不是出口 IP、不是我们的代码、不是缺 Cookie**；PO Token 也不是必要条件（新版地址同样无 `pot` 仍可取）。已实施的修复与仍未验的边界见 K66。**该条件已于 2026-12-26 解除**（公开视频、直链路径端到端真机通过，见 K66）；清单轨双输入分支未端到端验证、M10 登录会话下载仍未修复，两者都不在「已打通」范围内 |
| K60 | **P6 上传失败被静默吞掉（2026-12-24 修复）+ P6 正常链路、直链兜底与 403 快失败全部真机通过** | 抖音视频轨在扩展上下文取源被 403 拒绝时，扩展只把错误留在临时诊断里、**不向桌面端上报**，计划一直 `running` 到桌面端 5 分钟超时才转 `failed`（`upload_abandoned`）。根因事实：①扩展上下文（Service Worker / 弹窗）对视频候选 7 种请求形态**全部 403**，音频候选全部 200/206；②同一条地址在**页面上下文**（`chrome.scripting.executeScript` + `world: "MAIN"`）取则 200/206；③`Origin` / `Sec-Fetch-*` 是 fetch 禁止头，扩展无法伪装——**加请求头修不了**（要真正支持需新增「页面上下文取字节」传输，属架构级改动，本轮未做） | 已修：扩展任何轨道失败都**立刻** `DELETE /api/upload { state: "aborted", reason }`（`reason` 脱敏：地址→`<url>`、压空白、限长 200），桌面端清洗后**只写日志**（不落库、不展示），无会话轨道的 `aborted` 也让计划立即失败、迟到中止只记 `upload_abort_ignored`；用户文案改为可操作建议（关闭「浏览器下载模式」后重试）。**真机已验（2026-12-24，最终构建 + 重载扩展）**：①P6 正常链路 `browser/browser` 3.2 s `completed`（4,006,019 B，ffprobe h264 1920×1080 + aac 15.348 s）；②直链兜底 `direct/direct` 2.7 s `completed`（788,493 B）；③弹窗候选 / 任务 / 设置三页布局目视正常；④**403 快失败**：抖音视频页浏览器下载模式计划 **0.10 秒**转 `failed`（`upload_aborted`、0 字节），日志 `reason="媒体地址返回 403"`。两条操作事实：扩展「重新加载」会触发 `onInstalled(update)` 清空 `storage.session` 里已捕获的候选（需重新播放页面）；后台桌面 Chrome 的键盘 / 文本 / 滚轮不接受后台投递（需 `delivery_mode: "foreground"`） |
| K61 | **抖音页面占位在精选页必然失败 `douyin_session_expired`：根因是 `aweme/detail` 签名墙，不是缺 cookie（2026-12-25 定位，本轮未修）** | 2026-12-25 真机：精选页正在播放的视频（`/video/7721687970499005736`，829 s）在采集里**没有任何直链候选**，只有页面占位（`streamId=page:player-aq29f9`）；52 条直链属于 feed 里另外 26 个视频。点占位建的计划 `p_30f659ef…` 2 秒内 `failed`、`errorCode=douyin_session_expired`，日志 `page_resolve_attempt attempt=1 with_runtime_headers=true header_names=Cookie,Origin,Referer exit_code=1 duration_ms=1896 outcome=site_error`——**Cookie / Origin / Referer 都带上了仍然失败**，且 `site_error` 不重试（只 1 次）。原因是精选页不发 `aweme/v1/web/aweme/detail`（[handover §8 第 13 条](handover.md)），而 yt-dlp 的抖音提取器只请求这个接口 | **本轮未修**。适配器把 yt-dlp 的 `Fresh cookies` 映射成 `douyin_session_expired`（`adapters/douyin/adapter.json`），所以用户看到的是「需要新鲜会话」。三条候选修法都不成立：①换 yt-dlp 为打过补丁的分支构建——上游 [PR #17826](https://github.com/yt-dlp/yt-dlp/pull/17826) 经 GitHub API 核实**仍为 open、未合并**（`viking1304:douyin-fix`，2026-10-15 提交、2026-12-08 最后更新），替换会影响**所有站点**的 page 解析；②自建抖音专用解析器——违反 A-105 / A-118（站点差异只能进 `adapters/*/adapter.json`，适配器不得影响下载路径）；③自己算签名——外部资料对缺哪个签名说法不一（`x-secsdk-web-signature` + `aid=6383`，或 Argus / `uifid` 环境指纹），且常量会过期。**「不检查 cookie、缺的是签名」来自外部资料（两份独立实测 + 提取器源码片段），本机按 B-722 不记录 yt-dlp stderr，未本地复核**。可用替代路径（**文档记载，本次未验**）：打开该视频详情页 `douyin.com/video/<id>`——抖音只在详情页发 `aweme/detail`，该接口适配器已声明 hook，2026-12-02 有真机 PASS |
| K62 | **K55 仍未被真实抖音验证（2026-12-25 复核）** | 当日 5 条抖音直链计划全部 `completed`（证据见 §3.7），但**这批地址本身不重定向**：对真正下载的 4 个 `groupKey` 各发一次不跟随重定向的 `Range: bytes=0-0` 探测，4 条全部 `206`、**无 `Location`**。另需注意：**成功路径本来就不打重定向日志**（2026-12-24 的同域重定向合成用例成功时也只有 `delivered`），所以「日志里没有重定向事件」既不能证明走了、也不能证明没走 | **不得据此宣称 K55 / K36 已在抖音真机验证**。[CONTEXT](../CONTEXT.md) §3.1 待办 1 的「未验前不得宣称抖音直链下载已修复」保持不变。复验判据不变：拿到一条会跨主机重定向的真实抖音签名 CDN 地址，看同一计划终态不再是 `download_redirect_cross_origin` 且产物通过 ffprobe 校验 |
| K63 | **调试采集的截断正好落在关键证据上（2026-12-25 定位失败的原因）** | 要给「正在播放的那条没有直链候选」补声明，必须知道它的数据来自哪个接口，但 `capture-20261225.jsonl` 的 `truncated` 是 `{pageHtml: 65536, storageLocal: true, performance: 30, network: 40}`：`network` 只留 40 条（被 `mcs.zijieapi.com/list` ×36 与 douyinvod 206 占满）、`performance` 只留前 30 条且全是静态资源、`pageHtml` 截在 65536 字符（该视频 ID 与 `play_addr` / `bit_rate_audio` / `_ROUTER_DATA` 在截断后的 HTML 里 0 次命中）；`page.globals` 只记名字与类型（`__INLINE_PLAYER_DATA__` 是 object，**内容不存**）；`storage.local` 只有 `CurrentVideoProgress` 与 `__PRE_CACHE__KEYS`（`…$7721687970499005736#h264#DASH`），没有媒体地址 | 本轮**未改**采集上限（改了也要重新采集才生效）。另两条取证路本次都不通：内置浏览器未登录时精选页 feed 不渲染（`[data-e2e="feed-item"]` 数量 0、全程无 feed 请求）；用户 Chrome 未装 MiniMax Code 扩展、无法驱动。**下一步只需要一件事**：一次登录态页面观察（调大采集的 `network` / `performance` 上限后重采，或在已登录页面读一次 `__INLINE_PLAYER_DATA__` 的结构），拿到真实结构后改动只在 `adapters/douyin/adapter.json`，下载路径一行不动 |
| K64 | **候选列表的重复与降级条目（2026-12-25 观察到，只影响列表干净度）** | 快照 7（10:59:27）56 个候选 = 52 条直链（26 个 `groupKey`）+ 4 条页面占位。占位里 `page:player-aq29f9` **被登记两次**（同 `groupKey`、同地址、时长 829 与 828.954，标题一条带 `@…第36集：`、一条不带）；`page:player-i1u4yg` 的地址是页面地址、标题是页面标题「抖音精选电脑版 - 抖音旗下优质视频平台」；`page:player-1jytyzb` 与已有直链的 `frame-0:7694512778857532691` 是同一条视频。26 组直链里 2 组只有视频没有音频、2 组有两条音频、1 组视频 `label` 为空 | **本轮未改**（不影响下载：5 条直链计划全部成功）。属于候选生成 / 去重层，改动前需先确认不影响已适配站点的分组与默认选择（K51 的分组层刚改过） |
| K65 | **计划的 `sourceUrl` 记的是页面 / 弹窗地址，不是所选视频地址** | 2026-12-25 的 5 条抖音直链计划，`sourceUrl` 全是同一个 `https://www.douyin.com/jingxuan?modal_id=7721687970499005736`（正在播放的那条的弹窗地址），而实际下载的是 feed 里另外 4 条视频。标题与产物都对，但按 `sourceUrl` 复现会对不上 | **本轮未改**。属于可追溯性缺口，不是下载缺陷；任务页有「打开任务来源」动作，先确认它的语义（打开页面 vs 打开所选视频）再决定要不要把所选候选的地址一并落库 |
| K66 | **YouTube 下载修复：解析器升级 + 选轨直链优先 + 清单轨双输入兜底 + 过期提示（2026-12-26 实施，直链路径端到端已验）** | 根因见 K59：随包 yt-dlp `2026.06.09` 解析成功但产出的地址必然 403。已实施四项：①随包 `media-tools/yt-dlp.exe` 升级到 `2026.12.12`（SHA-256 `4ecf269c…d8c76b6`，与官方 `SHA2-256SUMS` 一致），`YOUTUBE-RESOLVER-VERSION.json` 同步 5 个字段，Deno 保持 2.8.1（实测够用）；②选轨改为「分辨率 → 直链优先 → 码率」（`internal/media/page.go` 的 `betterVideoFormat` / `isDirectFormat`）——同分辨率先取直链，因为直链走 P1（可续传、字节口径进度、按 §8 重试），清单走 P2（FFmpeg 一次性拉取、无续传）；③双轨里只要有一条是清单就改走 P2 双输入（`splitManifestTracks` + `executeManifestInputs`）——P3 的 `downloadTrack` 一律按直链取字节，清单轨会把清单文本当字节下回来；④诊断页「媒体工具」卡片对版本号读得出日期的工具显示「可能过期 · 已 N 天」，诊断导出 C 组同步带 `freshness`。规范落点 [05 §4.2](05-DOWNLOAD.md)、[05 §4.6.1](05-DOWNLOAD.md)、[05 §4.6.4](05-DOWNLOAD.md)、[04 §3.3.10](04-INTERFACES.md)、[09 §3.5](09-UI.md) | **已验与未验（逐条不得夸大）**：①**直链路径端到端已验（2026-12-26 真机）**——桌面端 API 建 YouTube 公开视频计划 `p_7dfe1e1eeeda5cd613d2e8c4fa6a523a` → `completed`，产物 629,172 B，ffprobe `h264 320×240 + aac 立体声 18.9 s`、`probe_score=100`；走的是新规则选中的 format 18 直链，字节数与 CLI 对照实验的 `new18.mp4` 一致。**双轨（视频轨 + 音频轨）合并已端到端验证（2026-12-26 复核）**——`https://www.youtube.com/watch?v=2PuFyjAs7JA` 计划 `p_6b9e441f89be63c0c0f5b8d986a5bb6f` → `completed`，产物 16,273,134 B，ffprobe `vp9 3840×2160 11.72 Mbps + aac 128 kbps 立体声`、11.05 s；选中的正是新规则要选的 format 313 直链（同分辨率的清单 format 625 是 13.7 Mbps，未被选），这条给的是精确 `filesize`、字节断言通过。**清单轨双输入分支仍未端到端验证**——实测的三个视频在每个分辨率与每条音频上都有直链可选、新规则优先直链，触发不了该分支；它只有单元测试（`TestSplitManifestTracks` 7 例 + FFmpeg 参数用例）与一次手工 FFmpeg 双输入实证。②**M10（YouTube 登录会话下载）仍未修复**，本轮只测公开视频。③第二输入自己也是清单时，音频只取第一条流（`1:a:0?`），**不按码率挑**。④**调用方自己声明的清单轨**（`req.Tracks` 里给清单地址）仍走 P3，本轮未改。⑤**抖音未回归**（没有真实抖音地址），升级对抖音的影响未验证。⑥过期提示的 **90 天阈值是本项目自定**，yt-dlp 自身没有「版本过期」概念；它只是提示，**不阻断下载**。⑦长期方向「借浏览器上下文取字节」（cat-catch 的 UMP 旁路）**未实施**，只做了分析。顺带修掉一个静默降画质的缺口：`runManifestFFmpeg` 在有第二输入时原本写死 `-map 0:v:0?`，会丢掉 DASH 选中的 `0:v:N`，现在由 `videoMapArg` 保住序号 |
| K67 | **验证脚本的字节数断言在解析器只给近似值时必然 FAIL（2026-12-26 真机）** | YouTube 端到端验证的下载与产物校验都 PASS，但最后一步报 `产物大小 629172 != plan.totalBytes 635110`。原因：yt-dlp 对 format 18 **没有精确 `filesize`、只有 `filesize_approx`**（按码率×时长估算），而 `internal/media/page.go` 的 `formatBytes` 在缺精确值时回落用它，于是计划的 `totalBytes` 是估算值；实际落盘 629,172 B（与 CLI 对照实验的 `new18.mp4` 一致），计划的 `downloadedBytes` 也是 629,172——**产品数据是对的** | 不是下载缺陷，也不是截断：引擎的截断判据用响应自己的 `Content-Length`（[05 §4.1](05-DOWNLOAD.md)），不受估算值影响。**本轮未改**验证脚本的断言，也未改 `formatBytes` 的近似值回落（改了会让所有只给近似值的站点进度退回阶段语义）。复验时把脚本的「产物大小 == `totalBytes`」当作**仅在解析器给了精确 `filesize` 时成立**的断言 |
| K68 | **B 站 1080p 下载被重定向策略拒绝：解析器升级解锁了更高分辨率，而这条格式的 CDN 主机会跨注册域跳转（2026-12-26 回归发现，本轮未修）** | 回归验证 `verify-link.ps1 -Url https://www.bilibili.com/video/BV1NN11ziEb3/ -MediaKind page` 的计划 `p_9b324483f9d008c81481823591b81ecd` **解析成功**（`page_resolve_attempt outcome=ok`）但取字节失败：`download_redirect_cross_origin`、`redirect_policy=same_registrable_domain`、`downloadedBytes=0`；计划 `totalBytes=28,441,928` 正好等于 format 30080 的 26,145,406 加 format 30280 的 2,296,522，说明选轨符合预期。实测选中的 format 30080（1080p avc1、tbr 2323.9）主机是 `upos-sz-mirrorhw`／`upos-sz-estghw.bilivideo.com`，**302 跳到 `https://zz10`／`zz12.yirujs.com`**（3 次探测全部跳转；不带 yt-dlp 请求头时该主机直接 403）；同视频的 100026（1080p av01）、30064（720p）、30016（360p）、30280（音频）都是 206 直出、零跳转。`yirujs.com` 与源主机同属 39.135／39.136 段（移动 CDN）。**证书取证（2026-12-30）**：源主机出示 `CN=*.bilivideo.com, O=上海幻电信息科技有限公司`、签发者 GlobalSign GCC R46 OV TLS CA 2025、链到 GlobalSign Root R46、`chainOk=True`、TLS 1.3；跳转目标出示 `CN=*.yirujs.com`、签发者 DigiCert Encryption Everywhere DV TLS CA - G2、链到 DigiCert Global Root G2、`chainOk=True`。两张证书都出自公共 CA，**都不是本机那把「微信视频号本机捕获根证书」签的**，所以这个 302 是持有 B 站私钥的服务器发出的——**是 CDN 自身行为，不是本机中间人**（这一条是取证结论，不再是推断） | **不是本轮选轨规则造成的**：这条视频 8 个视频格式与 3 个音频格式**全是 https 直链**（一条清单都没有），「同分辨率直链优先」在它上面是空操作，新旧规则都选 30080。**是解析器升级的副作用**：旧版 `2026.06.09` 对同一视频只给到 480p（7 个格式），选中 30032（`upos-sz-estgoss`，206 直出）——2026-11-30 那次成功的 7,120,123 字节正是它；新版解锁 1080p 后，「最高分辨率优先」选中了会跨注册域跳转的 30080，**这条视频于是从「能下（480p）」变成「下不动」**。拦住它的是 2026-12-24 实施的 [ADR-007](adr/ADR-007-redirect-same-registrable-domain.md)（同 scheme + 端口 + eTLD+1），而 K62 当时就写明「还没有一条真实的跨主机重定向地址可验」——**这是它的第一个真实反例**。可选修法（**都未实施，需用户裁决**）：①取字节遇 `download_redirect_cross_origin` 时改选同分辨率的下一条格式重试（不动安全边界，代价是可能落到同分辨率的较低码率或不同编码）；②对**不带凭据**的媒体请求放宽到「可跨注册域，但换主机必须剥离 `Cookie`／`Authorization`／`Proxy-Authorization`，且仍拦本地目标」（要改 ADR-007 与 B-304 的口径）；③不改，记为已知限制。**未验**：受影响的范围**仍未统计出来**——2026-12-30 用 B 站热门接口取 3 条样本，只有 1 条解析出视频格式（`BV1jH2KzLEki`，最优格式落在 `*.mcdn.bilivideo.cn`、206 直出、不跳转），另 2 条解析不出视频格式；所以既不能说「B 站普遍受影响」，也不能说「只有这一条」。B 站其余分辨率与 AV1 档没有在应用内端到端跑过 |
| K69 | **根 `dist/` 被 `.gitignore` 整目录忽略（与 [18 §7](18-DOC-GOVERNANCE.md) 第 9 条矛盾）；三份载荷文档不在仓库，干净克隆打不出合规安装包（2026-12-30 文档普查发现，本轮未改）** | ①`.gitignore` 第 6 行是**未锚定**的 `dist/`，因此整个根 `dist/` 都不入库——实测 `git ls-files dist` 返回 **0 条**，其中包括 `dist/使用说明.txt`；而 [18 §4](18-DOC-GOVERNANCE.md) 的顶层表原把 `dist/` 写成「入库：是」、[18 §7](18-DOC-GOVERNANCE.md) 第 9 条又要求「根 `dist/` 与 `frontend/dist/` 是两回事……要用 `/前缀` 锚定」，**文档与现实互相矛盾**（本轮已把这两处改成如实记录）。②`tools/Build-Installer.ps1` 把 `SOURCE.txt`、`RELEASE-NOTES.md`、`使用说明.txt` 当作「不在仓库里」的文档（脚本注释原话）：`Copy-StageDocument` 先找仓库根、再退到 `dist/release/<*-版本-win-x64>`，两处都没有就 `Write-Warn` 跳过**且不失败**；`使用说明.txt` 走 `Find-UsageReadme`（仓库根没有非 ASCII 名 `.txt`，恒为 null），同样只 WARN 跳过。根 `LICENSE` 在仓库里，这三份不在。③因此在**干净克隆**上构建安装包会缺这三份载荷，而 [02 B-901](02-BEHAVIOR.md) 与 [10 §5.3](10-DISTRIBUTION.md) 要求用户可见发行目录必须含使用说明与源码获取说明 | **本轮只改文档，不动 `.gitignore`**（改它会改变下次提交的内容，由用户决定）。三条可选修法（**都未实施，需用户裁决**）：①把 `dist/` 改成锚定的 `/dist/release/`、`/dist/verify-installer/`、`/dist/verify-shots/`、`frontend/dist/`，并把 `dist/使用说明.txt` 纳入版本库；②把三份载荷文档收进仓库（如 `docs/release/`）并让 `Build-Installer.ps1` 从仓库取、找不到时**失败而不是跳过**；③不改，记为已知限制。**未验**：干净克隆构建缺件这件事**没有实测**——本轮没有做干净克隆安装包构建，结论来自脚本源码与 `git ls-files` 读数 |

### 3.9 站点无关性

协议脚本**不得包含站点名/域名分支**：链接只是参数，任意直链走同一 8 步（[14](14-SITE-ADAPTERS.md) 的 A-101/A-102 精神：站点差异只进适配器声明，不进公共代码）。示例素材（§3.7）只是证据，不构成依赖；换链接不改脚本。

### 3.10 扩展链路的真机复验（浏览器侧，2026-11-30 增补）

协议 A 覆盖桌面端 API 下载链路（K6）；扩展链路需要真实 Chrome 与用户登录态，无法完全脚本化（站点 WAF 会拦自动化浏览器）。复验步骤：

1. `chrome://extensions` → 开发者模式 → 加载/重新加载 `E:\AIWork\DSH\download_refactor\extension`（站点声明改动后必须点「重新加载」）。
2. 启动桌面端（`build\bin\留底下载器.exe` 或已安装版本），扩展弹窗顶部应显示「已连接」。
3. 打开目标页面（如 `https://www.xinpianchang.com/a13867644`）并播放几秒；再点扩展图标 →「候选」应出现视频候选（新片场为 `720P`/`360P` 两条，带封面与时长）。
4. 点「下载到电脑」→ 桌面端「下载任务」出现计划；终态 `completed` 后用 ffprobe 核对产物轨道与时长。
5. 失败时收集：扩展弹窗文案、桌面端任务错误、`%LOCALAPPDATA%\LiudiDownloader\logs\liudi.log` 末尾 50 行；不要用 `-MediaKind page` 对 WAF 站点下结论（K8）。

判定：候选出现 + 计划 `completed` + 产物可播放 = 扩展链路 PASS；任一步失败按证据归档，不改协议断言。

**2026-12-05 增补（Behance / Vimeo / CCV 真机）**：Behance 页两类视频都要各验一遍——① 自有视频（页面里 `VideoModule.embed` 是 `www-ccv.adobe.io/v1/player/ccv/<ID>/embed` 的 CCV 播放器，banner 里通常看不到 `<video>`）；② 内嵌 Vimeo（`player.vimeo.com/video/<id>?h=<hash>` iframe）。判据是 popup 出现 **清单**候选（如「最高 2160p」，详情里有 240p–2160p 档位），点下载后桌面端计划 `completed`、`ffprobe` 同时有视频与音频流；若只出现「视频 · N 个资源」并按段下载，走 K13 排查。用户于 2026-12-05 实测两类均可下载。

**2026-12-05 增补（Vimeo 独立观看页）**：`https://vimeo.com/<id>` 与 Behance 内嵌播放器不同——它的播放器在顶层、用 `blob:` + MSE，页面没有 `playerConfig` 与播放器 iframe（K14）。验法是打开观看页、点播放、等 3–5 秒再看 popup：应出现带档位的清单候选（426p–2160p），点下载后计划 `completed`、`ffprobe` 同时有 h264 视频与 aac 音频。若 0 条，先看采集文件里 `pageData.reason`（`not_found` 属正常，走的是 `request` 通道）与桌面端日志；用户于 2026-12-05 实测通过（后端同链路 1080p：h264 1920×1080 778.53 s + aac 778.58 s）。

**2026-12-05 增补（Instagram 首页多帖）**：IG 首页是无限流，一屏多条帖子、轮播帖内还含多个视频，验证要分三层：①**帖子级**——滚 3 屏后 popup 每行应是 `@作者 · 文案`，而不是「媒体」或「Instagram」；②**轮播级**——含多个视频的帖子详情里应出现「视频 1/N」，序号与页面顺序一致，单条与「全部下载」都可用；③**完整媒体**——选一档下载后 `ffprobe` 的时长应与页面一致（几秒、几十秒都正常），绝不能是 2 秒的分片（若是，走 K15 排查，看采集里 hook 候选是否只有 ~40 条）。采集文件里可先看 `pageData.hooks` 是否被补挂、`candidates` 里 `qualitySource: "page_hook"` 的条数与 `groupKey` 分布。

**2026-12-05 增补（IG 帖子页 / 弹窗）**：点开单个帖子（`/p/<短码>/`、`/reel(s)/<短码>/`，含从主页九宫格或 feed 点开的弹窗）后，popup 里应出现**当前这条**的候选，标题是 `@作者 · 文案`，详情有多档清晰度与音频轨。判据三条：①行标题不是页面标题「Instagram」；②`pageData` 通道的候选 `qualitySource: "page_api"`；③下载产物 `ffprobe` 时长与页面一致。若当前帖不出现，先看 `pageData.request` 是否被渲染出来（`videoId` 由地址里的短码解析）、后台响应是否 `too_large`——帖子页首屏 HTML 约 1.9 MB，属 K17 场景；抓整页时只看 `<script type="application/json" data-sjs>` 里的 SSR 数据块，别去 page 的 XHR 里找。

**2026-12-05 增补（弹窗 v2 布局）**：v2 是主从双栏（600×574，左 344 / 右 256），验收不靠肉眼对图，而是 `python design/preview/shoot.py`——用真实 CSS/JS + `chrome` 桩 + 六套夹具在 `file://` 下渲染六态（普通/轮播/批量/空态/任务/设置），对 `design/spec-v2.json` 的 124 项元素做 ±2px 几何断言 + 59 项行为断言（标签/折叠入口/浮层/批量条/任务动作），并输出 `design/screens/actual-*.png`（2×，与 `design/screens/v2-*.png` 参考图同尺寸）。改任何 popup 布局后先跑它；`RESULT: PASS` 且 27 个 `tests/js` 全绿才算完成。注意 K16：断言选择器必须取自实现（`.bridge-nav`/`.bridge-nav-gear`/`.bridge-inspector-preview`/`#bridgeCandidateFooter` 等），不能照抄设计稿的类名。

**2026-12-05 真机复验（用户 Chrome 实测，三项均通过）**：①设置是右列抽屉——打开时左侧候选仍可见可滚可点，点左侧或 Esc 即关；②候选持续增长时轮播帖「视频 1/N」列表保持在原滚动位置，不再弹回顶部；③ⓘ 气泡移开锚点 / 切视图 / 点任意处立即消失，不再叠加。

## 4. 方案 B：最小可观测性改动

> **实施状态（2026-11-30）：本章已实施并逐项核对**（状态列见 §4.4/§4.5；契约同步见 [05 §7](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md)，[12 §3.1](12-CONVENTIONS.md) 复核后无需改动）。§4.1 保留**实施前**的问题现状作为改动依据；§4.2/§4.3 的表格是权威契约，不因实施而改写。

### 4.1 问题（实施前现状，已验证）：跨源重定向被压成"网络错误"

| 环节 | 现状 | 后果 |
| --- | --- | --- |
| 重定向策略 | `sameHostRedirectOnly`（`internal/media/downloader.go:279-288`）在 scheme/host/port 任一不同时返回**普通 error**（文案已安全，不含 URL） | 拒绝本身正确；但错误没有稳定类型/码 |
| net/http 包装 | 该错误被 `net/http` 包成 `*url.Error`，其文本含请求 URL | 不能把原始文本外传（B-303/B-722，[12 §3.3](12-CONVENTIONS.md) E3） |
| 洗错 | `send`（`internal/media/downloader.go:687-722`，第 719 行）用 `scrubURLError`（`internal/media/http_direct.go:195`）把非超时/非取消错误统一成"网络错误" | **跨源信息丢失**，也丢失了"这是不可重试的安全拒绝" |
| 落码 | `downloadDirect` 取字节失败处（`internal/media/downloader.go:540-543`）固定 `d.fail(req, CodeDownloadFailed, err)` | 落为**可重试**的 `download_failed`，按 [05 §8](05-DOWNLOAD.md) 白白重试（默认 5 次） |
| 日志 | `logFailure`（`internal/media/errcode.go:239-248`）只记 `component/event/code/plan_id/cause` | 日志看不出"本次代理模式"与"重定向策略" |

约束提醒：`internal/media/errcode.go:23-26` 明确要求 `Code` 取值域**只有** [05 §7](05-DOWNLOAD.md)、§7.3 已定义的码，新增码必须先登记进 05 对应表（[12 §7](12-CONVENTIONS.md)：行为边界变更先改文档）。本节是**改动前**的落点记录（行号同改动前）；实施后的落点与状态见 §4.4/§4.5。

### 4.2 错误分型（已实施）

#### 4.2.1 新增错误码

| 项 | 值 |
| --- | --- |
| 错误码 | **`download_redirect_cross_origin`** |
| 语义 | 取字节过程中，HTTP 重定向因**跨源**（scheme + host + port 任一不同）被 `sameHostRedirectOnly` 拒绝而中止 |
| 触发范围 | **所有**经 `DefaultHTTPClient` 的取字节路径（P1 直链、P3 轨道取字节、清单探针、字幕）命中同一判据时统一报此码——判据是"哪个安全策略拒绝"，不是"哪条路径" |
| 可重试 | **否**。登记到 [05 §7.2](05-DOWNLOAD.md) 不可重试清单；`attempt_count` 不再增加（[05 §8](05-DOWNLOAD.md)） |
| 用户文案 | `下载地址跳转到了不同来源，已中止以保护请求凭据`（安全中文，不含 URL/路径/秘密，符合 [12 §3.3](12-CONVENTIONS.md) E3；`05 §7.4` 文案规则适用） |
| 稳定性 | 码一经发布语义不得改变（[12 §3.1](12-CONVENTIONS.md)） |
| 不适用 | 重定向次数超过 16 跳（`MaxRedirects`）**不算**跨源，本阶段不新增码，保持 `download_failed`；若将来要分型，必须先登记 05 §7.2 |

#### 4.2.2 分型矩阵（至少覆盖两类）

| 场景 | 错误码 | 可重试 | 行为 |
| --- | --- | --- | --- |
| 跨源重定向被拒绝（scheme/host/port 任一不同） | `download_redirect_cross_origin`（新） | 否 | 中止，不跟随、不剥凭据（B-304 行为不变）（2026-12-24 起改为同注册域，见 ADR-007 / K55） |
| 连接失败 / DNS / 连接重置 / TLS 失败 | `download_failed`（现有） | 是 | 按 [05 §8](05-DOWNLOAD.md) 有界退避重试 |
| 请求超时（`context.DeadlineExceeded`） | `download_failed`（现有），cause 保留"请求超时" | 是 | 同上 |
| 用户取消（`context.Canceled`） | 不产生用户可见失败（B-308 的 `canceled`） | — | 保持现状 |
| 重定向次数超过 16 跳 | `download_failed`（现有） | 是 | 保持现状 |

#### 4.2.3 实现约束（可直接照做）

1. 在 `internal/media/downloader.go` 定义哨兵错误（文案不含 URL），例如 `var errCrossOriginRedirect = errors.New("重定向到不同来源，已中止以保护请求凭据")`；`sameHostRedirectOnly` 的跨源分支返回该哨兵（可 `%w` 包装，但不得拼入 `req.URL`）。
2. **必须在洗错之前判定**：`scrubURLError`（`internal/media/http_direct.go:195`）内部先 `errors.Is(err, errCrossOriginRedirect)`，命中则返回**保留哨兵链**的错误；**不能**先统一成"网络错误"再交给上层判断——那样哨兵已丢失。
3. 错误分类**只能**用 `errors.Is` / `errors.As`（`net/http` 把它包成 `*url.Error`，`url.Error.Unwrap` 可穿透）。**禁止**字符串匹配错误文本、**禁止**用错误文本做流程控制（[12 §3.3](12-CONVENTIONS.md) E5）。
4. 取码：`downloadDirect` 取字节失败处（`internal/media/downloader.go:540-543`）由固定 `CodeDownloadFailed` 改为"从错误取码，缺省 `CodeDownloadFailed`"；`scrubURLError` 的其余调用点（`internal/media/manifest.go`、`downloader.go`、`subtitle.go`）同一判据生效，避免只修直链、清单/字幕仍丢诊断。
5. 文案与"可重试"两处都要同步：`internal/media/errcode.go` 的码定义/文案表/`Retryable`，以及 `internal/service/plans_errors.go` 的不可重试常量区与 `codeMessages`（两处码字符串必须完全一致）；本项**不改变**重定向策略、请求头转发、[05 §4.0](05-DOWNLOAD.md) 降级规则与 [05 §8](05-DOWNLOAD.md) 重试参数。

### 4.3 下载日志字段（已实施）

在下载失败日志（`event=download_failed` 的 WARN 行，落点 `internal/media/errcode.go:239-248` 的 `logFailure`）增加两个字段：

| 字段 | 取值域 | 含义 | 禁止 |
| --- | --- | --- | --- |
| `redirect_policy` | `same_registrable_domain`（2026-12-24 起的当前唯一值；此前为 `same_origin_only`。新增策略必须先改 [05 §4.1](05-DOWNLOAD.md) 并扩本表） | 本次取字节采用的重定向策略名 | 不得含重定向目标 URL、`Location` 头、host/端口 |
| `proxy_mode` | `system` \| `direct` | 本次取字节是否经 Windows 系统代理：`system` = 经系统代理；`direct` = 未经代理（系统代理关闭，或读取失败退化直连，已有 `proxy_read_failed` 事件） | 不得含代理地址/端口/认证信息 |

命名澄清：日志字段 `proxy_mode` 与设置键 `proxy_mode`（[03 §2.4](03-DATA.md)，取值 `auto`/`direct`/`manual`）**不是同一个概念**；前者是"本次取字节的代理路径"的观测值，不得把设置值直接搬进日志。

| # | 要求 |
| --- | --- |
| R1 | 每条 `event=download_failed` 必带 `redirect_policy` 与 `proxy_mode`；结构体默认值也必须有明确枚举值，不允许空串/`unknown` |
| R2 | 值域是**稳定枚举**；新增取值必须同步本表，不得自由文本 |
| R3 | 字段值不含 URL/签名/请求头/代理地址（[12 §4.3](12-CONVENTIONS.md)、B-722） |
| R4 | `level`/`time`/`component`/`event`/`code` 与 `plan_id` 等既有字段保持（[12 §4.1](12-CONVENTIONS.md)）；字段值不参与流程控制 |

落点建议：`logFailure` 增加可观测性参数（如 `func logFailure(code Code, planID string, obs FailureObservability, cause error)`）；`proxy_mode` 由 app 层在构造下载器时注入（`internal/app/downloader.go:161-176` 的 `systemProxyClient()` 读取系统代理成功 → `system`，未启用/读取失败 → `direct`）；`redirect_policy` 由 media 层常量提供。具体类型/命名由实施者决定，**字段名与取值域以本表为准**。

**代理链路补充（2026-12-05，已实施）**：`proxy_mode=system` 现在还覆盖 **FFmpeg/FFprobe 子进程**——`systemProxyClient()` 把解析出的代理地址同时交给 `media.Options.ProxyURL` 与 `service.Deps.ProxyURL`；凡是输入为 http(s) URL 的 FFmpeg/FFprobe 调用，都在输入地址之前带 `-http_proxy <url>`（有独立音频时按输入各带一次，与 `-headers` 同理）；本地文件输入（P1 校验、P3 合并）不带。创建期 DNS 预检在代理启用且解析失败时放行，记 `event=dns_lookup_failed_proxy_allowed`（[03 §4.3](03-DATA.md) 的例外）；解析成功的内网地址仍报 `blocked_local_target`。

### 4.4 契约同步点（实施清单，按顺序执行）

| # | 位置 | 动作 | 期望 | 状态（2026-11-30） |
| --- | --- | --- | --- | --- |
| 1 | [05 §7.2](05-DOWNLOAD.md) | 不可重试清单追加 `download_redirect_cross_origin` | 05 §7 仍是错误码唯一权威；§7.4 文案规则适用 | **已实施**：05 §7.2 清单已在 `disk_full` 之后追加该码 |
| 2 | [05 §4.1](05-DOWNLOAD.md) 重定向行 | 补一句"跨源中止报 `download_redirect_cross_origin`" | **只改错误表达**，"只允许同源跟随"的安全策略文字不改 | **已实施**：重定向行已补"（报 `download_redirect_cross_origin`，不可重试，§7.2）"，安全策略文字原样 |
| 3 | [12 §3.1](12-CONVENTIONS.md) | 复核稳定枚举规则与清单指针；**不在 12 复制码表** | 新码语义不得再变；清单指针仍指向 05 §7 | **已复核，无需改动**：12 §3.1 仍只写"清单见 05 §7、08 §9" |
| 4 | [02](02-BEHAVIOR.md) | **不改**：B-304 行为未变 | 安全契约原样 | **未改**：B-304 文字与行为均未触碰（2026-12-24 起改为同注册域，见 ADR-007 / K55） |
| 5 | [11](11-ACCEPTANCE.md) | 如登记新验收行，必须带 `A`/`A+M`/`M` 类型列（[11 §2](11-ACCEPTANCE.md) 表格式）；建议 ID `T-OBS-01`/`T-OBS-02`，**不强制** | `Check-ContractCoverage` 通过 | **未做**（建议不强制；门禁仍 `RESULT: OK`） |
| 6 | `internal/media/errcode.go` + `internal/service/plans_errors.go` | 码常量、中文文案、`Retryable=false` | 两处码字符串一致；文案不含 URL/路径/秘密 | **已实施**：两处码字符串一致、文案逐字一致；`TestRedirectCrossOriginCode_MatchesMedia` 钉住 |
| 7 | `tools/Check-ContractCoverage.ps1` | 实施后运行 | `RESULT: OK`。该脚本**不校验错误码清单**：它校验 B/P/A 契约覆盖、[11 §2](11-ACCEPTANCE.md) `T-*` 行类型列、`.md` 中 B/P/A 编号的反向引用 | **已通过**：`RESULT: OK` |
| 8 | `CONTEXT.md` | 本轮已登记 `docs/17` 的文档地图导航 | 码/字段权威值在 05 与本文，不复制到 CONTEXT（"一处事实，一处定义"） | **已登记**（用户既有改动；本轮未触碰 `CONTEXT.md`） |

### 4.5 测试要求

全部为**单元测试**，用 `httptest` 本地假服务 + 临时目录（[12 §5.2](12-CONVENTIONS.md) T2/T3），**不依赖外网**；不要求真机外网回归（外网验证属于方案 A 的协议运行，不属于单测）。

| 测试（建议命名，[12 §2](12-CONVENTIONS.md)） | 覆盖 | 断言 | 状态（2026-11-30） |
| --- | --- | --- | --- |
| `TestSameHostRedirectOnly_CrossOriginRejects` | 跨源重定向 | 返回错误且 `errors.Is(err, errCrossOriginRedirect)`；错误文本不含 `http`/`://`/目标 URL | **已实现**（`internal/media/redirect_observability_test.go`） |
| `TestSameHostRedirectOnly_DifferentPortRejects` | 同 host 不同 port（B-304 关键落点） | 仍拒绝（证明安全策略未放松）（2026-12-24 起改为同注册域，见 ADR-007 / K55） | **已实现**（同上） |
| `TestSameHostRedirectOnly_SameOriginFollows` | 同 scheme+host+port 重定向 | 不报错，正常跟随 | **已实现**（同上） |
| `TestScrubURLError_CrossOriginMapsToStableCode` | 码稳定性 | 分类结果字符串 == `download_redirect_cross_origin`；不可重试 | **已实现**（同上；含码字符串/文案稳定性断言） |
| `TestDownloadDirect_CrossOriginRedirectFailsWithNewCode` | 直链取字节到失败点 | 计划错误码为新码；不进入重试 | **已实现**（同上） |
| `TestDownloadFailureLog_HasRedirectAndProxyFields` | 日志字段 | 捕获 slog：`redirect_policy=same_registrable_domain`、`proxy_mode ∈ {system, direct}`、`code` 正确、无完整 URL | **已实现**（同上；覆盖 `system` 注入与默认 `direct` 两例） |
| `TestScrubURLError_NetworkStillDownloadFailed` | 普通网络失败/超时 | 仍是 `download_failed`；超时 cause 为"请求超时" | **已实现**（同上；含端到端连接失败例） |

补充实现的用例（不在上表）：`TestSameHostRedirectOnly_TooManyHopsStaysDownloadFailed` 与 `TestRunDirect_RedirectLoopStaysDownloadFailed` 钉住"超 16 跳仍 `download_failed`"（§4.2.1 "不适用"行）；`TestFailureObservability_NormalizesDefaults` 钉住 R1 的零值归一化（空串/unknown 不得出日志）。补充要求：新码字符串要有**稳定性断言**（防改名）；文案断言必须检查不含 URL/路径/秘密（[12 §3.3](12-CONVENTIONS.md) E3）——已满足（`TestScrubURLError_CrossOriginMapsToStableCode` 与 `internal/service/redirect_code_test.go` 的 `TestRedirectCrossOriginCode_MatchesMedia`）。

### 4.6 安全边界不变（声明）

1. 仍**只允许同源**（scheme + host + port 全等）重定向跟随；跨源仍中止；不剥离凭据后继续跟随（B-304，[05 §4.1](05-DOWNLOAD.md) 不改）（2026-12-24 起改为同注册域，见 ADR-007 / K55）。
2. 请求头/凭据转发规则不变（B-303、B-722 不改）。
3. `retry_max` 与退避算法不变（[05 §8](05-DOWNLOAD.md)）；新码只是把"不可重试"表达正确，不新增重试。
4. 日志新增字段只是**枚举观测值**，不含 URL/秘密（[12 §4.3](12-CONVENTIONS.md)）。
5. 方案 A、B 都不改产品安全策略。**截至 2026-11-30，本章契约已实施；§4.1 是实施前现状记录，不是代码现状描述。**

## 5. A 与 B 的关系

| 维度 | 方案 A（自证协议） | 方案 B（失败可观测性） |
| --- | --- | --- |
| 角色 | **证据生成器**：证明"这一次能下载成功" | **失败诊断器**：证明"为什么失败、失败属于哪一类" |
| 触发时机 | 每来一条新链接运行一次 | 下载失败时自动生效（错误码 + 日志字段） |
| 验证对象 | 真实桌面端 + 真实 API + 真实产物 | 取字节错误分类与日志 |
| 依赖 | 不依赖 B；B 未实施也能跑 | 不依赖 A；单测自足 |
| 输出 | PASS/FAIL + 退出码 + 产物元数据 | 稳定错误码 + 可过滤日志字段 |

闭环用法：新链接 → 先跑 A；A 的终态里若 `status=failed`，用 `errorCode` 判定：`download_redirect_cross_origin` → 命中已知边界 K3：安全策略正确中止，**不是缺陷**；`download_failed` 且 A 摘要显示网络异常 → 按普通网络失败处理（重试/换网络）；其它码 → 按 [05 §7](05-DOWNLOAD.md) 对应语义处理。A 与 B **不互相替代**：A 不是回归矩阵（[11](11-ACCEPTANCE.md)），B 不是错误码扩容（只新增一个码）。

## 6. 验收标准

### 6.1 方案 A 的验收

| # | 判据 | 证据 |
| --- | --- | --- |
| A1 | 脚本位于 `tools/verify/verify-link.ps1` 且为 UTF-8 **with BOM**（含中文；[12 §1.1](12-CONVENTIONS.md)） | 文件编码检查 / read 回读（**已满足**：T3 移入仓库，前 3 字节 `EF BB BF`，294 行） |
| A2 | 对 §3.7 的链接复跑，退出码 **0**，摘要 8 步全 PASS | 脚本 stdout（**仓库版复跑 PASS**：退出码 0、8 步全 PASS，证据见 §3.7） |
| A3 | 证据链完整：计划 id、状态序列、产物字节数、ffprobe（或显式 SKIP 理由） | 摘要表（**仓库版复跑 PASS**：计划 id/状态序列/产物字节/ffprobe 齐全） |
| A4 | 清理生效：计划已 remove、产物已删、本次启动的进程已退出；`-KeepArtifact`/`-NoCleanup` 的运行**不得**声称"已清理" | 摘要表 + API 复查 |
| A5 | 失败/边界语义正确：前置缺失 → 2（T3 后）；产品断言不符 → 1；已知边界 → 记边界证据，不与 PASS/FAIL 混淆 | 摘要表 |
| A6 | 站点无关：脚本文本中不含站点/域名分支 | 代码 review |

> T4 终检（2026-11-30）：仓库版已真实复跑（`-Url 'https://media.w3.org/2010/05/sintel/trailer.mp4' -WaitSeconds 300`），退出码 0、摘要 8 步全 PASS，A2/A3 证据见 §3.7；A1（UTF-8 with BOM、294 行）与 A4/A5/A6 状态不变。

### 6.2 方案 B 的验收

| # | 判据 |
| --- | --- |
| B1 | §4.5 单测全部通过；测试不依赖外网 |
| B2 | 新码已登记 [05 §7.2](05-DOWNLOAD.md)，且 media/service 两处文案与码字符串一致 |
| B3 | `event=download_failed` 日志必带 `redirect_policy` 与 `proxy_mode`（取值域符合 §4.3） |
| B4 | 用户可见消息不含 URL/路径/秘密（[12 §3.3](12-CONVENTIONS.md) E3） |
| B5 | **B-304 未变**：同 host 不同 port 的重定向仍被拒绝（有测试证明）（2026-12-24 起改为同注册域，见 ADR-007 / K55） |
| B6 | 门禁全绿（§6.3） |
| B7 | 新码 `Retryable=false`，不再进入无意义重试 |

> **核对状态（2026-11-30）**：B1–B7 均满足；证据见 §1.3、§4.4/§4.5 状态列与 `internal/media/redirect_observability_test.go`、`internal/service/redirect_code_test.go` 的 PASS，§6.3 门禁全绿；B 真机验证（跨源 301）计划终态 `failed`、`errorCode=download_redirect_cross_origin`、`errorMessage` 不含 URL、`attemptCount=0`——见 §3.7。另：B 站页面回归的 `mark_completed_failed` 修复是 `internal/service/plans_scheduler.go` 的 `runPlan` 终态写库**重开窗**（`dbContext` 10 s 超时在下载开始前创建、覆盖整个下载期；`executePlan` 返回后重新创建写库窗口再写终态），不属于 B 的错误码/日志契约变更——见 §3.7 对应行。

### 6.3 门禁命令

```powershell
gofmt -l internal
go vet ./...
go build ./...
go test -count=1 ./ ./internal/...
& '.\tools\Check-ContractCoverage.ps1'   # 期望 RESULT: OK
& '.\tools\Check-BrandVersion.ps1'       # 期望 OK - all 4 sources report 2.0.0
& '.\build\gen-site-adapters.ps1' -Check # 期望 up to date with adapters/
```

说明：`gofmt -l internal` 应无输出；`Check-ContractCoverage` 失败时按其输出定位（三类检查见脚本头注释）。扩展 JS 与前端门禁不属于本文范围，见 [12 §6.2](12-CONVENTIONS.md) 与 `AGENTS.md` §3。

## 7. 维护

### 7.1 何时更新本文档

| 触发 | 更新位置 |
| --- | --- |
| 协议步骤、断言、退出码变化 | §3 与**同轮**修改脚本（脚本是规范的可执行载体） |
| `health`/`plan`/`plans` 接口契约变化 | §3.4 与脚本同步（接口权威在 [04](04-INTERFACES.md)） |
| 新增/改名错误码或日志字段 | §4 表格 + [05 §7](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md) + 单测 + [12 §3.1](12-CONVENTIONS.md) 复核 |
| 发现新的已知边界 | §3.8 增行（记录表现与处置，不改协议断言） |
| 外网素材失效/漂移 | **只**更新 §3.7 的证据记录；不改协议 |
| T3–T14 实施记录（2026-11-30 ~ 12-02；含 T5 调度写库超时修复、T12 抖音扩展 hook 通道） | 已回写 §1.3、§3.7、§3.8（K3/K9/K10）、§3.10、§4.4/§4.5 状态列、§6.1/§6.2；证据见 §3.7、`internal/media/redirect_observability_test.go`、`internal/service/redirect_code_test.go`；脚本由临时目录移入 `tools/verify/` 后 §1.3/§3.6/§6.1 同步 |

### 7.2 脚本与文档的联动纪律

1. **改一必须改另一**：§3 与 `tools/verify/verify-link.ps1` 是一个整体的"规范文本 + 可执行载体"；只改文档或只改脚本都算文档不一致。
2. **版本可回溯**：脚本在摘要中打印协议版本（如 `protocol=v0`），并让 §3.7 记录该版本；证据与协议版本对应。
3. **不复制**：不把 [11](11-ACCEPTANCE.md) 的矩阵、[05](05-DOWNLOAD.md) 的错误码全集、[12](12-CONVENTIONS.md) 的约定条文抄进本文；只引用。
4. **CONTEXT 只登记导航**：`CONTEXT.md` 的文档地图登记本文一行即可，内容不进 CONTEXT（"一处事实，一处定义"，[CONTEXT.md](../CONTEXT.md) §6）。

## 8. 与其他文档的关系

| 文档 | 关系 | 本文不重复什么 |
| --- | --- | --- |
| [05](05-DOWNLOAD.md) | 下载路径、状态机、重定向规则、错误码、重试的权威 | 六条路径流程、错误码全集、退避算法 |
| [12](12-CONVENTIONS.md) | 错误码稳定枚举、E1–E5、日志字段、编码规则、测试层次、门禁、文档同步 | 约定条文本身 |
| [02](02-BEHAVIOR.md) | 行为与安全契约（B-303/B-304/B-305/B-308/B-722 等） | 契约正文 |
| [11](11-ACCEPTANCE.md) | 回归矩阵、人工验收、阶段门禁 | 测试矩阵与判定数值 |
| [14](14-SITE-ADAPTERS.md) | 站点无关性（A-101/A-102）与适配器边界 | 适配器规范 |
| [04](04-INTERFACES.md) | `health`/`plan`/`plans` 等 API 契约 | 字段全集 |
| [03 §2.4](03-DATA.md) | 设置键 `proxy_mode` 的取值域（与本文日志字段同名不同义） | 设置定义 |
| [01 §8](01-ARCHITECTURE.md) | 日志目录与进程模型 | 架构描述 |
| [`AGENTS.md`](../AGENTS.md) | 交付门禁与助手工作纪律 | 命令清单与执行习惯 |
| [`CONTEXT.md`](../CONTEXT.md) | 项目现状与文档地图（本文在此登记） | 现状叙述 |
