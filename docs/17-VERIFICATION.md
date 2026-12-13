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
| K20 | **Eagle 自动导入整条链路在桌面端不存在，界面却按"已支持"画** | 用户要求「自动导入 Eagle 做好」时，仓库里只有空接口：`internal/service/plans_scheduler.go` 的 `EagleProbe` 是空接口、`eagleAvailable()` 读一个永远为 false 的缓存、补导判据 `ImportToEagle && eagleAvailable()` 恒假；`frontend/src/app/TopBar.tsx` 直接把「Eagle 未连接」写死（注释"阶段 1 未接入 Eagle（阶段 4）"）；全仓没有 Eagle 端口调用，`jobs` 表只被读来展示、没人消费。单独"加一个开关"只会让开关控制一段不存在的代码 | 已补：①`internal/eagle`（回环 `Client`：`Available`/`AddFromPath`/`UpdateSource`，v2 端点缺失回落旧端点）；②`internal/store` 的 `jobs` 仓储 + `internal/service/eagle_import.go`（完成即入队、后台 drain、类微信 `queued/waiting/running/imported/failed/skipped` 状态机、`plan_id` UNIQUE、退避 5s→5min 上限 8 次，Eagle 未启动退避、4xx 终态）；③设置在 `eagle_auto_import`（默认开）；④`POST /api/plan/import-eagle` 补导、`PlanView.eagleImport` 供任务行展示。判据：Eagle 未启动时导入失败且能「补导」重试；Eagle 启动后一次「重试」成功、作品出现在 Eagle「已完成」目录；`go test ./internal/...` 全绿；桌面端设置开关与行内状态真实变化 |
| K21 | **抖音只声明详情接口 → 信息流往下滑一次都不出新候选** | 旧 `adapters/douyin/adapter.json` 的 `pageData.hooks` 只有 `aweme/v1/web/aweme/detail`，而推荐/关注流是分页接口（`aweme/v1/web/tab/feed`、`aweme/v1/web/aweme/post`、`aweme/v1/web/general/search/single`），条目在 `aweme_list[]`（搜索是 `data[].aweme_info`）里——用户「往下滑不会自动获取新视频、只抓一次」的直接原因。另外通用嗅探（cat-catch 血统的 `findMedia`）只认 URL 后缀与响应 MIME，不解析响应体，所以单靠嗅探也补不齐 | 已修（声明层，无新增站点代码）：补三条容器 hook，`itemsPath: aweme_list[]`、`groupKeyPaths: aweme_id`、条目级 `desc`/`video.cover`/`video.duration`/`play_addr` + `bit_rate_audio[]`；回归 `tests/js/test_adapter_douyin.js` I 段（两条条目 → 两条视频候选、带音频的条目多一条音轨、重复响应不重复入列）、`tests/js/test_page_hook.js` A 段（四条匹配串都下发）、`internal/adapter` `TestLoad_RealAdapters`（hooks=4）。限制：信息流条目若没有 `bit_rate_audio`，该条只有视频轨（可能无声）——这是站点侧不提供音频轨，需真机确认；已记入 §3.8 待复验 |
| K22 | **删除已完成计划报 500：`jobs.plan_id` 外键没有级联** | 2026-12-05 真机 `POST /api/plan/remove` 删除已完成计划返回 `internal_error`（日志 `route=/api/plan/remove status=500`）。根因：`jobs` 表 `FOREIGN KEY(plan_id) REFERENCES plans(id)` 没有 `ON DELETE CASCADE`，而 A-04 落地的导入任务在计划完成后**永久保留**该行（`plan_id` UNIQUE）；`RemovePlan` 直接 `DELETE FROM plans` 撞外键。历史库上 `CREATE TABLE IF NOT EXISTS` 不会改已有 DDL，所以只改声明字符串不够 | 已修：①`RemovePlan` 改为事务内先 `DELETE FROM jobs WHERE plan_id = ?` 再删计划（新旧表结构都成立）；②`schema.go` 的 DDL 补 `ON DELETE CASCADE`（新建库）；③回归 `internal/store/jobs_test.go` 的 `TestRemovePlan_DeletesDependentJobs`（插入计划 + 已导入任务 → 删除计划成功、任务一并消失）。真机：重建 exe 后删除已完成计划返回 `{"ok":true}`，取消中的计划先 stop 再删也成功 |
| K23 | **同一 URL 原地换视频不产生新候选（抖音精选 / IG 无限流）** | 2026-12-05 用户实测：抖音精选页每次刷新换一个视频，弹窗始终只有一条旧候选、标题是页面标题。根因在 `extension/js/content-script.js` 的两条页面解析路径都拿 **`pageUrl` 去重**（`_pageResolverSent.has(pageUrl)`），而这类页面地址不变、内容在变；适配器的 `requireId` 与 DOM 元数据选择器取不到值时，标题只能退回 `document.title` | 已修：①两条路径的去重键改为内容身份 `groupKey`（`page:stableVisualKey(pageUrl,0,duration)`），同页换视频可产生新候选；②设置页删除「Eagle 导入」卡片与 `eagle_auto_import` 键（自动导入恒定生效，避免与任务行「补导到 Eagle」重复）；③任务行固定行高 200→104、操作移到右侧，不再漂在卡片中间；④缓存块改为 FlClash 卡片（图标 + 统计 chips + 右侧动作，保留期在卡内分割线下）。单测：前端 143 通过（含「不存在 Eagle 导入卡片」断言）、扩展 27、service/store/eagle 全绿。**未验**：抖音精选的标题/封面仍依赖真实 DOM（页面是 JS 壳，无头浏览器拿不到 aweme 数据），待用扩展「采集当前页」产物核对后再补 K24 |
| K24 | **抖音精选：候选标题=页面标题、封面为空、网络分片混成一组** | 2026-12-05 用户真机采集（`%LOCALAPPDATA%\LiudiDownloader\debug\capture-20261205.jsonl`）显示：`pageData.ok=false/not_declared`、`network` 为空，说明页面数据钩子在该页没命中；候选里有一条 `url == 页面地址`、`duration=0/size=0` 的「页面视频 · 最佳可用」占位（来源是结构化 meta 通道无证据也放行），另有一组 `network:<tab>:www.douyin.com` 把多个视频的音/视频分片混在一张卡里（14 条）。标题回退到 `document.title`、封面为空，是因为 `metadata` 声明的 `feed-video-nickname`/`video-desc` 在精选弹层里不存在，而容器文本拿到的是整页文本 | 已修：①结构化 meta 通道加证据门槛（必须 `og:video` 或时长>0），不再产出 `url == 页面地址`、`duration=0/size=0` 的占位候选；②适配器 `adapters/douyin/adapter.json` 的 `capture.containers` 增加 `[class*="modalPlayer"]`、`[class*="slider-video"]`（精选弹层真实容器，来自 2026-12-05 19:08 采集的 `videos[].dom.ancestors`）；③新增 `selectAuthorHandle`（`extension/js/eagle-bridge-candidate-logic.js`，从容器文本行首 `@作者 · 日期` 取昵称）与容器标题回退（`content-script.js` 的 `declaredMetadata` 组装）；④采集加 `domIndex`、`videos[].dom`（祖先链/容器文本/附近图片）、`bodyHtml`/`bodyHtmlLength` 与 `environment.captureBuild`（判断采集是否来自重新加载后的扩展）。验证：`node tests\js\test_adapter_douyin.js` 新增「J 精选弹层作者/标题」通过；扩展 27 个测试 FAIL=0；`tools\verify\verify-link.ps1` 对采集里的抖音直链真机下载 PASS（40,788,376 字节、ffprobe duration=279.8s、video=1/audio=1）。未验：网络分片仍按 `network:<tab>:<host>` 归组，同组可能混多个视频；真实选择器需重载扩展后再采集一次确认。<br> ⑤19:47 采集（`captureBuild=2026-12-05.e2e-dom`）拿到真实 `domIndex`：弹层最外层是 `[data-e2e="modal-video-container"]`（内含 `feed-video-nickname`/`video-desc`/`video-info`），据此把适配器 `containers` 补成 `modal-video-container`/`slideList`/`feed-item`/`feed-active-video`/`feed-video`/`video-info` 与 class 兜底；并新增 `capture.ignoreUnboundStream: true`（`background.js` 的 `siteIgnoresUnboundStream`）——抖音走 yt-dlp 页面解析，裸 `douyinvod` 分片无视频身份，不再进候选。测试：`test_adapter_douyin.js` 新增「J 精选弹层作者/标题」「K 精选容器/裸流声明」；扩展 27 个测试 FAIL=0。 容器顺序按参考项目 `download_video/chrome-extension/js/content-script.js:312` 对齐：`feed-item` 排最前（`video.closest` 落"这张卡"，而不是整个弹层），`test_adapter_douyin.js` 的 K 段断言该顺序。 |
| K25 | **信息流列表页只上报"当前播放器"，滚动/切换视频不再新增候选** | 2026-12-05 用户实测抖音精选：重载扩展后标题/封面已正确，但"只有一个帖子、不能持续获取"。根因是 `capture.primarySelection: "current-player"` 每轮只允许一个播放器进入 `planAdapterDiscovery`，列表页二十多张卡片被裁成一张。修法：新增声明 `capture.catalog` / `catalogContainer`（信息流列表模式）——采集侧只收卡片容器内的播放器并绕过主播放器过滤，每张卡各自成为候选；配套 `capture.ignoreUnboundStream` 让同标签页 CDN 分片不再挤占卡片。落地：`internal/adapter/adapter.go` 的 `Capture.Catalog/CatalogContainer` + `validateCatalog`（A-119）、`extension/js/eagle-bridge-candidate-logic.js` 的 `adapterCatalog/adapterCatalogContainer`、`extension/js/content-script.js` 的 `discoverPageResolvers` 逐卡上报、`adapters/douyin/adapter.json` 声明。 | 验证：`tests/js/test_adapter_runtime.js` H 段（catalog 三个播放器全报、容器取值、**详情页回退**）、`Check-All` OK。**同日第二个坑**：`catalog` 被当成站点属性后，`/video/<id>` 详情页没有卡片容器，正在播放的视频被容器约束整条丢掉（弹窗只剩上一页遗留的 4 条）。修法：采集侧"容器内一个播放器都没有 → `catalogEffective = false` 回退主播放器"，`planAdapterDiscovery` 接受 `input.catalog` 覆盖声明；`background.js` 的 `applyTabLocationChange` 只在 pathname 变化时清候选（同列表切 `?modal_id=` 继续累积）。 |

| K26 | **信息流卡片只有第一张有封面，其余全是占位图** | 2026-12-05 用户实测抖音精选弹窗：首屏卡片有封面，后面的卡片清一色是下载器占位图标。根因是 `content-script.js` 的 `containerArtwork` 用 `naturalWidth/width >= 96` 过滤图片，而信息流封面是**懒加载**的——未进入视口时 `src` 为空、真实地址在 `data-src`/`srcset`，`naturalWidth` 与 `width` 都是 0，于是除首屏外全部被过滤掉；容器里没有大图时也不再向上找一层。修法：尺寸判定改为"已解码尺寸 / `getBoundingClientRect` 布局尺寸 / 懒加载属性"三者择一，过滤器保留 96×54 下限挡头像；容器取不到再向父节点找一层（详情页播放器容器只包 `<video>`）。20:18 采集（`capture-20261205-06.jsonl`）证实容器 `div.modalPlayer` 里确实有 `p3-pc-sign.douyinpic.com/tos-cn-p-0015/...` 封面图与 100×100 头像，旧过滤器把两者都判为 0 尺寸。**同日二次修正**（同一采集复看）：①头像 100×100 面积并不小，按面积排序会把头像选成封面，过滤器改为"接近正方形且长边 <200 的图直接排除"；②封面链改成固定顺序——声明封面 → `<video poster>` → 播放器自身向上的 `background-image`（照参考项目 `download_video/chrome-extension/js/content-script.js:417`）→ 容器最大图 → `og:image`，不再交给 `selectThumbnail` 在"附近图片"里按面积挑；③采集新增 `videos[].dom.artwork` 与每张图的 `nw/nh/bw/bh/srcset/data-src` 探针，`captureBuild` 升为 `2026-12-05.artwork`，下次采集可直接判定"取不到"还是"取到但被判小"。 | **同日三次修正（真正根因）**：20:43 采集（build=`2026-12-05.artwork2`）证明「向上找最近祖先图」已能取到每张卡的 `p3-pc-sign` 封面，但弹窗仍占位，且标题退化成页面标题「抖音精选电脑版…」与按钮文字「进入全屏H」——说明候选在**卡片 DOM 渲染完成前**就被发送，随后被 `_pageResolverSent` 与后台按 URL 去重锁死，之后补上的封面/标题再也进不来。修法：①半成品（既无封面、标题也仍等于 `document.title`）先不发、不记去重；②已发候选若后续补到封面，用 `update: true` 补发一次，`background.js` 的 `addMedia` 分支把它合并进已有候选并推 `popupAddData`；③采集摘要新增 `thumbnailUrl`/`title`（发送时产物），`captureBuild` 升为 `2026-12-05.timing`。 | 验证：`node --check`、扩展 27 个测试 FAIL=0、`Check-All` OK；真机需重载扩展后确认非首屏卡片有封面且标题不再是页面标题 |
| K27 | **抖音精选信息流卡片封面/标题（已修复并真机验证）**<br>状态：**已修，真机已验证（2026-12-05 20:56）** | 现象：信息流 7 张卡片里只有"网络流"那张有封面，其余仍是下载器占位图；卡片候选的标题退化为页面标题 `document.title` 或按钮文字「进入全屏H」。此前已做四次修正（方向对，但都不是根因）：①封面尺寸过滤放行懒加载图（`data-src`/`srcset` 且 `naturalWidth=0` 的图改按布局尺寸或懒加载属性判定）；②排除头像（近正方形且长边 <200）并把封面链固定为"声明封面 → `<video poster>` → 播放器向上的 `background-image` → 容器最大图 → `og:image`"；③从 `<video>` 向上找最近祖先图（20:43 采集已能取到 `p3-pc-sign` 封面）；④发送时机——半成品（无封面且标题仍等于 `document.title`）不发、不记去重，补到封面后用 `update: true` 补发一次（`captureBuild=2026-12-05.timing`）。**根因（2026-12-05 20:52 定位，数据+复现双证）**：`extension/js/content-script.js` 的 `absoluteImageUrl("")` 里 `new URL("", location.href)` 返回**页面地址本身**——"没有声明封面"因此变成一个合法但打不开的 URL；`capture-20261205-08.jsonl`（`captureBuild=2026-12-05.timing`）里页面候选的 `thumbnailUrl` 就是 `https://www.douyin.com/jingxuan` / `https://www.douyin.com/jingxuan?modal_id=...`，弹窗拿它当 `<img src>` 加载失败，于是显示占位图；node 复现 `new URL('', 'https://www.douyin.com/jingxuan').href` 同样等于页面地址 | **修法**：`absoluteImageUrl` 先挡空值/`#`，并显式排除等于 `location.href` 的退化值（`extension/js/content-script.js`，2026-12-05）。**验证**：`node --check extension/js/content-script.js`、扩展 27 个测试 FAIL=0、`Check-All` 11 项 OK（含 go test / 前端测试）；采集证据 `capture-20261205-07/08.jsonl`，其中 `videos[].dom.artwork.container[]` 已能取到每张卡的 `p3-pc-sign` 封面（选图侧已通，断点在 URL 退化值）。**真机确认（2026-12-05 20:56）**：用户重载扩展后打开抖音精选，信息流 **9 个帖子全部显示封面与正确标题**（例「王中王？名人堂！年度最佳谁最强？！」「@田间农人小妞 - 机场全能型地勤…」），封面为对应视频帧、标题不再等于页面标题；逐卡上报、滚动累积、详情页单卡均正常。本条关闭，不再作为待办。 |
| K28 | **顶栏 Eagle 状态写死「未连接」，Eagle 实际已连接** | 2026-12-05 用户实测：Eagle 正在运行（`http://127.0.0.1:41595` 可访问、后端 `/health` 返回 `eagleAvailable:true`），但桌面端顶栏一直显示「Eagle 未连接 · 下载可用」。根因：`frontend/src/app/TopBar.tsx` 里那段 pill 是**硬编码文案**（注释还写着「阶段 1 未接入 Eagle（阶段 4）」），从未读取 `AppStatus.eagleAvailable`——健康接口早就在真实探测，界面没用。修法：新增 `frontend/src/stores/health.ts`（`eagle: unknown/connected/disconnected` 三态，读 `appStatus()`；读失败保留上一轮结论，一次超时不得把「已连接」翻成「未连接」），顶栏 pill 改为读它并支持点击重探；刷新时机＝启动、窗口重新聚焦、页面可见性恢复（遵守 PF-1，不轮询）。**验证**：`npx tsc --noEmit` 干净；`stores/health.test.ts` 3 例（已连接 / 未连接 / 读失败保留旧值）；真机重启后顶栏显示绿点「Eagle 已连接」，与 `/health` 的 `eagleAvailable:true` 一致（截图 `%TEMP%\liudi-eagle-pill.png`）；前端 148 passed、`Run-Finish-Task` 全绿。 |
| K29 | **自绘标题栏的关闭键点了没反应** | 2026-12-05 用户实测「关闭那个按钮还是点不了 那个叉」。根因：`WindowControls` 的 `close()` 调用 `window.runtime.WindowClose()`，但当前 Wails 版本的 `frontend/wailsjs/runtime/runtime.d.ts` **只导出 `WindowHide`/`WindowMinimise`/`WindowToggleMaximise` 等，没有 `WindowClose`**；可选链 `?.()` 把缺失方法静默吞掉，于是按钮永远无效（最小化/最大化走的是存在的原生方法，所以没露馅）。修法：关闭键优先 `WindowHide()`（B-813 语义：关闭＝隐藏到托盘），仅在它缺失时退回 `WindowClose()`；新增 `frontend/src/app/TopBar.test.tsx` 3 例锁定「关闭→WindowHide、WindowHide 缺席→WindowClose、最小化→WindowMinimise」。**验证**：3 例 PASS、`tsc` 干净、前端 148 passed；重建后用户实测关闭键可用（2026-12-05 23:04）。教训：给运行时绑定写 `?.()` 之前，先确认 `runtime.d.ts` 里真有这个方法——可选链会把「方法不存在」伪装成「点了没效果」。 |
| K30 | **自定义目录静默卸载失败（`uninstall.exe --uninstall /S` 不带 `/dir`）** | 2026-12-05 安装器独立验证实测：自定义目录安装后执行 `<dir>\uninstall.exe --uninstall /S` → exit 2，目录与注册表都残留，日志「静默卸载开始：目录=""」+「未找到已安装的留底下载器：`%LOCALAPPDATA%\Programs\LiudiDownloader`」。根因：`Uninstall` 在 `opts.Dir` 为空时直接走 `resolveDir` → `DefaultDir()`，忽略了注册表登记的 `InstallDirectory`（向导层的 `quietUninstall` 也没把解析到的目录传下去）。修法（本轮）：`internal/setup/uninstall.go` 在 `opts.Dir` 为空时**先读注册表 `InstallDirectory`，再退到卸载程序自身所在目录**，两者都拿不到才报错；同时补 `TestUninstallRootSelection` 锁定卸载项键位，`docs/10 §9.1/§9.2` 写明该回退顺序。**验证**：`go test ./internal/setup/` 全绿（31 个测试）；真实卸载复验待重打安装器后由独立验证跑一次。 |
| K31 | **`--removedata` 静默卸载 exit -1、数据目录清不掉（火绒 `ADV:Trojan/SelfRemove.BA` 自删除误报）** | 2026-12-05 真机实验：安装到临时目录后执行数据目录里的 `uninstall.exe --uninstall --removedata --quiet` → **exit -1**，安装目录与注册表删干净、数据目录内容原样残留、卸载器本体消失；同一时刻火绒安全弹「恶意行为监控 / 发现风险」，风险名 `ADV:Trojan/SelfRemove.BA`（木马病毒 / 自删除）。根因（读火绒 `C:\ProgramData\Huorong\Sysdiag\log.db` 的 `HrLogV3_60` 表：`fname='behavior'` 共 4 条记录，本地时间 22:59 / 23:11 / 23:33 / 23:38 全部对应卸载）：卸载时 `Uninstall` 先用 `detachSelf` 把**正在运行的自身 exe 重命名**到 `%TEMP%\liudi-uninstall-<pid>-<nano>.exe`（记录里 `derivatives.renfiles` 精确列出该 rename），再删安装目录与数据目录；火绒行为监控把「程序重命名/删除自身可执行文件、删除自身所在目录」判为自删除型木马，**击杀进程并隔离 exe** → 后续清理全部中断，故数据目录残留、退出码 -1。这是**行为规则而非静态特征**，改文件名/加签名解决不了 | 已修（第一性原理：卸载器永不碰自己）：①删除 `detachSelf` 与 `scheduleDelete`（连同只服务它的 `cleanup_windows.go`）；②`--removedata` 改为 `wipeDataDirExceptSelf` → `wipeDataDirKeep`：用 `os.Executable()` 定位自身，`ReadDir` 时跳过自身 exe，其余条目逐个 `removeAllRetry`，数据目录只保留 `uninstall.exe`（约 3.2 MB）与目录本身，`Result.DataRetained` 记录保留条目数；③`DataKept` 仅在保留条目 >1（有内容删不掉）时为 true，部分删除失败不再硬失败（exit 0 + 提示手工清理）；④卸载器仍常驻数据目录（卸载时它删的是「别人的目录」，自身不在被删路径里），但绝不移动/重命名/删除自身。**真机验证（2026-12-05 23:45–23:46，两轮）**：①无进程时安装 → `--removedata --quiet` → exit 0、`{"ok":true,...,"dataRetained":1}`、安装目录删、注册表两键清、数据目录只剩 `uninstall.exe`；②客户端运行中卸载 → exit 0、`stopRunning` 杀掉进程、同样只剩 `uninstall.exe`。两轮后重读火绒 `log.db`：`behavior` 仍只有修复前 4 条，**无任何新增 `ADV:Trojan/SelfRemove.BA`**。单测 `TestUninstallRemoveData`（目录保留、内容清空）+ `TestWipeDataDirKeepSelf`（保留自身、删除其余）PASS；`go test ./...`、`gofmt`、`go vet`、`go build ./...` 全绿。**已知边界**：残留 3.2 MB 卸载器本体是刻意设计（卸载提示与 [10 §9.4](10-DISTRIBUTION.md) 已写明可手动删除）；若客户端从**非安装目录**（如开发版 `build\bin`）启动并锁着数据库，`stopRunning` 匹配不到，数据库会删不掉（`DataKept=true`、`DataRetained>1`），提示用户关闭程序或手动清理（**历史**：2026-12-06 安装器整体换为 Inno Setup 6，本条修复对象已随 Go 安装器移除，见 K32） |
| K32 | **安装器整体换为 Inno Setup 6（方案 B），旧 Go 安装器移除** | 2026-12-06 用户反馈：「现在这个安装器太垃圾了……不是那种正常装软件的那种安装器」。决策（用户在三版方案中选 B）：完整替代——删除 `cmd/setup`、`cmd/uninstall`、`internal/setup`（25 个文件备份 `%TEMP%\dsh-bak\go-installer-20261206-0004`；`payload.zip` 属构建产物不备份），新增 `installer/setup.iss`（Inno Setup 6.7.4 编译，UTF-8 BOM，522 行）与重写的 `tools/Build-Installer.ps1`（三源版本校验 → staging 75 文件/327.2 MB → ISCC → 产物+sha256）。安装器能力：中文现代向导（`WizardStyle=modern`）、默认先询问安装范围（Inno「选择安装模式」——仅为我安装（推荐）/ 为所有用户安装，后者走 UAC 提权）、固定 `AppId`、`CloseApplications=yes`、旧版 Go 安装器自动迁移（检测 `HKCU\Software\LiudiDownloader\InstallDirectory` 且无 `unins000.exe` → 调旧卸载器，30 s 超时）、`/S`（cmd.exe 转启动 `/VERYSILENT`）、`/dir=`、`/noshortcut`、`/nolaunch`、`/REMOVEDATA`、未知参数非 0 且不弹框、卸载询问「是否同时删除下载记录与设置」（默认否）。**产物**：`dist\release\LiudiDownloader-Setup-2.0.0.exe` 106,752,906 B（101.8 MB），sha256 `c4607f9db9c5a8ccc11dca7e401dd32e8cc0a9a537a45f269da80c66497f569a`（dialog 版；首个 commandline 版为 734df7e8…）。**验证**：ISCC 编译 103 s 成功；安装器脚本真机矩阵（installer-dev）——干净静默安装/重复安装//dir 忽略/原生 `/VERYSILENT`/`/noshortcut`/未知参数/旧版迁移三情形/静默卸载/`/REMOVEDATA`/交互向导截图，全过；独立 verify-inno（2026-12-06，真机报告 `dist\verify-shots\REPORT.md`，30 张截图）**全矩阵 PASS**：A 产物/版本资源、B 静默安装矩阵（干净 `/S /CURRENTUSER`、已安装裸 `/S`、`/dir=` 忽略、原生 `/VERYSILENT`、未知参数非 0 无模态）、C 卸载矩阵（默认保留数据、`/REMOVEDATA` 与 `--removedata` 别名、装→卸→重装→卸往返）、D 交互向导（中文首屏「选择安装程序安装模式」→ 仅为我安装 → 全中文向导 → 桌面/开始菜单快捷方式 → 完成页自动启动；D3 交互卸载确认框与「是否同时删除下载记录与设置」默认「否」）、E 旧版 Go 安装器迁移（假旧卸载器被调用、缺失时 exit 1 不装）、F 火绒日志 TOTAL=52/BEHAVIOR=4 **零新增**、G 清理与数据恢复；**唯一需人工一次**：「为所有用户安装」的 UAC 安全桌面无法无人值守自动化（未写 HKLM/Program Files，无残留）。**已知问题**（不阻断发布）：①【一般】程序运行中卸载会残留主程序 exe 并提示「有部分内容未能被删除」——Wails 未注册 Restart Manager/AppMutex，Inno 的 `CloseApplications` 无法关闭占用文件；建议后续加 AppMutex 或文档注明「卸载前请退出程序」；②`/REMOVEDATA` 测试注意 Inno `{localappdata}` 是真实 Known Folder、不跟随 `LOCALAPPDATA` 环境变量（测试前先备份真实数据目录）；③卸载器未知参数被 Inno 忽略（原生行为）；④`/?` 帮助为英文。**dialog 版补充验证（2026-12-06，lead）**：无参数启动首个界面为中文「选择安装程序安装模式」（仅为我安装（推荐）/ 为所有用户安装，已截图存证）；干净机器 `/S /CURRENTUSER /dir=<临时> /nolaunch /noshortcut` → exit 0、装到指定目录、注册表写入；已安装后裸 `/S /nolaunch` → exit 0、**不弹对话框**（沿用既有安装模式，阶段 8 升级链路成立）；`unins000.exe /VERYSILENT` 卸载 → exit 0、安装目录与注册表清空、用户数据目录（12 文件 58.5 MB）完好。**遗留**：`PrivilegesRequiredOverridesAllowed=dialog` 下干净机器 `/S` 静默首装须显式 `/CURRENTUSER` 或 `/ALLUSERS`（已安装机器沿用既有模式、不弹框，见 [10 §9.2](10-DISTRIBUTION.md)）；安装包未签名（V5）；实现契约见 [10 §9](10-DISTRIBUTION.md) |
| K33 | **顶栏 Eagle 状态假阴性：一次探测 `false` 就翻「未连接」** | 2026-12-05 用户实测：Eagle 正在运行、`/health` 返回 `eagleAvailable:true`，但顶栏 pill 偶发翻成「Eagle 未连接 · 下载可用」并一直挂着，直到再次聚焦/点击才恢复。根因：`/health` 对 Eagle 的探测是「报告能力」语义——Eagle 读自己的大索引超时也会如实报 `false`（HTTP 200，不报错）；`frontend/src/stores/health.ts` 直接采信一次 `false`，瞬时抖动被当成真断开。修法：`refresh()` 在上一轮为 `connected` 时把一次 `false` 只当可疑，`RECHECK_DELAY_MS = 1200` ms 后复探，两次都 `false` 才翻转；读失败（`state = null`）仍保留上一轮结论。**验证**：`frontend/src/stores/health.test.ts` 两例（一次 false 复探仍连接 → 保持已连接；复探也 false → 翻未连接），前端 153 tests 全绿、`npx tsc --noEmit` 干净。 |
| K34 | **退出卡住不退出 + 托盘交互与关闭键 hover** | 2026-12-09 用户实测：①托盘左键应直接显示主窗口、右键菜单应为「退出」；②点「退出」后软件卡住，窗口消失但进程一直在；③顶栏关闭键悬停时没有左侧按钮那种小方框。根因（第一性原理，三条独立）：①Wails v2.16.0 的 `Frontend.Quit()` 先调用 `OnBeforeClose`，返回 true 就直接 return；首版 `beforeClose` 为「关闭即隐藏」无条件 `WindowHide + return true`，把退出请求一起吞了；②systray v1.12.2 的 Windows 实现里 `WM_LBUTTONUP`/`WM_RBUTTONUP` 默认都弹菜单，需显式 `systray.SetOnTapped` 才能让左键走自定义行为；③`TopBar.tsx` 的 `hover:bg-danger-soft hover:text-danger` 引用的 `--color-danger*` 在 `tokens.css` 里不存在，Tailwind v4 不生成该类。修法：`Core` 增加 `quitting atomic.Bool`，`Quit()` 先置位再 `runtime.Quit`，`beforeClose` 见 `l.core.Quitting()` 立即 `return false` 放行；`startTray` 在 `systray.Run` 之前 `systray.SetOnTapped(c.ShowWindow)`，菜单只留「退出」，`quit.ClickedCh` 分支不再 `return`（退出失败仍可再点）；关闭键改 `hover:bg-err/15 hover:text-err`（`--liudi-err` 已有定义）。**验证（消息级真机，非人工点击）**：`WM_CLOSE`→窗口隐藏、进程存活；`WM_LBUTTONUP`→窗口重新可见；`WM_COMMAND id=1`→进程 exit 0（<1 s）；构建产物 CSS 已含 `.hover\:bg-err\/15:hover` 与 `--liudi-err:#dc2626/#f87171`；`go vet`/`go test` 全绿、前端 153 tests、扩展 27 个测试文件全 PASS；gofmt 在本机 CRLF 工作区对整仓库报行尾差异（既有环境现象，LF 副本下本次三个文件 gofmt 干净）。 |
| K35 | **抖音精选页"10 张卡 9 张不可用"：页面占位被当媒体、无身份裸流全量上报、页面计划不带会话** | 2026-12-09 真机 + 采集文件离线回放：精选页 `?modal_id=...` 一次捕获 14 条候选，弹窗可见 10 张；逐条点验只有 1 张能下（24,551,287 B 完成），另 9 张必失败——3 张是 `resolver=page` 的页面占位（建计划后由 `route_fallback` 从 direct 改路 page，yt-dlp 无会话 → `douyin_session_expired`），6 张是无 `role`、无 `groupKey` 的 CDN 分片（`media-audio-und-mp4a` 地址被当 video，按 size 各自成组）。根因三条：①`adapters/douyin/adapter.json` 声明 `ignoreUnboundStream: true`，但 `background.js` 的 `findMedia` 只把裸流标记为 `unboundPageMedia` 后**继续上报**，界面层从不消费该标记；②`eagle-bridge-ui-logic.js` 的 `partitionGroups` 用 `catalogItem !== true` 作折叠门槛，抖音信息流每张卡都是 `catalogItem: true`，于是"同一视频既有直链卡又有占位卡"永远折不掉；③页面占位提交时 `mediaKind` 为空 → `effectiveMediaKind` 按直链推成 `direct`，且没有任何 Cookie 传给 yt-dlp。修法（4 处，均已落地）：①`background.js` 在 `unboundPageMedia` 且站点声明 `ignoreUnboundStream` 时直接 `return`（不再产出候选）；②`partitionGroups` 改为**按内容身份去重**——从 `streamId`/`groupKey`/页面地址 pathname 抽 8~30 位数字 ID，占位与真实媒体同 ID 才折，异 ID 保留（`declaredQualitySource` 同步收窄为 `page_data/page_api/page_hook` 精确白名单，属防御性收紧，对现有 6 个取值行为等价）；③`eagle-bridge.js` 的 `eagleBridgeCreatePlan` 对"整组都是页面占位"的计划显式提交 `mediaKind: "page"`，并经 `chrome.cookies.getAll({url})` 把当前 Cookie 放进 `runtimeHeaders.cookie`（只进内存，不落 storage）；④`/api/source` 返回 501 时按"已消费"跳过并只提示一次，`eagleBridgeCandidate` 停止每条候选都排 source 事件；`internal/service/plans_validate.go` 的 `resolveMediaKind` 对 `page` 与 `wechat` 一并豁免浏览器下载模式（否则 page 会被改写成 browser，把 HTML 当媒体上传）。**验证**：新增 `tests/js/test_page_placeholder_contract.js`（A~G 七组：占位判 resolver、`page_data` 仍判媒体、普通占位折叠、catalog 同 ID 折叠、catalog 异 ID 保留、页面模式 `mediaKind==="page"` 且 cookie 只进 runtimeHeaders、直链模式不查 cookie）；全量扩展测试 **28 个文件 0 失败**；`gen-site-adapters.ps1 -Check` → `RESULT: OK`；用真实采集 `capture-20261209.jsonl` 离线回放（`normalizeCandidate→filterCandidates→groupCandidates→partitionGroups`）line0/1 由 `visible 10 / hiddenResolver 0` 变为 `visible 9 / hiddenResolver 1`，被折的正是与直链同 ID 的 `page:player-ctpend`，直链双轨组原样保留。**未验边界（必须运行时复核）**：①裸流拦截（采集建于改动前、且精简结构无 `mediaMeta`，离线无法验证）；②Cookie 是否真能让抖音页面解析成功；③`mediaKind=page` 在真实后端的落库与改路；④`resolveMediaKind` 的 Go 改动本机无 Go 工具链，未编译未跑 `go test`。**已知取舍**：`ignoreUnboundStream` 全量丢弃裸流后，若某页 hook/pageData 全未命中，弹窗会变成 0 候选（比 10 张坑卡好，但缺"整页无候选"的兜底提示，待补）；`/api/source` 仍是 501 stub，点击类来源事件会被静默消费。**2026-12-09 19:56 复测（用户重载扩展后点页面占位卡）**：仍报 `douyin_session_expired`、0 字节；数据库确认该计划 `media_kind=page`（修复已生效，不再被推成 direct），日志无 `route_fallback`、无 `/api/source` 501（说明新 background 在跑）。手动用随包 `yt-dlp.exe`（2026.06.09）复现：`[Douyin] Downloading web detail JSON` → `WARNING: Failed to download web detail JSON: HTTP Error 403: Forbidden` → `ERROR: Fresh cookies (not necessarily logged in) are needed`；`--cookies`（Netscape 文件）与 `--add-headers "Cookie: ..."` 两种注入方式结果相同。**结论：抖音 web detail API 需要 `a_bogus` 请求签名，yt-dlp 生成不了，Cookie 不是充分条件**——页面占位走 yt-dlp 这条路当前不可用，只能靠页面 hook 直链。Cookie 传递链路保留（对其他站点的页面解析仍有用），但抖音页面候选需要另行设计（隐藏、或点击后导航到视频页再抓直链）。**2026-12-13 核对**：本行「已知取舍」里的两条已不成立——`/api/source` 已随 K37（移除 IDM 集成）整体删除，不再是 501 stub；弹窗 0 候选已有空态「暂未发现媒体」（`extension/js/eagle-bridge-ui.js` 的 `renderCandidateEmpty`），不缺兜底提示。 |
| K36 | **抖音"信息流其他卡片无直链"：`module/feed` 未声明、hook 响应 1 MiB 上限、URL 模式过窄（候选发现已修，下载仍未打通）** | 2026-12-09 真机复测（K35 修完后仍"10 张卡只有 1 张可下"）：采集 `capture-20261209-04.jsonl` 的 network 段证明抖音每屏都发 `POST /aweme/v2/web/module/feed/`（200），但候选里只有当前播放视频 1 条直链；`page-hook.js` 的 `MAX_RESPONSE_CHARS = 1 << 20` 会把一屏多条 aweme 的完整 `play_addr` 整段丢弃，且适配器 `pageData.hooks` 只声明了 `tab/feed`、`aweme/post`、`general/search/single`，**漏了 `module/feed`**，`urlPattern` 又写死 `aweme/v2/...`（v1 不匹配）。修法（3 处，纯声明 + 常量）：①`adapters/douyin/adapter.json` 补 2 条 `module/feed` hook（`itemsPath` 分别 `aweme_list[]` 与 `data[].aweme_list[]`，覆盖两种容器形状）；②`urlPattern` 放宽为 `web/module/feed`（v1/v2 都命中）；③`page-hook.js` 上限提到 `8 << 20`，并在 `content-script.js` 对"hook 命中但解析为空"打 `console.warn`（F12 可见顶层字段，不再静默）。**验证**：28 个扩展测试 0 失败、`gen-site-adapters.ps1 -Check` OK；20:23:37 重载扩展后同一页面候选从 4~10 条涨到 **60 条（58 条 `douyinvod.com` 直链、28~31 个不同 aweme_id、54~57 条 `page_hook` 候选）**，证明 `module/feed` 解析已生效。**但"候选能发现"不等于"能下载"：同轮点这些直链 3 次仍全部 `download_redirect_cross_origin`，本次修复并未打通下载链路**。**未解决（新根因，本机无 Go 工具链）**：点这些直链下载 3 次全部 `download_redirect_cross_origin`（20:23:47 / 20:23:57 / 20:24:05，`total_bytes` 已探到 40,907,107 / 130,627,844），即抖音 CDN 在 `*.douyinvod.com` 子域间 302，被 `internal/media/downloader.go` 的 `sameHostRedirectOnly` 按"跨源"拒绝。修复需改 Go（允许同一注册域子域跳转，或按适配器声明放行），当前环境无 `go` 可执行名，未编译验证。**2026-12-10 本机构建复验**：go1.27.1 + wails v2.16.0 构建通过；发现 `TestLoad_RealAdapters` 仍按 4 条 hooks 断言（module/feed 两条新增后为 6 条、tab/feed 不再下标 1），已修为按 URLPattern 查找；Go 全量、扩展 28、前端 153 全绿。 |
| K37 | **产品范围收敛为下载与 Eagle 导入（IDM 集成整体移除）** | 2026-12-10 用户决定（m00321「IDM 我都不做了 那个就删掉吧」，m00433「eagle要做啊 eagle别删了」）。实现：Go 删 `/api/source`·`/api/jobs`·`/api/preview` 与 `notImplemented`/`writeNotImplemented`/`handleSource`，`/api/plan/import` 改调 `Service.RetryEagleImport`（`handlePlanImport`，`TestPlanImport_ForwardsToService` 覆盖 200/404）；扩展删 `content.js`、`eagle-bridge.js` 的 `pendingEvents`/重试 alarm/`/api/source` 501 消费、manifest 项；前端删 IDM 导航与 `PAGE_STAGE.idm`；文档原地删除引用。验证：`go build ./...` + `go test -count=1 ./...` 全绿、扩展 28 个测试 0 失败、前端 `pnpm test` 153 全过、契约覆盖/文档卫生/markdownlint OK；`Check-All` 仅 gofmt 报 CRLF（既有环境现象，`core.autocrlf=true`）。工作区改动未提交（用户要求）。 |
| K38 | **「下载完成后弹系统通知」（用户硬性要求第 3 条）此前完全未实现** | 背景：用户硬性要求第 3 条要求「下载完成后系统通知」，此前**完全未实现**——全仓没有任何通知发送代码。原 `tray.notify` 只记 `slog.Warn`，`Core.NotifyPlanTerminal` 全仓无调用者，两处都是死代码。根因：`fyne.io/systray@v1.12.2` **没有任何通知 API**（无 `ShowMessage`/`Notify`/`NIF_INFO`），且其 `Shell_NotifyIcon` 的 `nid` 与窗口句柄未导出，无法在库外补发；托盘库这条路走不通，只能另接 Windows 原生 toast（[13 §7.7](13-ROADMAP.md) 的两条路选了后者）。修法：①平台层新增 `internal/platform/notify.go` + `notify_windows.go` + `notify_other.go`，导出 `Notify(title, message, folder string) error`——Windows 原生 toast，AUMID 固定 `LiudiDownloader.Desktop`，首次通知时惰性写 `HKCU\SOFTWARE\Classes\AppUserModelId\<AUMID>`（`DisplayName`=留底下载器、`IconUri`=当前 exe；注册失败不缓存，下次通知重试）；点击通知用 `protocol` 激活 + `file://` URI，由 Windows 直接打开文件夹，**不经过本进程**；推送钉在 `runtime.LockOSThread()` 的常驻线程上串行执行（COM 初始化是线程级的），单条 15 秒超时；库在 COM 失败时会用隐藏窗口的 PowerShell 回退弹一次，此时仍返回错误，调用方只记日志；非 Windows 返回明确错误，不静默成功。②业务层新增 `internal/service/plans_notify.go`：`Deps.Notifier func(title, message, folder string) error`（为 nil 时整套通知关闭，计划照常完成）；只在 `MarkPlanCompleted` / `MarkPlanFailed` **写库成功之后**入队——写库成功即「这条计划刚刚第一次进入终态」，所以「每个计划只通知一次终态」由状态守卫机械保证；重试（转回 queued）、用户停止、启动恢复都**不**通知；**2 秒合并窗口**内多条终态合并成一条；程序退出（调度 ctx 结束）时关闭聚合器并丢弃未发事件，退出过程不弹通知；通知失败只记 `slog.Warn`，不影响计划状态、不弹给用户（B-812）。③装配层 `internal/app/app.go` 注入 `Notifier: platform.Notify`；同时删除两处死代码（原 `tray.notify` 与 `Core.NotifyPlanTerminal`）；托盘库 `fyne.io/systray` 仍只负责托盘图标与菜单。依赖：库 `git.sr.ht/~jackmordaunt/go-toast/v2 v2.0.3`（**Unlicense OR MIT** 双许可，Copyright (c) 2023 Jack Mordaunt）原为 indirect（Wails 带入），本轮**提为直接依赖**，**未新增任何其它第三方库**。验证：`go vet ./...`、`go build ./...`、`go test -count=1 ./...` 全绿（12 个包）；`wails build` 成功产出 `build/bin/留底下载器.exe`；`internal/platform` 20 个顶层用例 + 6 个子测试全 PASS、2 个 SKIP（`TestNotifyE2E` 真机门控、`TestAutostartRegistryRoundTrip` 既有门控），`LIUDI_NOTIFY_E2E=1` 真机 `TestNotifyE2E` PASS（`Notify` 走 COM 返回 nil）；`internal/service` 新增 11 个用例全 PASS（合并语义在聚合器层验证：`TestPlanNotifier_MergesThreeCompletedEvents` / `TestPlanNotifier_MergesMixedEvents`），包内 152 个顶层用例 + 85 个子测试 0 失败，`go test -count=3 ./internal/service/` 稳定通过；`tools/Check-ContractCoverage.ps1` → `RESULT: OK`。**未验边界（必须如实记录）**：①toast 的**真机可见性**与「点击通知打开文件夹」需要用户目视确认——自动化只证明 `Notify` 返回 nil；②PowerShell 回退路径未实测（真机走的是 COM）；③失败通知没有可打开的文件夹（设计取舍）；④`-race` 竞态检测不可用（本机无 gcc）；⑤非 Windows 桩只在单文件层面交叉编译通过，整包 `GOOS=linux` 因**既有**的 `internal/platform/single_instance.go` 没有构建标签而失败（与本轮无关）；⑥`design/preview/shoot.py` 在本机跑不起来（Playwright 首屏加载超时；已用干净 HEAD 的 worktree 做 A/B，证明是改动前既有问题）；⑦生产路径 `patchCandidateRow` 的「选中状态更新」没有任何测试断言覆盖（既有缺口，被删的测试只测死函数）。 | **协议处置**：自动化只证明 `Notify` 返回 nil；toast 真机可见性与「点击打开文件夹」经用户目视确认前，[11](11-ACCEPTANCE.md) T-UI-09/10 的**人工项不算通过**，也不据此改协议断言。 |
| K39 | **视频号捕获与诊断导出整条链路未经真机验证** | 阶段 5 的捕获子系统（证书安装 → 代理接管 → bridge 注入 → 候选 → 页内/桌面下载 → 停止恢复）与诊断导出（`DiagnosticsExport` / `DiagnosticsOpenDir`）本轮只到「代码 + 单测 + 全仓门禁」：M2 证书确认、M3 捕获期间微信播放、M4 页内与桌面下载（含页内「源文件升级」拒绝判定）、M6 连续切换 ≥5 条不串片、M7 秘密不落盘、M8 停止后代理恢复、M9 换出口对照**全部待用户真机配合**；M5（高清）仍**未通过**——W12 高清资产签发接口与完整参数无定论，原画 feature-gate 默认关闭，**不得宣称视频号高清已修复**；`04 I8`（就绪超时，现写死 10 s）与 `I9`（download 回执 10 s）待真机校核 | 自动化只证明状态机与投影结构正确（`internal/capture`、`internal/diagnostics`、`internal/service`、`internal/ui` 全绿）。真机项按 [11](11-ACCEPTANCE.md) 的人工项逐条确认后才算通过；未验之前**不得**对外宣称「视频号可用」，也不得据此改协议断言 |
| K40 | **真实 WinHTTP 调用从未执行；诊断页「复制摘要」的剪贴板路径未验证** | 上游解析（`internal/proxy/upstream.go` + `upstream_winhttp.go`）的 `readIEProxyConfigWinHTTP` / `winHTTPProxyForURL`、结构体布局、`GlobalFree`、`WinHttpCloseHandle` 与 CONFIG_URL / AUTO_DETECT 两个分支**只经静态审阅与假实现**（`upstream_test.go` 全部替换包级函数变量），真机一次都没跑过；WPAD 自动检测的耗时未测（app 侧已加 5 s 预算兜底）。诊断页「复制摘要」在 Wails WebView2 下 `navigator.clipboard` 的可用性同样未验证（已要求实现降级路径） | 在**真实配了 PAC / WPAD 的机器**上跑一次「开始捕获」，确认上游解析的来源与耗时；复制摘要在真机上点一次，未走通就按降级路径呈现。两者都不影响其它功能，但**不得**据未验结果宣称「上游解析已验证」 |
| K41 | **便携包 / zip 没有对应构建脚本，现有产物不含 `liudi-capture.exe`** | 捕获子进程已接入 `wails build` 的 `postBuildHooks` 与 `tools/Build-Installer.ps1`（安装包实测 `RESULT: OK`，载荷 77 文件 / 334.7 MB），但**免安装目录与 zip 没有构建脚本**——`dist/release/` 下现有的便携目录与 zip 是本轮之前打的，不含 `liudi-capture.exe`，从它们启动会在「开始捕获」时报 `capture_spawn_failed` | 发布前必须用带 capture 的构建重新打便携包；在此之前**不得**把现有便携包当作「支持视频号」的版本分发。启动警告与诊断页会如实报出缺失，不静默降级 |
| K42 | **捕获期间系统代理被其他软件抢占（2026-12-13 真机现场）** | 现场：19:41:59 捕获启动写入 `ProxyEnable=1` / `ProxyServer=127.0.0.1:7184` / `ProxyOverride` 追加 `finder.video.qq.com;*.finder.video.qq.com`，`proxy-restore.json` 记 `original = {enable:0, server:127.0.0.1:7890}`；随后 FlClash（进程 `iKuuuVPNCore`，`C:\Program Files\FlClash\app\iKuuuVPNCore.exe`，监听 `127.0.0.1:7890`）把系统代理改回 `enable=1` / `server=127.0.0.1:7890`，绕过列表里没有视频号条目，微信 `WeChatAppEx` 的 3 条连接指向 7890。现象：视频号页「候选 0 / 观察 0」，界面却显示「系统代理=已应用」。根因两处：① `capture.State.ProxyApplied` 是启动时写死的快照，捕获期间从不回读注册表；② 视频号页面在捕获开始前就已加载，bridge 只在页面重新加载时注入（参考项目 `docs/WECHAT_CHANNELS.md` 要求「退出当前视频并重新进入播放」）。捕获链路本身已实测正常：curl 经 7184 访问 `channels.weixin.qq.com` 返回 200 且已注入 `bridge.js?token=…` 脚本标签；`finder.video.qq.com` 走隧道不终止 TLS；`example.com` 走隧道 200。子进程 stderr 仍由 `internal/capture/pipe.go` 的 `drainStderr` 丢弃（E3/B-722 既定决策），本轮**不改透传** | 规范与实现均已落地（后端 `internal/{wechat,capture,service,ui,diagnostics}` + 前端视频号页，**自动门禁全绿、真机未验**；提示规则另补了阶段守卫——只有 `waiting_wechat` / `capturing` 才显示）：[04 §3.3.6](04-INTERFACES.md) 的 `CaptureState` 增 `proxyLost` / `proxyNotice` / `proxyStats`（11→14 字段）并新增 §3.3.6.1 十项计数、§3.2 新增绑定 `CaptureReacquire`、§5.2 父→子 4→5 方法（`set_upstream`）；[06 §7.6](06-WECHAT.md) 现场检测（2 秒轮询 / `state` 1 秒超时、**只告知不自动抢**）与重新接管七步；[09 §3.2](09-UI.md) 系统代理卡三态 + 次按钮「重新接管流量」+ 只读代理诊断区；B-724、T-WX-21~23、T-UI-15。**修复后待验（全部未验）**：① 重新接管后 `proxyLost=false` 且系统代理等于本次 applied；② **重新进入视频号页面后候选是否增长**（`bridgeServed` 是否由 0 变正、`candidateCount` 是否随之增长）；③ 停止后系统代理等于抢占者的值；④ 2 秒轮询对微信播放与下载吞吐的影响（对照 PF-A5）；⑤ 真实 Clash 内核类软件写回频率下的翻转与恢复稳定性。在此之前**不得**宣称「视频号捕获已修复」，也不得据此改协议断言 |

| K43 | **视频号捕获「微信流量完全不进捕获代理」（2026-12-13 深夜真机，未解决）** | 2026-12-13 22:32 重新构建后真机复验：视频号页点「开始捕获」，界面「系统代理=已应用」（`127.0.0.1:3927`），代理诊断在清零后随微信播放增长到「已处理请求 17 / 当前连接 4 / 峰值 9 / TLS 已解析 13 / 识别脚本投递 1 / 已注入页面 1 / 已插桩脚本 9」，但 **`candidateCount` 恒为 0**；同一时刻微信 4.2.1.11 的 `WeChatAppEx` / `Weixin` 全部连接是 **IPv6 直连腾讯**（`2409:...:443`、`:8080`），没有一条连到 `127.0.0.1:3927`。系统代理在捕获期间被外部反复改写（`ProxyEnable` 1↔0、`ProxyServer` 回 `127.0.0.1:7890` 或残留），而 FlClash 进程当时并未运行（改写来源未定）。微信每次打开视频号都会**新起 `WeChatAppEx` 容器进程**（22:44 / 22:46 / 22:47 均新增）。已按参考项目 issue #604 的社区方案把两份 `engineConfig.json` 的 `featureSwitch.handleFinder` 由 `true` 改为 `false`（备份 `%TEMP%\dsh-bak\engineConfig-*-20261213-224016.json`，现场与恢复方法见 [handover §11.8](handover.md)），微信重启后配置未被覆盖回 `true`；但旧实验的失败顺序是「先重启微信（22:41）、后开捕获（22:42）」——容器启动时系统代理仍是关闭的，**「先开捕获、再打开视频号」的顺序尚未验证**。用户反馈「只要开启代理就白屏」；白屏是否由注入导致未证实，两个待查点：`internal/wechat/proxy.go` 的 `decodeBody` 只解 gzip/deflate（上游若回 `br`/`zstd`，压缩体会被原样输出且删除编码头，浏览器渲染必然失败）、`internal/wechat/inject.go` 的 `InstrumentJS` 对大型 bundle 做字节级括号计数改写（可能误改）。 | 先按「开始捕获（系统代理先变 3927）→ 微信退出视频号页面 → 重新打开视频号（新建容器读代理）→ 播放」顺序复验；**2026-12-13 深夜未及执行**（用户要求先记录文档）。若仍无任何 3927 连接：说明 4.2.1.11 的 LiteApp 连页面资源都不走系统代理，需按参考项目 `pkg/scraper/wxchannels/liteapp.go`（687 行）与 `inject/runtime.js`（366 行 / 13,157 B）的方案补 LiteApp 注入——拦 `res.wx.qq.com` 的 `libpag` SDK 脚本（`^/t/wx_fed/cdn_libs/res/libpag/[^/]+/libpag(?:\.min)?\.js$`）注入 runtime、新增 `/__assets/wxchannels/liteapp/bootstrap` 端点（用 `channels.weixin.qq.com/web/pages/feed` 注入资产拼 bootstrap、把 `"assets_base_url":"/__assets"` 替换为 `https://res.wx.qq.com/__assets`，仅 `location.origin === "https://liteapp.weixin.qq.com"` 生效）。**本条未解决**：不得宣称视频号捕获已修复，也不得据此改协议断言；M5 高清同样仍未通过。 |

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
