# 留底下载器 2.0 · 重写工作区

Windows 本机媒体下载与归档工具。**无登录、无账号、无配对，安装即可用。**

- **仓库**：<https://github.com/Ly233ly/download_video_new>（分支 `main`）
- **旧项目**（只读，永不修改）：`E:\Users\MSI\Desktop\codex_download`

## 用户需求（不可违背）

用户逐条明确提出的要求，**任何时候都不得违反**。括号内是规范落点。

| # | 要求 | 落点 |
| --- | --- | --- |
| 1 | **无登录、无账号、无配对**——下载安装就能用 | 02 B-105 · ADR-003 |
| 2 | **不做手动粘贴 URL 下载**（明确否决） | — |
| 3 | **下载完成后托盘气泡提示** | 02 B-810~813 · 09 §3.6（实现口径为 Windows 原生 toast 通知，不是托盘气泡） |
| 4 | **界面必须好看**——旧版是 Tkinter 手绘 Canvas 控件 | 09 · `design/mockup.html` |
| 5 | **数据全新重写，不做迁移** | 03 · ADR-004 |
| 6 | **验证要有，但别太复杂** | 03 §4 · ADR-003 |
| 7 | **一切优先功能** | 设计原则 1 |
| 8 | **开发只在 `E:\AIWork\DSH\download_refactor`**（旧文档写的 `E:\DSH\download_refactor` 是迁移前路径，本机只剩空壳） | — |
| 9 | **旧源码只读** | 规则 3 |
| 10 | **要效率和准确性** | 11 · 13 |
| 11 | **浏览器下载模式开关，默认关闭**（原始原因：当时 YouTube 同样的链接下载不了；2026-12-26 起 YouTube 公开视频桌面端已可下载，该开关保留为「只认浏览器会话」场景的退路，登录会话下载 M10 仍未修复） | 02 B-220~226 · 04 §2.5 · 05 §4.4 |
| 12 | **扩展列表必须重点优化**（旧版列表非常卡） | 07 P-101~P-110 · 11 T-EXT-15~19 |
| 13 | **特定抓取方法要规范化**（文件命名好、文档记录好、放到特定地方） | 14 · `adapters/` |
| 14 | **先出文档再开发** | 13 §3.1 |

**用户对产品的定位**：「我们这个软件是没有登录系统的，下载安装就能用，不要搞的太复杂，一切优先功能。」

**视觉方向**（2026-09-27 确认）：**浅色主调 + 白卡片 + 单一蓝色强调色**（`#2f6df6`）。「macOS 原生取向」方案已否决，详见 [09 §4](docs/09-UI.md)。

---

## 设计原则

三条原则是全部取舍的依据，任何冲突按此裁决。

### 1. 功能优先

不为假想场景增加复杂度。每引入一个机制，必须回答：**它解决了用户实际遇到的什么问题？** 答不上来就不做。

### 2. 防自己出错，不防攻击

对手不是攻击者，是**程序自己的 bug**。

| 要做 | 不做 |
| --- | --- |
| 不误删用户文件 | 防同机恶意进程 |
| 崩溃后不断网 | 防伪造 Origin 头 |
| 不损坏数据库 | 防时序攻击 |
| 不静默降级画质 | 防侧信道 |
| 路径穿越 / 命令注入（这是 bug） | 配对认证、令牌轮换 |

保留的校验都是**输入合法性校验**，不是身份与权限体系。

### 3. 一处事实，一处定义

同一个值、同一条规则、同一个配置，只允许有一个权威定义位置。其余地方引用它。

---

## 架构总览

```text
┌─ 留底下载器.exe ──────────────────────────────────┐
│  UI (WebView2)  ←Wails 绑定/事件→  Go 后端         │
│  Go 后端：下载引擎 · 本地 API · SQLite · 日志       │
│  捕获守护：按需启动子进程，持有代理恢复责任          │
└───────┬───────────────────────────┬───────────────┘
        │ 管道 JSON-RPC              │ 回环 HTTP
        ▼                            ▼
┌────────────────────┐      ┌──────────────────┐
│ liudi-capture.exe  │      │  浏览器扩展       │
│ MITM 代理（按需）   │      │  (纯 JS, MV3)    │
│ 页面 bridge 注入    │      └──────────────────┘
└────────────────────┘
        ▲ 代理拦截 /__liudi/report
   [微信内嵌页面 bridge]
```

### 通信方式（全部简单）

| 通道 | 方式 | 认证 |
| --- | --- | --- |
| UI ↔ Go | Wails 绑定 + 事件推送 | 同进程，无需认证 |
| 扩展 ↔ Go | 回环 HTTP | **仅 Origin 白名单** |
| Go ↔ 捕获子进程 | **管道 JSON-RPC**（stdin/stdout） | 父子关系即身份 |
| 网页 bridge → 捕获 | 代理拦截 `/__liudi/report` | 无端口、无令牌 |

**没有**：端口令牌、配对码、bootstrap 秘密、令牌恢复流程、租约归属判定。

### 关键机制

| 机制 | 做法 |
| --- | --- |
| 崩溃不断网 | 启动**第一件事**检查代理残留并恢复；子进程崩溃由父进程立即恢复 |
| 界面不卡 | 前端**不轮询**，全部状态由事件推送 |
| 不删用户文件 | 只删程序写入「已完成」目录且记录匹配的文件 |
| 画质不降级 | FFprobe 实测校验，失败即报错而非交付低清 |
| 链接拿不到时有退路 | **浏览器下载模式**（扩展弹窗开关，默认关闭）：用浏览器自身会话取字节，流式中转给桌面端后照常合并校验落盘 |

---

## 目录结构

```text
download_refactor/
├── main.go / app.go / wails.json    Wails 主包（必须在仓库根）
├── internal/                        Go 业务代码（16 包）
│   ├── service/                     唯一业务入口（计划 / 设置 / 上传 / 事件）
│   ├── media/                       下载引擎（直链 / 清单 / 双轨 / 页面 / 浏览器中转 / 合并 / 校验）
│   ├── api/                         回环 HTTP API（127.0.0.1:47652，Origin 白名单）
│   ├── adapter/                     声明式站点适配器加载与校验
│   ├── store/                       SQLite（modernc，纯 Go）
│   └── platform/ proxy/ logging/ app/ ui/ debug/ capture/ cert/ diagnostics/ eagle/ wechat/
├── frontend/                        React 19 前端（Vite + Tailwind）；dist/ 被 embed 进 exe
├── extension/                       MV3 浏览器扩展（源码即产物，无构建步骤）
│   ├── js/page-hook.js              MAIN world 页面钩子（站点 pageData.hooks 驱动）
│   └── site-adapters.json           由 adapters/*/adapter.json 生成（勿手改）
├── adapters/                        站点声明（behance / bilibili / ccv / douyin / generic / instagram / vimeo / wechat-channels / xinpianchang）
├── tools/                           门禁脚本（Check-All / Check-Docs / Check-ContractCoverage / Check-BrandVersion）+ verify/
├── build/                           构建脚本与 Wails 平台资源（build-capture.ps1 / check-go.ps1 / gen-site-adapters.ps1 / windows/ / darwin/）；产物 bin/ 不入库
├── cmd/                            liudi-capture/ 捕获子进程入口（唯一子进程）
├── installer/                      Inno Setup 安装脚本（setup.iss + ChineseSimplified.isl）
├── licenses/                       第三方许可证文本（GPL-3.0 / FFmpeg / yt-dlp / Deno）
├── dist/                           分发与验证产物（release/ · verify-installer/ · verify-shots/ · 使用说明.txt）；当前整目录不入库
├── .tmp/                           本地临时目录（当前为空，不入库）
├── tests/js/                        扩展 34 个 CommonJS 测试（不依赖 npm）
├── media-tools/                     FFmpeg / FFprobe / yt-dlp / Deno（不入库，随安装包分发）
├── design/                          界面设计稿（不参与构建）
├── docs/                            规范 01–18 + adr/ + baseline.md / handover.md
├── .dsh/skills/liudi-verification/  项目级 skill（验证协议 / 站点攻克 / 门禁 / 坑清单）
└── CONTEXT.md / AGENTS.md / README.md / LICENSE / go.mod / go.sum
```

| 目录 | 职责 | 不该放什么 |
| --- | --- | --- |
| `internal/` | Go 业务代码，按职责分包 | 生成物、临时脚本 |
| `frontend/` | 前端工程（构建产物 `dist/` 被 embed） | 手改 `dist/` |
| `extension/` | MV3 扩展源码（`site-adapters.json` 是生成物） | 手改生成物、站点硬编码 |
| `adapters/` | 站点声明（唯一事实源，见 [14](docs/14-SITE-ADAPTERS.md)） | 站点专用逻辑 |
| `tools/` | 门禁脚本与验证协议 | 一次性排查脚本（放 `%TEMP%`） |
| `tests/js/` | 扩展测试（CommonJS，node 直跑） | 产品代码 |
| `media-tools/` | 外部二进制（不入库、随安装包分发） | 源码 |
| `docs/` | 规范（编号）、ADR、交接/基线 | 过程报告（见 `AGENTS.md` §5） |
| `build/` | 构建脚本与 Wails 平台资源（`windows/` `darwin/`）；产物 `bin/` 不入库 | 运行时代码 |
| `cmd/` | 捕获子进程入口（`liudi-capture/`，只做装配） | 业务逻辑 |
| `installer/` | Inno Setup 安装脚本（`setup.iss`、`ChineseSimplified.isl`） | 运行时代码 |
| `licenses/` | 第三方许可证文本（随发行包分发） | 源码 |
| `design/` | 界面设计稿与自检脚本（不参与构建） | 运行时资源 |
| `dist/` | 分发与验证产物；**当前整目录不入库**（`.gitignore` 的 `dist/` 未锚定，见 [17 K69](docs/17-VERIFICATION.md)） | 需要入库的说明文档 |
| `.tmp/` | 本地临时目录（当前为空） | 需要保留的东西 |

---

## 文档索引

**新对话窗口请先读 [`CONTEXT.md`](CONTEXT.md)**——它给出"现在在哪、下一步做什么、什么绝对不能碰"，并指向下面的规范。

| # | 文档 | 内容 |
| --- | --- | --- |
| 01 | [架构规格](docs/01-ARCHITECTURE.md) | 进程、通信、目录、并发、启动关闭时序 |
| 02 | [行为契约](docs/02-BEHAVIOR.md) | 必须成立的核心行为（精简清单） |
| 03 | [数据规格](docs/03-DATA.md) | 新库 v1、5 张表、输入校验 |
| 04 | [接口规格](docs/04-INTERFACES.md) | 扩展 API、前端绑定、事件、进程协议 |
| 05 | [下载引擎](docs/05-DOWNLOAD.md) | 状态机、下载路径、校验、重试 |
| 06 | [视频号捕获](docs/06-WECHAT.md) | 代理、bridge、身份绑定、画质 |
| 07 | [浏览器扩展](docs/07-EXTENSION.md) | 复用策略、适配清单、**列表渲染性能** |
| 08 | [Eagle 导入](docs/08-EAGLE-IDM.md) | 导入、补导、文件所有权 |
| 09 | [界面规格](docs/09-UI.md) | 信息架构、主题、交互、性能 |
| 10 | [安装与发行](docs/10-DISTRIBUTION.md) | 安装、升级、回滚、卸载、自动更新 |
| 11 | [验收规格](docs/11-ACCEPTANCE.md) | 回归矩阵、性能验收、人工边界 |
| 12 | [工程约定](docs/12-CONVENTIONS.md) | 结构、命名、错误、日志、测试 |
| 13 | [实施路线](docs/13-ROADMAP.md) | 分阶段计划与门禁 |
| 14 | [站点适配器](docs/14-SITE-ADAPTERS.md) | **特定抓取方法**的目录、命名、声明与文档要求 |
| 15 | [上游来源与合规](docs/15-UPSTREAM.md) | 复用 / 行为研究 / 二进制三类来源、GPL-3.0 义务、第三方库 |
| 16 | [前端框架规范](docs/16-FRONTEND.md) | React 19、React Compiler、虚拟列表、渲染约束 |
| 17 | [验证与自证](docs/17-VERIFICATION.md) | 单链接端到端自证协议 A、下载失败诊断 B（错误分型/日志字段） |
| 18 | [文档治理与验证自动化](docs/18-DOC-GOVERNANCE.md) | 文档生命周期、门禁脚本、目录规范、skill 沉淀（agent 执行手册） |

**项目级 skill**（不是规范）：

- [`.dsh/skills/liudi-verification/SKILL.md`](.dsh/skills/liudi-verification/SKILL.md)——验证协议、站点攻克流程（Cookie 解密 + Scrapling / 半人工调试采集）、门禁命令与实测坑清单。
- [`.dsh/skills/doc-governance/SKILL.md`](.dsh/skills/doc-governance/SKILL.md)——任务收尾与文档治理执行入口：判断流、一键收尾（`tools\Run-Finish-Task.ps1`）、检查清单与汇报模板。

**另有实测记录**（不是规范；`baseline.md` 是阶段 0.5 的**旧版**产物）：

| 文档 | 内容 |
| --- | --- |
| [`docs/baseline.md`](docs/baseline.md) | **旧版** 1.6.3 冻结版冷启动与空闲常驻实测；未测项如实标注 |
| [`docs/handover.md`](docs/handover.md) | **交接文档**（2026-12-30 更新）：本机安装事实、已修断点、未修问题、取证方法、重建/部署/门禁命令、坑、下一步顺序 |

> 阶段 1–3 的过程报告（原 `phase1/2/3-report.md`）已按文档生命周期规则删除（任务过程文档不永久化，见 `AGENTS.md` §5）；需要历史证据时查 git：`git log -- docs/phase1-report.md`。

架构决策记录见 [`docs/adr/`](docs/adr/README.md)。界面设计稿见 [`design/mockup.html`](design/mockup.html)（静态 HTML，双击浏览器打开，不参与构建；底部演示控制条可切换标题栏形态/主题/失焦态与扩展弹窗、托盘通知画布）。设计稿自检：`node design/_check.mjs`（结构 + token 与 09 §4 逐项比对）。目标风格见 [09 §4.1](docs/09-UI.md)；旧版留底 `design/mockup.v1-gray-blue.html` 仅作对照。

站点适配器（特定抓取方法）见 [`adapters/`](adapters/README.md)。

> 早期 `HANDOFF.md` 交接文档已按用户要求删除且不再重建，有效信息并入 README、`docs/` 与 [`CONTEXT.md`](CONTEXT.md)。

---

## 技术栈

| 层 | 选型 |
| --- | --- |
| 后端 | Go |
| 桌面壳 | Wails |
| 渲染 | 系统 WebView2 |
| 前端 | React 19 + TypeScript + Vite + Tailwind（[16](docs/16-FRONTEND.md)） |
| 数据库 | SQLite（`modernc.org/sqlite`，纯 Go） |
| 扩展 | 原生 JS，MV3，**复用** |
| 媒体工具 | FFmpeg / FFprobe / yt-dlp / Deno（复用旧项目 `media-tools/`） |

## 环境前置

| 组件 | 状态 |
| --- | --- |
| Node.js | ✅ 24.15.0 / npm 11.12.1 |
| Go | ✅ **1.27.1**（`C:\Users\MSI\go-sdk\go`；官方 ZIP 免管理员安装，MSI 报 Error 1925） |
| Wails CLI | ✅ **v2.16.0**（`C:\Users\MSI\go\bin`）；`wails doctor` 报 SUCCESS |
| WebView2 Runtime | ✅ 本机已装（154.x）；Win10 由安装器部署 |
| C 编译器 | ⛔ **不需要**——`wails build` 在无 gcc 环境实测成功；仅引入 CGO 依赖时才需要 |

> 本机环境要点（UAC 提权、MSI 1925 绕法、GOPROXY 现状）见 [`CONTEXT.md` §3.4](CONTEXT.md)。

### 本机安装与试用

2.0 已装在本机：`%LOCALAPPDATA%\Programs\LiudiDownloader\留底下载器.exe`；桌面与开始菜单快捷方式都指向它（**旧的「打开留底桌面端」指向 1.6.1，别点**）。

**浏览器端必须先加载我们的扩展**：`chrome://extensions` → 开发者模式 → 加载已解压 → 选安装目录 `extension/`；同时移除/停用 1.6.1 旧扩展——它的 Origin 不在白名单，留着它一切请求都是 `403 forbidden_origin`（界面只表现为"点了没反应"）。

完整步骤（构建→部署→启动→装扩展→首测）见 [`CONTEXT.md` §3.5](CONTEXT.md)；"为什么点了没反应"看 [07 §7.1](docs/07-EXTENSION.md)。

**2026-10-16 第四测结果**（历史；2026-11-30 ~ 12-02 已修复并真机复验，以 [docs/17](docs/17-VERIFICATION.md) 为准）：站酷 ✅ 端到端成功（9,606,351 B）；B 站 ✅ 出候选但产物缺视频（`output_no_video`）→ **已修复**（双流合并真机 PASS）；新片场 ✅ 出候选但直链 403 → **已修复**（Range 重试 + 声明式页面 API，1080P 真机 PASS）；抖音 **未验** → **已真机 PASS**（2026-12-02，hook + 分轨合并，1080P h264+aac）；Vimeo / Instagram 未验。**改过 `extension/` 代码后必须回 `chrome://extensions` 点「重新加载」（⟳）再 F5**——只刷新页面跑的还是旧代码。

现场状态、未解决问题、取证方法与重建命令见 [`docs/handover.md`](docs/handover.md)。

---

## 关于简化前的文档

简化前的 28 份文档**已删除**；已核实的技术事实在新文档中保留引用（Eagle 端点 404/405 回退、腾讯 CDN 直连规则、视频号 ISAAC64 前 131072 字节、FFmpeg 请求头预算 6 KB 等）。

**已废弃的机制**：三重认证与配对令牌、威胁模型、迁移链 v1→v7、候选三表持久化、租约归属判定、SSRF 每跳校验、数据库单写者队列、实体事件版本协议、更新器自动健康检查与原子回滚。

---

## 规则

1. 文档是规范，实现服从文档。冲突时先改文档。
2. 行为契约条目不得在实现中丢失。
3. 旧项目 `E:\Users\MSI\Desktop\codex_download` **只读**，不得修改。
