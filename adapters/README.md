# 站点适配器

本目录是「特定抓取方法」的**唯一事实源**。

规范：[docs/14-SITE-ADAPTERS.md](../docs/14-SITE-ADAPTERS.md)。**加新站点前先读规范 §11 的八步流程。**

---

## 索引

| 站点 | ID | 层 | 定制原因 | 最后核对 | 文档 |
| --- | --- | --- | --- | --- | --- |
| 通用兜底 | `generic` | L0 | 无匹配时生效，不针对任何站点 | — | — |
| 抖音 | `douyin` | L1 | 需从多个播放器中选主播放器（`primarySelection: current-player`）；需放宽通用路径「必须有 blob 源」的约束；ID 有路径/查询参数/类名三种来源 | **尚未核对** | [douyin](douyin/README.md) |
| 哔哩哔哩 | `bilibili` | L1 | 播放页 DOM 里没有可下载地址（MSE，`<video>` 只有 blob），DASH 清单只在页面内联的 `__playinfo__` 里、标题/封面/bvid 在 `__INITIAL_STATE__` 里；靠声明取流与画质即可，无需扩展侧代码 | **2026-10-08**（`durl` 兜底与 DRM 未核对） | [bilibili](bilibili/README.md) |
| Vimeo | `vimeo` | L1 | 播放清单只在 `player.vimeo.com` 帧的内联 `playerConfig` 里（观看页是 JS 外壳）；需允许直连流，并从多个 CDN 取同一份 HLS | **2026-10-08**（`progressive` 未核对） | [vimeo](vimeo/README.md) |
| Instagram | `instagram` | L1 | 只负责身份与展示信息（短码取 ID、规范化地址、og 标题/封面）；媒体直链由通用引擎在 webRequest 层还原并去掉分段参数，站点侧不需要代码 | **尚未核对**（未登录是登录墙） | [instagram](instagram/README.md) |
| 新片场 | `xinpianchang` | L1 | 需允许直连流与网络层裸流：播放器 `<video src>` 就是真实 MP4 直链，页面地址本身对非浏览器请求 403（页面解析不可行）；直链是单文件完整 MP4，**不**声明裸流分轨 | **尚未人工核对**（2026-10-17 调试采集证据，`updatedFor: null`） | [xinpianchang](xinpianchang/README.md) |
| 微信视频号 | `wechat-channels` | L2 | 需代理捕获与专用解密；媒体 CDN 必须绕过代理 | **尚未移植** | [docs/06-WECHAT.md](../docs/06-WECHAT.md) |

「最后核对」指**按真实页面人工验证过**的时间。旧实现还原出来的适配器一律为「尚未核对」，因为旧行为不等于新架构下已验证的行为。

层次按 **A-101** 从严判定：能用声明表达的**禁止**写 L2。抖音原先按旧实现登记为 L2，核对后确认它需要的每一项都能声明，因此改为 **L1**（[14 §10](../docs/14-SITE-ADAPTERS.md)），其行为由扩展侧的通用声明式引擎执行（`extension/js/eagle-bridge-candidate-logic.js` 里的 `adapter*` 函数），离线测试在 `tests/js/test_adapter_douyin.js`。

阶段 3 新增的三个站点同属 L1，测试分布如下（都只跑离线夹具，不访问站点）：

| 适配器 | 离线测试 |
| --- | --- |
| 抖音 | `tests/js/test_adapter_douyin.js`（声明层字段、匹配、身份、标题、源约束） |
| 哔哩哔哩 | `tests/js/test_adapter_bilibili.js`（身份夹具、`__playinfo__` DASH 流目录、`durl` 兜底、DRM、封面兜底） |
| Vimeo / Instagram | `tests/js/test_adapter_page_data.js`（F 组遍历 `adapters/*/adapter.json` 与生成物逐字比对；`pageData` 路径方言与流目录整形同在该文件） |

跨站点的声明契约（字段、路径方言、只读边界）统一由 `tests/js/test_adapter_page_data.js` 与 `tests/js/test_adapter_runtime.js` 覆盖。

---

## 目录约定

```
adapters/
  README.md              本文件
  generic/               通用兜底
  <site-id>/
    adapter.json         声明（唯一事实源，必填）
    README.md            站点文档（必填）
    extension.js         扩展侧代码（仅 L2，可选）
    fixtures/            离线测试夹具
```

**只允许出现以上文件名。** 草稿、截图、抓包、笔记一律不得留在这里——放 `fixtures/` 或移出仓库。

---

## 命名

| 对象 | 规则 | 示例 |
| --- | --- | --- |
| 目录名 | 主域名去公共后缀；全小写；只允许 `[a-z0-9-]` | `douyin.com` → `douyin` |
| 多词 | 用连字符，不用下划线 | `wechat-channels` |
| 声明文件 | 固定 `adapter.json` | — |
| 站点文档 | 固定 `README.md` | — |
| 扩展代码 | 固定 `extension.js` | — |
| 夹具 | `fixtures/<场景>.<ext>` | `feed-item.html` |

---

## 两端如何取用

| 端 | 来源 |
| --- | --- |
| 桌面端（Go） | 直接读本目录 |
| 扩展（MV3） | 读包内 `extension/site-adapters.json` |

`extension/site-adapters.json` 是**构建生成的**，从本目录抽取扩展所需字段（`id` / `name` / `version` / `updatedFor` / `match` / `identity` / `capture` / `title` / `metadata` / `pageData`；`resolve`、`errors`、`codeReason` 只给桌面端）。**禁止手工编辑**——改了也会被下次构建覆盖。

生成与校验：`powershell.exe -NoProfile -ExecutionPolicy Bypass -File build\gen-site-adapters.ps1`（生成）；加 `-Check` 只校验不一致（CI 用）。

加站点或改声明后必须重新构建，否则扩展侧不生效。

---

## 禁止

1. 在 `content-script.js`、`media.py` 等公共文件里写站点名判断——站点逻辑只属于本目录。
2. 在声明里加入与安全边界有关的字段（跳过校验、允许绝对路径等）。
3. 在声明或站点文档里写入真实 Cookie、签名 URL、账号信息、抓包原文。
4. 为了让某个站点通过而修改公共发现代码的分支——那些分支属于所有站点。

---

## 与 `site_rules` 的区别

| | 本目录 | `site_rules` 表 |
| --- | --- | --- |
| 归属 | 随程序分发的内置内容 | 用户在设置里的开关 |
| 内容 | **怎么抓** | **抓不抓** |
| 存储 | 磁盘文件 | SQLite |

用户禁用某站点时，在进入发现流程**之前**就已拦截，与本目录无关。
