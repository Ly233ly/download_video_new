# 14 · 站点适配器

本文定义「特定抓取方法」的组织方式、命名规范、目录位置与文档要求。

**这是旧实现中最混乱的部分**：同一站点的定制逻辑散落在 3 个文件里，没有命名规范，没有文档，加入新站点只能靠改公共代码。**已证实的完整先例**：抖音——§10 把它逐字段还原为规范中的第一个适配器。

## 1. 为什么需要适配器

### 1.1 先划清与 yt-dlp 的边界

**适配器不负责"解析出媒体地址"——那是 [yt-dlp](15-UPSTREAM.md) 的职责**（934 个站点提取器）。适配器只负责 yt-dlp **做不到**的那部分。

| 环节 | 谁负责 |
| --- | --- |
| 在**页面上认出**这是哪个视频（候选发现） | **适配器** |
| 判断当前页面地址是否属于该站点 | **适配器**（且规则不得比 yt-dlp 更宽） |
| 从页面地址**解析出媒体流** | **yt-dlp** |
| 身份绑定、画质档位、错误翻译 | **适配器** |

> **由此得出**：不要为 yt-dlp 已支持的站点重写解析逻辑。判断标准是——**这一步能不能只靠一个 URL 完成？** 能，就交给 yt-dlp；不能（要在 DOM 里判断、要读实时播放状态），才是适配器的活。

### 1.2 四类必须定制的原因

通用发现（嗅探媒体请求 + 读页面元数据）能覆盖大多数站点。少数站点必须定制，原因分四类：

| 原因 | 抖音实例（实测行号） |
| --- | --- |
| 页面身份不唯一 | 需要 `data-aweme-id` → `data-video-id` → `className` → `location.href` 四类信号才拼得出视频 ID（`content-script.js:184-190`） |
| 需要放宽通用约束 | 通用路径要求 blob 源；抖音允许直连流（`content-script.js:389-390`） |
| 多播放器需选主 | 页面同时存在多个 `<video>`，只有当前播放器是目标（`content-script.js:372`） |
| 错误需翻译 | yt-dlp 的 `Unsupported URL` / `Fresh cookies` 对用户无意义（`media.py:1936-1946`） |

**注意这四条全都不是"解析"**——它们都是"在页面上判断"。这正印证了 §1.1 的边界。**旧实现的代价**（实测）：抖音相关逻辑散在 `chrome-extension/js/content-script.js`（44 处命中）、`chrome-extension/js/eagle-bridge-candidate-logic.js`（15 处）、`src/idm_eagle_bridge/media.py`（7 处）；视频 ID 与规范化地址在两端**各写一遍**；文档 **0**。有测试覆盖（`test_candidate_presentation.js` 25 处、`test_popup_logic.js` 36 处、`test_extension.py` 8 处、`test_media.py` 21 处），但**没有清单**说明它们保护的是哪个站点的哪条规则。

## 2. 三层模型

| 层 | 名称 | 形态 | 何时用 |
| --- | --- | --- | --- |
| L0 | 通用发现 | 无适配器 | **默认**。绝大多数站点 |
| L1 | 声明式适配器 | 只写 `adapter.json` | 能用声明表达的一切：匹配、身份、规范化、标题、错误映射、工具参数 |
| L2 | 代码适配器 | `adapter.json` + `extension.js`（扩展侧） | 必须遍历 DOM 做决策的场景，如"从多个播放器里选主" |

**契约 A-101**：能用 L1 表达的，**禁止**写 L2。L2 仅在该站点的判定逻辑无法用声明表达时才允许，且必须在 `adapter.json` 的 `codeReason` 字段写明理由。

**契约 A-102**：L2 的代码**只允许**放在该站点的适配器目录内。禁止在 `content-script.js`、`media.py` 等公共文件里写站点名判断。

## 3. 目录与命名

**唯一源目录**：仓库根的 `adapters/`。

```text
adapters/
  README.md            适配器索引（必须，见 §7）
  generic/
    adapter.json       通用兜底，无匹配时生效
  douyin/
    adapter.json       声明（唯一事实源）
    README.md          站点文档（必须）
    extension.js       扩展侧代码（仅 L2，可选）
    fixtures/          离线测试夹具（如 feed-item.html、signals-modal-id.json）
```

### 3.1 命名规范

| 对象 | 规则 | 示例 |
| --- | --- | --- |
| 目录名（站点 ID） | 主域名去掉公共后缀；小写 ASCII；只允许 `[a-z0-9-]` | `douyin.com` → `douyin` |
| 冲突时 | 加后缀区分，在 `README.md` 说明 | `bilibili` / `bilibili-tw` |
| 声明文件 | 固定名 `adapter.json` | — |
| 站点文档 | 固定名 `README.md` | — |
| 扩展侧代码 | 固定名 `extension.js` | — |
| 测试夹具 | 放在 `fixtures/`，命名 `<场景>.<ext>` | `feed-item.html`、`signals-modal-id.json` |
| 临时/参考文件 | 一律放 `fixtures/` | — |

**契约 A-103**：适配器目录内**只允许**出现上表列出的文件名。多出来的文件（草稿、截图、抓包、笔记）必须移出仓库或放进 `fixtures/`。

### 3.2 大小写与分隔

- 目录、文件名**全小写**；多词用连字符，不用下划线：`wechat-channels`，不是 `wechat_channels`。

**为什么不与 [12 §2](12-CONVENTIONS.md) 冲突**：12 的"小写下划线"针对的是 **Go 源文件**。适配器目录名是**站点标识**，会被写进 `match.hosts` 与构建产物，连字符更贴近域名习惯。两者是针对不同对象的规则。

## 4. 单一源头与构建期分发

**问题**：适配器需要被**两端**使用，但两端取不到同一份文件。

| 端 | 能力 |
| --- | --- |
| 桌面端（Go） | 能读程序安装目录的 `adapters/` |
| 扩展（MV3） | **只能读自己包内的文件**。扩展在桌面端未安装时也必须能发现候选，因此**不能**依赖桌面端接口 |

**契约 A-104**：`adapters/` 是唯一事实源。构建时把扩展所需的字段抽取为 `extension/site-adapters.json`。

| 字段组 | 扩展需要 | 桌面端需要 |
| --- | --- | --- |
| `match` | ✓ | ✓ |
| `identity` | ✓ | ✓ |
| `capture` | ✓ | — |
| `title` | ✓ | — |
| `resolve` | — | ✓ |
| `errors` | — | ✓ |

> 上面「扩展需要 ✓」只对**缺省 `surface`（= `extension`）**的适配器成立：`surface: "capture"` 的适配器整个不进生成物（A-123，§5.7）。

**契约 A-105**：`extension/site-adapters.json` 是**生成物**，禁止手工编辑。文件头必须带 `"generated": true` 与 `"source": "adapters/"`，生成物规则见 [12 §6.3](12-CONVENTIONS.md)。

### 4.1 生成步骤（`SA2` 已定）

由**一个独立脚本** `build/gen-site-adapters.ps1` 完成：读 `adapters/*/adapter.json`，按上表抽取扩展需要的 `match` / `identity` / `capture` / `title` 四组字段，写出 `extension/site-adapters.json`；**并跳过 `surface: "capture"` 的适配器**（A-123）——它们只服务桌面端捕获子系统，写进生成物会让扩展按捕获域名去采集。

| 时机 | 用法 | 为什么必须跑 |
| --- | --- | --- |
| 任何 `adapters/` 改动之后、提交之前 | 生成 | 产物必须与唯一事实源一致（A-104） |
| 打包 / 分发扩展之前 | 生成 | 扩展包内必须带最新副本——桌面端未安装时扩展也要能发现候选（A-104） |
| 提交门禁第 6 项（[12 §6.2](12-CONVENTIONS.md)） | 校验（`-Check`，**不写盘**） | 产物与 `adapters/` 不一致即失败。门禁**不得**靠静默重写来"通过"——那会把手工改动掩盖掉（T-ADP-03 的另一半"下次构建覆盖"仍由生成模式保证） |

**为什么不并入既有脚本、也不挂到 `wails build`**：[12 §1.1](12-CONVENTIONS.md) 已把 `build/` 定义为**构建脚本**目录；`tools/` 现存的是只读检查脚本（如 `tools/Check-ContractCoverage.ps1`），不产出文件。`build/check-go.ps1` 的职责被 [12 §10](12-CONVENTIONS.md) 的 `Z1` 限定为「门禁第 1 项：Go 格式化与静态检查」，塞进适配器抽取会让一个脚本承担两项门禁、退出码语义（0/1/2）被两类失败共用。`wails.json` 现在除 `frontend:*` 那几条前端 npm 命令外，还有 `postBuildHooks`（`windows/*` → `build/build-capture.ps1`，构建期产出捕获子进程 `liudi-capture.exe` 并放到与主 exe 同目录；2026-12-13 加入，见 [01 §1.1](01-ARCHITECTURE.md)）。但那个钩子的动机是**主 exe 与捕获子进程必须同目录**（缺子进程时主进程报 `capture_spawn_failed`，[04 §5.5](04-INTERFACES.md)），与扩展产物无关；适配器抽取**仍然不得**挂上去——那会让**扩展**的产物依赖**桌面端**的构建，且钩子的 cwd 被 Wails 固定为 `build\bin`、只按平台键匹配，与 `adapters/` 的生成/校验语义没有交集。

**阶段 2 不需要这一步**：消费这份产物的适配器加载与匹配（§5.3）在阶段 3 才落地——[13 §6](13-ROADMAP.md) 把「`extension/site-adapters.json` 构建生成」明确列在阶段 3，其判据 `T-ADP-03` 也归在阶段 3（[11 §6](11-ACCEPTANCE.md) 的阶段表把「全部 `T-ADP-*`」列在阶段 3）；阶段 2 的扩展只做通用发现与列表重写（[13 §5](13-ROADMAP.md) 的 `D2`），不读适配器数据。因此脚本与扩展侧的适配器加载一起在**阶段 3 第一次改动 `adapters/` 的那次提交**里落地，**不得**提前产出一个空或过期的生成物。这一步**不违反** [12 §9](12-CONVENTIONS.md) 的 `C9`（禁止引入构建步骤到浏览器扩展）：它只往 `extension/` 写一个数据文件，不参与扩展 JS 的转换或打包——扩展仍是"源码即产物，无打包器"（[07 §1](07-EXTENSION.md)、[07 §2](07-EXTENSION.md)）。

**这样做的好处**：加站点只改一个目录；扩展侧不再有与桌面端重复的 ID 解析逻辑（旧实现正是两端各写一遍）。

## 5. `adapter.json` 字段

**下面的示例只示字段形状，不构成任何站点的声明。** 站点声明的唯一事实源是 `adapters/<id>/adapter.json`（契约 A-104）：抖音的实际取值见 [`adapters/douyin/adapter.json`](../adapters/douyin/adapter.json)，其字段与旧实现的对应关系见 §10。

```jsonc
{
  "id": "example", "name": "示例站点", "version": 1, "updatedFor": null,
  "match": { "hosts": ["example.com", "*.example.com"], "priority": 100 },
  "identity": {
    "urlRules": [
      { "path": "^/video/(\\d+)/?$", "id": "$1" },
      { "query": "vid", "pattern": "^\\d+$", "id": "$0" }
    ],
    "domSignals": ["[data-video-id]"],
    "canonical": "https://example.com/video/{id}", "requireId": true
  },
  "capture": {
    "containers": ["video"], "primarySelection": "current-player",
    "allowDirectStream": true, "requireBlobSource": false, "allowUnboundStream": false
  },
  "title": { "template": "{nickname} - {description}", "fallback": "{站点名}视频 {id}" },
  "metadata": {
    "nickname": { "selectors": ["[data-owner-name]"] },
    "description": { "selectors": ["[data-media-title]"] },
    "cover": { "selectors": ["[data-cover] img"], "attribute": "src" }
  },
  "pageData": {
    "globals": ["__PLAYER_STATE__"], "scriptMarkers": ["window.__PLAYER_STATE__="],
    "titlePaths": ["video.title"], "coverPaths": ["video.cover"],
    "groupKeyPaths": ["video.id", "clip.id"], "drmPaths": ["drm", "protection"],
    "streams": [{ "role": "video", "path": "streams.video[]", "urlPaths": ["url", "backupUrl[0]"],
      "idPath": "quality", "qualityMap": { "0": "示例画质" }, "ext": "mp4" }]
  },
  "resolve": { "engine": "yt-dlp", "requiresFreshCookies": true, "canonicalizePageUrl": true },
  "errors": [{ "match": "<上游错误片段>", "code": "<稳定机器码>", "message": "<面向用户的可读提示>" }],
  "codeReason": null
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `id` | ✓ | 必须等于目录名，加载时校验 |
| `version` | ✓ | 整数，改动适配器即递增 |
| `updatedFor` | ✓ | 最后按真实页面核对的时间（`YYYY-MM`）。**从未按真实页面核对过填 `null`**，界面显示「尚未核对」 |
| `match.hosts` | ✓ | 支持 `*.` 前缀通配。**不写协议、不写路径** |
| `match.priority` | ✓ | 越大越优先 |
| `surface` | — | `"extension"`（缺省）或 `"capture"`。见 §5.7 与 A-123：`capture` 的适配器只服务桌面端捕获子系统、**不进** `extension/site-adapters.json` |
| `identity` | — | 无则为纯通用发现 |
| `identity.urlRules` | — | 三种形态与尝试顺序见 §5.4；正则必须是两端都能编译的方言 |
| `identity.domSignals` | — | 页面上的身份信号选择器，取值的顺序见 §5.4 |
| `identity.canonical` | — | `{id}` 占位符形式的规范地址。加载时校验含 `{id}` 且主机在 `match.hosts` 之内（A-119） |
| `identity.requireId` | — | `true` 时取不到 ID 丢弃候选，避免产生无法归属的条目 |
| `capture.containers` | — | 候选所在容器，按声明顺序取第一个命中项 |
| `capture.primarySelection` | — | 见 §5.1 |
| `capture.allowDirectStream` / `requireBlobSource` | — | **放宽或收紧通用约束的唯一入口** |
| `capture.allowUnboundStream` | — | 布尔，缺省 `false`。`true` 表示本站的媒体地址**只出现在网络请求里**：允许把无法归属到页面播放器的裸媒体请求按候选提交（依据与边界见 §5.6） |
| `capture.ignoreUnboundStream` | — | 布尔，缺省 `false`。与 `allowUnboundStream` 相反：本站的裸媒体请求**一律不进候选**（抖音精选的同标签页 CDN 分片/音轨会淹没页面解析候选）。声明它必须同时声明 `allowUnboundStream: true`（A-119） |
| `capture.catalog` | — | 布尔，缺省 `false`。`true` 表示本页是**信息流列表**：每张卡片容器里的播放器都是独立内容，扩展不按 `primarySelection` 只取主播放器，而是逐卡上报，滚动/切换视频可持续新增候选（§5.6） |
| `capture.catalogContainer` | — | 配合 `catalog`：卡片容器选择器（如 `[data-e2e="feed-item"]`）。声明了 `catalogContainer` 却没声明 `catalog` 直接报错（A-119）；不声明表示不限容器 |
| `capture.tlsHosts` | — | **只由捕获子系统读取**：需终止 TLS 的主机（支持 `*.` 通配）。扩展不消费、生成器不抽取（§5.7） |
| `capture.bypassHosts` | — | **只由捕获子系统读取**：既不终止 TLS、也写入系统代理绕过列表的主机（B-704，§5.7） |
| `title.template` / `title.fallback` | — | `{nickname}` / `{description}` / `{id}` 模板；渲染为空时落到 `fallback` |
| `metadata.{nickname,description,cover}.selectors` | — | 取值选择器，按声明顺序取**第一个非空**结果；收集范围先是候选容器、取不到再退到整篇文档（与 `identity.domSignals` 同口径，§5.4） |
| `metadata.*.attribute` | — | 取值属性，缺省 `text`（`textContent`）；`cover` 另支持 `src` / `href` / `content` / `data-src`，取到后按页面地址绝对化 |
| `pageData.globals` | — | 允许只读读取的页面全局名（点路径，如 `a.b`）。扩展侧在 MAIN world 里**只读取值**（A-121） |
| `pageData.scriptMarkers` | — | 内联脚本里的赋值标记；全局取不到时按括号配平从脚本文本抽出 JSON（A-121） |
| `pageData.jsonScripts` | — | 页面内联 JSON 脚本的 id（如 `__NEXT_DATA__`），扩展侧读取并解析（§5.5 页面 API 通道）。产品端 page 解析不消费 |
| `pageData.titlePaths` / `coverPaths` / `groupKeyPaths` / `drmPaths` / `durationPaths` | — | 对取到的页面 JSON 求值的点路径（`a.b`、`a[]`、`a[N]`、`a.*`），第一个非空结果生效。`a.*` 遍历对象的每个值（Vimeo 的 `…files.hls.cdns.*` 用来取每个 CDN），可与后续段继续串联（`a.*.b`） |
| `pageData.streams[]` | — | 流目录：`role`（`video` / `audio`）、`path`（数组路径，方言同上）、`urlPaths`（按序取第一个非空地址）、`idPath` + `qualityMap`（画质标签；`idPath` **只接受单值点路径**，带 `[]`/`[N]` 会被扩展侧丢弃、被桌面端拒收）、`sizePath`（取文件大小的单值路径，扩展侧用它填候选大小）、`ext`（缺省按地址推断） |
| `pageData.request` | — | 扩展侧「页面 API 二次请求」声明（§5.5）：`url`（http(s) 模板，主机必须落在 `match.hosts` 内）、`params`（模板占位符 → 页面 JSON 取值路径）、`headers` / `mediaHeaders`（后者附到候选上作为下载头）、响应侧 `titlePaths` / `coverPaths` / `groupKeyPaths` / `durationPaths`、`streams[]`（字段同 `pageData.streams[]`）；2026-12-05 增补 `html` / `scriptMarkers`（HTML 响应模式）与 `credentials`（跨域 GET 的凭据口径，见 §5.5）。产品端只做结构校验、**不执行请求** |
| `pageData.hooks[]` | — | 扩展侧「页面 hook 通道」声明（§5.5）：`urlPattern`（页面接口响应地址的匹配子串）、响应侧 `titlePaths` / `coverPaths` / `groupKeyPaths` / `durationPaths` / `durationDivisor`（毫秒→秒，缺省 1）、`titleTemplate`（可选标题模板，2026-12-05 增补，语义见 §5.5：≤200 字符，`{path}` 占位 ≤4 个且按路径方言校验；元素取不到值时回退父 media（轮播内层），按 `·` 分段、空段丢弃，单值 60 字符 / 标题 120 字符截断，如 `"@{user.username} · {caption.text}"`）、`streams[]`（字段同 `pageData.streams[]`；**可声明多条**——DASH 分轨站点必须把视频轨与音频轨都声明）。产品端只做结构校验、**不执行 hook** |
| `resolve.engine` | — | 目前只允许 `yt-dlp` 与 `builtin` |
| `resolve.builtin` | — | `engine` 为 `builtin` 时必填，指向 §6.2 的内置处理器名 |
| `resolve.requiresFreshCookies` | — | 声明该站点依赖浏览器新鲜会话（用户侧提示用；**不是**自动改用浏览器下载模式，见 A-117） |
| `resolve.canonicalizePageUrl` | — | `true` 时桌面端才用 `identity.canonical` 改写交给解析器的地址（[14 §10] 的 M12） |
| `errors` | — | 按顺序匹配，**首个命中生效**；每条的 `code` 与 `message` 都必须非空（A-119） |
| `codeReason` | — | L2 必填 |

### 5.1 `primarySelection`

| 值 | 语义 |
| --- | --- |
| `current-player` | 在多个 `<video>` 中选当前播放的那个（抖音） |
| `first` | 取文档中第一个 |
| `all` | 全部上报为独立候选（默认） |

### 5.2 约束

**契约 A-106**：`adapter.json` **不得**声明任何与安全边界有关的字段。不存在"该站点跳过校验""该站点允许绝对路径"这类配置。适配器只影响**发现与解析**，不影响输入校验、路径归属与删除保护。

**契约 A-107**：`match.hosts` 之外的任何字段都**不得**包含完整 URL、Cookie、令牌或签名参数。适配器随程序分发，属于公开内容。

**契约 A-117**：适配器**不得**声明或切换**浏览器下载模式**（[04 §2.5](04-INTERFACES.md)）。该开关只由用户在扩展弹窗内决定，**禁止**"检测到某站点就自动改用浏览器下载"——用户明确否决了按站点自动切换：同一站点在不同会话下的失败原因不同，自动切换会让"为什么这次变慢了"无法解释。适配器最多可以在**诊断信息**里记录某站点曾出现握手类失败，供用户自行决定是否切换。

**契约 A-118**：适配器**不得**声明或影响**下载路径**（P1~P6，[05 §4](05-DOWNLOAD.md)）的选择。`resolve.engine` 决定的是「页面地址怎么解析出媒体地址」，不是「用哪条路下载」——实际路径由桌面端按 [05 §4.0](05-DOWNLOAD.md) 确定，与适配器无关。理由是路径选择要能看到**响应本身**（`Content-Type`、重定向落点、是否已写入字节），这些只有下载时才知道；适配器在页面上看不到它们，声明路径只会制造错误预期。

### 5.3 加载与优先级

启动时扫描 `adapters/` 下的**一级子目录**，读取各自的 `adapter.json`。**匹配顺序**（自上而下，先命中者胜）：

| 顺序 | 规则 |
| --- | --- |
| 1 | `match.priority` 降序 |
| 2 | 同优先级下，精确域名优先于通配域名 |
| 3 | 都不匹配时使用 `generic` |

**契约 A-114**：`adapter.json` 的 `id` **必须**等于其目录名。不一致时启动失败并指出两个值。

**契约 A-115**：同一域名被两个适配器以**相同 `priority`** 声明时，启动失败并列出冲突域名与两个目录名。**禁止**静默取其一——那会让"某站点行为忽然变了"变成无法定位的问题。

**契约 A-116**：任一 `adapter.json` 解析失败时，**必须**报错并指出文件路径，**禁止**静默跳过。静默跳过的表现是"这个站点突然抓不到了"，用户与开发者都无从排查。

**契约 A-119**：加载时**必须**校验声明自身"写了就起作用"，任一条不满足即按 A-116 报错并指出是哪一条：

| # | 要求 | 不校验会发生什么 |
| --- | --- | --- |
| 1 | `errors[].code` 与 `errors[].message` **均非空**（只有空白的也算空） | 空码永不命中；空文案把错误吞成一句空话——两种都是"声明写了却不起作用" |
| 2 | `identity.canonical` 存在时**必须**含 `{id}` | 替换无从发生，规范化出一个和视频无关的地址 |
| 3 | `identity.canonical` 的**主机名必须落在 `match.hosts` 之内**（支持 `*.` 通配） | 规范化之后的地址会带着**本页凭据**去请求（[05 §4.2](05-DOWNLOAD.md) 的 B-304），跨站规范化等于把用户的 Cookie 送到适配器自己都没声明的站点 |

> 这三条针对的都是**程序自己的错误**，符合第 2 条设计原则：不防攻击者，但要让自己出错时立刻看得见。

**桌面端的加载时机**：启动时加载（[01 §5.1] 的启动序列里排在媒体工具解析之后）。加载失败**必须**报错并指出路径（A-116），但**不终止启动**——适配器只影响候选发现与页面解析，缺了它程序仍应能打开并下载别的内容；失败以可见警告呈现，与媒体工具缺失同口径（README 设计原则：不静默降级）。这一条与 A-116 不冲突：A-116 要求的是"不许装作没这回事"，不是"整程序退出"。

**扩展端的加载时机**：内容脚本不读包内文件（`manifest.json` 没有 `web_accessible_resources`，也不该为这个数据文件加上），声明由背景侧读取后经既有消息通道下发；下发失败时退化为"没有适配器"的通用行为并 `console.warn` 一次，**不得**让候选发现整体失效。

### 5.4 `identity.urlRules` 的三种形态

`urlRules` 按声明顺序尝试，**先命中者胜**；三种形态共用同一个 `id` 取值表达式（`$0` 整串、`$1` 捕获组）：

| 形态 | 字段 | 作用于 |
| --- | --- | --- |
| 路径规则 | `path` | `location.pathname`（以及作为信号传入的地址的 path） |
| 查询参数规则 | `query` + 可选 `pattern` | 该查询参数的取值；`pattern` 不匹配即视为不命中 |
| 文本规则 | 只有 `pattern` | **任意字符串信号**：页面地址、`identity.domSignals` 命中的元素属性值、类名等 |

文本规则是「整串就是 ID」与「ID 藏在类名里」这两类页面形态的声明式表达（旧实现里对应 `douyinVideoIdFromSignals` 的三段猜测）。**信号的收集顺序是：先逐个 DOM 信号，再页面地址**——信息流的地址栏会随滚动变化，正在播的那一个才是目标（[14 §10]）。同一份规则表两端共用，所以规则必须写成**两端都能编译的方言**——桌面端是 Go 的 RE2，扩展端是 JS 的 `RegExp`，因此**不得使用 lookahead / lookbehind / 反向引用**（RE2 不支持，加载期会直接报错，见 `internal/adapter/adapter.go` 的校验）。

DOM 信号的**收集范围**是「候选容器之内，取不到再退到整篇文档」，取值去重且有数量上限（声明只给选择器，不给范围）：候选单元就是容器（§5.1），先从容器里找与页面结构一致，而退到整篇文档是兜底——信息流里同一个 `data-aweme-id` 会重复出现在多个卡片上，去重与上限保证候选不会因此爆炸。

声明**尚未到达**时（扩展侧取声明失败或还没回来），发现流程按「没有适配器」执行，**候选发现本身不得因此失效**；为避免同一候选被通用路径与声明路径各上报一次，扩展侧**先等一次声明**（有上限，超时即按通用行为开跑）。

扩展侧的通用引擎（`extension/js/eagle-bridge-candidate-logic.js` 的 `matchAdapter` / `videoIdFromAdapterSignals` / `canonicalPageUrlFromAdapter` / `adapterCandidateTitle` / `selectPrimaryVideoIndex` / `adapterAllowsCapture`）是这些声明的**唯一执行者**；它不含任何站点名，站点判定只存在于 `adapter.json`（契约 A-102、`T-ADP-01`）。

### 5.5 `metadata` 与 `pageData`（阶段 3 增补）

这两段是**真机首测后补的**（背景见 git 历史中的 `phase3-report.md` §8.6）：只靠后缀/类型/响应头，弹窗里会出现两类空白——① 标题落到播放器自己的占位文本（如视频元素的 `img[alt]`）、封面整列为占位图；② 把画质清单放在**页面内 JSON** 里的站点（音视频分离的 DASH 清单）只有裸分片可看，`m4s` / `ts` 这类后缀还被当成"技术资源"隐藏。

**`metadata` 的语义**：只解决"标题/封面从页面上哪里取"。

| 键 | 用途 |
| --- | --- |
| `nickname` | 填 `title.template` 的 `{nickname}`（此前恒为空，模板退化成 `{description}`） |
| `description` | 填 `{description}`；未声明或取不到时仍用通用页面标题启发式 |
| `cover` | 候选封面链的**最高优先级**：声明的封面 → `<video poster>` → 容器背景图 → 附近大图 → `og:image` / JSON-LD（§通用顺序不变） |

**`pageData` 的语义**：把"页面自己已经拿到的播放清单"变成候选流目录。取值来源有两个，按顺序：① `pageData.globals` 声明的页面全局（扩展侧在 MAIN world 只读读取后结构化克隆回隔离世界）；② `pageData.scriptMarkers` 命中的内联脚本文本（括号配平抽 JSON，覆盖"清单只写在页面 HTML 里"的形态）。两处都取不到即视为没有这段声明。

**扩展侧页面 API 二次请求（2026-11-30 增补）**：有些站点的页面是 CSR 空壳——媒体直链不在页面 JSON 里，而是页面自己再请求一个站点 API 才拿到（新片场：`__NEXT_DATA__` 里只有 `vid`/`appKey`，直链在 `mod-api.xinpianchang.com/mod/api/v2/media/{vid}?...` 的响应里）。这类站点用 `pageData.jsonScripts` + `pageData.request` 声明：① 扩展侧读 `jsonScripts` 声明的内联 JSON 脚本（如 `__NEXT_DATA__`），按 `request.params` 的路径取模板参数；② 按 `request.url` 渲染地址，带 `request.headers` 发**只读 GET**（`credentials` 缺省为 `omit`、8 秒超时、响应 ≤1 MiB、默认按 JSON 解析；HTML 模式见 §5.5，上限 3 MiB）；③ 按 `request` 的 `titlePaths` / `coverPaths` / `groupKeyPaths` / `durationPaths` 与 `streams[]` 解析响应，产出候选；`request.mediaHeaders` 附到候选上作为下载头（如 `referer: {pageOrigin}/`）。

约束：`request.url` 只允许 http(s) 模板，**主机必须落在本适配器的 `match.hosts` 之内**（与 `identity.canonical` 同一安全口径，桌面端加载期校验），模板里不得出现换行；`params` 的值只允许页面 JSON 路径，禁止执行页面字符串或调用页面函数（A-121 的"只读取值"边界不变）；请求失败、响应非 JSON、超限、参数缺失一律**降级为没有这段声明**（A-122），不得让发现流程报错。产品端只容忍并校验这段声明的结构、**不执行请求**——产品端 page 解析消费的仍是 `globals` / `scriptMarkers` 通道。**A-107 的例外**：`pageData.request.url` 允许出现完整 URL 模板——它是**站点公开的 API 地址**，不含会话凭据与签名参数（签名由响应给出、不进声明）；除此之外 A-107 不变。

**HTML 响应模式与凭据口径（2026-12-05 增补）**：有些站点的媒体清单不在观看页的 JSON 里，只写在另一个**播放器页 HTML 的内联赋值**里（Vimeo：观看页没有 `playerConfig`，`https://player.vimeo.com/video/<id>` 的 HTML 里有 `window.playerConfig = {...}`）。为此 `pageData.request` 新增三个可选字段：

| 字段 | 默认值 | 语义 |
| --- | --- | --- |
| `html` | `false` | 为真表示响应是 **HTML 文档**：扩展端不按 JSON 解析，而是按 `scriptMarkers` 在 HTML 文本里按括号配平抽取内联 JSON（如 `window.playerConfig = {...}`）。响应不是 HTML、标记没命中、抽出的不是合法 JSON，一律降级为没有这段声明（A-122）。 |
| `scriptMarkers` | 空 | HTML 里的赋值标记（如 `playerConfig`），最多 8 条、每条不超过 120 字符，且与 `pageData.scriptMarkers` 同一套公开文本校验（A-107：不得夹带完整 URL 与 Cookie）。`html: true` 时至少一条，否则这段声明永远取不到数据（A-119）；`html: false` 时允许声明（留给"JSON 内容里再找标记"的形态），当前只有 HTML 模式消费它们。 |
| `credentials` | `""`（等价 `omit`） | 这次跨域 GET 的凭据口径，只允许 `""` / `"omit"` / `"include"`。`include` 让浏览器在**这一次**请求上带上它在该站点的会话 Cookie——Vimeo 部分视频匿名访问播放器页返回 401，带 Cookie 才 200。 |
| `titleTemplate` | 空 | 响应是**单条媒体**时的标题模板（与 `hooks[].titleTemplate` 同一套渲染与校验：`{path}` 占位 ≤4 个、模板 ≤200 字符、`·` 分段、空段丢弃、结果 ≤120 字符）。Instagram 帖子页用它把 `@用户 · 文案` 拼出来；不写则只用 `titlePaths`。 |

HTML 模式（`html: true`）的响应上限是 **3 MiB**（`PAGE_API_HTML_BYTE_LIMIT`），JSON 接口仍是 **1 MiB**（`PAGE_API_BYTE_LIMIT`）：帖子页这类 SSR 页面首屏 HTML 常有一两 MB（Instagram 帖子页实测约 1.9 MB），用接口的上限会把整段声明判成 `too_large` 而静默失效。

`credentials: "include"` 的安全边界：它只是让浏览器使用**用户自己已有的会话**，适配器声明本身仍不含任何 Cookie、签名参数或会话值（`url` / `params` / `headers` 里写了同样会被 A-107 拒绝）——A-107 的"禁 Cookie/签名参数"约束的是**声明内容**，与这里不冲突；响应只用于发现（A-120：地址仍走同一套下载校验），且所有失败一律降级（A-122），不得让发现流程报错。

扩展端 URL 模板除 `params` 声明的占位外，还内建 `{videoId}`（取自 `identity` 规则提取的视频 ID，如 Vimeo 的 `player.vimeo.com/video/{videoId}`）。产品端**不校验占位符集合**（`validateRequestURLTemplate` 只校验协议 / 主机 / 换行 / 长度），两端以同一份声明为准（A-105）；因此 `{videoId}` 不需要在 `params` 里声明，也不要为它编造页面路径。

**扩展侧页面 hook 通道（2026-12-02 增补）**：有些站点的媒体接口由页面自己请求、且带浏览器生成的签名参数（抖音：`aweme/v1/web/aweme/detail` 带 `a_bogus` 等，纯 HTTP 复现 403）——声明式「主动请求」拿不到，只能拦截页面自己的响应。`pageData.hooks[]` 声明扩展要 hook 的接口：① `urlPattern`：页面接口响应地址里必须出现的子串（如 `aweme/v1/web/aweme/detail`）；② 扩展在 MAIN world、`document_start` 注入 hook（`extension/js/page-hook.js`），按 patterns 拦截页面自身的 XHR/fetch JSON 响应，把 `{url, payload}` 通过 postMessage 交给内容脚本；③ 内容脚本用 `hooks[]` 的响应侧路径（`titlePaths`/`coverPaths`/`groupKeyPaths`/`durationPaths`/`durationDivisor` 与 `streams[]`）解析出候选；`streams[]` **可声明多条**——DASH 分轨站点必须把视频轨与音频轨都声明（抖音的 `play_addr` 只有视频轨、声音在 `bit_rate_audio[]`，只声明视频轨会让产物无声，见 [17 §3.8 K10](17-VERIFICATION.md)）。

约束：hook 只读**已经发生**的响应（不重发请求、不执行页面代码；A-121 边界不变）、响应体上限 1 MiB、命中后按 `dedupeKey` 去重；`hooks` 最多 8 条，`streams[].idPath` 仍只接受单值点路径。产品端只容忍并校验结构、**不执行 hook**（页面自己发请求，扩展只读拦截）。

**流式 feed 的逐条成组（`itemsPath`，2026-12-04 增补）**：`pageData` 与 `pageData.hooks[]` 可选 `itemsPath`（路径方言同 §5，如 `a.b.edges[].node.media`）。声明后先按它取出**元素数组**，再对每个元素**相对解析** `titlePaths` / `coverPaths` / `groupKeyPaths` / `durationPaths` 与 `streams[].path`；每个元素按自己的 `groupKeyPaths` 产出 `groupKey`（而不是整段响应共用一个），一次响应里的多条媒体因此拆成独立候选组，同一媒体在重复响应里仍按既有 `streamId = groupKey:role:identity` 幂等去重。**不写 `itemsPath` 时行为与旧声明完全一致**。

**DASH 清单字符串的双轨解析（`dashPath`，2026-12-04 增补）**：`streams[]`（含 `request.streams[]` / `hooks[].streams[]` 内）可选 `dashPath`，指向响应里的 DASH MPD **字符串**（如 Instagram 的 `video_dash_manifest`）。解析时按 `mimeType`（取不到再看 `contentType`）分派：`video/*` 的 Representation 只进 `role: "video"` 的流，`audio/*` 只进 `role: "audio"` 的流；每个 Representation 产出一条候选，`url` 取该 Representation 的第一个 `<BaseURL>`（相对地址按页面地址解析、XML 实体如 `&amp;` 反转义），`label` 取 `FBQualityLabel`，缺省用 `${height}p`。同一条流可同时声明 `path`（兜底）与 `dashPath`（优先）：`dashPath` 取不到、解析失败或按 `role` 过滤后零候选时回退到 `path`；只声明 `dashPath` 的流（如音频轨）不需要 `urlPaths`。桌面端加载期要求 `path` 与 `dashPath` 至少有一个，两条路径都按同一套路径方言校验。

**hook 级标题模板（`titleTemplate`，2026-12-05 增补）**：流式 feed 的元素不一定自带可读标题——Instagram 的轮播内层元素 `code`/`caption`/`user` 全是 `null`，身份与文案都在父 media 上（2026-12-05 登录态实测，见 `adapters/instagram/README.md`）；只靠 `titlePaths`（`caption.text`）取不到值，标题会落到页面标题「Instagram」。`pageData.hooks[]` 因此可选 `titleTemplate`（字符串）：渲染时把每个 `{path}` 占位按路径方言对**当前元素**求值，取不到值再回退**父 media**（`itemsPath` 末尾是 `[]` 时的 owner，见上一条），值折叠空白并截断 60 字符；模板按 `·` 分段，渲染为空的段丢弃（占位取不到值留下的孤立 `@` 随段丢弃），再用 ` · ` 连接，结果截断 120 字符；整条结果为空时回退到 `titlePaths`，因此**没写 `titleTemplate` 的适配器行为不变**。桌面端加载期校验：非空、≤200 字符、`{…}` 占位 ≤4 个、每个占位是合法页面路径（含 `[]`/`[N]` 方言）、禁止空占位 / 含空白 / 嵌套花括号（A-119）。Instagram 的用法是 `"titleTemplate": "@{user.username} · {caption.text}"`：顶层 media 直接渲染；轮播内层两项都取不到，自动继承父 media 的 `user.username` 与 `caption.text`，标题因此是 `@作者 · 文案` 而不是页面标题。

**hook 候选的条数上限（2026-12-05 增补）**：每条 hook 的 `streams[]` 展开后最多产出 **40** 条候选（扩展 `PAGE_DATA_STREAM_LIMIT`），**按 hook 独立计数**；同一次 `pageData` 调用（一份响应依次跑多条 hook）另有 **200** 条总上限（`PAGE_DATA_HOOK_TOTAL_LIMIT`）。两个上限只在真被触及时生效，未触及的声明行为不变。区分这两种计数是必须的：旧实现把 40 当「整次调用累积」，Instagram 首页的同一条响应里 feed 顶层 hook 先吃掉 40 条（8 帖 × 5 流），排在后面的轮播 hook 一条也执行不到（真机复现与判据见 [17 §3.8 K15](17-VERIFICATION.md)）。声明方要覆盖长列表，应让 `itemsPath` 指向更细的元素粒度，而不是靠调高上限。

**分轨合并的默认选择（2026-12-02 增补）**：同一 `groupKey` 下同时存在 video 与 audio 时，扩展的默认选择必须走「合并下载」（`tracks` 模式），不得把单条视频轨当完整文件——否则产物无声且不报错（文件合法、只是没音轨）。视频轨排序在同分辨率下优先 `avc1`/H.264（`avc1 > av01 > hevc/hvc1`），避免默认给用户 HEVC。这条规则在 `extension/js/eagle-bridge-ui-logic.js`（`createDefaultSelection`/`qualityScore`），站点差异仍不进公共代码。

采集结果的**键就是声明里的名字**：`globals` 的名字原样作键；标记命中的结果按标记里**最后一个标识符**归一后放进同一个键（`window.__playinfo__=` → `__playinfo__`），同名时 `globals` 的值优先、标记只补空缺。这样一条路径（如 `__playinfo__.data.dash.video[]`）对两个来源都成立，声明不必为"全局"和"内联"各写一套。（标记串本身含 `.` 与 `=`，`parsePagePath` 的段语法寻址不到它，所以才要先归一。）

`streams[]` 的每一项按 `path` 迭代数组，对每个元素用 `urlPaths` 取地址、`idPath` + `qualityMap` 取画质标签，产出与 `addMedia` 同形状的候选：`role` 必填，因此这些候选**不是**传输分片（[07 §P-107 之后的分区规则]：`explicitRole` 的 `m4s` 不隐藏）；`separateAv` 由"同一 `groupKey` 下同时存在 video 与 audio 流"决定。地址一律按页面地址绝对化，且**必须**继续走桌面端的输入校验（固定字节区间、`blob:`、DRM 的拒收规则不变，[05 §4.2](05-DOWNLOAD.md)）。

**契约 A-120**：`metadata` 与 `pageData` 只影响**发现与展示**（标题、封面、候选清单），**不得**影响输入校验、下载路径（P1~P6）、路径归属与删除保护——A-106 与 A-118 对新字段同样有效。凡是从页面 JSON 里来的地址，与网络层抓到的地址走**同一套**校验，不存在"声明来源就更可信"。

**契约 A-121**：`pageData` 只允许**只读取值**。注入 MAIN world 的函数只读取 `globals` 里声明的名字并做结构化克隆返回；**禁止** `eval` / `new Function` / 执行页面字符串 / 调用页面上的函数；单次结果有字节上限（超限即放弃该来源，不得截断出半个 JSON），取到的对象**不得**跨消息长期驻留（用完即丢）。站点名照旧只允许出现在 `adapter.json`（A-102）。

**契约 A-122**：这两段声明解析失败、为空或取不到值时，**必须**降级为"没有这段声明"——标题回 `title.fallback`（再回通用启发式）、封面回通用封面链、`streams` 为空即不产出候选；**不得**让候选发现整体失效（与 §5.3 的下发失败降级同一口径）。

### 5.6 `capture.allowUnboundStream`：裸请求的归属（2026-10-16 增补）

**§5.5 解决的是"页面内 JSON 里的清单"，这一节解决"内联数据与 DOM 都拿不到、媒体地址只出现在网络请求里"的站点。**

**语义**：声明"本站的媒体地址只出现在网络请求里"。网络层判为「无法归属到页面播放器的裸媒体请求」（`info.unboundPageMedia`，[02](02-BEHAVIOR.md) 的 **B-205**）的那些请求，命中声明时不再按技术资源分区隐藏，而是补上**最小可用的轨道身份**后作为候选提交：

| 补的字段 | 取值 | 依据 |
| --- | --- | --- |
| `role` | 优先按 `capture.unboundStreamRoles` 匹配媒体地址的 **pathname**；未命中才按响应 MIME 推断：`audio/*` → `audio`，其余媒体类型 → `video` | `streams[]` 的候选要求 `role` 必填（§5.5）；裸流 MIME 不可靠时由声明兜底 |
| `groupKey` | `network:<tabId>:<hostname>` | 同一个标签页、同一个域名下的音轨与视频轨因此落进**同一个候选组**，按 DASH 分轨成组下载（§5.5 的 `separateAv` 由"同组内同时存在 video 与 audio"决定） |

**`capture.unboundStreamRoles`（2026-10-17 增补）**：裸流的响应 MIME 不足以判断轨道角色——B 站的 PCDN 节点把**音频轨**也回成 `video/mp4`（CDP 实测：同一页面里音频与视频的捕获 MIME 相同，主 CDN 则回 `application/octet-stream`）。只按 MIME 推断会把音频当视频提交，桌面端合并/校验时得到 `output_no_video`（用户第四测现场）。声明是一组**按顺序匹配媒体 URL 的 `pathname`** 的规则，首个命中生效：

| 字段 | 取值 |
| --- | --- |
| `match` | 匹配 pathname 的正则；与 `identity.urlRules` 同一两端共用方言，加载期用 Go 的 RE2 编译校验，编不过即启动失败 |
| `role` | 只允许 `video` / `audio`；未命中回退 MIME 推断 |

前提：声明了 `unboundStreamRoles` 必须同时声明 `allowUnboundStream: true`（契约 A-119：写了就起作用——裸流不参与候选时这些规则不会被任何一段消费）。当前声明者是 bilibili：

```json
"unboundStreamRoles": [
  { "match": "-(?:302\\d{2})\\.m4s$", "role": "audio" },
  { "match": "-(?:30[01]\\d{2}|1\\d{5})\\.m4s$", "role": "video" }
]
```

q 码来自流文件名（`<avid>_<stream>-<qn>.m4s`）：`302xx` 是音频档（64K / 132K / 192K / 杜比全景声 / Hi-Res），`300xx` 与 `1xxxxx` 是视频档。

**未声明的站点行为一字不变**：默认仍是 `false`，裸请求照旧走 B-205 的隐藏与"已隐藏 N 个技术资源"计数。**这是唯一的例外入口**，不是通用发现路径的默认放宽。

**两端落点**：

| 端 | 落点 | 要点 |
| --- | --- | --- |
| 桌面端（Go） | `internal/adapter/adapter.go` 的 `Capture` 新增 `AllowUnboundStream bool`，JSON 标签 `json:"allowUnboundStream"` | 可选，**缺省 `false`**。加载器对适配器 JSON 用 `DisallowUnknownFields`，所以这个键**必须先在 Go 结构体里声明**才能出现在 `adapters/<id>/adapter.json` 里；未声明即按 `false` |
| 生成链路 | `build/gen-site-adapters.ps1` | `capture` 段是**整体透传**（不是白名单），新增这个键**不需要改生成器**——只有 `metadata` / `pageData` 两段是白名单透传。生成后扩展侧读到的是 `extension/site-adapters.json` 里对应适配器的 `capture.allowUnboundStream` |
| 扩展端（背景侧） | `extension/js/background.js` 的 `findMedia` | 新增判定入口 `siteAdaptersCache`（`site-adapters.json` 解析完成后的**同步**快照——`findMedia` 是同步路径，不能 `await`）、`siteHostOf(pageUrl)`、`siteAllowsUnboundStream(pageUrl)`。**适配器还没读好时保守返回 `false`**，即维持 B-205 的原行为；读好后按声明放行 |

**当前唯一声明者**：`adapters/bilibili/adapter.json` 的 `capture.allowUnboundStream: true` 与两条 `capture.unboundStreamRoles`（音频在前、视频在后）。`internal/adapter/adapter_test.go` 现在断言 `bilibili.Capture.AllowUnboundStream` **必须为真**，且两条规则能把实测文件名（`-30216.m4s` / `-30016.m4s` / `-100110.m4s`）分到正确角色；扩展侧同一组用例在 `tests/js/test_adapter_runtime.js` 的 K 段。Go 侧校验函数 `validateUnboundStreamRoles`、扩展侧 `unboundStreamRoleOf(adapter, mediaUrl)` 与 `background.js` 的 `siteUnboundStreamRole(pageUrl, mediaUrl)`（`findMedia` 的裸流判定与 `role` 赋值都先问它）。

**依据（2026-10-16 实测）**：B 站播放页 `https://www.bilibili.com/video/BV1n6Hr6kEU4/` 的页面 HTML 共 **149,396 字符**，其中 `__playinfo__` 只出现 **2 次且都是引用**——`if (window.__playinfo__) {` 与 `playUrl: window.__playinfo__`，**没有任何 JSON 赋值**：该全局变量已改由播放器 JS 在运行时填充，首屏不再内联。而 `adapters/bilibili/adapter.json` 的 `pageData.streams` 三条**全部**指向 `__playinfo__.data.dash.*` 与 `durl[]`（§10.1 的核对记的是 2026-10-08 的页面形态），于是页面内联数据通道永远产出 0 候选；网络层确实抓到了 `.m4s`，却又因 `unboundPageMedia` 被归入技术资源隐藏——界面上只显示「已捕获 0 个内容 · 已隐藏 1 个技术资源」。用户实测该改动后 B 站**已能抓到内容**。

**信息流列表（`capture.catalog` / `catalogContainer`，2026-12-05 增补）**：抖音精选页（`/jingxuan`）是滚动列表，每张 `[data-e2e="feed-item"]` 卡片各有一个播放器。扩展原先按 `primarySelection: "current-player"` 每轮只上报一个播放器，用户切换/滚动后新视频永远进不来（"只能抓一次、只有一个"）。现在的分工：

| 端 | 落点 | 要点 |
| --- | --- | --- |
| 桌面端（Go） | `Capture` 的 `Catalog bool` / `CatalogContainer string` 与 `validateCatalog` | 只声明 `catalogContainer` 而不声明 `catalog` 直接报错（A-119）；容器选择器 ≤200 字符、不含换行/空字节 |
| 扩展端（逻辑层） | `extension/js/eagle-bridge-candidate-logic.js` 的 `adapterCatalog` / `adapterCatalogContainer` | 纯函数，供 `planAdapterDiscovery` 与采集侧共用 |
| 扩展端（采集） | `extension/js/content-script.js` 的 `discoverPageResolvers` | `catalog` 为真时**只收卡片容器内的播放器**，并绕过 `primaryIndex` 过滤，逐卡生成候选；MutationObserver 已监听 DOM 变化，滚动加载的新卡片会被下一轮扫描收进来 |
| 扩展端（背景侧） | `background.js` 的 `siteIgnoresUnboundStream(pageUrl)` | 与 `catalog` 配套：同标签页的 CDN 分片/音轨不再作为裸流候选上报，避免"14 条分片挤一张卡" |

`catalog` 只影响"报哪些候选"，**不改变下载方式**：每个候选仍走页面地址（`identity.canonical`）交给解析器。界面侧这些候选带 `catalogItem: true`（`mediaMetaInfoFields` 白名单透传）。`partitionGroups` 对它们的处理是**按内容身份去重**：同一内容 ID（`streamId`/`groupKey`，以及页面地址的 pathname）已有直链媒体时，指向该内容的页面占位作为重复卡折起来；不同内容 ID 的卡片各自保留（2026-12-05 实测：不加这个标记时弹窗只剩 1–2 张卡；2026-12-09 反过来修"同一条视频既出直链卡又出占位卡"）。当前声明者：`adapters/douyin/adapter.json`（`catalog: true` + `catalogContainer: "[data-e2e=\"feed-item\"]"` + `ignoreUnboundStream: true`）。离线断言在 `tests/js/test_adapter_runtime.js` 的 H 段（catalog 三个播放器全报、`adapterCatalog` 真假、容器取值、详情页回退）、`tests/js/test_popup_logic.js` 的 catalog 分组用例与 `tests/js/test_page_placeholder_contract.js`（同 ID 折叠 / 异 ID 保留 / `mediaKind=page` 提交契约）。

**详情页回退（2026-12-05 实测补丁）**：`catalog` 是**页面形态**而不是站点属性。抖音的 `/video/<id>` 详情页没有卡片容器，如果照搬"只收容器内播放器"，正在看的那个视频会整条消失（用户实测："我正在看的这个视频没显示出来"）。采集侧的规则是：先在 `catalogContainer` 里找播放器，**一个都没找到就回退普通模式**（`catalogEffective = false`，传进 `planAdapterDiscovery` 的 `catalog` 字段覆盖声明），于是详情页按 `primarySelection: "current-player"` 上报当前播放器。配套：`background.js` 的 `applyTabLocationChange` 只在 **pathname 变化**（列表 ↔ 详情）时清空该标签页候选；同一列表里切 `?modal_id=` 只换 query，候选继续累积。

**候选发送时机（2026-12-05 增补）**：`catalog` 逐卡上报必须区分"卡片已就绪"与"卡片还在渲染"——**未就绪的卡片不入列**：既没有取到封面、标题也仍等于 `document.title` 时，采集侧不发送、也不写去重表（`_pageResolverSent`），避免占位候选先占住 URL/`groupKey`。已入列的卡片随后补到封面时，允许一次 `update: true` 补发（同一 `groupKey`/页面地址），背景侧 `addMedia` 把它**合并**进已有候选、再推 `popupAddData` 刷新界面——这是合并语义而不是重复上报，弹窗里不得因此出现第二张卡；补发成功后不再重复发送。注意"拿到一张地址"不等于"拿到封面"：空封面经 URL 解析可能退化成页面地址（`absoluteImageUrl` 的坑见 [17 §3.8 K27](17-VERIFICATION.md)），这类值不应当作已就绪。

**不要往"放宽直链"的方向解决**：本轮曾试过把 generic 的 `capture.allowDirectStream` / `requireBlobSource` 翻成放宽直链，**已回滚**。两条测试钉住了现状：`tests/js/test_adapter_douyin.js` 第 **178** 行断言"通用路径必须没有直连源"，`tests/js/test_adapter_runtime.js` 第 **41** 行断言"生成物里应有一份 `requireId` 不为真、只认 blob 源的兜底声明"。generic 现在是 `allowDirectStream: false` + `requireBlobSource: true`；bilibili 是 `allowDirectStream: false` + `requireBlobSource: false` + `allowUnboundStream: true`——三个字段各管一件事。**验证**：把真实播放页存成 `fixtures/`，按 §8 写离线测试——B 站侧见 `tests/js/test_adapter_bilibili.js`（DASH 流目录 → 候选的逐条断言、`durl` 兜底走同一声明）。

### 5.7 `surface` 与捕获侧声明（2026-12-13）

**契约 A-123**：`surface: "capture"` 的适配器只服务桌面端捕获子系统；`build/gen-site-adapters.ps1` **不得**把它写入 `extension/site-adapters.json`，扩展侧因此永不按它采集；缺省 `surface` 等价于 `extension`，现有适配器行为不变；该声明不影响下载路径选择。

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `surface` | — | `"extension"`（缺省）或 `"capture"` |
| `capture.tlsHosts` | — | **只由捕获子系统读取**：需终止 TLS 的主机（支持 `*.` 通配） |
| `capture.bypassHosts` | — | **只由捕获子系统读取**：既不终止 TLS、也写入系统代理绕过列表的主机（B-704） |

**视频号声明**：`adapters/wechat-channels/adapter.json` 用 `surface: "capture"` + `resolve.engine: "builtin"` + `resolve.builtin: "wechat_channels"`，`match.hosts` 为捕获域名；`capture.tlsHosts` 为 `channels.weixin.qq.com` 与 `res.wx.qq.com`（含子域），`capture.bypassHosts` 为 `finder.video.qq.com`（含子域）。处理器落 `internal/adapter/wechat_channels.go`（A-109）。

**不得在捕获代码里硬编码域名**（A-102）：捕获子系统从适配器声明读取这两组主机；声明缺失时按「无捕获域名」处理并报错，**不猜默认值**。

**不参与下载路径选择**：`capture.tlsHosts` / `capture.bypassHosts` 只影响代理行为，不参与 P1~P6 的选择，与 A-118 不冲突——A-118 说的是 `resolve.engine` 不得声明下载路径，这里连解析器都没换（视频号是 `builtin`）。

**SA5 不因它落机制**：视频号是桌面侧 `builtin`（不是扩展侧 L2），§6 的「L2 代码如何进扩展包」本轮仍不解决。

**加载器口径（2026-12-13 实现）**：`surface: "capture"` 的适配器**不参与页面匹配**——`Set.Match` 跳过它、A-115 的域名冲突检查也跳过它（它的 `match.hosts` 只是「本适配器负责哪些主机」的记录，不改变任何页面地址交给谁解析）；`resolve.builtin` 必须已注册且属于本适配器，否则加载期报错（A-109 的正面实现）；加载器**不要求** capture 适配器必须声明主机（§5.7 没有这条要求），声明缺失时按「无捕获域名」报错、不猜默认值。捕获子系统通过 `adapter.Set.CaptureHosts()` 读取这两组主机，**装配层不得自己读 JSON 或写默认值**。

**已知例外：bridge 资产内部硬编码 `finder.video.qq.com`**。`internal/wechat/assets/wechat_channels_bridge.js`（[06 §4.3](06-WECHAT.md) 逐字节复用的资产）在页面内用它判断「当前地址是否是媒体 CDN」。这与适配器声明的 `capture.bypassHosts` 是**两件事**（前者是页面脚本如何识别媒体地址，后者是代理是否终止 TLS），且该资产由 `tests/js/test_wechat_channels_bridge.js` 逐字节钉住，**本轮不改**。若将来要改为声明驱动，必须同时改该测试并重新评估 §4.3 的复用决定。

## 6. 代码适配器（L2）

**当前没有任何适配器是 L2**：抖音曾按旧实现登记为 L2，核对后改为 L1（原因见 §10）。按 **契约 A-101**，能用声明表达的一律不得写 L2，所以 L2 应当是稀缺形态，而不是默认形态。

L2 代码**如何进入扩展包**目前**尚未定义**：§4.1 的生成步骤只往 `extension/` 写一个数据文件，扩展保持"源码即产物、无打包器"（[12 §9](12-CONVENTIONS.md) 的 `C9`）；把 `adapters/<id>/extension.js` 拷进扩展包会给扩展引入 JS 构建步骤，与 `C9` 直接冲突。该问题登记为 §12 的 `SA5`，**在第一个确实需要 L2 的站点出现之前不落机制**——为不存在的东西造构建步骤违反功能优先。**2026-12-13 重申**：视频号走桌面侧 `builtin`（A-109），不会触发 SA5，因此 SA5 本轮仍保持待确认。

### 6.1 扩展侧 `extension.js`

必须导出固定签名的函数，**只允许**使用传入参数，不读全局页面状态：

| 函数 | 签名 | 返回 |
| --- | --- | --- |
| `videoIdFromSignals` | `(signals: string[]) => string` | 视频 ID，取不到返回 `""` |
| `selectPrimaryIndex` | `(videos: Array<{index, rect, isPlaying}>) => number` | 主播放器下标，`-1` 表示无 |
| `candidateTitle` | `({nickname, description, videoId}) => string` | 标题 |
| `normalizePageUrl` | `(url: string, videoId: string) => string` | 规范化页面地址 |

**契约 A-108**：这四个函数**必须纯函数**——不访问 `document`、不发请求、不读 storage。信号由调用方收集后传入。这样它们可以被 `tests/js/` 直接单测，不需要浏览器环境。

### 6.2 桌面侧

**不引入 Go 插件机制**（Windows 上 `plugin` 包限制多且需要 CGO，与 [ADR-002](adr/ADR-002-go-wails.md) 的纯 Go 约束冲突）。桌面端只有两种形态：

| 形态 | 适用 |
| --- | --- |
| `resolve.engine = "yt-dlp"` + `errors` 映射 | 绝大多数定制，含抖音 |
| `resolve.engine = "builtin"` + `builtin: "<name>"` | 确需 Go 代码时（如视频号），代码放 `internal/adapter/<name>.go` |

**契约 A-109**：`internal/adapter/` 下的每个内置处理器，都必须在 `adapters/<site>/README.md` 与 `adapter.json` 中登记。**不允许**存在没有对应适配器目录的内置处理器。

## 7. 文档要求

### 7.1 `adapters/README.md`（索引）

必须包含一张表，每行一个适配器：

| 列 | 内容 |
| --- | --- |
| 站点 | `adapter.json` 的 `name` |
| ID | 目录名 |
| 层 | L1 / L2 |
| 定制原因 | 一句话 |
| 最后核对 | `updatedFor` |
| 文档 | 指向 `adapters/<id>/README.md` |

### 7.2 `adapters/<id>/README.md`（站点文档）

**契约 A-110**：每个适配器目录**必须**有 `README.md`，且必须包含以下小节：

| 小节 | 内容 |
| --- | --- |
| 匹配范围 | 域名、是否含子域、不覆盖什么 |
| 抓取方法 | 媒体地址是怎么拿到的，写清链路 |
| 字段映射 | 页面上哪个元素/接口 → 候选的哪个字段 |
| 与通用路径的差异 | 放宽了什么、收紧了什么、为什么 |
| 已知问题 | 当前未解决的行为 |
| 验证方法 | 手工步骤 + 对应 fixtures |
| 变更记录 | 日期、改了什么、依据 |

**契约 A-111**：站点文档里**禁止**写入真实 Cookie、签名 URL、账号信息或抓包原文。需要举例时用占位符。

## 8. 测试要求

**契约 A-112**：每个适配器**必须**有 `fixtures/`，且测试**离线可跑**——不访问真实站点。

| 层 | 测什么 | 新仓库落点（Go / JS） |
| --- | --- | --- |
| L1（桌面端消费） | 加载后匹配、URL 规则命中、错误映射 | `internal/adapter/adapter_test.go`（加载与字段）、`internal/adapter/<id>_test.go`、`adapters/<id>/fixtures/*.json` |
| L1（扩展侧消费） | 声明 → 候选的**纯函数**结果：身份与 canonical、容器选择、主播放器、直连流放宽、标题模板；`metadata` / `pageData` 的取值与路径方言 | `tests/js/test_adapter_<id>.js`（站点专项）；跨站点的声明契约与 `pageData` 引擎行为在 `tests/js/test_adapter_page_data.js`；生成物 ↔ 事实源一致性也在该文件（F 组，自动覆盖所有适配器） |
| L2 扩展侧 | §6.1 的四个纯函数 | `tests/js/test_adapter_<id>.js` |
| L2 桌面侧 | 内置处理器的解析结果 | `internal/adapter/<id>_test.go` |

> 技术栈是 Go + 原生 JS（[12 §5.1](12-CONVENTIONS.md) 的测试层次），**不引入 Python**。上表第一、三行的测试必须能在 `go test ./...` 下跑完。

**契约 A-113**：抖音的现有测试必须**按适配器归位**，不得散落在通用测试文件里。下表左列是**旧实现的 Python/JS 测试**（位于只读的旧项目），右列是归位目标：

| 旧实现的测试 | 归位到 |
| --- | --- |
| `test_candidate_presentation.js` 中的抖音部分 | `tests/js/test_adapter_douyin.js` |
| `test_popup_logic.js` 中的抖音部分 | `tests/js/test_adapter_douyin.js` |
| `test_media.py` 中的抖音部分 | `internal/adapter/douyin_test.go` |
| `test_extension.py` 中的抖音部分 | `internal/adapter/douyin_test.go` |

归位时**不得降低覆盖**：原断言数量必须全部保留（[07 §8](07-EXTENSION.md)）。

**阶段 3 的补充（同类归位）**：`tests/js/test_bilibili.js` 原本断言 `extension/catch-script/bilibili.js` 的通道形状，而 `catch-script/` 已按 [07 §2](07-EXTENSION.md) 取消，该文件长期以 SKIP 结束。bilibili 适配器落地后，原断言按本节口径迁到 **`tests/js/test_adapter_bilibili.js`** 并恢复为真实门禁：身份夹具逐例、DASH 流目录 → 候选（角色/画质/分组/标题/封面）、`durl` 兜底、DRM 判定、og 封面兜底。**无法等值迁移的三项**已在迁移文件头部写明原因：通道形状（`source` / `channel`，随 `catch-script/` 取消而消失）、`width`、`estimatedSize`（后两者由页面解析层与网络层提供，声明式候选不带）。原文件保留为历史占位，SKIP 文案指向迁移目标。

## 9. 与 `site_rules` 的区别

两者名字接近，语义完全不同，**不得混用**：

| | `adapters/<id>/adapter.json` | `site_rules` 表（[03 §2.5](03-DATA.md)） |
| --- | --- | --- |
| 归属 | 随程序分发的**内置**内容 | **用户**在设置里的开关 |
| 内容 | 怎么抓 | 抓不抓 |
| 存储 | 磁盘文件 | SQLite |
| 可变 | 由版本更新 | 用户随时改 |
| 作用域 | 发现与解析 | 是否在该站点工作 |

**优先级**：`site_rules` 判定为禁用时，**先于**适配器匹配生效——压根不进入发现流程。

## 10. 首个适配器：抖音

本节只记录**旧实现出处**——即每个规范字段是从旧项目的哪一行还原出来的，供移植时回溯。**字段的实际取值不在这里**：唯一事实源是 [`adapters/douyin/adapter.json`](../adapters/douyin/adapter.json)（契约 A-104）。

> 早先这里有一列"取值"，与 `adapter.json` 构成两处定义，并且**已经漂移**（此处写 `feed-item`，json 写 `[data-e2e="feed-item"]`）。按 A-104 删列：声明以 json 为准，本文只管"从哪来"。

| 规范字段 | 旧实现出处 |
| --- | --- |
| `match.hosts` | `content-script.js:311`、`media.py:242` |
| `identity.urlRules` | `media.py:243-248` |
| `identity.domSignals` | `content-script.js:185-189` |
| `identity.canonical` | `media.py:250` |
| `identity.requireId` | `content-script.js:402`（无 ID 直接 `continue`） |
| `capture.containers` | `content-script.js:182-183` |
| `capture.primarySelection` | `content-script.js:372` |
| `capture.allowDirectStream` / `requireBlobSource` | `content-script.js:389-390` |
| `title.template` / `title.fallback` | `content-script.js:321` / `:322` |
| `resolve.engine` 与新鲜 Cookie 要求 | `media.py:1934-1959` |
| `errors[0]` | `media.py:1937-1941` |
| `errors[1]` | `media.py:1942-1946` |
| `updatedFor` | —（`null`：**从未按新架构核对**） |

**层次：L1，且不得加 `codeReason`。** 早先这里写的是「L2 理由：`selectPrimaryIndex` 需要读取实时播放状态（`content-script.js:372`），无法用声明表达」——那是从旧实现照搬过来的判断，与 §5.1 直接冲突：`primarySelection` 的 `current-player` 取值就是「在多个 `<video>` 中选当前播放的那个」的**声明式**表达，§5.1 还把抖音点名为该取值的用例。

按 **契约 A-101**（能用 L1 表达的**禁止**写 L2）与 `T-ADP-01`（判据即「无越层声明（能用 L1 却写 L2）」），抖音所需的一切——`match.hosts`、`identity.urlRules`、`domSignals`、`canonical`、`requireId`、`capture.containers`、`primarySelection`、`allowDirectStream`/`requireBlobSource`、`title.template`/`fallback`——**都已在 `adapter.json` 中声明完毕，没有一项需要代码**。「谁在播、谁可见、谁已就绪」这类判断属于**通用发现代码**，由 `primarySelection` 的取值驱动，与站点无关；旧实现之所以写死 `videoIndex === douyinPrimaryIndex`，是因为旧版把站点判断放进了公共脚本，而新架构下这类分支按 **A-102** 只能待在适配器目录里——它已被声明覆盖，代码形态不再需要。

**迁移状态：已移植并真机验证（2026-12-01/02）。** 旧实现已按新架构核对：候选发现走声明（`identity`/`capture`/`primarySelection`），页面解析走 `pageData.hooks`（2026-12-01 落地）与 yt-dlp（`requiresFreshCookies`），分轨默认合并 2026-12-02 修复并真机 PASS（证据见 [17 §3.7/§3.8 K10](17-VERIFICATION.md)）。M12 已执行通过（[11 §5](11-ACCEPTANCE.md)）。

**信息流分页（2026-12-05 增补）**：只声明详情接口时，用户在推荐/关注流里往下滑不会产生新候选——信息流走的是分页接口，条目在 `aweme_list[]` 里（搜索在 `data[].aweme_info`）。`adapter.json` 的 `pageData.hooks` 现声明六条：详情、`web/module/feed`（两条，`itemsPath` 分别 `aweme_list[]` 与 `data[].aweme_list[]`，2026-12-09 补，匹配 v1/v2）、`aweme/v1/web/tab/feed`、`aweme/v1/web/aweme/post`、`aweme/v1/web/general/search/single`；后四条带 `itemsPath` + 条目级路径（`aweme_id` 作 `groupKeyPaths`，每条独立成组）。回归：`tests/js/test_adapter_douyin.js` 的 I 段（两条 feed 条目 → 两条视频候选、带音频的那条多一条音轨）、`tests/js/test_page_hook.js` 的 A 段（五条匹配串都下发给页面 hook）、`internal/adapter` 的 `TestLoad_RealAdapters`（hooks=6、feed 的 `itemsPath` 与 `groupKeyPaths` 已校验）。（2026-12-09 实测：候选一屏可达 60 条、28 个不同视频 ID；但**直链下载受 `*.douyinvod.com` 子域 302 阻断**，见 [17 K36](17-VERIFICATION.md)）

### 10.1 阶段 3 后续落地的适配器（2026-10-08 起）

真机首测暴露出「弹窗有候选但没有标题/封面」「DASH 站点只有裸分片」两类空白后，按 §11 的流程又陆续落了多个站点，**全部 L1（无 `extension.js`，A-101）**——唯一的例外是 2026-12-13 新增的**微信视频号**：它是桌面端 `builtin` + `surface: "capture"`，既不是 L1 也不是扩展侧 L2（§5.7）：

| 站点 | 声明 | 层次 | 核对情况 | 离线测试 |
| --- | --- | --- | --- | --- |
| 哔哩哔哩 | [`adapters/bilibili/adapter.json`](../adapters/bilibili/adapter.json) | L1 | 2026-10-08 按真实播放页核对（`__INITIAL_STATE__` 的标题/封面/bvid、`__playinfo__` 的 DASH 清单、`.up-name`、`h1.video-title`、`#bilibili-player`）；`durl` 兜底与 DRM 路径**未核对** | `tests/js/test_adapter_bilibili.js` |
| Vimeo | [`adapters/vimeo/adapter.json`](../adapters/vimeo/adapter.json) | L1 | 2026-12-04 重新核对：`playerConfig` 是包装对象（`{playerConfig:{…}}`），**`pageData` 声明路径必须带 `playerConfig.` 前缀**；观看页仍无 `playerConfig`（JS 外壳），改由 `pageData.request` 以 HTML 模式读 `player.vimeo.com/video/<id>` 播放器页（`html: true` + `scriptMarkers: ["playerConfig"]`，见 §5.5）；实测 `request.files` 只有 `hls`/`dash`（`progressive[]` 为空），DASH 地址是 `…/playlist.json`（JSON，不是 `.mpd`）；identity 改为三条 pattern 规则，把未列出的 `/<id>/<hash>` 哈希折进 `{id}`（两端 path/query 规则先命中会吞掉 `?h=`）；yt-dlp 侧 Vimeo 取 OAuth token 401（页面解析走 pageData） | `tests/js/test_adapter_vimeo.js` |
| Instagram | [`adapters/instagram/adapter.json`](../adapters/instagram/adapter.json) | L1 | 2026-12-05 核对（登录态）：**feed/Reels** 走 `pageData.hooks`（`itemsPath` 逐条 media，`titleTemplate` 拼 `@作者 · 文案`，`dashPath` 解析 DASH 档位与独立音频轨，单 hook 40 / 合计 200 条上限）；**帖子页**（`/p/<短码>/`、`/reel(s)/<短码>/`）是 SSR，数据只在内联 JSON（`adp_PolarisPostRootQueryRelayPreloader_*` → `xdt_api__v1__media__shortcode__web_info.items[]`），改用 `pageData.request` 的 HTML 模式取整页再抽（`html: true` + `scriptMarkers` + `credentials: include` + 标记键前缀路径）；登录墙下的 `og` 选择器、story、explore 仍未逐条核对 | `tests/js/test_adapter_instagram.js` |
| Behance | [`adapters/behance/adapter.json`](../adapters/behance/adapter.json) | L1 | 2026-12-04 核对：作品页 curl 直连/代理均 **403**（Cloudflare），Stealthy 浏览器 200（2.55 MB）——页面本身没有可下载地址，**视频是内嵌的播放器 iframe**（Vimeo `player.vimeo.com/video/<id>` 实测 2 个；自有视频是 Adobe CCV `www-ccv.adobe.io/v1/player/ccv/<ID>/embed`）。2026-12-05 **移除 `capture.allowUnboundStream`**：内嵌帧清单改由**子帧 `pageData` 通道**采集（Vimeo/CCV 各自的声明），本页裸分片按 B-205 默认隐藏；保留 `primarySelection: all` + `allowDirectStream`；封面/描述取 `og:image`/`og:title`（`pageData` 不声明） | `tests/js/test_adapter_behance.js` |
| Adobe CCV | [`adapters/ccv/adapter.json`](../adapters/ccv/adapter.json) | L1 | 2026-12-05 核对（实测证据）：Behance 作品页自有视频是 CCV 播放器 iframe，iframe 内联全局 `window.ccv$serverData`（标识符带 `$`）直接给出 `m3u8URL`（master，576/720/1080 三档）与 `mp4URL`（完整文件，3,202,457 字节；ffprobe h264 1024x576 + aac / 15.07s），两者未带 Referer/Cookie 直接 GET 均 200；`posterframe`/`duration`/`ccvid` 同在该全局。只声明 `pageData`（globals + 两条流，`path` 指向对象、`urlPaths` 取 `m3u8URL`/`mp4URL`）与直链放宽，**不声明裸流放行**；未在本机复测（离线任务） | `tests/js/test_adapter_ccv.js` |
| 新片场 | [`adapters/xinpianchang/adapter.json`](../adapters/xinpianchang/adapter.json) | L1 | **未人工核对**（`updatedFor: null`）：2026-10-17 依据调试采集（`debug/capture-20261017.jsonl`）——播放器 `<video src>` 是真实 MP4 直链；**该 CDN 只认带 `Range` 头的请求**（无 Range → 403，桌面端已由通用 `openMedia` 补 Range 重试覆盖，见 [05 §4.1](05-DOWNLOAD.md)），页面地址本身对非浏览器请求 403（页面解析不可行）；只覆盖 `capture`：允许直连流（主修复）、兜底放行裸媒体请求（仅对 MIME 为 `video/*`/`audio/*` 的无绑定裸请求生效）、**不声明裸流分轨**（单文件 MP4，拆轨会丢音轨，见 [adapter README](../adapters/xinpianchang/README.md) §2） | `tests/js/test_adapter_xinpianchang.js`（消费 `fixtures/identity.json`） |
| 微信视频号 | [`adapters/wechat-channels/adapter.json`](../adapters/wechat-channels/adapter.json) | **桌面端 `builtin` + `surface: "capture"`**（不是 L1/L2） | **未人工核对**（`updatedFor: null`）：2026-12-13 按 §5.7 与 [ADR-005](adr/ADR-005-wechat-capture.md) 落声明——`match.hosts` 为三条捕获域名及子域，`capture.tlsHosts` = `channels.weixin.qq.com` / `res.wx.qq.com`（含子域），`capture.bypassHosts` = `finder.video.qq.com`（含子域），`resolve.builtin` = `wechat_channels`；**不声明**任何页面侧段（候选来自捕获会话），不进生成物（A-123） | `internal/adapter/wechat_channels_test.go`、`internal/adapter/surface_test.go`、`tests/js/test_adapter_wechat_channels.js` |

表中前三个站点的**旧实现出处**不另开一节：它们的字段是从旧项目（`content-script.js` 的 Vimeo `playerConfig` 分支、`background.js` 的 Instagram `bytestart`/`efg` 处理、旧 `catch-script/bilibili.js` 的 `__playinfo__` 读取）还原后再按新架构重写的，逐项对照写在各站 `README.md` 的 §3「字段映射」与 §7「变更记录」里。新片场（2026-10-17）没有旧实现可移植——它是首个**纯为了放开通用约束**而建的声明（只覆盖 `capture`），依据是一次调试采集而不是人工核对，`updatedFor: null` 表示尚未按真实页面复核。**新站点不会自动获得这层覆盖**：每加一个适配器都要按 §11 第 9 步同步门禁。

## 11. 新增一个适配器的流程

1. 在 `adapters/` 下建 `<site-id>/` 目录。
2. 写 `adapter.json`，先只填 `match` + `identity`，跑通用路径。
3. 通用路径确实不足时，再补 `capture` / `title` / `resolve` / `errors`。
4. 仍不足且无法声明时才加 `extension.js`，并填 `codeReason`。
5. 写 `README.md`（§7.2 的七个小节）。
6. 把真实页面存成 `fixtures/`，写离线测试。
7. 在 `adapters/README.md` 索引表加一行。
8. 跑 `build/gen-site-adapters.ps1`（§4.1），确认 `extension/site-adapters.json` 已更新且未被手工修改。
9. 更新门禁里**写死了清单**的那两处（漏了会红，且是故意的）：`internal/adapter/adapter_test.go` 的 `TestLoad_RealAdapters`（适配器数量、目录名顺序、该站点的关键字段断言）与 `adapters/README.md` 的索引表及「最后核对」列。若该站点启用了 `pageData`，`tests/js/test_adapter_page_data.js` 的 F 组会自动把它纳入"源文件 ↔ 生成物"逐字比对，不需要改测试。
10. 按站点补离线测试：能声明化的行为写进 `tests/js/test_adapter_<id>.js`（或用通用引擎断言）；夹具一律脱敏（A-111）。

**禁止**：为了让某个站点通过，去改公共发现代码的分支。那些分支属于所有站点。

> **攻克采集本身**（拿登录态、过 WAF/签名、定位媒体直链）不在这条流程里——见项目级 skill [`.dsh/skills/liudi-verification/SKILL.md`](../.dsh/skills/liudi-verification/SKILL.md) 的全自动（Cookie 解密 + Scrapling）与半人工（开发者调试采集）流程；拿到稳定特征后再回到本文做声明式落地。

## 12. 待确认

| # | 项 | 何时确认 |
| --- | --- | --- |
| ~~SA1~~ | ~~首批适配器清单（除抖音、视频号外还移植哪些）~~ **已定**：阶段 3 落地 **哔哩哔哩、Vimeo、Instagram**（§10.1，全部 L1）——判据是"通用路径确实抓不到"：前两者把播放清单放在页面内 JSON（`__playinfo__` / `playerConfig`），Instagram 靠通用网络层还原分段地址；新片场 / ZCOOL 等只需通用后缀与类型规则，**不建适配器**（A-101） | 已解决（2026-10-08） |
| ~~SA2~~ | ~~`site-adapters.json` 由哪个构建步骤生成~~ **已定**：**新增独立脚本** `build/gen-site-adapters.ps1`（生成与 `-Check` 校验两用），**不并入** `build/check-go.ps1`、也不挂到 `wails build`；生成时机（改 `adapters/` 后、打包扩展前、提交门禁第 6 项）与「**阶段 2 不需要**、随阶段 3 的适配器体系首次落地」见 §4.1 | 已解决 |
| ~~SA3~~ | ~~适配器 `version` 与产品版本是否需要绑定~~ **已定：不绑定**。适配器必须能独立于产品版本更新——站点改版不会等我们的发版节奏（见 [13 §8](13-ROADMAP.md) 的 `R10`）。`version` 只表示该适配器自身声明的修订号 | 已解决 |
| ~~SA4~~ | ~~诊断页的适配器状态：`updatedFor` 为 `null` 显示「尚未核对」，距今过久显示「可能过期」~~ **已定（2026-12-13）**：阈值定为 **12 个月**——`updatedFor` 缺失 = 「尚未核对」，距今**超过 12 个月** = 「可能过期」，其余 = 「已核对」；`YYYY-MM` 按**月末**算（否则本月刚核对会立刻变「可能过期」），写法不认识一律按「尚未核对」。判定在 service 层（`internal/service/sites.go`），界面与诊断导出共用同一处规则 | 已解决 |
| SA5 | **L2 代码如何进入扩展包**：§4.1 只生成一个数据文件，而 `adapters/<id>/extension.js` 要被执行就必须进包（拷贝会引入 JS 构建步骤，与 [12 §9](12-CONVENTIONS.md) 的 `C9` 冲突）。见 §6。**2026-12-13：视频号是桌面侧 `builtin`，不触发本项；机制本轮不落** | 第一个确实需要 L2 的站点出现时 |
| SA6 | **新片场 / ZCOOL 走通用声明，而通用声明只认 blob 源**：`generic` 的 `capture.requireBlobSource: true`（§5 字段表）在判据里一旦命中就即刻按"有无 blob 源"作答，**直链一律不放行**。用户点名的六个站点里这两站没有专用声明（`SA1` 已按"只需通用规则"裁决），若真机上它们给的是直链 / m3u8，就会出现"一个候选都没有"。可选出路：**或**放宽通用约束、**或**给这两站补一份只覆盖 `capture` 的声明。注意放宽会影响**所有**未声明站点，必须同时加尺寸/时长过滤以免抓到广告小文件（按 §11 的保守流程走） | **新片场已按"补一份只覆盖 `capture` 的声明"解决**（2026-10-17，§10.1）：`adapters/xinpianchang/adapter.json` 放开 `allowDirectStream`（主修复）与 `allowUnboundStream`（仅对 MIME 为 `video/*`/`audio/*` 的无绑定裸请求兜底），未动 `generic`；**ZCOOL 部分仍未决**（真机核对后） |
