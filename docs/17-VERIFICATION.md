# 17 · 验证与可观测性

本文定义两件事：

- **方案 A · 最小会话自证协议**：用外部脚本把「构建/启动 → 建计划 → 下载 → 产物校验 → 清理」固化成**可重复执行、能给出 PASS/FAIL 证据**的一次会话，每来一条新链接就跑一遍。
- **方案 B · 最小可观测性改动**：给下载失败增加**稳定错误分型**（重点：跨源重定向被安全策略拦下时，不能再被压成"网络错误"），并给下载日志增加**代理模式 / 重定向策略**字段。

两者都**不改变产品安全策略**，尤其不改变"只允许同源重定向"（B-304，[05 §4.1](05-DOWNLOAD.md)）。

> **文档状态**：A 已用 v0 脚本实测通过（证据见 §3.7）；B 已于 **2026-11-30 实施**（工作区未提交，证据与落点见 §1.3、§4.4/§4.5 状态列、§7.1 实施记录）。§4 的契约文本仍是权威描述，但**不再有"未实施的目标契约"**；行为/错误码/日志字段的最终权威值在 [05 §7](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md)。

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
| 不改变重定向安全策略（B-304），不放宽请求头/凭据转发 | B 只改错误表达、可重试判定与日志可观测性（§4.6） |
| 不覆盖扩展发现链路、UI、Eagle 导入、视频号 | 这些走 [11](11-ACCEPTANCE.md) 矩阵与人工项；协议只验证桌面端 API 下载链路 |
| 不把外网素材当作稳定依赖 | 外网会漂移（§3.8 K1）；证据只对当次执行有效 |

### 1.3 现状

| 项 | 状态 |
| --- | --- |
| A 协议脚本 v0 | **已实测通过**；**T3（2026-11-30）已移入仓库** `tools/verify/verify-link.ps1`（UTF-8 with BOM，294 行；默认 `-ProjectRoot` 由脚本位置推导；摘要打印 `protocol=v0`；退出码 0/1/2）。v0 实测时位于临时路径（275 行），证据见 §3.7 |
| B 错误分型 / 日志字段 | **已实施（2026-11-30，工作区未提交）**：新码 `download_redirect_cross_origin`（`internal/media/errcode.go` 与 `internal/service/plans_errors.go` 两处码字符串一致）＋失败日志 `redirect_policy`/`proxy_mode`（`logFailure`；观测值由 `internal/app/downloader.go` 的 `systemProxyClient` 注入）；单测 `internal/media/redirect_observability_test.go`、`internal/service/redirect_code_test.go`；契约同步 [05 §7.2](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md) |
| 扩展侧与站点（T10–T14） | **均已实施并真机验证（2026-11-30 ~ 2026-12-02，工作区未提交）**：T10 新片场页面 API 二次请求通道；T11 扩展 UI 16 个问题修复；T13 站点采集攻克流程（项目级 skill [`liudi-verification`](../.dsh/skills/liudi-verification/SKILL.md)：Cookie 解密 + Scrapling / 半人工调试采集）；T14 抖音 DASH 分轨默认合并；抖音登录态全链路实测 1080p 直链 132,729,034 B、ffprobe 1920×1080+aac（1148 s）。证据与数字见 §3.7 |

## 2. 术语

| 术语 | 含义 |
| --- | --- |
| 会话（session） | 一次完整的「构建或复用桌面端 → 建计划 → 下载 → 产物校验 → 清理」执行 |
| 自证（self-evidence） | 不靠人工声明，靠脚本断言 + 退出码 + 产物元数据组成的证据链 |
| 协议脚本 | `tools/verify/verify-link.ps1`，方案 A 的唯一实现载体 |
| 终态 | 计划的 `status ∈ {completed, failed, canceled}`（[05 §2](05-DOWNLOAD.md)） |
| 产物（artifact） | 计划完成后 `finalPath` 指向的文件 |
| 同源（same-origin） | scheme + host + **port** 三者全等（[05 §4.1](05-DOWNLOAD.md)；Go 的 `URL.Host` 含端口） |
| 跨源重定向 | HTTP 重定向链中任一跳与首跳不同源；被 `sameHostRedirectOnly` 拒绝 |
| 错误分型 | 用稳定错误码把"失败原因类别"与"是否可重试"分开表达（[05 §7](05-DOWNLOAD.md)） |
| `LIUDI_TOOLS_DIR` | **包含** `media-tools\` 的目录（例如项目根），**不是** `media-tools` 目录本身 |
| 边界证据 | 协议对已知不可能成功的场景（如跨源 301）给出的"安全中止"证据；它不是 PASS，也不是缺陷 |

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

> 该证据只对**当次构建、当次链接**有效。复跑结果不同时先按 §3.8 的边界排查，不要直接判定为产品缺陷。

### 3.8 已知边界

| # | 边界 | 表现 | 协议处置 |
| --- | --- | --- | --- |
| K1 | **外网素材会漂移** | 站点反爬、签名过期、404、内容被替换是常态；同链接不同时间 PASS/FAIL 都正常 | 结论只对当次执行有效；换素材或稍后重跑；**不据此改协议断言** |
| K2 | **本地 HTTP 服务器测不了端到端** | 反 SSRF 会拦本机/内网目标，计划失败码 `blocked_local_target`（[05 §3.2](05-DOWNLOAD.md)） | 这是安全策略的正确行为，不是缺陷；协议素材不要用 localhost/内网地址；该码记**边界证据** |
| K3 | **跨源 301 会被安全策略拦下** | 如 samplelib 直链跨域 301；B 已实施（2026-11-30）后计划错误码为 `download_redirect_cross_origin`（不可重试，日志含 `redirect_policy=same_origin_only` 与 `proxy_mode`）；实施前的构建会被 `scrubURLError` 压成"网络错误"、落成可重试的 `download_failed` | 该链接的**预期结果是"安全中止"而不是下载成功**；用其错误码作为 B 的诊断证据，不记 FAIL |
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
| K14 | **观看页播放器不等于播放器页** | Vimeo 独立观看页（`https://vimeo.com/<id>`）把播放器渲染在**顶层**：`<video src="blob:…">` + MSE 直连 DASH，页面 HTML 里没有 `window.playerConfig`、也没有播放器 iframe（只有一个 `player.vimeo.com/static/proxy.html` 通信桥）；`playerConfig` 只在 `https://player.vimeo.com/video/<id>` 播放器页。于是「页面内联数据」通道在观看页永远空转，popup 只剩被隐藏的 DASH 分片（实测表现为"已隐藏 13 个技术资源、0 个内容"） | 已修：`pageData.request` 增加声明式 `html`/`scriptMarkers`/`credentials` 三字段与内建 `{videoId}` 占位——观看页无内联数据时，扩展后台（`<all_urls>` 权限、不受页面 CORS 限制）代发 `GET https://player.vimeo.com/video/<id>`（`credentials:"include"` 带会话 Cookie，部分视频匿名访问是 401），从 HTML 里按标记抽内联 JSON 再走 `request.streams`。判据：观看页 popup 出现多档清单候选；适配器声明的仍是 `*.vimeo.com` 内地址，未引入站点专用代码 |
| K15 | **声明式 hook 的两个隐形截断** | Instagram 首页真机采集 454 条候选，其中 home feed 的 hook 候选只有约 40 条（8 帖 × 5 流），第 9 个帖子起及所有轮播帖都没有 hook 候选，popup 里只剩 `scontent-*.cdninstagram.com` 的 DASH 分片（用户点下载拿到 2 秒、420 KB 的"视频"）。根因两条：①`PAGE_DATA_STREAM_LIMIT=40` 在单个 hook 内累积、到 40 直接 `return`，同一响应里排在后位的轮播 hook 永远执行不到；②轮播 `carousel_media[]` 内层元素的 `code`/`caption`/`user` 三个键存在但值全为 `null`（真机 41/41），标题退化成页面标题「Instagram」 | 已修：限流改为**每个 hook 独立 40 条 + 整次调用总上限 200**（`PAGE_DATA_HOOK_TOTAL_LIMIT`）；`pageDataItemsWithOwner` 让轮播内层从父 media 继承短码/文案/作者/封面/时长；hook 新增 `titleTemplate`（如 `"@{user.username} · {caption.text}"`，空段丢弃、60 字截断）；候选新增 `mediaIndex`/`mediaCount` 并经 content-script → background 白名单透传到弹窗。判据：popup 行标题是 `@作者 · 文案`，轮播帖详情出现「视频 1/N」，下载产物时长与页面一致 |
| K16 | **UI 验收别拿设计稿的类名去量实现** | v2 弹窗验收工具第一版按参考样张的类名写断言（`nav.bridge-tabs`、`#bridgeSettingsToggle`、`.bridge-preview`、`.bridge-detail-foot`…），实测 124 项里 48 项 MISSING、21 项超差——不是布局坏，而是**实现用的是另一套类名/结构**（`.bridge-nav`、`.bridge-nav-gear`、`.bridge-inspector-preview`、`#bridgeCandidateFooter`）。另外用 PowerShell 拼接改动曾把 `eagle-bridge-ui.js` 压成一行（`-NoNewline` + `//` 注释吞掉后续代码），只能靠 `git checkout` + 压缩转录重放恢复 | 已定规矩：①验收断言只认**实现里的真实 DOM**（`design/spec-v2.json` 由实测生成，`design/preview/shoot.py` 按同一套选择器量），几何容差 2px，六态 124 项全 PASS 才算过；②改源码只用编辑工具（`read`/`edit`/`write`），禁止 PowerShell 读写；③布局改动先在 `design/preview/popup-preview.html`（真实 CSS/JS + `chrome` 桩 + 夹具，`file://` 直开、全部网络请求 abort）里复现，再改产品文件，最后用 `python design/preview/shoot.py` 出六张 2× 截图与 `report.json` |
| K17 | **帖子页是 SSR：数据不在 XHR 里，且整页 HTML 超过接口上限** | 用户在 IG 里点开某个帖子后，当前这条始终不进候选（列表只有之前 feed 抓到的旧帖）。抓 `https://www.instagram.com/p/DgStofmzx7f/` 整页 1,879,327 字符，`xdt_api__v1__media__shortcode__web_info` 只出现 1 次且**在 `<script type="application/json" data-sjs>` 的 SSR 数据块里**（`adp_PolarisPostRootQueryRelayPreloader_*` → `result.data.xdt_api__v1__media__shortcode__web_info.items[]`），页面不发对应 XHR，`pageData.hooks` 永远看不到；而 `pageData.request` 的 HTML 响应上限当时是统一的 1 MiB，这类页面 1.9 MB 会被判 `too_large` | 已修：①适配器用 `pageData.request`（`html: true` + `scriptMarkers: ["xdt_api__v1__media__shortcode__web_info"]` + `credentials: "include"` + `{videoId}` 模板）由后台取整页，按标记括号配平抽内联 JSON，路径以标记键为前缀；②`request` 新增 `titleTemplate`（拼 `@作者 · 文案`）；③后台只给 HTML 模式把上限放宽到 3 MiB（`PAGE_API_HTML_BYTE_LIMIT`），JSON 接口仍 1 MiB。判据：帖子页/弹窗点开后 popup 顶部出现当前帖的 `@作者 · 文案` 行，详情有多档清晰度与音频轨，下载产物时长与页面一致；`tests/js/test_adapter_instagram.js` F 段用脱敏夹具 `fixtures/post-page.html` 覆盖抽取与候选产出 |
| K18 | **无限流刷新会把详情列表滚回顶部** | IG 首页持续加载时 `rebuildGroups` 每收到一次候选快照就整块重绘详情（`renderInspector` 无条件 `clearChildren`），轮播帖的「视频 1/N」列表每次被重建、`scrollTop` 归零——用户实测「往下滑就回到最上面」，根本没法挑第 3 个之后的视频 | 已修：①`renderInspector` 先算内容签名（组 ID/标题/选择/文件名/媒体条目及各自 selection/档位/投递能力/校验结果/连接态），签名相同直接返回，候选增长不再重建详情 DOM；②重绘前后保存并恢复 `#bridgeInspector` 与 `.bridge-media-list` 的 `scrollTop`；③设置从全屏浮层改成只覆盖右列的抽屉（左列候选保持可见），点左侧或 Esc 关闭。判据：`shoot.py` 新增两条行为断言「候选增长后轮播列表滚动不回顶（60/60/60）」「点设置外面即关闭」，六态 124 项几何 + 59 项行为全 PASS；④ⓘ 气泡挂在 `document.body` 上、删除却用 `root.querySelector`（永远匹配不到）→ hover 几次就叠几个、切到任务页仍挂着，改为模块变量持有 + 全局 `pointerover` + 重绘/切换/失焦/点击时统一收起，断言「只留一个、离开即收」 |
| K19 | **「打开所在文件夹」三处都坏：接口 501、explorer 被文件名切碎、没有归属校验** | 插件点「打开所在文件夹」恒报错——`POST /api/plan/open` 在 `handlePlanOpen` 里是 `writeNotImplemented`（501）；桌面端走 `explorer.exe "/select,<绝对路径>"`，产物名带空格与「·」（`@here.creative · TRUMPF Semicon …_1.mp4`）被 explorer 按空格再切一刀，打开到别处或没反应；而且路径来自库里的 `final_path`，不校验是否在「已完成」内，也不区分「文件被外部删掉」。契约（[04 §2.3.2](04-INTERFACES.md)）要求 `target` 必填、先校验归属、不改计划状态、文件缺失给 `plan_file_missing` | 已修：①平台层 `OpenFolder` 改为**打开目录本身**（文件先取所在目录，去掉 `/select,`），新增 `OpenFile` 走 `rundll32 url.dll,FileProtocolHandler`（不闪控制台、不被引号/空格切碎）；②`service.PlanOpen` 统一做归属校验（`filepath.Rel`，`已完成2` 不算子目录）+ 存在性检查，错误码 `plan_file_missing`/`plan_file_not_owned`/`open_folder_unavailable`；③HTTP 层实现 `/api/plan/open`（body `{id,target}`，非法 → 400，未知 id → 404），桌面端 `PlanOpenOutput` 委托同一方法；④单测覆盖 8 个服务层用例 + 6 个平台层用例 + 3 个 HTTP 用例。判据：真机 `POST /api/plan/open {"target":"folder"}` 返回 `{"opened":true,"target":"folder"}` 并弹出「已完成」目录；未知 id → 404 `plan_not_found`；缺 `target`/非法值 → 400 `invalid_request` |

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

> **实施状态（2026-11-30，工作区未提交）：本章已实施并逐项核对**（状态列见 §4.4/§4.5；契约同步见 [05 §7](05-DOWNLOAD.md)/[05 §4.1](05-DOWNLOAD.md)，[12 §3.1](12-CONVENTIONS.md) 复核后无需改动）。§4.1 保留**实施前**的问题现状作为改动依据；§4.2/§4.3 的表格是权威契约，不因实施而改写。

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
| 跨源重定向被拒绝（scheme/host/port 任一不同） | `download_redirect_cross_origin`（新） | 否 | 中止，不跟随、不剥凭据（B-304 行为不变） |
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
| `redirect_policy` | `same_origin_only`（当前唯一值；新增策略必须先改 [05 §4.1](05-DOWNLOAD.md) 并扩本表） | 本次取字节采用的重定向策略名 | 不得含重定向目标 URL、`Location` 头、host/端口 |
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
| 4 | [02](02-BEHAVIOR.md) | **不改**：B-304 行为未变 | 安全契约原样 | **未改**：B-304 文字与行为均未触碰 |
| 5 | [11](11-ACCEPTANCE.md) | 如登记新验收行，必须带 `A`/`A+M`/`M` 类型列（[11 §2](11-ACCEPTANCE.md) 表格式）；建议 ID `T-OBS-01`/`T-OBS-02`，**不强制** | `Check-ContractCoverage` 通过 | **未做**（建议不强制；门禁仍 `RESULT: OK`） |
| 6 | `internal/media/errcode.go` + `internal/service/plans_errors.go` | 码常量、中文文案、`Retryable=false` | 两处码字符串一致；文案不含 URL/路径/秘密 | **已实施**：两处码字符串一致、文案逐字一致；`TestRedirectCrossOriginCode_MatchesMedia` 钉住 |
| 7 | `tools/Check-ContractCoverage.ps1` | 实施后运行 | `RESULT: OK`。该脚本**不校验错误码清单**：它校验 B/P/A 契约覆盖、[11 §2](11-ACCEPTANCE.md) `T-*` 行类型列、`.md` 中 B/P/A 编号的反向引用 | **已通过**：`RESULT: OK` |
| 8 | `CONTEXT.md` | 本轮已登记 `docs/17` 的文档地图导航 | 码/字段权威值在 05 与本文，不复制到 CONTEXT（"一处事实，一处定义"） | **已登记**（用户既有改动；本轮未触碰 `CONTEXT.md`） |

### 4.5 测试要求

全部为**单元测试**，用 `httptest` 本地假服务 + 临时目录（[12 §5.2](12-CONVENTIONS.md) T2/T3），**不依赖外网**；不要求真机外网回归（外网验证属于方案 A 的协议运行，不属于单测）。

| 测试（建议命名，[12 §2](12-CONVENTIONS.md)） | 覆盖 | 断言 | 状态（2026-11-30） |
| --- | --- | --- | --- |
| `TestSameHostRedirectOnly_CrossOriginRejects` | 跨源重定向 | 返回错误且 `errors.Is(err, errCrossOriginRedirect)`；错误文本不含 `http`/`://`/目标 URL | **已实现**（`internal/media/redirect_observability_test.go`） |
| `TestSameHostRedirectOnly_DifferentPortRejects` | 同 host 不同 port（B-304 关键落点） | 仍拒绝（证明安全策略未放松） | **已实现**（同上） |
| `TestSameHostRedirectOnly_SameOriginFollows` | 同 scheme+host+port 重定向 | 不报错，正常跟随 | **已实现**（同上） |
| `TestScrubURLError_CrossOriginMapsToStableCode` | 码稳定性 | 分类结果字符串 == `download_redirect_cross_origin`；不可重试 | **已实现**（同上；含码字符串/文案稳定性断言） |
| `TestDownloadDirect_CrossOriginRedirectFailsWithNewCode` | 直链取字节到失败点 | 计划错误码为新码；不进入重试 | **已实现**（同上） |
| `TestDownloadFailureLog_HasRedirectAndProxyFields` | 日志字段 | 捕获 slog：`redirect_policy=same_origin_only`、`proxy_mode ∈ {system, direct}`、`code` 正确、无完整 URL | **已实现**（同上；覆盖 `system` 注入与默认 `direct` 两例） |
| `TestScrubURLError_NetworkStillDownloadFailed` | 普通网络失败/超时 | 仍是 `download_failed`；超时 cause 为"请求超时" | **已实现**（同上；含端到端连接失败例） |

补充实现的用例（不在上表）：`TestSameHostRedirectOnly_TooManyHopsStaysDownloadFailed` 与 `TestRunDirect_RedirectLoopStaysDownloadFailed` 钉住"超 16 跳仍 `download_failed`"（§4.2.1 "不适用"行）；`TestFailureObservability_NormalizesDefaults` 钉住 R1 的零值归一化（空串/unknown 不得出日志）。补充要求：新码字符串要有**稳定性断言**（防改名）；文案断言必须检查不含 URL/路径/秘密（[12 §3.3](12-CONVENTIONS.md) E3）——已满足（`TestScrubURLError_CrossOriginMapsToStableCode` 与 `internal/service/redirect_code_test.go` 的 `TestRedirectCrossOriginCode_MatchesMedia`）。

### 4.6 安全边界不变（声明）

1. 仍**只允许同源**（scheme + host + port 全等）重定向跟随；跨源仍中止；不剥离凭据后继续跟随（B-304，[05 §4.1](05-DOWNLOAD.md) 不改）。
2. 请求头/凭据转发规则不变（B-303、B-722 不改）。
3. `retry_max` 与退避算法不变（[05 §8](05-DOWNLOAD.md)）；新码只是把"不可重试"表达正确，不新增重试。
4. 日志新增字段只是**枚举观测值**，不含 URL/秘密（[12 §4.3](12-CONVENTIONS.md)）。
5. 方案 A、B 都不改产品安全策略。**截至 2026-11-30，本章契约已实施（工作区未提交）；§4.1 是实施前现状记录，不是代码现状描述。**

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
| B5 | **B-304 未变**：同 host 不同 port 的重定向仍被拒绝（有测试证明） |
| B6 | 门禁全绿（§6.3） |
| B7 | 新码 `Retryable=false`，不再进入无意义重试 |

> **核对状态（2026-11-30，工作区未提交）**：B1–B7 均满足；证据见 §1.3、§4.4/§4.5 状态列与 `internal/media/redirect_observability_test.go`、`internal/service/redirect_code_test.go` 的 PASS，§6.3 门禁全绿；B 真机验证（跨源 301）计划终态 `failed`、`errorCode=download_redirect_cross_origin`、`errorMessage` 不含 URL、`attemptCount=0`——见 §3.7。另：B 站页面回归的 `mark_completed_failed` 修复是 `internal/service/plans_scheduler.go` 的 `runPlan` 终态写库**重开窗**（`dbContext` 10 s 超时在下载开始前创建、覆盖整个下载期；`executePlan` 返回后重新创建写库窗口再写终态），不属于 B 的错误码/日志契约变更——见 §3.7 对应行。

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
