# 架构决策记录

本目录记录重写过程中的重大架构决策。**已接受的 ADR 不得修改**；决策变更必须新增一份 ADR 并说明取代关系。

| # | 标题 | 状态 |
| --- | --- | --- |
| [ADR-001](ADR-001-full-rewrite.md) | 采用全量重写 | 已接受 |
| [ADR-002](ADR-002-go-wails.md) | 桌面端采用 Go + Wails + WebView2 | 已接受 |
| [ADR-003](ADR-003-simplified-security.md) | 安全模型简化为「防自己出错」 | 已接受 |
| [ADR-004](ADR-004-no-migration.md) | 数据不迁移，新库从 v1 开始 | 已接受 |
| [ADR-005](ADR-005-wechat-capture.md) | 视频号捕获：独立子进程、复用 bridge 与反向 ISAAC64 | 已接受 |
| [ADR-006](ADR-006-diagnostics-export.md) | 诊断导出：单文件 JSON、绑定 only、默认含脱敏日志尾部 | 已接受 |
| [ADR-007](ADR-007-redirect-same-registrable-domain.md) | 媒体取字节的重定向边界改为同注册域（eTLD+1） | 已接受 |

## 何时需要新增 ADR

| 触发条件 | 示例 |
| --- | --- |
| 变更已接受的决策 | 从前端框架 Svelte 改为 React |
| 引入新的结构性机制 | 新的进程间通信方式 |
| 改变信任边界 | 重新引入认证机制 |
| 改变进程模型 | 捕获代理改回同进程 |
| 改变持久化策略 | 允许某种秘密落盘 |

## 不需要 ADR

- 实现细节选择（在对应文档的待确认项中记录）
- 遵循既有决策的常规开发
- 缺陷修复
