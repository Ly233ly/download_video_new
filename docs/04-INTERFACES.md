# 04 · 接口规格

本文定义系统内部**五类接口**的契约。

---

## 1. 全景

| # | 接口 | 双方 | 传输 | 认证 |
| --- | --- | --- | --- | --- |
| IF-1 | 扩展 API | 浏览器扩展 → 桌面端 | 回环 HTTP | **仅 Origin 白名单** |
| IF-2 | 前端绑定 | WebView 前端 → Go | Wails 方法调用 | 同进程 |
| IF-3 | 事件推送 | Go → WebView 前端 | Wails Events | 同进程 |
| IF-4 | 捕获进程协议 | 主进程 ↔ `liudi-capture` | **管道 JSON-RPC** | 父子关系 |

### 1.1 通则

| # | 规则 |
| --- | --- |
| G1 | 每个跨边界调用必须有**超时** |
| G2 | 错误必须返回稳定机器码 + 可安全展示的消息 |
| G3 | 秘密不得出现在日志、诊断或持久化中 |
| G4 | 载荷必须有大小上限 |
| G5 | 绑定层与 HTTP handler 只做参数校验与转发，不含业务逻辑 |

### 1.2 唯一业务入口：Service 层

**Wails 绑定与 HTTP handler 必须调用同一个 Service，不得各写一套业务逻辑。**

```text
UI / Extension → Wails Binding 或 HTTP Handler → App Service（唯一业务入口）→ Store / Media / Eagle
```

| 规则 | 说明 |
| --- | --- |
| 职责 | Service 持有全部业务规则；Binding 与 Handler 只做参数解析、调用、结果序列化 |
| 禁止 | 在 Handler 或 Binding 里写业务判断（状态校验、重试决策、降级逻辑） |
| 好处 | 改逻辑只改一处；扩展与 UI 的行为必然一致 |

**不引入** Clean Architecture 的分层（domain / repository / usecase / adapter / port / gateway）。一个 Service 层足够。

---

## 2. IF-1 扩展 API

### 2.1 传输

| 项 | 规定 |
| --- | --- |
| 绑定 | **仅 `127.0.0.1`** |
| 端口 | 默认 `47652`；被占用时用备用端口并写入扩展可发现位置 |
| 协议 | HTTP/1.1，回环，无 TLS |
| 请求体上限 | **256 KB**；唯一例外是浏览器下载模式的中转上传端点（§2.5），其上限见该节 |
| 超时 | 每请求读写超时必须有界 |

**跨源**：中转上传使用 `PUT` / `DELETE` 与自定义请求头，浏览器会先发 `OPTIONS` 预检。预检请求只回 CORS 头、**不进入业务处理**；其余请求在 Origin 白名单通过后回显该 Origin。

### 2.2 认证：Origin 白名单

```text
读请求 Origin 头
  → 等于 settings.extension_origin          → 放行
  → 空（缺头）且带 X-Liudi-Client: 1        → 放行（扩展的 CORS-exempt 请求）
  → 其他值，或空且没有该头                   → 403
```

- 白名单值默认来自**编译常量**（见 [01 §2.1](01-ARCHITECTURE.md)）；`settings.extension_origin` 仅作为开发调试的**覆盖值**。**安装器不写入任何 Origin。**
- **无配对码、无令牌、无恢复流程**（B-105、B-212）。除 `GET /health` 外全部端点都需要 Origin 校验。
- **`X-Liudi-Client: 1` 这一条例外是实测倒逼出来的**（2026-10-16）：扩展 manifest 声明了 `host_permissions`，Chrome 因此把它的跨源请求当 **CORS-exempt**——既**不带 `Origin`**，也不要求 CORS 响应头；实测现象是扩展在跑、请求路径也对，桌面端日志里却全是 `origin_present=false` 的 403。它不放宽攻击面：自定义头会让请求变成非简单请求，预检一定带 `Origin` 并在白名单处被拦下；`<img>` / `<form>` 这类标签也设不了自定义头。两端常量分别落在 `internal/api/constants.go` 的 `ClientHeaderName`/`ClientHeaderValue` 与 `extension/js/eagle-bridge.js` 的 `EAGLE_BRIDGE_CLIENT_HEADER`，改名必须同步两处。

### 2.3 端点

| 方法 | 端点 | 用途 | schema 落点 |
| --- | --- | --- | --- |
| GET | `/health` | 健康与能力（含 `eagleAvailable`），免 Origin 校验 | **§2.3.2（阶段 2）** |
| GET | `/api/plans` | 计划列表 | **§2.3.2** |
| GET | `/api/plan` | 单个计划详情 | **§2.3.2** |
| GET | `/api/sites` | 站点规则列表 | **已实现（§2.6）** |
| GET | `/api/mode` | 读取浏览器下载模式（§2.5） | **已实现（§2.5）** |
| POST | `/api/plan` | 创建下载计划 | **§2.3.2** |
| POST | `/api/plan/retry` | 重试 | **§2.3.2** |
| POST | `/api/plan/stop` | 停止 | **§2.3.2** |
| POST | `/api/plan/remove` | 删除记录 | **§2.3.2** |
| POST | `/api/plan/open` | 打开文件或所在目录 | **已实现（§2.3.2）**；桌面端 `PlanOpenOutput` 与 HTTP 共用 `Service.PlanOpen`（§3.2） |
| POST | `/api/plan/import` | 补导 Eagle | **已实现（§2.3.2）**；与桌面端 `PlanImportEagle` 共用 `Service.RetryEagleImport` |
| POST | `/api/sites` | 设置站点规则 | **已实现（§2.6）** |
| POST | `/api/mode` | 设置浏览器下载模式（§2.5） | **已实现（§2.5）** |
| POST | `/api/debug/capture` | 采集一次调试快照（旁路排错，§2.7） | **已实现（§2.7）** |
| PUT / POST / DELETE | `/api/upload` | 中转上传的开始与结束（§2.5） | **已实现（§2.5）** |

> **本表是端点清单的唯一出处**：新增端点必须先改本表，并同步 [07 AD-3](07-EXTENSION.md)——不得只改实现。完整 schema 按上表的「schema 落点」在对应阶段回填。
>
> **当前实现状态**（真值以 [`internal/api/routes.go`](../internal/api/routes.go) 的 `routeTable()` 为准）：**本表列出的端点**均已实现，无 `501` 占位；**表外没有端点**——视频号捕获与诊断导出**均无 HTTP 端点**，只走 Wails 绑定（§3.2），前端与扩展都不得期望它们出现在本表；`/api/plan/import` 为补导 Eagle。
**两条边界**：

| 项 | 规定 |
| --- | --- |
| 站点适配器 | **不通过本 API 分发**。扩展使用包内构建副本（[14 §4](14-SITE-ADAPTERS.md)），因此桌面端未安装时扩展仍能发现候选 |
| 轮询频率 | 见 [07 P-108](07-EXTENSION.md)——本文不重复其取值 |

### 2.3.1 通用约定（全部端点）

| 项 | 规定 |
| --- | --- |
| 请求编码 | 有请求体时必须 `Content-Type: application/json; charset=utf-8` |
| 请求体上限 | 见 [03 §4.5](03-DATA.md)；**唯一例外**是 §2.5 的中转分片端点（取值见 [03 §4.6](03-DATA.md)） |
| 成功 | `{ "ok": true, "data": <该端点的返回类型> }`——**外壳就是 §3.1 的 `Result<T>`**（同构，不另立一套），端点与绑定方法共用 |
| 失败 | §2.4 的形状：稳定机器码 + 可直接展示的消息 |
| 时间 | JSON 数字，语义与单位同 [03 §1](03-DATA.md) 的 `P3` |
| 缓存 | 响应必须带 `Cache-Control: no-store`——状态类数据不得被缓存 |
| 幂等 | 逐端点规定见 §2.3.2；**不引入**通用幂等键（§3.2 的既有结论） |

**HTTP 状态码与业务结果正交**：业务失败**不**改状态码，客户端一律读 JSON 的 `ok`。

| 状态码 | 何时 |
| --- | --- |
| `200` | 服务端已处理完请求（`ok` 为 `true` **或** `false`） |
| `400` | 参数或请求体形态错误：非合法 JSON、缺必填字段、字段类型不符、查询参数越界或取值不在被引用文档的取值域内 |
| `403` | Origin 不在白名单（`/health` 除外，见 §2.2） |
| `404` | 路径不在 §2.3 的清单内（清单内但尚未实现的端点见 `501`） |
| `405` | 方法与该端点的规定不符 |
| `413` | 请求体超过 [03 §4.5](03-DATA.md) 的上限 |
| `500` | 未预期内部错误——**仅**在无法构造业务错误码时使用，且必须记录日志（[12 §4](12-CONVENTIONS.md)） |
| `501` | 路径已在 §2.3 的清单内、但属后续阶段且当前未实现（见下表 `not_implemented`） |

**本机 API 层自有的错误码**（权威定义就在本表）。它们描述的是**请求本身**的问题，**不进入** `plans.error_code` / `jobs.error_code`——那两列的取值域在 [03 §3.4](03-DATA.md) 与 [05 §7](05-DOWNLOAD.md) / [08 §9](08-EAGLE-IDM.md)：

| 码 | 何时 | 状态码 |
| --- | --- | --- |
| `invalid_request` | 参数或请求体形态错误（上表 `400` 的所有情形） | `400` |
| `forbidden_origin` | Origin 不在白名单 | `403` |
| `not_found` | 路径不在 §2.3 的清单内 | `404` |
| `method_not_allowed` | 方法与该端点的规定不符 | `405` |
| `request_too_large` | 请求体超上限 | `413` |
| `internal_error` | 未预期内部错误 | `500` |
| `not_implemented` | 清单内、但属后续阶段未实现 | `501` |

| 规则 | 说明 |
| --- | --- |
| 业务错误的码归 Service | `plan_not_found`、`invalid_url` 这类**业务**码由 Service 返回（§1.2 的 G5），取值域见 [05 §7](05-DOWNLOAD.md) / [08 §9](08-EAGLE-IDM.md)；本文**不复制**它们的取值 |
| 业务失败的**码**与**状态码** | 码一律来自 Service；状态码由本层按下表映射。映射只表达"失败的**类别**"，**不改变判断依据**——调用方仍然只按 `error.code` 分支（与 §3.1 的 `Result<T>` 走同一条路径），状态码是给日志、代理与排错看的 |
| 消息 · 同码同义 | `message` 必须可直接展示，**不含路径、堆栈或秘密**（§2.4、[12 §3.3](12-CONVENTIONS.md)）；同一含义不得有两个码，借用 [05 §7](05-DOWNLOAD.md) 中语义不同的码是禁止项（[03 §3.4](03-DATA.md)） |
| 新增流程 | 新增本层错误码必须先改本节 |

**业务码 → 状态码映射**（`plans` / `jobs` 的码先按 [05 §7](05-DOWNLOAD.md) 与 [08 §9](08-EAGLE-IDM.md) 的语义归类，再落状态）：

| 码的类别 | 状态码 | 依据 |
| --- | --- | --- |
| `plan_not_found`、`plan_file_missing` | `404` | 目标不存在 |
| `plan_not_retryable`、`plan_state_changed`、`plan_not_importable` | `409` | 与当前状态冲突 |
| `plan_file_not_owned` | `403` | 归属校验不通过（[05 §11](05-DOWNLOAD.md)） |
| `open_folder_unavailable` | `503` | 环境暂时不可用 |
| 创建期校验类（[05 §3.2](05-DOWNLOAD.md) 的输入类码与 [05 §7.2](05-DOWNLOAD.md) 的不可重试输入类） | `400` | 输入不合法 |
| **未登记的码** | `500` | **刻意如此**：不得把实现缺口伪装成"用户输入错了"；它同时是一条"有码没归类"的实现待补信号 |

### 2.3.2 阶段 2 端点（完整 schema）

其余端点按 §2.3 上表的「schema 落点」在对应阶段回填。本节用到的类型名（`PlanView`、`Paged<T>`、`CreatePlanRequest`…）**只在 §3.3 定义一次**，HTTP 端点与绑定方法共用同一份。

#### `GET /health`

免 Origin 校验（§2.2）。**请求**：无参数。**响应 `data`**：`Health`——下表就是它的**全部**字段（即 [07 AD-4](07-EXTENSION.md) 所说的能力字段全集）。

| 字段 | 类型 | 判据 |
| --- | --- | --- |
| `service` | string | 固定 `"liudi-desktop"`；扩展据此确认对端是本软件，而不是占用同一端口的其他进程（[07 AD-2](07-EXTENSION.md)） |
| `version` | string | 产品版本；取值来源唯一（[12 §8.1](12-CONVENTIONS.md)）。**只用于显示与一致性核对**（B-104） |
| `apiProtocol` | int | 本机 API 协议版本，**当前为 `1`**。不兼容变更（增删端点、改字段语义、改取值域）**必须** `+1` |
| `eagleAvailable` | bool | Eagle 可用性（B-503）；由 [08 §3](08-EAGLE-IDM.md) 的探测与内存熔断得出。**消费方**：扩展据此决定能否「导入 Eagle」；桌面端顶栏的连接状态 pill 也读它（经 `AppStatus` 绑定，[09 §2.2](09-UI.md)）——2026-12-05 之前顶栏写死「未连接」，Eagle 开着也显示未连接（K28），现在两端读同一份现场探测结果 |
| `mediaToolsReady` | bool | [05 §5.1](05-DOWNLOAD.md) 的外部工具是否**全部**解析成功 |

| 规则 | 说明 |
| --- | --- |
| 始终成功 | **必须**返回 `200` + `ok: true`：某个能力为 `false` 只表示该项当前不可用，**不得**让整个响应失败（B-502、B-503） |
| 不含路径 | 响应里**不得**出现路径、URL、Cookie 或任何环境细节（B-722、[12 §4.3](12-CONVENTIONS.md)）；工具缺失只报 `false`，不报是哪个路径缺 |
| single-flight · 字段全集 | 探测必须复用同一轮结果（B-307），**不得**让每个请求各自等一次外部连接；上表就是**全部**字段：增删字段都属于不兼容变更（`apiProtocol` 需 `+1`）。两端各锁一遍——桌面端 [`internal/api/middleware_test.go`](../internal/api/middleware_test.go) 的 `TestHealth_PublishesContractFieldSet`，扩展 `tests/js/test_auth_race.js` 的能力快照用例。**扩展的判据是 `service`，不是"端口上有人应答"**：桌面端曾发出一组自造字段而缺 `service`，扩展即判"未连接桌面端"（阶段 3 收尾实测，查 git 历史中的 `phase3-report.md` §5） |
| 扩展侧判据 + 不含 P6 | `ok === true && data.service === "liudi-desktop"` → 视为已连接；`data.apiProtocol` 与扩展内期望值不等 → **提示**版本不匹配并禁用依赖新协议的动作，**不得静默**。浏览器下载模式的可用性与取值一律走 `/api/mode`（§2.5），**不**在健康响应里放同名字段（否则"能力"与"设置值"两义） |

#### `GET /api/plans`

**请求（查询参数）**

| 参数 | 必填 | 规则 |
| --- | --- | --- |
| `status` | 否 | 过滤；`status=a,b` 与重复出现 `status=a&status=b` 两种写法**等价**（去重，保持首次出现顺序）；取值域见 [03 §3.1](03-DATA.md)，取值非法 → `400`；缺省 = 不按状态过滤 |
| `offset` | 否 | 默认 `0`；非整数或负数 → `400` |
| `limit` | 否 | 默认 `50`；非正整数或超过 [03 §4.5](03-DATA.md) 的单次返回上限 → `400`——**不静默截断**：少给条数会让调用方以为已经拿全 |

参数校验属 §2.3.1 的「参数校验」，**不是**业务判断（§1.2 的 G5 明确把它留给 Handler/Binding）。**响应 `data`**：`Paged<PlanView>`（§3.3）。排序**必须**是 `updated_at DESC`——命中 [03 §5](03-DATA.md) 的 `Q2` 所指索引。**错误**：只有形态错误（§2.3.1）。**列表为空是成功**（`items: []`），不是错误。

#### `GET /api/plan`

**请求**：`id`（查询参数，必填）。**响应 `data`**：`PlanView`（§3.3）。**错误**：`plan_not_found`（[05 §7.3](05-DOWNLOAD.md)）——记录已被删除时返回同一个码。

#### `POST /api/plan`（创建）

**请求体**：`CreatePlanRequest`（§3.3）。**响应 `data`**：创建后的 `PlanView`（`status = queued`，[05 §2](05-DOWNLOAD.md)）。

| 规则 | 说明 |
| --- | --- |
| 校验 | 入参与创建期校验**必须**走 [05 §3](05-DOWNLOAD.md)，本接口不另定一套 |
| 地址只在内存 | 请求体里的媒体地址由 Service 持在**内存**，**不落库**（[03 §2.1](03-DATA.md)）；落库的 `source_url` 是**页面地址**（按 [03 §4.1](03-DATA.md) 归一化） |
| 阶段 2 的收窄 | ~~只接受 `mediaKind = direct` 且 `streams` 恰为一个 `main` 轨道~~ **已在阶段 3 放宽**：路径取值与轨道数按 [05 §3](05-DOWNLOAD.md) 判定，本接口不再另设更窄的门 |
| 两套字段名并存 | 请求体同时接受**扩展形态**（`pageUrl` / `pageTitle` / `streams[]` / `runtimeHeaders[]` / `mergeMode` / `outputName`，即 [07 §6.3](07-EXTENSION.md) 的 `eagleBridgeCreatePlan` 载荷）与**文档形态**（`url` / `sourceUrl` / `sourceTitle` / `mediaKind`）。归一只落在 [`internal/api/data.go`](../internal/api/data.go)：`pageUrl`→落库的 `source_url`、`streams[].url`→只进内存的媒体地址（[03 §6](03-DATA.md)）、`streams[].role`→轨道 `kind`（`video` / `audio` / `subtitle`；多流时 `track` 取同名值，字幕**独立成轨**，见 [03 §2.1.1](03-DATA.md)）、`mergeMode` 的扩展词表（`direct` / `local_streamcopy`）**按轨道数**译为 [03 §3.3](03-DATA.md) 的枚举 |
| `runtimeHeaders[].extra` | 可选的**补充头**（`map<string, string>`，键为小写头名，**不含** `referer` / `origin` / `user-agent` / `authorization` / `cookie` 五个固定头）。与固定头一起合并成每个计划一组（[05 §4.2](05-DOWNLOAD.md)），**仅内存**（B-303）；与固定头同名时**忽略**（固定字段优先）；请求头总量仍受 [05 §4.2](05-DOWNLOAD.md) 的 6 KB 预算约束，超限按 `headers_too_large` 拒绝 |
| `mediaKind` 可省 | 扩展形态不带它：有 `streams` 时按流的 mime 与地址推断 `hls` / `dash`，否则按 `direct`；实际路径仍由 [05 §4.0](05-DOWNLOAD.md) 在执行时改写 `resolved_kind`。**不声明 ≠ 拒绝**——实测：扩展原样载荷（不含 `mediaKind`）能建出计划 |
| 多余字段忽略 | `thumbnailUrl`（封面只用于来源展示，[03 §2.1](03-DATA.md) 无此列）、`route`、`tabId`、`browserDownloadMode` 一律不落库、不进计划。请求体解析**容忍未知字段**：服务端先行、扩展随后跟进是常态，字段名的严格性由契约测试兜，而不是由运行时严格模式兜（§1.2：Handler 只做参数解析） |
| 导入意图 | `importToEagle = false` 时 `deleteAfterImport` **必须**落库为 0；Eagle 不可用时两者都落库为 0（B-504、[08 §3.1](08-EAGLE-IDM.md)）——请求里的 `true` 不得被采纳 |
| 不去重 | 重复提交由前端避免（§3.2 幂等性）；本接口**不**引入幂等键 |

**错误**：`invalid_url` · `blocked_local_target` · `blob_not_downloadable` · `fixed_range_fragment` · `invalid_merge_mode` · `invalid_container` · `missing_media`（[05 §3.2](05-DOWNLOAD.md)），以及 [05 §7](05-DOWNLOAD.md) 中与该次失败对应的码。

#### `POST /api/plan/stop`

**请求体**：`{ "id": string }`（必填）。**响应 `data`**：当前 `PlanView`。

| 规则 | 说明 |
| --- | --- |
| 非终态 | 转 `canceled`（[05 §10](05-DOWNLOAD.md)），且**不得**被后续完成回调覆盖（B-308） |
| 终态 | **幂等空操作**：原样返回当前 `PlanView`，不报错（扩展与界面都可能重复点击） |

**错误**：`plan_not_found`（[05 §7.3](05-DOWNLOAD.md)）。

#### `POST /api/plan/retry`

**请求体**：`{ "id": string }`（必填）。**响应 `data`**：`PlanView`（已转 `queued`）。

| 规则 | 说明 |
| --- | --- |
| 可重试状态 | 只有 `failed` 可手动重试（[05 §2.2](05-DOWNLOAD.md) 第 3 条）；其他状态 → `plan_not_retryable` |
| 上下文必须在内存 | 执行上下文只存在于内存（[03 §2.1](03-DATA.md)）：不再持有 → **拒绝**并返回 `context_expired`（[05 §7.2](05-DOWNLOAD.md)），提示「请重新创建任务」（[05 §9](05-DOWNLOAD.md)）——**不得**入队空转 |
| 计数不重置 | 手动重试**不重置** `attemptCount`（B-315 的持久化计数不得被界面操作抹掉）；`nextAttemptAt` 置为当前时间后，按 [05 §8](05-DOWNLOAD.md) 判定后续 |

**错误**：`plan_not_found` · `plan_not_retryable` · `context_expired`（[05 §7](05-DOWNLOAD.md)）。

#### `POST /api/plan/remove`（删除记录）

**请求体**：`{ "id": string }`（必填）。**响应 `data`**：`{ "id": string, "removed": true, "filePreserved": bool }`

| 规则 | 说明 |
| --- | --- |
| 只删记录 | **不删除任何文件**：`已完成` 的交付文件与 `预览` 的预览一律保留（B-401、B-403）。`filePreserved` 如实反映交付文件此刻是否仍在磁盘上（`finalPath` 为空 → `false`） |
| 运行中 | 未终结的计划按 [05 §10](05-DOWNLOAD.md) 先取消、再删记录，同一次调用内完成 |
| 关联导入 | 同事务删除引用该计划的 `jobs` 行——`jobs.plan_id` 是外键（[03 §2](03-DATA.md)），删 `plans` 行前必须先处理它，**不得**留下违反外键的引用。`fingerprints` 行**保留**：那是内容级事实，不随记录删除而消失，[08 §4.1](08-EAGLE-IDM.md) 的去重判定照旧成立 |
| 重复删除 | **不静默成功**：删完再删返回 `plan_not_found` |
| 文件删除 | **不在本端点范围内**（批量清理语义见 [03 §8](03-DATA.md) 的 `D5`，阶段 3） |

**错误**：`plan_not_found`（[05 §7.3](05-DOWNLOAD.md)）。

#### `POST /api/plan/open`

**请求体**：`{ "id": string, "target": "file" | "folder" }`——两项都必填，**不设默认值**："打开文件"与"打开所在目录"必须由调用方明确。**响应 `data`**：`{ "opened": true, "target": "file" | "folder" }`

| 规则 | 说明 |
| --- | --- |
| 前置条件 | 只有 `finalPath` 非空（即 [03 §3.1](03-DATA.md) 的 `completed`）才能打开；否则 `plan_file_missing` |
| 归属校验 | 打开前**必须**校验路径位于 [01 §8](01-ARCHITECTURE.md) 的 `已完成` 目录内，否则 `plan_file_not_owned`——**不得**打开任意路径 |
| 文件被外部删除 | 归属校验通过但文件已不在 → `plan_file_missing` |
| 无状态变更 | 本端点**不**修改任何计划状态 |

**错误**：`plan_not_found` · `plan_file_missing` · `plan_file_not_owned` · `open_folder_unavailable`（[05 §7.3](05-DOWNLOAD.md)）。

### 2.5 浏览器下载模式与中转上传

**模式定义**：浏览器下载模式开启时，扩展用**浏览器自身的会话**取媒体字节，再流式 POST 给桌面端；关闭时按 [05 §4](05-DOWNLOAD.md) 的下载路径由桌面端出站获取。

| 项 | 规定 |
| --- | --- |
| 默认值 | **关闭**（`browser_download_mode = 0`） |
| 开关位置 | **只在扩展弹窗的「设置」标签页内**，桌面端设置页**不设**此开关（[09 §4.8](09-UI.md)、[07 §6.3](07-EXTENSION.md)） |
| 权威位置 | 桌面端数据库 `settings.browser_download_mode`，经 `/api/mode` 读写。扩展**不**用本地副本做权威；弹窗打开时读一次 |
| 设计原因 | 部分站点对同一直链的握手 / 会话校验严格，桌面端重复请求拿不到；浏览器凭自身会话可直接取得。**2026-12-26 起 YouTube 公开视频不再需要它**——取字节 403 的根因是随包解析器过期，升级后桌面端直取已端到端验证（[17 K66](17-VERIFICATION.md)）；它现在是登录会话类场景的用户侧退路，**不构成 M10 的修复** |
| 适用边界 | **不适用于视频号**——该路径产出的是加密字节，必须由捕获链路的会话密钥解密（[06](06-WECHAT.md)）。此模式下视频号入口保持原逻辑并提示。**也不适用于页面解析（`page`）**——页面计划必须把 URL 交给 yt-dlp 解析；若改写成 browser，扩展会对页面 HTML 发起 fetch 再上传，引擎按媒体校验必然失败。`resolveMediaKind` 对二者一并豁免（2026-12-09 补） |
| 模式切换时机 | 模式在**创建计划时**决定并写入计划记录，运行中改开关**不影响**已创建的计划 |

**端点**

| 方法 | 端点 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/api/mode` | — | `{ browserDownloadMode: bool }` |
| POST | `/api/mode` | `{ browserDownloadMode: bool }` | 同 GET |
| PUT | `/api/upload` | `{ planId, track, declaredBytes, contentType, sourceUrl }` | `{ file, received }` |
| POST | `/api/upload?planId=&track=&offset=` | 请求体为**裸字节分片** | `{ received }` |
| DELETE | `/api/upload` | `{ planId, track, state: complete \| aborted, reason? }` | `{ ok, path? }` |

| 规则 | 说明 |
| --- | --- |
| 会话键 | `planId + track`；`track` 取 `main` / `video` / `audio` / `subtitle`。多流计划的字幕轨用 `subtitle`（落盘为 `subtitle.bin`），**不得**与音频共用 `audio`——同名会让两条会话撞成一条，字幕被覆盖或被当成「已复用」丢掉 |
| 幂等与续传 | `PUT` 可重复调用：若临时文件已存在，返回**已接收字节数**与同一 `file`，扩展从该偏移继续 |
| 分片语义 | 桌面端按 `offset` **顺序追加**；`offset` 不等于当前已接收字节数时返回 `upload_offset_mismatch`（含当前值），扩展从返回的偏移重发 |
| 校验 | `DELETE ... complete` 时比对 `declaredBytes` 与实际字节数，不符返回 `upload_incomplete` 并保留临时文件 |
| 轨迹汇聚 | 同一计划的多个 `track` 落在同一 `temp/<plan_id>/` 下；全部到齐后才进入 `merging` |
| 终止 | `aborted` 或会话空闲超时 → 清理该计划未完成的临时文件，plan 转 `failed`（`upload_aborted` / `upload_abandoned`）。`aborted` 可带**可选** `reason`（2026-12-24 增补）：**只写日志**，不落库、不展示；写入前清洗（地址一律替换为 `<url>`、压掉换行、限长 200 字符，B-303）。**没有上传会话的轨道**上报 `aborted` 也会让该计划立即失败；会话已结束后的迟到 `aborted` 只记 `upload_abort_ignored`、不留计划级标记 |
| 轮询解耦 | 中转上传**不得**依赖扩展弹窗存活；弹窗关闭不中断上传循环 |

| 项 | 规定 |
| --- | --- |
| 分片上限 | 单次请求体、总大小上限的**取值只在 [03 §4.6](03-DATA.md) 定义**，本文不重复 |
| 超时 · 内存 | 每次分片请求读写超时有界；会话本身不设总时长上限；桌面端**不得**把单个分片以上的内容驻留内存 |
| 降级 | 扩展 `ReadableStream` 请求体不可用时，上限降到 **64 MB**，超限提示改用软件下载 |
| 落库编码 | `browser_download_mode` 是 **int 键**（[03 §2.4](03-DATA.md)）：写入**必须**落裸数字 `1`/`0`（写入器 `Service.SetSettingInt`），读取走 `Settings` 视图里的 `decodeBoolSetting`（int ↔ bool 的唯一转换点，[03 §2.4](03-DATA.md)）。写成带引号的 `"1"` 会让创建计划热路径上的 `settingInt` 解析失败、模式**静默失效**——实测症状是 `GET /api/mode` 答 `true`、建出来的计划仍是 `direct` |

> `sourceUrl` 仅用于来源展示与站点规则判定，**不落盘为可点击链接以外的形式**，且不得进入日志（B-303）。
**实现状态**（2026-10-17，P6 完成）

| 层 | 落点 | 说明 |
| --- | --- | --- |
| 会话管理 | [`internal/service/upload.go`](../internal/service/upload.go) | `uploadRegistry` 按 `planId + track` 持有会话；`UploadBegin` / `UploadChunk` / `UploadFinish` 是 Service 方法（HTTP 层只搬参数）；会话空闲 10 分钟、或执行等待上传 5 分钟无进展，分别按 `upload_abandoned` 收场（[05 §4.4.3](05-DOWNLOAD.md)）；`aborted` 分支按计划级标记收场，`reason` 经 `sanitizeUploadReason` 清洗后只写日志（2026-12-24） |
| 调度 | [`internal/service/plans_scheduler.go`](../internal/service/plans_scheduler.go) 的 `executeBrowserPlan` | `media_kind = browser` 的计划**不进改路循环**（[05 §4.0](05-DOWNLOAD.md) 的"没有备胎"）；调度侧只等上传、不取字节 |
| 引擎 | [`internal/media/upload.go`](../internal/media/upload.go) | `Request.BrowserMode` + `Track.LocalPath`：字节已在盘上，只做合并（与 P3 共用 `mergeTracks`）、FFprobe 校验与原子交付；**不出站** |
| 体积上限 | `media.UploadChunkLimit`（1 MB）/ `UploadTrackLimit`（2.0 GiB）/ `UploadPlanLimit`（8.0 GiB） | [03 §4.6](03-DATA.md) 的数字只在这里定义一次；API 层的 1 MB 请求体例外直接引用它 |
| 鉴权与限流 | [`internal/api/upload.go`](../internal/api/upload.go) | 走既有 `originGate`；`offset` 不匹配的响应体带 `received`（§2.4 的可选错误字段） |

> 与本文的一处细化：`upload_offset_mismatch` 的**当前偏移**放在错误对象的 `received` 字段（§2.4 的错误响应体允许该可选字段），不另起响应形状。
>
### 2.6 `GET/POST /api/sites`（阶段 3 第一段）

**为什么先做它**：扩展在**每一次候选上报之前**都会问一次站点状态——[07 §6.3](07-EXTENSION.md) 的候选链路里 `const state = await eagleBridgeSiteStatus(domain)` 之后紧跟 `if (!state?.enabled) return;`。该调用在 `501` 时抛错、被同一函数的 `try/catch` **静默吞掉** → 候选永不入队 → 界面里一个可下载的媒体都没有。实测证据（2026-10-08，`%LOCALAPPDATA%\LiudiDownloader\logs\liudi.log`）：连续 **214 条** `POST /api/sites status=501 code=not_implemented origin_present=true`。

| 方法 | 入参 | 返回 |
| --- | --- | --- |
| GET | `domain`（查询参数） | `{ enabled: bool, domain: string }` |
| POST | `{ domain, enabled?, includeSubdomains? }` | 同 GET（回显本次 `enabled`） |

| 规则 | 说明 |
| --- | --- |
| 恒允许 | GET **恒**答 `enabled: true`：本阶段没有"按域名禁用"的持久化需求（[03 §2.5](03-DATA.md) 的 `site_rules` 仍是后续阶段的落点），而答 `false` 会让扩展把每次候选都标成 `site_disabled` 丢弃——与修复前的 `501` 是同一个后果 |
| 只回显不落盘 | POST **不写任何持久状态**（因此不需要 Origin 之外的校验、也没有并发写竞态）；扩展在 POST 后会自行清掉本地站点缓存。**已知缺口**：`enabled=false` 重启后回到"全部允许"，补法是给 Service 加一对站点开关读写、由本包转发（§1.2 的 G5：Handler 不自己存状态） |
| 域名归一 | 去空白、去协议与路径、去端口（IPv6 按 `]` 切）、转小写；超 **253** 字符按"未给域名"处理（**不截断**——截断出来的域名会匹配到别的站点）。**不做** IDNA 与主机名校验：站点状态是只读问答，非法域名由 [05 §3.2](05-DOWNLOAD.md) 的地址校验拦住，在这里复制一份校验就会变成第二处事实 |
| 载荷形状 | `includeSubdomains` 目前**不参与判定**（没有规则表，就没有"子域是否被覆盖"这个事实），保留字段只为让扩展的载荷能被完整解析 |

### 2.7 `POST /api/debug/capture`（开发者调试采集）

**用途**：开发者调试模式下，扩展把当前页面的**完整诊断快照**写到本机 JSONL 文件，用于回答"为什么页面没有候选""为什么这次下载失败"。快照包含：页面（完整 URL、`document.cookie`、localStorage / sessionStorage、HTML 快照、`script[src]` / `iframe[src]`、常见数据全局量、performance resource 条目）、`video` 元素全字段、meta 标签、适配器命中、pageData 形状、最近 60 条网络请求（完整 URL、请求头 / 响应头、请求体摘要、重定向链）、候选摘要。**旁路端点**：不参与任何业务状态机，不读写 `plans` / `jobs` / `settings`。

| 项 | 规定 |
| --- | --- |
| 开关 | 只在扩展侧（`chrome.storage.local.liudiDebugCapture`，兼容 `true` 与 `{enabled:true}`）；桌面端不持久化、不设开关 |
| 请求体 | 单个 JSON 对象；`schema: 2`、`captureMode: "full"`，由扩展侧完整采集（用户显式开启调试模式后） |
| 网络字段 | `network[]`（每标签页最近 **60** 条，静态资源 `stylesheet/script/image/font/ping/csp_report` 不入环）：完整 URL（签名 query 原样）、`method`、`type`、`status`/`statusLine`、`fromCache`、`initiator`、`frameId`、`timeStamp`、`requestHeaders[{name,value}]`、`responseHeaders[{name,value}]`（`onHeadersReceived`）、`requestBody`（formData 或 raw 摘要，≤ 8 KB）、`redirects[]`（`onBeforeRedirect`，≤ 10 段）、`error` |
| 页面字段 | `page.{url,cookie,title,referrer,userAgent,readyState,visibilityState,html,htmlLength,htmlTruncated,scripts,iframes,globals,storage,performance}`：URL 不脱敏；HTML ≤ 256 KB；storage 每值 ≤ 8 KB、共 ≤ 200 条；performance ≤ 100 条；meta 每条 content ≤ 4 KB；`video` 含 `currentSrc/src/poster/readyState/duration/videoWidth/videoHeight/paused/muted/ended/errorCode/errorMessage/hasSrcObject/srcObjectType/currentTime/buffered/networkState/playbackRate/crossOrigin/autoplay/loop/controls` |
| 上限 | 单条 **1 MB**；扩展侧裁剪到 960 KB（UTF-8 字节），超限分级降级后仍超则 `413 request_too_large`。`POST /api/debug/capture` 由 `bodyLimitMiddleware` 按路径放行 1 MB，不改通用 256 KB |
| 响应 | `ok: true` 时 `data = { accepted, bytes, file }`（`file` 为 `debug/capture-YYYYMMDD.jsonl`） |
| 落盘 | [01 §8](01-ARCHITECTURE.md) 的 `debug/` 目录：单条 ≤ 1 MB、单文件 8 MB 轮转、保留 7 天、最多 12 个文件 |
| **敏感性** | 调试文件包含**完整** Cookie、`Authorization`、Referer、签名 / 令牌 URL、页面 HTML、localStorage 等敏感信息。它是**本地排障文件**：不要分享、不要提交仓库、不要贴到 issue/聊天；排障结束后可删除整个 `debug/` 目录 |
| 失败 | 非 JSON / 非对象 / 空体 → `400 invalid_request`；目录不可用 → `500 internal_error`（只记日志，不回显路径） |

> 这是**排错通道**不是产品功能：开关关闭后不再自动采集；"采集当前页"按钮在开关关闭时同样不可用。完整采集是用户显式开启调试模式后的**刻意例外**（[12 §4.3](12-CONVENTIONS.md)）；"仅开关开启时采集""快照不写 `chrome.storage`""Service Worker 休眠丢内存环"这三条边界不变。
>
### 2.4 错误响应

```json
{ "ok": false, "error": { "code": "plan_not_found", "message": "任务不存在" } }
```

可选的 `error.received`（int64）**只在** `upload_offset_mismatch` 时出现：表示桌面端已接收的字节数，扩展从该偏移续传（§2.5）。`message` 必须可直接展示，**不含路径、堆栈或秘密**。
**HTTP 状态码与业务结果的关系见 §2.3.1**：由 Service 返回的业务码（`plan_not_found` 这类）其状态码按 §2.3.1 的**映射表**决定；请求本身的问题（参数、Origin、路径、方法、体积、未实现）用该节的**状态码表**。两者都只是"类别标签"——客户端一律按 `error.code` 分支。

---

## 3. IF-2 前端绑定（Wails 方法）

### 3.1 约定

```ts
type Result<T> =
  | { ok: true; data: T }
  | { ok: false; error: { code: string; message: string } }
```

| # | 规则 |
| --- | --- |
| B1 | 方法不得阻塞渲染超过 16 ms；耗时工作异步执行并经事件回推 |
| B2 | 不得返回秘密字段 |
| B3 | 列表方法必须有分页或硬上限 |
| B4 | 前端不得通过绑定层直接访问文件系统、进程或注册表 |
| B5 | **绑定方法不得声明 `context.Context` 形参**。Wails v2 按 `reflect.NumIn()` 逐个生成入参、**不跳过 ctx**（依赖 `github.com/wailsapp/wails/v2@v2.16.0` 的 `internal/binding/reflect.go` 与 `boundMethod.go`），因此 `PlansList(ctx, req)` 在前端看来要传 2 个实参，而前端只传 1 个 → 运行时 `error parsing arguments: received 1 arguments to method 'ui.UI.PlansList', expected 2`，界面顶部出现"任务列表未能从桌面端读取"横幅。需要 context 时在方法内部自取：`context.Background()`，或由调用点限时（§1.1 的 G1） |

### 3.2 方法清单

| 域 | 方法 | 入参 | 返回 |
| --- | --- | --- | --- |
| 应用 | `AppStatus` | — | `AppStatus` |
| 应用 | `AppQuit` | — | — |
| 应用 | `AppOpenFolder` | — | — |
| 应用 | `AppOpenLogFolder` | — | — |
| 计划 | `PlansList` | `{status[], offset, limit}` | `Paged<PlanView>` |
| 计划 | `PlanGet` | `id` | `PlanView` |
| 计划 | `PlanCreate` | `CreatePlanRequest` | `PlanView` |
| 计划 | `PlanRetry` | `id` | `PlanView` |
| 计划 | `PlanStop` | `id` | `PlanView` |
| 计划 | `PlanRemove` | `id` | — |
| 计划 | `PlanClearTerminal` | — | `{removed:int}` |
| 计划 | `PlanOpenOutput` | `id` | — |
| 计划 | `PlanImport` | `id` | `PlanView` |
| 计划 | `PlanImportEagle` | `id` | —（错误 `eagle_unavailable` / `eagle_rejected` / `eagle_already_imported`；A-04，2026-12-05） |
| 计划 | `PlanCreateFromCandidate` | `{candidateId, variantId, importToEagle, deleteAfterImport}` | `PlanView`（`variantId` 为空串时按 [06 §6.2](06-WECHAT.md) 规则选默认档；媒体地址与解密上下文由后端从内存会话取，不经前端。字段名 2026-12-13 由 `qualityLabel` 改为 `variantId`） |
| 任务 | `JobsList` | `{status[], offset, limit}` | `Paged<JobView>` |
| 任务 | `JobRetry` | `id` | `JobView` |
| 任务 | `JobOpenFile` | `id` | — |
| 任务 | `JobOpenSource` | `id` | — |
| 任务 | `JobRemove` | `id` | — |
| 任务 | `JobAttachSource` | `id, url` | `JobView` |
| 媒体与站点 | `MediaHealth` | — | `MediaHealth`（single-flight） |
| 媒体与站点 | `PreviewGet` | — | `PreviewResult` |
| 媒体与站点 | `SitesList` | — | `SiteRuleView[]` |
| 媒体与站点 | `SiteSet` | `domain, enabled, includeSubdomains` | `SiteRuleView` |
| 设置与缓存 | `SettingsGet` | — | `SettingsView` |
| 设置与缓存 | `SettingsUpdate` | `SettingsPatch` | `SettingsView` |
| 设置与缓存 | `CacheStatus` | — | `CacheStatus` |
| 设置与缓存 | `CacheClear` | `manual` / `auto` | `CacheClearResult` |
| 视频号捕获 | `CaptureState` | — | `CaptureState` |
| 视频号捕获 | `CaptureStart` | — | `CaptureState` |
| 视频号捕获 | `CaptureStop` | — | `CaptureState` |
| 视频号捕获 | `CaptureReacquire` | — | `CaptureState`（现场核对系统代理后**重新接管**：`proxyLost` 时由用户点击触发，七步顺序见 [06 §7.6](06-WECHAT.md)；检测本身**不得**自动调用它。未运行时返回 `capture_bad_request`，上游无法安全解析时返回 `capture_upstream_unresolvable` 且不改系统代理） |
| 视频号捕获 | `CaptureCandidates` | — | `[]CaptureCandidateView`（**不含 URL 与解密信息**） |
| 视频号捕获 | `CaptureCertStatus` | — | `CertStatus` |
| 视频号捕获 | `CaptureCertInstall` | — | `CertStatus` |
| Eagle 与更新 | `EagleStatus` | — | `EagleStatus` |
| Eagle 与更新 | `UpdateCheck` | — | `UpdateInfo` |
| Eagle 与更新 | `UpdateApply` | — | — |
| 诊断 | `DiagnosticsExport` | — | `DiagnosticsExportResult`（§3.3.9；**不返回绝对路径**） |
| 诊断 | `DiagnosticsOpenDir` | — | —（打开导出目录） |

**`PlanCreateFromCandidate` 是视频号的提交入口**：候选列表不返回媒体 URL（避免泄露签名与解密信息），用户选中后只提交 `candidateId` 与 `variantId`（`variantId` 为空串时由后端按 [06 §6.2](06-WECHAT.md) 选默认档），由后端从**当前内存会话**取出地址、轨道与解密上下文。页内按钮与桌面候选页走**同一条**创建逻辑——页内按钮经 §5.7 的往返通道调用同一个方法。入参里的 `importToEagle` / `deleteAfterImport` 是**可选**的：界面只传两个 ID，缺省按零值 `false` 处理（Eagle 导入发生在下载完成之后，见 §5.7），后端签名不变。
**捕获与诊断的绑定契约**：`CaptureState` / `CaptureCandidates` / `CaptureCertStatus` / `CaptureCertInstall` / `DiagnosticsExport` / `DiagnosticsOpenDir` **只经 Wails 绑定暴露**（§2.3 已明确无 HTTP 端点）。`DiagnosticsExport() (DiagnosticsExportResult, error)` 返回 `{fileName, createdAt, bytes, truncated, truncations}`（后两项见 §3.3.9），**不返回绝对路径**——路径会泄露用户名，且 [03 §6](03-DATA.md) 与 [12 §4.3](12-CONVENTIONS.md) 禁止路径进入诊断导出；用户需要定位文件时用 `DiagnosticsOpenDir()`（无参）。
**幂等性**：只对**真正需要**的操作做幂等——`PlanImport` 复用同一 `jobs` 记录（B-505）、inbox 按 `file_path` 去重、`Retry` 按当前状态判断。**不引入通用幂等键**（作用域、保留期、响应缓存）；`PlanCreate` 的重复提交由前端禁止重复点击避免。

### 3.3 视图与请求类型

本节是绑定方法与 HTTP 端点**共用**的数据类型：下表即 §3.1 的 `Result<T>` 里的 `T`，也是 §2.3.2 各端点 `data` 的类型。**同一个类型不在两处各定义一份**——两端共用同一个 Service（§1.2），类型自然也只有一份。

#### 3.3.1 `Paged<T>`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | `T[]` | 当前窗口的记录 |
| `offset` | int | 与请求一致 |
| `limit` | int | 与请求一致（**不截断**：越界在 §2.3.2 的参数校验就被 `400` 拒掉） |

**不含总数**：界面是连续滚动列表、没有分页控件（B-310），算总数只会引入无界的 `COUNT`（[03 §5](03-DATA.md) 的 `Q4`）。判"还有更多"的方式：`items.length === limit`。

#### 3.3.2 `PlanView`

**除 `retryMax` 外，全部字段来自 `plans` 行（[03 §2.1](03-DATA.md)）**；派生布尔只做状态推导，**不得**引入 `plans` 没有的事实（B-313）。

| 字段 | 类型 | 来源 | 说明与硬约束 |
| --- | --- | --- | --- |
| `id` | string | `id` | 计划 ID |
| `sourceTitle` | string | `source_title` | 标题；可为空字符串 |
| `sourceUrl` | string | `source_url` | 归一化后的页面地址（[03 §4.1](03-DATA.md)）；**只在展开后展示**（B-203），**不得**进入日志（B-303）与诊断导出（B-722） |
| `mediaKind` | string | `media_kind` | **调用方的路径提示**，不是命令；取值域见 [03 §3.3](03-DATA.md) |
| `resolvedKind` | string \| null | `resolved_kind` | **实际执行的路径**（规则见 [05 §4.0](05-DOWNLOAD.md)）；`null` = 尚未确定。与 `mediaKind` 不同即说明发生了降级——界面据此显示实际路径（B-316） |
| `outputName` | string | `output_name` | 经 [03 §4.4](03-DATA.md) 清洗后的输出名 |
| `outputContainer` | string | `output_container` | 取值域见 [03 §3.3](03-DATA.md) |
| `qualityLabel` | string | `quality_label` | 可读档位标签；**必须如实**——未经验证不得标为高清（B-714、B-723）；可为空字符串 |
| `status` | string | `status` | 取值域与终态判定见 [03 §3.1](03-DATA.md) |
| `phase` | string | `phase` | 取值域见 [03 §2.1](03-DATA.md)；`status = running` 时**必须非空**（[05 §2.2](05-DOWNLOAD.md) 第 5 条） |
| `phaseDetail` | string | `phase_detail` | 可直接展示的短文案；**不得**含路径、URL 或秘密（[03 §2.1](03-DATA.md)） |
| `progress` | number | `progress` | 0–100。**只有 `completed` 允许 100**（[05 §2.2](05-DOWNLOAD.md) 第 1 条、B-312）；其余状态必须 < 100 |
| `downloadedBytes` | int | `downloaded_bytes` | P6 下的口径是**桌面端已接收字节数**（[05 §4.4.4](05-DOWNLOAD.md)） |
| `totalBytes` | int \| null | `total_bytes` | `null` = **长度未知**；**不得用 `0` 表示未知**（[03 §2.1](03-DATA.md)） |
| `attemptCount` | int | `attempt_count` | 已用尝试次数；落库且**重启不重置**（B-315） |
| `retryMax` | int | [03 §2.4](03-DATA.md) 的 `retry_max` | 全表同一个值；界面据此显示「第 2/5 次」这类文案 |
| `nextAttemptAt` | number \| null | `next_attempt_at` | 下次自动尝试时间；`null` = 不等待重试 |
| `finalPath` | string \| null | `final_path` | `status = completed` 时**必须非空**（[03 §2.1](03-DATA.md)、B-309）；其余状态为 `null` |
| `previewPath` | string \| null | `preview_path` | 预览文件路径；它怎么被加载见 §7 的 `I7`（阶段 6） |
| `errorCode` | string \| null | `error_code` | `status = failed` 时**必须非空**（[03 §3.4](03-DATA.md)） |
| `errorMessage` | string \| null | `error_message` | 可直接展示的中文消息（[05 §7.4](05-DOWNLOAD.md)）；**不得**含路径、URL 或秘密 |
| `createdAt` · `updatedAt` · `completedAt` | number / number / number \| null | `created_at` / `updated_at` / `completed_at` | 单位与语义见 [03 §1](03-DATA.md) 的 `P3`；`updatedAt` 每次状态写入都会更新（[05 §2.2](05-DOWNLOAD.md) 第 4 条）；`completedAt` 未完成时为 `null` |
| `canRetry` · `canStop` · `canOpen` · `canImport` | bool | 派生 | `canRetry` = `status = failed`（[05 §2.2](05-DOWNLOAD.md) 第 3 条：终态只能手动重试）；`canStop` = **非终态**（终态集合见 [03 §3.1](03-DATA.md)）；`canOpen` = `completed`（等价于 `finalPath` 非空，B-309），文件被外部删除时**仍为 `true`**——界面只投影数据库真实状态（B-313），打开失败由 `/api/plan/open` 返回 `plan_file_missing`；`canImport` = `completed`（[08 §4.2](08-EAGLE-IDM.md)：任何 `completed` 的计划都可补导）。**Eagle 是否可用不在本视图里**：按钮启用与否由 `/health` 的 `eagleAvailable` 决定（B-211、B-504） |

#### 3.3.3 `CreatePlanRequest`

字段与 [05 §3.1](05-DOWNLOAD.md) 的入参**一一对应**（新增字段必须先改 [05 §3](05-DOWNLOAD.md)）。

| 字段 | 类型 | 必填 | 说明与落点 |
| --- | --- | --- | --- |
| `mediaKind` | string | 否 | **路径提示**，不是命令：实际路径由桌面端在执行时确定并落库到 `plans.resolved_kind`（[05 §4.0](05-DOWNLOAD.md)、B-316）；取值域见 [03 §3.3](03-DATA.md)。**阶段 2 只接受 `direct`**，阶段 3 起接受全部取值。**扩展形态不提供它**（前端不知道服务端枚举）：有 `streams` 时按流的 mime 与地址推断 `hls` / `dash`，否则按 `direct`——见 §2.3.2 的 `POST /api/plan` |
| `pageUrl` | string | 否 | 页面地址；按 [03 §4.1](03-DATA.md) 归一化后 → `plans.source_url`。**扩展创建时必须提供**（否则界面上没有来源可显示，B-203）；缺失时落库为空字符串 |
| `pageTitle` | string | 否 | → `plans.source_title`；上限见 [03 §4.5](03-DATA.md) |
| `outputName` | string | 是 | 服务端**必须**按 [03 §4.4](03-DATA.md) 再清洗一次（不信任调用方）→ `plans.output_name` |
| `outputContainer` | string | 是 | 取值域见 [03 §3.3](03-DATA.md)；不支持 → `invalid_container`（[05 §3.2](05-DOWNLOAD.md)） |
| `mergeMode` | string | 是 | 取值域与语义见 [03 §3.3](03-DATA.md)；不支持 → `invalid_merge_mode`（[05 §3.2](05-DOWNLOAD.md)）；**阶段 2 必须为 `single`**，阶段 3 起接受全部取值（与路径的关系见 [05 §4.6](05-DOWNLOAD.md)）。**扩展词表不同**（`direct` / `local_streamcopy`，描述"用什么方式取字节"）：归一在 [`internal/api/data.go`](../internal/api/data.go)，依据是**轨道数**而不是扩展的词——≥2 轨 → `av`、唯一字幕轨 → `subtitles`、其余 → `single`。不信扩展的词是因为它决定引擎走哪条路径，硬译会得到"轨道给了却被忽略"的静默错误 |
| `streams` | array | 是 | 轨道选择（[05 §3.1](05-DOWNLOAD.md) 的「轨道选择」）；元素见下表。**阶段 2 恰好一个 `main` 轨道**；阶段 3 起按路径取值（[03 §2.1.1](03-DATA.md)、[05 §4.6](05-DOWNLOAD.md)） |
| `qualityLabel` | string | 否 | 可读画质档位（[05 §3.1](05-DOWNLOAD.md) 的「画质档位」）→ `plans.quality_label`；无档位时为空字符串 |
| `importToEagle` | bool | 否 | → `plans.import_to_eagle`；缺省 `false`（[05 §3.1](05-DOWNLOAD.md) 的默认 0） |
| `deleteAfterImport` | bool | 否 | → `plans.delete_after_import`；缺省 `false`。`importToEagle = false` 或 Eagle 不可用时**必须**落库为 0（[05 §3.1](05-DOWNLOAD.md)、B-504） |

**扩展实际发送的字段**（[07 §6.3](07-EXTENSION.md) 的 `eagleBridgeCreatePlan`）：`pageUrl` / `pageTitle` / `thumbnailUrl` / `outputName` / `outputContainer` / `mergeMode` / `route` / `importToEagle` / `deleteAfterImport` / `tabId` / `browserDownloadMode` / `streams[]` / `runtimeHeaders[]`。要点：**来源地址有两套字段名**（扩展发 `pageUrl`，桌面端形态发 `sourceUrl`，两者同义、优先 `sourceUrl`；标题同理，`sourceTitle` 优先于 `pageTitle`）；`thumbnailUrl` / `route` / `tabId` / `browserDownloadMode` **不属于**本类型：封面不进 `plans`（[03 §2.1](03-DATA.md) 没有这一列）；`route` 与 `browserDownloadMode` 的判定归 §2.5 的模式逻辑（路线最终由 Service 按 `mediaKind = browser` 定）；`tabId` 是浏览器侧的一次性句柄，只用于把日志对上"哪一次点击"；`runtimeHeaders[]` 是"每条流一组会话头"的数组形态，合并成每个计划一组（[05 §4.2](05-DOWNLOAD.md)）；元素可带可选的 `extra`（补充头，键为小写头名、不含五个固定头，同名键以固定头为准），形状见 §2.3.2；请求体解析**容忍未知字段**，因此"扩展先行、文档随后跟进"不会互相阻塞（§2.3.2）。
**`streams` 元素**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `track` | string | 是 | 轨道标识；取值域与 §2.5 的上传会话键、[03 §2.1.1](03-DATA.md) 的 `stream_plan.track` 是**同一个词**，不在此重复定义 |
| `kind` | string | 是 | 媒体类型：`video` / `audio` / `subtitle`。`main` 轨按其主媒体类型取值（音视频同文件取 `video`，纯音频取 `audio`）——与 [03 §2.1.1](03-DATA.md) 的 `stream_plan.kind` 同一个词 |
| `url` | string | 是 | 媒体地址；**只驻留内存**（B-722、[03 §2.1](03-DATA.md)）。合法性按 [05 §3.2](05-DOWNLOAD.md) 的创建期校验 |
| `quality` | string | 否 | 该轨的画质标签；无档位时为空字符串 |
| `container` | string | 否 | 该轨的容器 / 扩展名（取值域见 [03 §3.3](03-DATA.md)）；缺省时按 `outputContainer` |
| `bytes` | int | 否 | 声明字节数（供进度与 [03 §4.6](03-DATA.md) 的上限预检用）；**未知时省略**——对应 `totalBytes = null`，不得用 `0` 表示未知 |

**服务端把 `streams` 投影为 `plans.stream_plan`**（[03 §2.1.1](03-DATA.md)）：只保留 `track` / `kind` / `quality` / `container`，**地址与字节数一律丢弃**。

#### 3.3.4 `JobView`

字段来自 `jobs` 行（[03 §2.2](03-DATA.md)）；派生布尔只做状态推导。

| 字段 | 类型 | 来源 | 说明 |
| --- | --- | --- | --- |
| `id` | string | `id` | 任务 ID |
| `planId` | string | `plan_id` | 补导生成的任务必有来源计划 |
| `filePath` | string | `file_path` | 可落库、可在本地日志出现，但**不得**进入诊断导出与用户可见错误消息（[03 §6](03-DATA.md)） |
| `fileName` | string | `file_name` | 文件名 |
| `extension` | string | `extension` | 扩展名；视频扩展名集合见 [03 §3.3](03-DATA.md) |
| `status` | string | `status` | 取值域与终态判定见 [03 §3.2](03-DATA.md) |
| `sourceUrl` | string \| null | `source_url` | 无可靠来源时为 `null`——**不得猜测网址**（B-507）；展示受 B-203 约束、不得进日志（B-303） |
| `sourceTitle` | string \| null | `source_title` | 同上 |
| `fingerprint` | string \| null | `fingerprint` | 内容指纹；界面以等宽字体展示（[09 §4.5](09-UI.md)） |
| `eagleItemId` | string \| null | `eagle_item_id` | Eagle 条目 ID；未导入时为 `null` |
| `attemptCount` | int | `attempt_count` | 已用尝试次数 |
| `retryMax` | int | [08 §8.3](08-EAGLE-IDM.md) | 任务重试上限——**与 `PlanView.retryMax` 不同源**：那个取自 [03 §2.4](03-DATA.md) 的 `retry_max` |
| `nextAttemptAt` | number \| null | `next_attempt_at` | 下次尝试时间；`null` = 不等待 |
| `errorCode` | string \| null | `error_code` | `status = failed` 时**必须非空**（[03 §3.4](03-DATA.md)）；`status = skipped` 时表示跳过原因（[03 §3.2](03-DATA.md)）；取值域见 [08 §9](08-EAGLE-IDM.md) |
| `errorMessage` | string \| null | `error_message` | 可直接展示的中文消息；**不得**含路径、URL 或秘密 |
| `createdAt` · `updatedAt` · `completedAt` | number / number / number \| null | `created_at` / `updated_at` / `completed_at` | 单位与语义见 [03 §1](03-DATA.md) 的 `P3`；`completedAt` 未完成时为 `null` |
| `canRetry` · `canOpenFile` | bool | 派生 | `canRetry` = `status = failed`（[08 §8.3](08-EAGLE-IDM.md)：达上限转 `failed`）；`canOpenFile` = `filePath` 非空。**Eagle 是否可用不在本视图里**：由 `/health` 的 `eagleAvailable` 决定（B-504） |

#### 3.3.5 `SettingsView` / `SettingsPatch`

**`SettingsView` 覆盖 `settings` 表的全部已知键**（[03 §2.4](03-DATA.md) 的 13 个），并额外带一个**系统状态字段** `autostart`（HKCU 的 Run 键是否已登记本程序，不落库、每次查询）。类型、默认值与取值范围**只在 [03 §2.4](03-DATA.md) 定义**，本表只做「键 → 视图字段 → 界面呈现」的映射。

| 视图字段 | 类型 | `settings` 键（[03 §2.4](03-DATA.md)） | 桌面端界面呈现 |
| --- | --- | --- | --- |
| `theme` | string | `theme` | 外观组（[09 §3.3](09-UI.md)）；首帧注入见 B-803 |
| `proxyMode` | string | `proxy_mode` | 网络代理组 |
| `proxyUrl` | string | `proxy_url` | 网络代理组 |
| `cacheRetentionDays` | int | `cache_retention_days` | 文件管理组 |
| `browserDownloadMode` | bool | `browser_download_mode` | **只在扩展弹窗的「设置」标签页呈现**（B-220）：桌面端设置页**不得**出现该开关（[09 §3.3](09-UI.md)、T-UI-08） |
| `lastUpdateCheck` | number | `last_update_check` | 更新组（可显示上次检查时间） |
| `downloadConcurrency` · `progressThrottleMs` · `uploadSessionLimit` | int | `download_concurrency` / `progress_throttle_ms` / `upload_session_limit` | **不在桌面设置页呈现**（[09 §3.3](09-UI.md) 未列该项）：实测取值见 [13 §7.4](13-ROADMAP.md) 的 `05 N4` / `05 N3`；上传会话数为 P6 相关（阶段 2.5） |
| `retryMax` | int | `retry_max` | **不在桌面设置页呈现**；它同时是 §3.3.2 的 `PlanView.retryMax` 的来源 |
| `outputDir` · `extensionOrigin` | string | `output_dir` / `extension_origin` | **不在桌面设置页呈现**：`outputDir` 空表示默认目录（[01 §8](01-ARCHITECTURE.md)）；`extensionOrigin` 只是开发调试用的白名单覆盖值（§2.2） |
| `autostart` | bool | **无（系统状态）** | 启动组（[09 §3.3](09-UI.md)）：写系统启动项，`SettingsPatch.autostart` 只改注册表；写入失败返回 `autostart_unavailable`（[05 §7.3](05-DOWNLOAD.md)） |

| 规则 | 说明 |
| --- | --- |
| 布尔转换 | 库里以 `INTEGER` 0/1 存的键（[03 §2.4](03-DATA.md)）在本视图与 §2.5 的 `/api/mode` 里一律是 JSON `bool`——转换只做一次 |
| `SettingsPatch` | `SettingsView` 字段的**子集**：只含要修改的键，未出现的键保持不变；未知键**拒绝**；取值校验按 [03 §2.4](03-DATA.md) 的范围。`autostart` 例外：它写系统启动项，失败时同一补丁里的其他键也不写 |
| 保存失败 | 必须返回 §3.1 的错误结果；界面留在当前页并保留用户输入（[09 §3.3](09-UI.md)） |
| 不含秘密 | 本视图不含任何秘密（B2、[03 §6](03-DATA.md)） |

#### 3.3.6 `CaptureState`

共 **14** 个字段（2026-12-13 起；此前 11 个，新增 `proxyLost` / `proxyNotice` / `proxyStats`）。`phase` 与 §5.2 的 `state.result.phase` 是**同一套取值**；`lastErrorMessage` 必须可直接展示。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `phase` | string | `stopped` · `starting` · `waiting_wechat` · `capturing` · `stopping` · `failed` |
| `candidateCount` | int | 当前会话登记过的候选数 |
| `observationCount` | int | 页面内部观察计数（诊断用，见 [06 §10](06-WECHAT.md)） |
| `activeObjectId` | string \| null | 当前绑定的内容；无 active 时为 `null`（**不得**用空串冒充） |
| `activeTitle` | string \| null | 当前标题，便于界面显示 |
| `certInstalled` | bool | 根证书是否已安装且指纹匹配 |
| `certFingerprint` | string \| null | 已安装根证书的 SHA-1（大写十六进制） |
| `proxyApplied` | bool | 本程序当前是否持有并写入了系统代理（[01 §6](01-ARCHITECTURE.md)）——**凭据仍在**，不等于现场仍是本程序的值（见下） |
| `proxyLost` | bool | 捕获**运行期**现场核对系统代理，发现已不是本程序写入的值（[06 §7.6](06-WECHAT.md)）。仅在 `proxyApplied = true` **且**子进程在运行时可能为 `true`；未运行时**恒 `false`** |
| `proxyNotice` | string \| null | `proxyLost = true` 时后端给出的**固定文案**，界面**逐字显示**；否则为 `null`。文案见 [06 §7.6](06-WECHAT.md)，**不含地址、路径、URL 与秘密** |
| `proxyStats` | object | 代理侧计数，类型见 §3.3.6.1；与 §5.2 子进程 `state.result.proxyStats` 是**同一个类型**；未运行时十项全 **0** |
| `lastErrorCode` | string \| null | 稳定机器码；`phase = failed` 时必须非空；证据冲突时为 `current_video_ambiguous`（[06 §5.2](06-WECHAT.md)，此时 `phase` **不变**、全部候选不可提交） |
| `lastErrorMessage` | string \| null | 可直接展示的中文短文案；**不含路径、URL 或秘密** |
| `browserModeNotice` | string \| null | 浏览器下载模式下的提示文案（[06 §1](06-WECHAT.md)）；其他情况为 `null` |

**`proxyApplied` 与 `proxyLost` 的关系（两者不互斥，必须分开读）**：

| 字段 | 含义 |
| --- | --- |
| `proxyApplied` | 「本程序写过，且凭据仍归我们」——**写入事实** |
| `proxyLost` | 「运行期现场发现已被别人改写」——**现场事实** |
| 同时为 `true` | **持有凭据但现场已被改写**：这是需要用户处理的唯一状态，界面给「重新接管流量」入口 |

界面三态判定（顺序固定，不自行推断）：`proxyLost = true` → **已被其他软件改写**；否则 `proxyApplied = true` → **已应用**；否则 → **未应用**。

#### 3.3.6.1 `CaptureProxyStats`

`CaptureState.proxyStats` 与 §5.2 `state.result.proxyStats` 的**同一个类型**：代理侧**只计数**，**不含主机名、地址、URL、路径与秘密**。十项全部为整数，未运行时全 **0**。

| 字段 | 类型 | 语义 |
| --- | --- | --- |
| `connectionsHandled` | int | 已处理的代理请求数 |
| `activeConnections` | int | 当前活动连接数 |
| `peakConnections` | int | 峰值连接数 |
| `rejectedConnections` | int | 因为超过连接上限被拒的连接数 |
| `tlsIntercepted` | int | 成功终止 TLS 并解析出请求的次数 |
| `tlsFailed` | int | 终止 TLS 握手失败的次数 |
| `bridgeServed` | int | `bridge.js` 投递次数 |
| `htmlInjected` | int | 已注入 bridge 的 HTML 响应数 |
| `scriptsInstrumented` | int | 已插桩的 JS 响应数 |
| `upstreamFailures` | int | 上游或隧道建立失败次数 |

**不用 stderr 传代理层事实**：子进程 stderr 只写日志、不参与协议与计数（§5.6 与 [12 §4.3](12-CONVENTIONS.md) 的 E3 口径），父进程不解析其内容；因此代理层可观测性只走本类型的计数。刷新时机见 [06 §7.6](06-WECHAT.md)（运行期 **2 秒**轮询、`state` 调用 **1 秒**超时）。

#### 3.3.7 `CaptureCandidateView`

**不含任何 URL（含封面）、`decodeKey`、`token`、`encfilekey`**——媒体地址与解密上下文只驻内存（B-721、B-722），提交时只传 `candidateId` + `variantId`。封面本轮**不展示**，前端用占位图。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 候选 ID（会话内唯一；提交时用它） |
| `objectId` | string | 内容 ID |
| `title` | string | 标题 |
| `author` | string | 作者名 |
| `authorId` | string | 作者 ID |
| `durationMs` | int | 时长（毫秒） |
| `createdAt` / `updatedAt` | string | RFC 3339 |
| `variantCount` | int | `variants` 长度（列表页用，避免前端再算） |
| `variants` | Variant[] | 见下表 |

`Variant` 项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 档位 ID（提交时作 `variantId`） |
| `qualityLabel` | string | 可读档位标签，**必须如实**（B-723） |
| `width` / `height` | int | 声明分辨率（不是验真结果） |
| `fileSize` | int | 声明字节数 |
| `format` | string | `spec[].fileFormat` 原样字符串 |
| `deliverySpec` | string | 明确档的 `X-snsvideoflag` 值；原画候选为空串 |
| `isOriginal` | bool | 是否走原画路径；**默认 false**，feature-gate 关闭时不出现 true（[06 §6.7](06-WECHAT.md)） |
| `bitrate` | int | 声明码率（b/s），未知为 0 |
| `encrypted` | bool | 是否需要前缀解密（`decodeKey` 非 0） |

#### 3.3.8 `CertStatus`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `installed` | bool | 是否已安装且指纹匹配 |
| `fingerprint` | string \| null | 根证书 DER 的 SHA-1（大写十六进制） |
| `subject` | string | 证书主体名（CN） |
| `notAfter` | string \| null | 到期时间（RFC 3339） |
| `needsUserConfirm` | bool | 安装时是否还需要用户亲自确认 Windows 警告（B-702、M2） |

#### 3.3.9 `DiagnosticsExportResult`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `fileName` | string | 导出文件名（不含目录） |
| `createdAt` | string | 生成时间（RFC 3339） |
| `bytes` | int | 文件字节数 |
| `truncated` | bool | 导出内容是否因 2 MiB 硬上限被截断（[09 §3.5](09-UI.md)） |
| `truncations` | `{group, bytes}[]` | 被截断的分组与各自**保留**的字节数；未截断时为空数组 |

**不含绝对路径**：路径会泄露用户名，且 [03 §6](03-DATA.md) 禁止路径进入诊断导出；打开目录用 `DiagnosticsOpenDir()`。分组与脱敏口径见 [09 §3.5](09-UI.md)；捕获分组（`capture`）包含 `proxyLost` 与 `proxyStats`（**只计数**，见 §3.3.6.1），其余脱敏规则不变。截断事实由后端**如实回报**——界面不得自行判断文件是否被截断，也不得读文件。

#### 3.3.10 `MediaHealth`

`MediaHealth()` 的返回（[09 §3.5](09-UI.md) 的「媒体工具」与「系统代理」两张卡片共用）。**不含任何路径**。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `ready` | bool | 四个工具**全部**就绪（与 `Health.mediaToolsReady` 同义） |
| `tools` | `MediaToolHealth[]` | 按固定顺序给出四项：名称、版本、是否就绪、版本新鲜度 `freshness`（**无 Path**） |
| `systemProxyEnabled` | bool | Windows 系统代理是否启用（现场读数，**不含地址与 PAC URL**） |
| `fetchProxyMode` | string | 本次取字节的代理路径：`system` / `direct`（[17 §4.3](17-VERIFICATION.md) 的 `proxy_mode`） |
| `fetchRedirectPolicy` | string | 本次取字节的重定向策略，当前只有 `same_registrable_domain` |

`systemProxyEnabled` 是**现场读数**；`fetchProxyMode` 与 `fetchRedirectPolicy` 是引擎**装配期的观测值**（客户端那时构造，之后不再重读）——用户中途改代理时两者会不同，界面按后端给的值显示，不自行推断。

`tools[].freshness`（2026-12-26 增补）：`{ageDays, stale, staleAfterDays}`。**缺失表示判断不了**——版本号里没有日期（FFmpeg 的 `8.1.2`、Deno 的 `2.8.1`）时后端给 `null`，界面既不写「新鲜」也不写「过期」。`stale = true` 只表示**可能**过期：它是提示，**不阻断任何下载**；阈值由后端给出（当前 90 天，本项目自定——yt-dlp 自身没有「版本过期」这个概念），界面不写死。判定逻辑在 `internal/media` 的 `FreshnessOf`。

#### 3.3.11 `SiteRuleView`

`SitesList()` 的元素（[09 §3.5](09-UI.md) 的「站点适配器」卡片）。**不含声明文件路径与主机清单本身**。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 适配器 id（等于它的目录名） |
| `name` | string | 界面展示名 |
| `updatedFor` | string \| null | 最后按真实页面核对的时间（`YYYY-MM`）；从未核对为 `null` |
| `isGeneric` | bool | 是否通用兜底声明 |
| `hostRuleCount` | int | `match.hosts` 的条数 |
| `reviewStatus` | string | `reviewed` / `unreviewed` / `maybe_stale`；阈值由后端按 [14](14-SITE-ADAPTERS.md) 判定，界面不另定 |

适配器集合未装配时 `SitesList()` **明确报错**，不返回空列表冒充「一个适配器都没有」。

---

## 4. IF-3 事件推送

前端**不轮询**——状态由事件驱动。

### 4.1 极简模型

**Go 是唯一权威状态，事件只负责通知「东西变了」。**

```text
状态变化 → 发事件 planChanged(id) → 前端重新 PlanGet(id)
```

| 事件 | 载荷 | 前端动作 |
| --- | --- | --- |
| `planChanged` | `{id}` | 重新 `PlanGet(id)` |
| `plansChanged` · `jobChanged` | `{}` / `{id}` | 重新 `PlansList()`（批量变化时用）/ 重新拉取任务列表 |
| `captureState` | `CaptureState` | 直接覆盖 |
| `captureCandidate` | `CaptureCandidateView` | 追加到候选列表 |
| `eagleStatus` | `EagleStatus` | 直接覆盖 |
| `settingsChanged` | `{}` | 重新 `SettingsGet()` |
| `appNotice` | `{level, code, message}` | 弹出提示 |
| `updateState` | `UpdateInfo` | 直接覆盖 |

### 4.2 进度例外

下载进度是高频变化，**不**走「通知 + 重查」（会产生大量往返）。

| 规则 | 说明 |
| --- | --- |
| 推送内容 | 每 **200 ms** 推送一次**完整** `PlanView` |
| 前端处理 | 直接覆盖本地该条记录 |
| 为什么不需要版本号 | 推送由同一 goroutine 串行发出，后到的必然更新 |
| 终态 | **立即**推送一次，不受 200 ms 节流限制 |

### 4.3 乱序防护

「通知 + 重查」唯一的风险是**同一个 id 的两次 `PlanGet` 并发返回乱序**。防护放在前端本地，不涉及后端：

```text
为每个 id 维护本地请求序号 → 发起 PlanGet 时 seq++ → 返回时若 seq < 最新序号则丢弃
```

这比后端维护实体版本号简单得多，完全够用。

### 4.4 启动与重连

前端启动、窗口重新聚焦或断线重连时，直接调用 `PlansList()` 对齐。**明确不做**：实体版本号、`plans:sync` 事件、后端版本比较、终态强制二次回查、事件重放与可靠性协议。
> **理由**：事件不是数据库。它只负责告诉 UI「东西变了」——权威状态永远在 Go 侧。

---

## 5. IF-4 捕获进程协议

传输是 [01 §2.2](01-ARCHITECTURE.md) 的 C3 管道；**本节是协议的唯一权威定义**——消息形状、事件载荷、错误码与上限都在这里，其他文档只引用。

### 5.1 启动

| 项 | 规定 |
| --- | --- |
| 启动者 | 主进程，仅在用户明确开始捕获时 |
| 参数 | `--capture-port`、`--cert-dir`、`--parent-pid` |
| 通信 · 就绪 | **stdin/stdout 行分隔 JSON**，stderr 仅日志；子进程输出 `{"event":"ready","data":{…}}` 后父进程才开始改代理 |
| 就绪超时 | 具体秒数见 §7 的 `I8`（本轮登记，**不在本节另造数值**；口径与 [01 §5.3](01-ARCHITECTURE.md) 的既有预算一致） |
| 失败 | 超时未就绪或 `ready` 之前任何失败 → 父进程终止子进程并中止，**不改代理**（[06 §7.2](06-WECHAT.md)） |

### 5.2 方法（父 → 子）

| 方法 | `params` | `result` |
| --- | --- | --- |
| `start` | `{"tlsHosts":[…],"bypassHosts":[…],"upstream":"<http://host:port 或空串>"}`——**主机清单来自适配器**（[14 §5.7](14-SITE-ADAPTERS.md)，A-102 禁止在捕获代码里写死域名），上游由主进程按 [06 §7.1](06-WECHAT.md) 解析并已在 spawn 前校验（[06 §7.5](06-WECHAT.md) 第 2 步）；端口、证书目录与父 PID 仍**只经 §5.1 的启动参数**，不进 `params` | `{"listenAddr":"127.0.0.1:<port>","certFingerprint":"<SHA-1 大写十六进制>"}`；随后另行输出 `ready` 事件 |
| `stop` | `{}` | `{"phase":"stopped"}`。只停监听、释放端口，**不碰系统代理**（[06 §7.5](06-WECHAT.md)） |
| `state` | `{}` | `state` 结果：`phase`（六个取值见 §3.3.6）、`candidateCount`、`observationCount`、`activeObjectId`（可空）、`lastError`（`code` + `message`，可为 `null`） |
| `set_upstream` | `{"upstream":"<http://host:port 或空串>"}` | `{}`。热替换上游，**只影响替换之后新建的连接**，已有连接不重连。仅由重新接管流程调用（[06 §7.6](06-WECHAT.md)）；子进程未运行 → `capture_bad_request`；形状非法（非 `http://host:port` 且非空串）→ `capture_upstream_unresolvable`，**两种情况都不改系统代理** |
| `shutdown` | `{}` | `{}`；优雅退出（等价于 `stop` 后结束进程） |

**父 → 子只有这五个方法**（`start` / `stop` / `state` / `set_upstream` / `shutdown`）。子 → 父的请求只有 `downloadRequest`（§5.7）；其余子 → 父消息都是不带 `id` 的单向事件（§5.3）。

子进程在收到 `start` 之前**不得监听、不得输出 `ready`**：主机清单与上游是监听行为的前提，缺失时按 `capture_bad_request` 失败（此时系统代理未被改动）。

### 5.3 事件（子 → 父）

| 事件 | `data` | 说明 |
| --- | --- | --- |
| `ready` | `{"listenAddr":"127.0.0.1:<port>","certFingerprint":"<SHA-1 大写十六进制>"}` | 就绪；父进程收到后才写系统代理 |
| `state` | 同 `state.result`（含 `proxyStats` 十项计数，见 §3.3.6.1） | 状态变化 |
| `candidate` | 候选对象：`objectId`、`title`、`author`、`authorId`、`durationMs`、`variants[]`（字段同 §3.3.7 的 Variant），外加**内存媒体信息**（媒体 URL、`decodeKey`、`encfilekey`、`token` 等） | 父进程**不得落盘**媒体信息（B-721、B-722）；对外视图见 §3.3.7 |
| `feed` | `{"objectId","version","bound":<bool>,"reason":"<active_confirmed\|stale_version\|unknown_candidate>"}` | 当前绑定上报；绑定证据与冲突规则见 [06 §5](06-WECHAT.md)。`reason` 是**闭集三值**：`active_confirmed`（已确认当前内容）· `stale_version`（版本过期，拒绝）· `unknown_candidate`（候选未知）；新增取值必须先改本节 |
| `diagnostic` | `{"reason":"<枚举>","count":<int>}` | 计数（无秘密）；`reason` 全集见下 |
| `fatal` | `{"code","message"}` | 不可恢复错误；随后进程退出。**就绪之后监听死亡**也走这里（码为 `capture_listen_failed`，此时**不可重试**） |

`diagnostic.reason` **全集固定**（沿用参考实现）：`internal_api_observed` · `original_issuer_ready` · `original_issuer_failed` · `original_page_session_ready` · `original_page_session_failed` · `original_refresh_ready` · `original_refresh_failed` · `current_video_ambiguous` · `missing_object_id`。新增取值必须先改本节。

`candidate` / `feed` / `diagnostic` 是**单向事件**：父进程不回执，子进程也不等父进程——它对 bridge 的 HTTP 应答由**本地登记表**立即给出（[06 §4.1](06-WECHAT.md)）。只有 `download` 需要往返（§5.7）。

### 5.4 生命周期

```text
父进程退出 → 子进程 stdin EOF → 自行退出并恢复代理
子进程崩溃 → 父进程 read 失败 → 父进程恢复代理
子进程挂死 → 父进程超时后强杀 → 父进程恢复代理
```

**代理设置与恢复的唯一协调者是主进程。**

| 时机 | 负责方 | 动作 |
| --- | --- | --- |
| 正常启动 | 主进程 | **spawn 之前**原子写 `proxy-restore.json`（快照 original）；收到 `ready` 后写入系统代理并记录 applied |
| 正常停止 | 主进程 | 收到 UI/托盘停止指令后先 `stop`（子进程只停监听并退出），再由主进程恢复代理并删除恢复文件 |
| 子进程崩溃 | 主进程 | read 失败即触发恢复 |
| **父进程消失** | **子进程（兜底）** | 检测 stdin EOF 后自行恢复代理，再退出 |

子进程兜底时读取与父进程**同一份** `proxy-restore.json`，沿用同样的值比对规则。恢复文件的删除由**最后一个持有者**执行：正常情况下是主进程；兜底情况下是子进程。

**兜底与主协调者的关系**：兜底只在主进程**已经不存在**（被强杀、崩溃）时发生，目的是不让用户断网；它复用主进程写下的同一份快照与归属规则，**不是第二套协调逻辑**。常规路径下子进程从不读写系统代理——`stop` / `shutdown` 也不例外。

### 5.5 错误码

协议错误码的**唯一登记处**（与 [05 §7](05-DOWNLOAD.md) 的下载错误码是两套，不得混用）；`ok:false` 的 `error.code` 与 `fatal` 事件的 `code` 都取本表。"可重试"指父进程可对同一 `id` 重发一次；**不可重试**码必须中止捕获并向用户呈现。

| 码 | 可重试 | 处置 |
| --- | --- | --- |
| `capture_cert_invalid` | 否 | 证书或私钥损坏、指纹不符；提示重新安装证书。此时**代理未改** |
| `capture_cert_install_failed` | 是 | 用户取消了 Windows 确认框或安装失败；保留原状并提示（B-702——**不得**绕过确认） |
| `capture_listen_failed` | 是 | 回环端口不可用；允许重试并回退临时端口（[06 §1](06-WECHAT.md)） |
| `capture_upstream_unresolvable` | 是 | 上游 PAC/WPAD 无法安全解析；**必须在写代理之前**失败（[06 §7.2](06-WECHAT.md)） |
| `capture_bad_request` | 是 | 请求不是合法单行 JSON、`method` 未知，或 `params` 不是对象（`set_upstream` 除外：它的入参不成形按 `capture_upstream_unresolvable` 处理，见 §5.2 与 [11 T-WX-22](11-ACCEPTANCE.md)） |
| `capture_session_mismatch` | 是 | bridge 上报的 `token` 与会话不符（防重放，[06 §4.1](06-WECHAT.md)） |
| `capture_payload_too_large` | 是 | 单行超过 1 MiB，或 bridge 请求体超过 256 KB |
| `capture_internal_error` | 是 | 未归类错误；`message` 不得含路径、URL 或秘密（G2、G3） |
| `capture_candidate_unavailable` | 否 | `downloadRequest` 指向的候选或档位不存在/已过期（会话已变、候选被淘汰）；提示重新进入视频号页面 |
| `capture_plan_rejected` | 否 | 主进程拒绝建计划：不是当前绑定内容、画质校验不通过或建计划失败；`message` 必须可直接展示且不含路径/URL/秘密 |
| `capture_download_timeout` | 是 | 子进程等 `downloadRequest` 回执超过 §5.7 的上限；bridge 侧按失败提示，可重试 |
| `capture_spawn_failed` | 否 | **主进程侧**：`liudi-capture.exe` 缺失、不可执行或启动即失败；提示重新安装。此时**代理未改**（spawn 发生在写代理之前，[06 §7.5](06-WECHAT.md)） |

### 5.6 消息格式与上限

| 项 | 规定 |
| --- | --- |
| 编码 | UTF-8，一行一条 JSON，行分隔；**不得跨行** |
| 单行上限 | **1 MiB**；超限即 `capture_payload_too_large`，**不截断、不拼接** |
| 请求（父 → 子） | `{"id":<int>,"method":"start\|stop\|state\|shutdown","params":{…}}` |
| 请求（子 → 父） | `{"id":<int>,"method":"downloadRequest","params":{…}}`（§5.7） |
| 响应 | `{"id":<int>,"ok":true,"result":{…}}` 或 `{"id":<int>,"ok":false,"error":{"code":"<稳定码>","message":"<中文，不含路径/URL/秘密>"}}` |
| 事件 | `{"event":"ready\|state\|candidate\|feed\|diagnostic\|fatal","data":{…}}`，**不带** `id` |
| 关联 | `id` 由**发起方**分配、单调递增，接收方原样回填；父 → 子与子 → 父是**两个互不干扰的 id 空间**；**无法解析出 `id` 时**（非法 JSON、单行超限）回 `0` |
| stderr | 只写日志，不参与协议，也不得写入秘密（[01 §9](01-ARCHITECTURE.md) N5） |

### 5.7 子 → 父的请求与回执（`download`）

bridge 的「下载」按钮要求**同步拿到计划**（[06 §4.1](06-WECHAT.md) 的应答契约），而建计划只能由主进程做，因此这是协议里**唯一的往返通道**。

| 方向 | 消息 | 说明 |
| --- | --- | --- |
| 子 → 父 | `{"id":<int>,"method":"downloadRequest","params":{"objectId":"<…>","variantId":"<…>"}}` | **只带两个 ID**：媒体地址、解密键与请求头一律不进协议（它们随 `candidate` 事件只驻内存，B-721、B-722） |
| 父 → 子 | `{"id":<int>,"ok":true,"result":{"planId":"<…>","status":"<…>","title":"<…>","delivery":"local\|eagle"}}` | `delivery` 按**实际**结果给：Eagle 不可用或导入失败即 `local`，不得先承诺 `eagle` |
| 父 → 子 | `{"id":<int>,"ok":false,"error":{"code":"<§5.5 的码>","message":"<中文>"}}` | 候选或档位不可用 → `capture_candidate_unavailable`；拒绝建计划 → `capture_plan_rejected` |

| 规则 | 规定 |
| --- | --- |
| 创建逻辑 | 与桌面候选页**同一条** `PlanCreateFromCandidate`（§3.2）：同一个 Service 方法、同一套校验，含 [06 §5](06-WECHAT.md) 的「只有当前内容可提交」 |
| 等待上限 | 子进程等回执 **10 s**；超时按 `capture_download_timeout` 给 bridge 失败应答（§7 `I9` 登记为待真机校核）。等待期间**持有** bridge 的 HTTP 请求，不得提前应答 |
| 并发 | 同一 `objectId` 同时只允许一个在途 `downloadRequest`；重复请求直接拒绝（回 `capture_candidate_unavailable`，与「候选不可用」同义，不再另设码），不得并发建两个计划 |
| 停止与崩溃 | 捕获停止、子进程退出或父进程管道断开时，在途请求一律按失败应答，不得悬挂 |
| 秘密 | 两个方向都**不得**出现 URL、Cookie、`decodeKey`、`token`、`encfilekey`、签名参数与绝对路径（G2、G3） |
| 回执取值 | 当前实现 `delivery` **恒为 `local`**：Eagle 导入发生在下载完成之后，回执发出时还没有导入结果，因此不得先承诺 `eagle` |

---

## 7. 待确认

| # | 项 | 何时确认 |
| --- | --- | --- |
| ~~I1~~ · ~~I2~~ | ~~每端点的请求/响应 schema~~ **已定**：阶段 2 端点的完整 schema 见 **§2.3.2**；其余端点按 §2.3 的「schema 落点」列在对应阶段回填；通用约定（响应外壳、时间、状态码）见 **§2.3.1**。**已回填的还有 §2.5（`/api/mode`）与 §2.6（`/api/sites`）**；`POST /api/plan` 的两套字段名见 §2.3.2 与 §3.3.3。~~`PlanView` / `JobView` / `SettingsView` 字段~~ **已定**：三者与 `Paged<T>`、`CreatePlanRequest` 见 **§3.3** | 已解决（阶段 2 开工前） |
| ~~I3~~ · ~~I4~~ · ~~I5~~ | ~~端口发现与备用端口的具体机制~~ **已定**：主端口 `47652`；被占用时回退临时端口；实际端口写入 `%LOCALAPPDATA%\LiudiDownloader\api-port.json`（内容含 `port` 与 `pid`，扩展按 `pid` 校验进程仍在再用）——权威定义见 [01 §2.1.1](01-ARCHITECTURE.md) 的 `S4`，本文不复制。~~健康接口的能力字段全集~~ **已定**：`service` / `version` / `apiProtocol` / `eagleAvailable` / `mediaToolsReady` 的判据见 **§2.3.2** 的 `GET /health` | 已解决（阶段 1 提前 / 阶段 2 开工前） |
| I7 | 预览资源的加载方式（路径还是流） | 阶段 6 |
| I8 | 捕获子进程 `ready` 的**就绪超时**（协议要求是具体秒数）。**建议 10 s**：与 [01 §5.3](01-ARCHITECTURE.md) 的「关闭/退出总预算 10 s」同量级，覆盖证书装载 + 回环监听 + 上游探测；超时即终止子进程且**不改代理**（§5.1）。**本轮未写死**——真机测一次启动耗时后取整登记 | 阶段 5 开工前 |
| I9 | 子进程等 `downloadRequest` 回执的上限（§5.7 暂取 **10 s**：建计划是本地操作，正常远小于 1 s）。真机测一次后取整登记 | 阶段 5 |
