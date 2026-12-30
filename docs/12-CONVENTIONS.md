# 12 · 工程约定

本文定义代码结构、命名、错误处理、日志、测试与提交规则。

## 1. 目录与包

### 1.1 职责

| 目录 | 职责 | 禁止 |
| --- | --- | --- |
| 仓库根 `main.go` / `app.go` | Wails 主程序入口，只做装配与依赖注入（**必须在仓库根**，理由见 [01 §3](01-ARCHITECTURE.md)） | 含业务逻辑 |
| `cmd/` | 其余可执行入口（当前只有 `liudi-capture`；Go 安装器已随 [17 K32](17-VERIFICATION.md) 移除），只做装配与依赖注入 | 含业务逻辑 |
| `internal/` | 私有实现 | 被工作区外导入 |
| `frontend/` | Web 前端 | 直接访问文件系统/进程/注册表 |
| `extension/` | 浏览器扩展 | 引入构建步骤 |
| `build/` | 构建脚本 | 含运行时代码 |
| `adapters/` | 站点适配器声明与站点文档（唯一事实源） | 写公共发现逻辑（[14](14-SITE-ADAPTERS.md)） |
| `design/` | 界面设计稿与设计稿自检（**不参与构建**） | 被 `frontend/` 引用为运行时资源 |

`design/_check.mjs` 是**设计稿自检脚本**，职责与限制见 [09 §4.2](09-UI.md)，此处不重复；它是防止「文档与设计稿各写一套值」的机械手段（设计原则 3），改了设计稿或 09 §4 之后都要跑一次。该脚本在阶段 1 用真实前端工程重建设计系统后即可退役，届时职责由 §10 `Z3` 的契约校验脚本承接。

> **`frontend/` 会污染 Go 的包遍历（实测）**：`frontend/` 是 npm 项目，但 `node_modules` 里夹带第三方 Go 源码——`go list ./...` 实测出现 `frontend/node_modules/flatted/golang/pkg/flatted`，裸 `go vet ./...` / `go test ./...` 会下探编译它们，其中任何一个不能编译，全仓门禁就会**以与本项目无关的理由**失败。**不要**用嵌套 `go.mod` 隔离：`//go:embed` **不允许跨模块**嵌入，`main.go` 的 `//go:embed all:frontend/dist` 会直接编译失败（实测 `cannot embed directory frontend/dist: in different module`）；把前端产物移出 `frontend/` 属于架构改动（[01](01-ARCHITECTURE.md)）。所以 Go 命令范围**显式给出**：`build/check-go.ps1` 用 `git ls-files '*.go'` 反推本项目包目录——以「仓库跟踪的文件」为准，天然排除 `node_modules` 与忽略项，且新增顶层包不需要改脚本；手工跑测试用 `go test ./ ./internal/...`，不要裸 `./...`。干净克隆里还要**先构建前端**才能跑任何 Go 命令：`main.go` 的 `//go:embed all:frontend/dist` 要求该目录存在（缺它实测报 `pattern all:frontend/dist: no matching files found`；前端产物不入库，`.gitignore` 排除了 `dist/`），`wails build` 会自己先做这一步，`build/check-go.ps1` 对该前置做了显式检查并按「未执行」处理。
>
> **含中文的 `.ps1` 必须存为 UTF-8 with BOM**：Windows PowerShell 5.1 会把无 BOM 的脚本按系统 ANSI 代码页解码，中文注释与字符串变乱码后**可能连引号配对都错**（实测 `build/check-go.ps1` 无 BOM 时报 `MissingEndCurlyBrace` 无法解析）。纯 ASCII 脚本（如 [`tools/Check-ContractCoverage.ps1`](../tools/Check-ContractCoverage.ps1)）不受影响，故两种写法均可，但**要么全 ASCII，要么带 BOM**。
>
### 1.2 包划分

见 [01 §3](01-ARCHITECTURE.md)。包名必须与职责一一对应，**禁止**出现 `utils`、`common`、`helpers` 这类无边界包。

### 1.3 依赖方向

依赖方向：`cmd → internal/*`；`internal/* → internal/platform`；任意 →（尽量少的外部依赖）。**禁止**循环依赖。

## 2. 命名

| 对象 | 约定 | 示例 |
| --- | --- | --- |
| 包 | 小写单词，无下划线 | `capture`, `media`, `store` |
| 文件 | 小写下划线，按职责 | `plan_state.go`, `proxy_restore.go` |
| 导出标识符 | PascalCase | `PlanCoordinator` |
| 非导出标识符 | camelCase | `resolveTool` |
| 接口 | 名词或 `-er` 后缀 | `RestoreStore`, `ToolResolver` |
| 常量 | PascalCase | `MaxPackageBytes` |
| 错误变量 | `err` 前缀 | `errPlanNotRetryable` |
| 测试 | `Test<被测>_<场景>` | `TestPlanStop_DoesNotOverwriteCanceled` |
| 前端组件 | PascalCase 文件（`.tsx`） | `PlanList` |

**契约标注**：只在实现**关键外部行为**（文件删除、代理恢复、秘密边界）的函数上标注契约编号，例如 `// B-402`。**不做机器扫描，不要求全覆盖。**

## 3. 错误处理

### 3.1 错误码

错误码是**稳定枚举**，一经发布不得改变语义；清单见 [05 §7](05-DOWNLOAD.md)、[08 §9](08-EAGLE-IDM.md)；**绑定层（本机绑定 / Service）错误码见 §3.4**；面向用户的错误必须映射为**可安全展示的中文消息**。

### 3.2 分类与处理

| 类别 | 处理 |
| --- | --- |
| 输入错误 | 返回明确错误码，不重试 |
| 可重试错误 | 有界退避重试 |
| 环境错误 | 降级或等待，不终止进程 |
| 编程错误 | 记录并 panic（仅限启动期） |

### 3.3 禁止

| # | 禁止 |
| --- | --- |
| E1 | 吞掉错误 |
| E2 | 把原始错误或堆栈展示给用户 |
| E3 | 在错误消息中包含路径、URL 或秘密 |
| E4 | 无超时的网络、进程或数据库调用 |
| E5 | 用错误信息做流程控制 |

### 3.4 绑定层错误码

绑定层（本机 Wails 绑定 / Service 层）另有少量**不参与下载路径**的错误码，登记在本节与 [04 §3.2](04-INTERFACES.md)；它们**不进** [05 §7](05-DOWNLOAD.md) 的下载错误码表——那张表只描述计划与任务状态机上的错误。

| 错误码 | 类别（§3.2） | 触发 | 可重试 | 面向用户的消息要求 |
| --- | --- | --- | --- | --- |
| `diagnostics_export_failed` | 环境错误 | 导出目录不可写、序列化失败、写入或 rename 失败 | **不可重试**（用户修好目录后手动再点一次） | 固定文案「导出失败，请确认导出目录可写后重试」；**不含路径、URL 或秘密**（E3）；不附带原始错误 |

- E2（不展示原始错误与堆栈）与 E3（消息不含路径、URL、秘密）对本表全部错误码**同样生效**；E1（吞掉错误）要求它必须记一条 `Error` 级日志并带上 `code` 字段。
- 新增绑定层错误码时必须**同时**更新本节与 [04 §3.2](04-INTERFACES.md)，不得只改一处（§7 的「接口变更」与「契约变更」两条同时成立）。

## 4. 日志

### 4.1 结构化日志

使用标准库 `log/slog`，字段固定：

| 字段 | 说明 |
| --- | --- |
| `level` | 级别 |
| `time` | 时间戳 |
| `component` | 子系统（`media`、`capture`、`api`…） |
| `event` | 事件名 |
| `code` | 错误码（若适用） |
| 上下文 | 任务 ID、计划 ID 等**非敏感**标识 |

### 4.2 级别

| 级别 | 用途 |
| --- | --- |
| `Debug` | 开发诊断，默认关闭 |
| `Info` | 生命周期事件（启动、捕获启停、任务完成） |
| `Warn` | 可恢复异常、降级 |
| `Error` | 操作失败 |

### 4.3 禁止记录

**日志中不得出现任何秘密**（Cookie、`Authorization`、完整签名 URL、`decode_key`、解密键）。路径可以出现在**本地日志**中便于排错，但**不得出现在诊断导出**与用户可见错误消息中。

**开发者调试采集是唯一例外**（[04 §2.7](04-INTERFACES.md)）：用户在扩展设置页**显式开启**调试模式后，`debug/capture-*.jsonl` 会记录完整 URL（含签名 query）、完整请求头/响应头值（Cookie、`Authorization`、Referer、Origin、UA、Range、Set-Cookie、ETag 等）、`document.cookie`、localStorage / sessionStorage、页面 HTML 与 video 全字段——这是为了复现「为什么页面没有候选」「为什么这次下载失败」而刻意保留的完整值，半脱敏的快照无法定位签名、Cookie 或请求头相关的问题。但该文件因此是**敏感文件**：只允许本地排障使用，不要分享、不要提交仓库、不要贴到 issue/聊天，排障结束后可删除整个 `debug/` 目录；"仅开关开启时采集""快照不写 `chrome.storage`""Service Worker 休眠丢内存环"三条边界不变。除该显式开关下的例外，日志与其他诊断导出仍遵守上述禁止记录规则。

**调试采集原始文件不进诊断导出。** `debug/capture-*.jsonl` 记录的是完整值（Cookie / 签名 URL / 请求头），只用于本地排障；诊断导出对调试采集目录**只报文件数、字节与最新文件名**（[09 §3.5](09-UI.md)），**不得**把文件内容搬进导出，也**不得**把导出做成 ZIP 顺手打包整个 `debug/`（[ADR-006](adr/ADR-006-diagnostics-export.md)）。

### 4.4 性能记录

关键操作记录耗时，默认阈值 **50 ms**，超阈值记一条结构化事件。

### 4.5 轮转与保留量

**本节是日志保留量的唯一定义处**（§10 `Z4` 只引用，不重复）：

| 项 | 值 | 说明 |
| --- | --- | --- |
| 单个文件上限 | **10 MB** | 达到即轮转；**只按大小触发** |
| 保留的轮转文件数 | **5** | 当前活动文件**之外**最多 5 个历史文件，故磁盘占用上限约 **60 MB** |
| 按天 / 按龄清理 | **不设** | 不额外按天数清理——有界性由大小轮转保证，不引入会随时间漂移的规则 |

落点：`internal/logging/logging.go` 的 `maxSizeMB = 10` / `maxBackups = 5`，且**不设** `MaxAge`（即不按龄删除）；日志目录见 [01 §8](01-ARCHITECTURE.md) 的 `logs\`。

### 4.6 诊断导出脱敏规则

本节是**诊断导出**的脱敏规则权威位置（界面与内容清单见 [09 §3.5](09-UI.md)）：只规定「什么绝对不能进去、如何替换、体积上限」，字段清单不在此重复。

**4.6.1 绝对禁止进导出**

| 禁止项 | 依据 |
| --- | --- |
| Cookie、`Set-Cookie`、`Authorization`、页面凭据 | [03 §6](03-DATA.md)、B-303、B-722 |
| 完整签名 URL 及其 `sign` / `token` / `encfilekey` / `hy` / `idx` / `basedata` query | [03 §6](03-DATA.md)、B-722 |
| 媒体地址本身（含 CDN 主机名与路径） | B-722 |
| 视频号 `decode_key`、解密键、TLS 会话密钥 | [03 §6](03-DATA.md)、B-722 |
| `source_url`（计划表字段） | [03 §6](03-DATA.md) |
| 任何绝对路径（数据 / 下载 / 安装 / 日志 / 调试 / 导出目录） | [03 §6](03-DATA.md)、§4.3 |
| `debug/capture-*.jsonl` 原始内容 | §4.3（调试采集是**日志**的例外，不是诊断导出的例外） |
| 代理地址、PAC URL、代理认证信息 | [03 §6](03-DATA.md)、§4.3 |
| 原始错误对象、堆栈、含路径的 `errorMessage` 原样转发 | §3.3 的 E2、E3 |

**允许进入导出的捕获代理事实**：`proxyLost`（布尔）与 `proxyStats`（十项整数计数，语义见 [04 §3.3.6.1](04-INTERFACES.md)）——**只有计数**，不含主机名、端口、地址、URL、路径、PAC 与秘密。它是替代「透传子进程 stderr」的可观测性出口：stderr 仍只写日志（§4.3 的 E3 不变），代理层事实只经 `state` 的计数进入导出。

**4.6.2 路径占位替换**

导出中的任何路径片段一律替换为占位符，六种取值固定：`<数据目录>`、`<下载目录>`、`<安装目录>`、`<日志目录>`、`<调试目录>`、`<导出目录>`。匹配按**目录前缀**做且**长前缀优先**（避免 `<数据目录>` 吞掉 `<调试目录>`），替换后不得遗留路径分隔符残片。

**4.6.3 日志尾部过滤**

- 范围：当前 `liudi.log` 尾部 **500** 行 + 最近 **1** 个备份尾部 **500** 行。
- 顺序：① 命中敏感键（复用 `internal/logging` 的 `sensitiveKeys` **同一份清单**，不另写一份；当前清单为 `cookie` / `authorization` / `decode_key` / `decrypt` / `token` / `secret` / `password` / `credential`）→ 整行写成 `[已过滤]`；② 剥离 URL 的 query，并命中媒体域名的行整行过滤（该清单**刻意不含** `url`，签名 URL 必须靠这一步，不能指望 ①）；③ 路径占位替换。
- 行号必须保留（`[已过滤]` 行也占一行），否则无法与用户提供的截图对齐。
- 日志中原本由 `redact` 写入的 `[已隐藏]` 值保持原样，不二次处理。

**4.6.4 体积上限**

硬上限 **2 MiB（2097152 字节）**。超限时按 [09 §3.5](09-UI.md) 的分组顺序截断，写 `truncated: true` 与 `truncations[]`（组名 + 保留字节数）；截断必须落在**结构边界**（数组元素或字段值）上，产物仍须是合法 JSON。

**4.6.5 实现约束：专用投影结构**

- **必须**定义专用投影结构（`diagnostics.Export` 及其子结构）逐字段挑选后序列化。
- **禁止**直接序列化 `PlanView`（含 `sourceUrl`）、`media.Toolset`（含绝对路径）、调试采集条目、原始 `error` 值——「先整体序列化再字符串替换」的写法一律不接受，因为它无法证明没有漏项（§9 的 C11）。
- 单飞：同一时刻只允许一次导出，重复调用复用进行中的结果；先写 `.tmp` 再 rename，失败清理 `.tmp`（错误码见 §3.4）。
- 扩展侧诊断字段**不进导出**：桌面端没有该通道（[09 §3.5](09-UI.md)）。

## 5. 测试

### 5.1 层次

| 层 | 位置 | 内容 |
| --- | --- | --- |
| 单元 | 与实现同包 | 纯函数、状态机、规则判定 |
| 契约 | `internal/<pkg>/*_test.go` | 每条 B 契约的对应测试 |
| 集成 | `tests/` | 跨组件、真实文件系统与数据库 |
| 矩阵 | `tests/` 脚本 | [11 §2](11-ACCEPTANCE.md) 的回归矩阵 |

### 5.2 要求

| # | 要求 |
| --- | --- |
| T1 | 测试命名可追溯到契约编号或测试 ID |
| T2 | 使用临时目录，不污染用户目录 |
| T3 | 网络测试使用本地假服务，不依赖外网 |
| T4 | 时间相关逻辑可注入时钟 |
| T5 | 视频号解密必须有公共领域测试向量 |
| T6 | 数据库测试覆盖结构初始化与约束 |
| T7 | 新增绑定方法必须带来对应用例（如 2026-12-13 的 `CaptureReacquire`），且错误码一律取 [04 §5.5](04-INTERFACES.md) 已登记值，测试中不得另造码 |

### 5.3 禁止

**禁止**：测试之间共享可变全局状态；依赖执行顺序；跳过失败测试而不记录原因。

## 6. 提交与门禁

### 6.1 提交信息

格式：`<类型>(<范围>): <描述>`

| 类型 | 用途 |
| --- | --- |
| `feat` | 新能力 |
| `fix` | 修复 |
| `docs` | 文档 |
| `refactor` | 重构（行为不变） |
| `test` | 测试 |
| `build` | 构建与依赖 |
| `chore` | 杂项 |

### 6.2 提交前必须通过

| # | 门禁 |
| --- | --- |
| 1 | 格式化与静态检查 |
| 2 | 全部单元与契约测试 |
| 3 | 扩展 JS 语法检查 + 两份清单 JSON 解析 |
| 4 | 前端类型检查与构建 |
| 5 | 文档同步检查（见 §7） |
| 6 | 站点适配器构建产物与 `adapters/` 一致 |

### 6.3 生成物

以下文件由构建生成，**禁止手工编辑**——改了也会被下次构建覆盖：

| 生成物 | 来源 | 说明 |
| --- | --- | --- |
| `extension/site-adapters.json` | `adapters/` | 扩展所需的适配器字段副本（[14 §4](14-SITE-ADAPTERS.md)）；**生成步骤与时机**见 [14 §4.1](14-SITE-ADAPTERS.md) |

生成物**必须**带 `"generated": true` 与来源标记，便于识别误改。

## 7. 文档同步

**规则**：**行为或架构边界**变更必须同步文档。普通实现细节、内部重构、缺陷修复**不需要**。文档与实现冲突时，先改文档再改代码。

| 变更类型 | 必须同步 |
| --- | --- |
| 新增/变更契约 | [02](02-BEHAVIOR.md) + [11](11-ACCEPTANCE.md) 矩阵 |
| 结构变更 | [03](03-DATA.md) |
| 接口变更 | [04](04-INTERFACES.md) |
| 界面变更 | [09](09-UI.md) |
| 发行流程变更 | [10](10-DISTRIBUTION.md) |
| 架构决策变更 | **新增 ADR**，不修改已接受的 ADR |
| 适配器变更 | [14](14-SITE-ADAPTERS.md) + `adapters/<id>/README.md` |

## 8. 版本与依赖

### 8.1 版本

| 项 | 规定 |
| --- | --- |
| 当前版本 | `2.0.0` |
| 版本位置 | Go 常量（`internal/app/version.go` 的 `Version`）、前端清单（`frontend/package.json`）、扩展清单（`extension/manifest.json`——**第一版只有 Chromium 一份**，见 [07 §10](07-EXTENSION.md) 的 `E3`）、Wails 项目配置（`wails.json` 的 `info.productVersion`） |
| 安装器资源 | **不是独立版本源**：Inno 安装包的 `AppVersion` / `VersionInfoVersion` 由 `tools/Build-Installer.ps1` 以 `-DAppVersion=<版本>` 注入，取值自 Go 常量（`internal/app/version.go`）；脚本同时强制校验 Go 常量、`wails.json`、`frontend/package.json` 三处一致 |
| 一致性 | 提交前用 [`tools/Check-BrandVersion.ps1`](../tools/Check-BrandVersion.ps1) 机械校验上述**四处**一致（门禁 `T-BRAND-03`）。脚本只读，退出码 `0`/`1`/`2`（`2` = 有源读不到，**不得视为通过**） |

### 8.2 依赖

| 项 | 规定 |
| --- | --- |
| 允许 | 第三方依赖 |
| 要求 | 每个依赖必须有明确用途与许可证 |
| 锁定 | `go.mod` + `go.sum`（校验和）与 `package-lock.json` |
| 工具链 | Go 版本在 `go.mod` 的 `toolchain` 指令中声明 |
| 审查 | 新增依赖必须在提交信息中说明理由 |
| 禁止 | 引入与既有能力重复的大型框架 |
| 已登记的直接依赖 | `git.sr.ht/~jackmordaunt/go-toast/v2 v2.0.3`——**用途**：Windows 原生 toast 系统通知（B-810 ~ B-812，实现见 [09 §3.6](09-UI.md)）；**许可证**：**Unlicense OR MIT** 双许可（Copyright (c) 2023 Jack Mordaunt）；2026-12-10 由 indirect（Wails 带入）**提为直接依赖**，本轮**未新增任何其它第三方库**（登记见 [15 §4.3](15-UPSTREAM.md)） |

> `go.sum` 只记录校验和，**不是**依赖选择清单；依赖版本与工具链版本以 `go.mod` 为准。
>
### 8.3 外部工具版本

FFmpeg、FFprobe、yt-dlp、Deno 固定版本并记录校验和（[10 §5.4](10-DISTRIBUTION.md)）。

## 9. 禁止事项

| # | 禁止 |
| --- | --- |
| C1 | 无主的 goroutine / 未管理的异步任务 |
| C2 | 无超时的跨边界调用 |
| C3 | 无界队列或缓存 |
| C4 | 在日志、错误、事件中泄露秘密 |
| C5 | 未持有恢复凭据时改写系统代理 |
| C6 | 删除或修改归属不明的文件 |
| C7 | 绕过行为契约的任何条目 |
| C8 | 在 `frontend/` 直接操作文件系统、进程或注册表 |
| C9 | 引入构建步骤到浏览器扩展 |
| C10 | 修改旧项目 `E:\Users\MSI\Desktop\codex_download` |
| C11 | 诊断导出直接序列化内部结构（`PlanView` / `media.Toolset` / 原始错误）或写入路径、URL、秘密（规则见 §4.6） |

## 10. 待确认

| # | 项 | 何时确认 |
| --- | --- | --- |
| ~~Z1~~ | ~~静态分析与格式化的具体工具链~~ **已定**：格式化 `gofmt`（标准库、无配置）；静态检查 `go vet` + **`golangci-lint`**（启用 `errcheck` / `govet` / `ineffassign` / `staticcheck` / `unused`）。落点 `build/check-go.ps1`，由 §6.2 门禁第 1 项调用。**不引入** `gosec`（本项目的对手是自己出的 bug，见 [ADR-003](adr/ADR-003-simplified-security.md)），也不用全量 linter 集（噪声大） | 已解决 |
| ~~Z2~~ | ~~前端类型检查与测试框架~~ **已定**：类型检查 `tsc --noEmit`（`strict`）；lint 用 ESLint（`typescript-eslint` + `eslint-plugin-react-hooks` 的 `recommended-latest`，[16 §5.1 C3](16-FRONTEND.md) 要求）；格式化 Prettier（含 `prettier-plugin-tailwindcss`）；测试 **Vitest** + `@testing-library/react` + `jsdom`。落点 `frontend/package.json` 的 `check` / `test` 脚本，由 §6.2 门禁第 4 项调用 | 已解决 |
| Z3 | **契约编号引用有效性**的校验脚本：扫描 `docs/` 中出现的 `B-xxx` / `P-1xx` / `A-1xx` 与源码中的 `// B-xxx` 标注，报告指向不存在编号的引用、以及 02/07/14 中定义但从未被 11 覆盖的编号。**它只查引用有效性，不要求每条契约都被标注**（与 §2 的契约标注规则一致）。**主体已落地**：`tools/Check-ContractCoverage.ps1` 已覆盖"定义 → 11 覆盖"与 `B-101/102` 式分组展开（`RESULT: OK`：**B 123 · P 10 · A 22**，2026-10-16 复跑值；落地当时是 B 120 · P 10 · A 17）。**阶段 1 收尾两项**：① `docs/` 中出现的编号必须存在于对应定义文档（反向检查）；② [11 §2](11-ACCEPTANCE.md) 每行必须带「类型」列——缺口实例：`T-UI-08` 曾缺列，使 117 项里只有 116 项带类型（`98+17+1≠117`）。源码 `// B-xxx` 扫描待源码出现后启用 | 部分已解决（阶段 1 收尾） |
| ~~Z4~~ | ~~日志保留量的最终值~~ **已定**：单个文件 **10 MB**、保留 **5 个**轮转文件（总量上限约 **60 MB**）、**不额外按天清理**。**定义在 §4.5**，本行只引用、不重复第二份。依据：① 这三个值 §4.5 早已写入（"10 MB × 5 个文件"），本次只是从"默认"确认为**最终值**，取值不变；② 实现现状 `log/slog` + `lumberjack`（[`internal/logging/logging.go`](../internal/logging/logging.go) 的 `maxSizeMB = 10` / `maxBackups = 5` / 未设 `MaxAge`）与之一致，**不需要改实现**；③ 不按天清理的理由：§4.5 规定的是按**大小**轮转，全篇没有按时间的日志规则，而 [03 §2.4](03-DATA.md) 的 `cache_retention_days` 作用域是**缓存目录**（`临时`/`预览` 的归属见 [05 §11](05-DOWNLOAD.md)），不覆盖 [01 §8](01-ARCHITECTURE.md) 的 `logs\`；④ 6 个文件的硬上界已满足"避免无限增长"，再叠加按天清理只会让排错可用的历史长度不确定 | 已解决 |
