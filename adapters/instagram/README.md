# Instagram

| | |
| --- | --- |
| ID | `instagram` |
| 层 | **L1（纯声明）**——短码规则、当前播放器选取、标题/封面都只在 `adapter.json` 里，按 A-101 不得写 L2；媒体直链由扩展侧通用引擎在 webRequest 层处理，不需要站点代码 |
| 状态 | **未核对（登录墙）**——2026-10-08 匿名抓取只拿到登录墙/JS 外壳，`og` 选择器无法在真实页面复验 |
| 声明 | [adapter.json](adapter.json) |

---

## 1. 匹配范围

`instagram.com` 与其全部子域。

覆盖：`/p/<短码>/`（帖子）、`/reel/<短码>/`、`/reels/<短码>/`、`/tv/<短码>/`（IGTV 遗留形态），短码字符集 `[A-Za-z0-9_-]`、长度 5–20；埋点与私有 API 参数（`?utm_source=…`、`?__a=1`、`?__d=dis`）不影响取码。

**不覆盖**：快照 `/stories/…`、个人主页 `/用户名/`、话题页 `/explore/…`——这些页面地址解析不出短码（`requireId: false`，候选仍会上报，但标题只能用页面级元数据）。

---

## 2. 抓取方法

Instagram 的媒体直链在 **webRequest 层**就能看到（`scontent*.cdninstagram.com` / `*.fbcdn.net`），地址带 `&bytestart=`/`&byteend=` 分段参数与 `efg` 参数；**URL 还原由扩展侧通用引擎完成，本适配器不参与**（也不需要 `extension.js`）。本适配器负责的是**身份与展示信息**（页面地址规范化、标题、封面）。

链路：

1. **选主播放器**——`primarySelection: current-player`；**不声明 `capture.containers`**（退回通用容器策略：`article`/`[role=dialog]`/`figure` 等）。
2. **解析身份**——`^/(?:p|reel|reels|tv)/([A-Za-z0-9_-]{5,20})/?` → `$1`；页面地址里没带短码时由文本规则从信号里抓 `instagram.com/p/…` 这类地址。
3. **规范化地址**为 `https://www.instagram.com/p/<短码>/`（`canonicalizePageUrl: true`；`/reel/`、`/tv/` 也会被改写成 `/p/`，短码相同即同一媒体）。
4. **通用 `<video>` 通道**——`allowDirectStream: true`：页面里的播放器是 blob 源，允许直连流只是为了让已经出现在 DOM 里的 http(s) 地址也能上报；真正可下载的分片地址来自 webRequest 层。
5. **不声明 `pageData`**——Instagram 没有稳定的页面内联清单，服务端注入的 JSON 结构随构建变化且（未登录时）根本取不到；按 A-121/A-122 老老实实不写，缺少这段声明时引擎自动降级。

---

## 3. 字段映射

| 候选字段 | 来源 |
| --- | --- |
| 标题 | `metadata.description`：`meta[property="og:title"]` → `og:description` → `meta[name="description"]`（`attribute: "content"`）；模板 `{description}`，兜底 `Instagram 媒体 <短码>` |
| 页面地址 | 规范化后的 `https://www.instagram.com/p/<短码>/` |
| 清晰度 | 不声明（webRequest 层的分片地址没有可靠画质字段） |
| 音轨 | 不声明（页面是合轨播放；分片合并由通用引擎按同一媒体归组） |
| 归组键 | 短码（`{id}` 即页面地址里的短码） |
| 封面 | `metadata.cover`：`meta[property="og:image"]`（`attribute: "content"`） |

---

## 4. 与通用路径的差异

| 项 | 通用 | Instagram | 原因 |
| --- | --- | --- | --- |
| 上报前提 | 必须有 blob 源 | **允许直连流**（`allowDirectStream: true`、`requireBlobSource: false`） | 登录墙/JS 外壳下 DOM 里可能既没有 blob 也没有 `<video>`，放宽后由 webRequest 层补足 |
| 播放器 | 全部上报 | **只上报主播放器** | 弹窗/嵌入页会同时挂多个播放器 |
| 身份 ID | 可选 | **可选**（`requireId: false`） | 主页/快照页取不到短码，但仍要能抓 webRequest 层直链 |
| 流来源 | `<video>` 的 `src`/`<source>` | **webRequest 层（通用引擎）** | 分片地址不在 DOM 里，且带分段参数需要还原 |
| pageData | 有就采 | **不声明** | 结构不稳定 + 未登录取不到（A-121/A-122） |

---

## 5. 已知问题

| # | 问题 | 状态 |
| --- | --- | --- |
| 1 | **未登录状态是登录墙**：2026-10-08 抓 `https://www.instagram.com/p/CqLM8bIrQzN/`（636942 字节）与 `/embed/captioned/`（637297 字节）都只有 JS 外壳——`<title>Instagram</title>`、meta 只有 8 个且与内容无关、`og:image`/`scontent`/`fbcdn`/`bytestart`/`application/ld+json` **全为 0 次**、没有 `<link rel=canonical>`。因此 **`og` 选择器全部无法核对**，`updatedFor` 填 `null` | 未核对 |
| 2 | 未登录时**标题与封面会缺失**（og 元数据不存在），候选标题退化为 `Instagram 媒体 <短码>`，封面为空——用户登录后应恢复 | 待验证（需登录会话） |
| 3 | 短码选择器按地址形态写，未经真实页面复验（抓取用的短码是构造的，无法证明该帖子存在） | 未核对 |
| 4 | `/reel/`、`/reels/`、`/tv/` 都被规范化成 `/p/<短码>/`：三种形态的短码空间实际互通，但若站点今后区分命名空间，规范化地址可能指向不存在的 `/p/` 地址 | 未解决 |
| 5 | 快照（`/stories/…`）与主页不产生 ID：这类页面的候选没有归组键，分类与命名依赖通用引擎 | 设计如此 |
| 6 | 不声明 `errors`：没有可靠的上游错误原文样本（未登录连页面都拿不到），按 A-112 只放真实用到的声明 | 设计如此 |
| 7 | 声明路径前缀问题对本适配器不适用（没有 `pageData`），但同批的 bilibili/vimeo 受影响，见各自 README | 记录 |

---

## 6. 验证方法

### 手工

1. **用已登录的浏览器**打开 `https://www.instagram.com/p/<真实短码>/` → 候选 ≥ 1，标题为帖子文案，封面为 `scontent*.cdninstagram.com` 图片。
2. 播放 Reel → webRequest 层应出现 `*.fbcdn.net`／`scontent*.cdninstagram.com` 分片，候选地址**不带** `&bytestart=`/`&byteend=`（通用引擎还原后）。
3. 打开 `https://www.instagram.com/stories/<用户名>/<数字>/` → 不产生带短码的候选；直链候选由通用路径给出。
4. 未登录复跑第 1 步 → 预期复现**已知问题 1/2**（无标题、无封面），此时不应报错误码，只是元数据缺失。
5. 若站点改版导致 `og` 标签消失 → 记录实际 meta 列表（`document.querySelectorAll("meta")` 的 `property`/`name`），据此修 `metadata`。

### 离线夹具

| 夹具 | 用途 | 消费它的测试 |
| --- | --- | --- |
| `fixtures/identity.json` | 页面地址/信号 → 短码（`/p/`、`/embed/`、`/reel/`、`/reels/`、`/tv/`、短码字符集、分享参数、`?__a=1`；负例：stories、个人主页、话题页、首页） | `tests/js/test_adapter_instagram.js`（主代理落地的离线引擎级测试） |

**没有** `page-data.json`（不声明 `pageData`）也没有 `errors.json`（不声明 `errors`）——按 A-112 只放真实用到的夹具。夹具全部离线、不访问站点。

`go test ./internal/adapter/` 会用真实加载器扫 `adapters/` 树校验本目录声明；注意该包里的 `TestLoad_RealAdapters`（`internal/adapter/adapter_test.go:20`）目前硬编码"期望 2 个适配器"，新增本目录后会失败，需要同步改成按 ID 集合断言。

---

## 7. 变更记录

| 日期 | 变更 | 依据 |
| --- | --- | --- |
| 2026-10-08 | 建立适配器：`identity`（`/p\|reel\|reels\|tv/<短码>` 路径规则 + 文本兜底）、`capture`（current-player、允许直连流、不声明 containers）、`metadata`（og:title/og:description/description + og:image）、**不写 `pageData`**；`updatedFor: null`；一个夹具 | 2026-10-08 匿名抓取 `https://www.instagram.com/p/CqLM8bIrQzN/` 与 `/embed/captioned/` 均为登录墙/JS 外壳（meta 8 个、og:image 0 次、无 canonical）→ og 选择器未核对；[14 §5.5](../docs/14-SITE-ADAPTERS.md)、§11；契约 A-101/A-107/A-110/A-111/A-112/A-121/A-122 |
