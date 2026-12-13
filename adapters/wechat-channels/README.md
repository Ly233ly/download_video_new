# 微信视频号

| | |
| --- | --- |
| ID | `wechat-channels` |
| 形态 | `surface: "capture"` + `resolve.engine: "builtin"`（`wechat_channels`）——**桌面侧内置处理器**，不是 [14 §6](../../docs/14-SITE-ADAPTERS.md) 的扩展侧 L2 |
| 状态 | **尚未核对**（`updatedFor: null`）。本适配器**没有旧实现可移植**，字段来源是规范声明而非抓包或真机结果 |
| 声明 | [adapter.json](adapter.json) |
| 规范 | [14 §5.7](../../docs/14-SITE-ADAPTERS.md)（契约 A-123 / A-109 / A-102）；捕获机制见 [06-WECHAT](../../docs/06-WECHAT.md) |

---

## 1. 匹配范围

六条主机规则，三条域名各带一条裸域 + 一条 `*.` 通配（`*.` 只覆盖子域，不含裸域——[14 §5](../../docs/14-SITE-ADAPTERS.md)）：

| 域名 | 含子域 | 在捕获侧的职责 |
| --- | --- | --- |
| `channels.weixin.qq.com` | ✓ | 视频号网页本体：**终止 TLS**、注入 bridge（[06 §2.1](../../docs/06-WECHAT.md)） |
| `res.wx.qq.com` | ✓ | 页面已引用的 `finder*` 脚本：**终止 TLS**、做脚本插桩（[06 §2.1](../../docs/06-WECHAT.md)） |
| `finder.video.qq.com` | ✓ | 媒体 CDN：**不终止 TLS**，并写入系统代理绕过列表（B-704） |

**不覆盖**：微信客户端内的原生视频号（不在浏览器里，没有代理可写）、公众号图文页、以及 `match.hosts` 之外的任何 `*.qq.com` / `*.weixin.qq.com` 主机。

> **这六条规则不参与下载路径选择**：`surface: "capture"` 的适配器会被 `internal/adapter.Set.Match` 跳过（A-118、A-123）。它们在这里的作用只是把"本适配器负责哪些域名"写在同一处，供捕获侧与人工核对对照。

## 2. 抓取方法

**媒体地址不来自页面解析，来自桌面端捕获会话。** 视频号的播放清单与地址是页面脚本运行时算出来的，DOM 里没有可下载地址，也没有可供 yt-dlp 复现的公开接口；捕获链路（[06 §2](../../docs/06-WECHAT.md)、[ADR-005](../../docs/adr/ADR-005-wechat-capture.md)）：

1. 捕获子系统在本机回环地址上起代理（B-703），由用户显式开启（不是"检测到站点自动切换"，A-117）。
2. 代理对 `capture.tlsHosts` 的主机**终止 TLS**：注入 bridge，并在 `res.wx.qq.com` 上对页面已引用的 `finder*` 脚本做插桩。
3. 对 `capture.bypassHosts` 的主机**不终止 TLS**，同时写入系统代理绕过列表——媒体 CDN 因此走直连（B-704）。
4. 候选（内容 ID、媒体地址、解密上下文）由捕获会话经协议回传父进程，父进程内存里只留视图（[04 §5.3](../../docs/04-INTERFACES.md)）。

本适配器在其中只提供**域名**与**处理器名**两项；它不产出页面候选，也不决定这条流怎么下载。

## 3. 字段映射

**本适配器不存在"页面元素 → 候选字段"的映射**，如实列出它声明的每个字段被谁消费：

| 声明 | 消费方 | 用途 |
| --- | --- | --- |
| `surface: "capture"` | 桌面端加载器（`internal/adapter`）、生成器 | 标记"只服务捕获侧"：不进 `extension/site-adapters.json`（A-123） |
| `match.hosts` | 桌面端加载器 | 必填集合；捕获侧不读它（捕获侧读下面两组） |
| `capture.tlsHosts` | **捕获子系统**（`internal/capture`） | 需终止 TLS 的主机 |
| `capture.bypassHosts` | **捕获子系统**（`internal/capture`） | 既不终止 TLS、又写入代理绕过列表的主机 |
| `resolve.engine` / `resolve.builtin` | 桌面端加载器、处理器注册表 | 指到 `internal/adapter/wechat_channels.go`（A-109） |

加载器把两组主机暴露成**只读**访问：`(*Adapter).CaptureHosts()` 与汇总全部捕获适配器的 `(*Set).CaptureHosts()`，返回的都是副本（捕获侧改不到已加载的声明）。两者都**不参与** P1~P6 的下载路径选择（A-118）。

**没有声明的段及其原因**：`identity` / `title` / `metadata` / `pageData` / `capture.containers` / `capture.primarySelection` 全部不声明——它们描述的是"页面上怎么找候选"，而视频号的候选来自捕获会话。`errors` 也不声明：捕获侧的错误是协议错误码（`internal/wechat` 的 `Code*`），不是 yt-dlp 的原文，用 `errors[].match` 去猜上游文本没有依据。

## 4. 与通用路径的差异

| 差异 | 依据 |
| --- | --- |
| 整个适配器**不进** `extension/site-adapters.json`：扩展永不按这三个域名采集 | A-123 |
| **不参与** `Set.Match`（下载/页面解析的适配器选择）：这三个域名不改变页面地址交给谁解析 | A-118、A-123 |
| `resolve.engine` 是 `builtin` 而不是 `yt-dlp`：没有上游解析器可指；处理器也不实现下载解析 | [14 §5.7](../../docs/14-SITE-ADAPTERS.md)、A-109 |
| 域名只写在这里，捕获代码里不硬编码（A-102）；声明缺失时捕获侧报错、不猜默认值 | A-102、T-ADP-12 |

## 5. 已知问题

1. **尚未按真实页面核对**：三个域名与"哪个终止 TLS / 哪个绕过"的划分来自 [06 §2.1](../../docs/06-WECHAT.md) 的规范声明，本轮没有复核真实流量。核对后把 `updatedFor` 改成 `YYYY-MM`。
2. **没有 `fixtures/`**：A-112 要求适配器带离线夹具，但本适配器没有任何页面/响应可回放（候选来自捕获会话，夹具只能重复 `adapter.json` 的内容，反而会与唯一事实源漂移）。捕获侧需要夹具时应落在捕获子系统的测试里，用**行内声明**而不是复制本文件。
3. **捕获子系统尚在并行落地**：`internal/capture`、`internal/wechat`、`internal/proxy` 与装配层（把 `Set.CaptureHosts()` 填进 `capture.Options`）由其它工作项负责；在那之前本适配器只被加载与校验，没有运行时消费方。
4. `adapters/README.md` 的索引行已在 2026-12-13 同步（层改为桌面端 `builtin`、文档指向本文件）。`docs/` 里若仍把视频号登记为 L2 或指向旧实现（例如 [14 §10](../../docs/14-SITE-ADAPTERS.md) 的站点表），属文档负责人的范围，本轮不改。

## 6. 验证方法

离线（不访问站点、不需要浏览器）：

```powershell
$env:Path = 'C:\Users\MSI\go-sdk\go\bin;C:\Users\MSI\go\bin;' + $env:Path
go test -count=1 -run 'WechatChannels|Surface|SetMatch|Builtin|CaptureSubsystem' ./internal/adapter/...
& '.\build\gen-site-adapters.ps1' -Check      # 期望 RESULT: OK，且产物里没有 wechat-channels
node tests\js\test_adapter_wechat_channels.js  # 生成物跳过 + 扩展不按捕获域名采集（T-ADP-12）
```

手工（待捕获子系统落地后）：开启捕获 → 打开一个视频号网页播放视频 → 界面出现候选；随后关闭捕获，确认系统代理已恢复（[06 §7.4](../../docs/06-WECHAT.md)）。

## 7. 变更记录

| 日期 | 改动 | 依据 |
| --- | --- | --- |
| 2026-12-13 | 新建适配器：`surface: "capture"`、三个域名的两组捕获主机、`builtin` 处理器 `wechat_channels`；生成器跳过 capture surface；加载器新增 `surface` 与两组主机的解析/校验、`CaptureHosts()` 只读访问 | [14 §5.7](../../docs/14-SITE-ADAPTERS.md)、[11 §2.11](../../docs/11-ACCEPTANCE.md) 的 T-ADP-11 / T-ADP-12 |
