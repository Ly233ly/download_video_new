# 扩展弹窗 v2 · DOM 契约与尺寸基线

> 参考图：`design/popup-v2.html`（可交互样张）与 `design/screens/v2-*.png`（6 态 2× 截图）。
> 尺寸基线：`design/spec-v2.json`（**由实现实测导出**，`design/preview/shoot.py` 直接读它）。
> 验收：`python design/preview/shoot.py` → 六态截图 + 124 项几何断言（±2px）+ 59 项行为断言。
> 本文是结构约定的唯一权威；`extension/css/eagle-bridge.css` 与 `extension/js/eagle-bridge-ui.js` 必须同时满足。

## 画布

- `html, body.popupBody`：`600×574`，`overflow:hidden`；视口更窄/更矮时由 `fitCanvas()` 夹到视口。
- `#eagleBridgeRoot > .bridge-app`：`display:grid; grid-template-rows:48px 37px 1fr`。

## 结构（class / id 名唯一权威，2026-12-05 按实现核准）

```text
div.bridge-app
├── header.bridge-header                        48px，水平三栏
│   ├── .bridge-brand-lockup → img + h1.bridge-brand
│   ├── .bridge-page-context → strong#bridgePageTitle.bridge-page-title + span#bridgeDomain.bridge-domain
│   └── button#bridgeConnection.bridge-connection[data-state]
│       └── span.bridge-connection-dot + span#bridgeConnectionLabel
├── nav.bridge-nav                              37px
│   ├── button.bridge-nav-button[data-view=candidates] → span.bridge-tab-label + span#bridgeBadge-candidates.bridge-tab-badge
│   ├── button.bridge-nav-button[data-view=tasks]      → span.bridge-tab-label + span#bridgeBadge-tasks.bridge-tab-badge
│   └── button#bridgeSettingsToggle.bridge-nav-button.bridge-nav-gear → svg
├── div.bridge-content                          1fr，position:relative
│   ├── section#bridgePanel-candidates.bridge-panel[data-panel=candidates]
│   │   └── .bridge-split                      grid: 344px | minmax(0,1fr)
│   │       ├── aside.bridge-list-col
│   │       │   ├── .bridge-list-head          46px
│   │       │   │   ├── .bridge-list-titles → .bridge-list-title#bridgeSidebarTitle + .bridge-list-sub#bridgeListSub
│   │       │   │   └── .bridge-list-chips → button#bridgeBatchButton.bridge-chip[data-action=batch]
│   │       │   ├── .bridge-list-viewport      滚动容器（固定行高）
│   │       │   │   └── div#bridgeGroupList + div#bridgeCandidateEmpty（空态）
│   │       │   ├── .bridge-batch-bar#bridgeBatchBar[hidden]   38px，批量模式
│   │       │   └── .bridge-list-foot#bridgeListFoot           38px
│   │       │       └── button.bridge-link[data-action=toggle-segments]
│   │       └── section.bridge-detail-col
│   │           ├── section#bridgeInspector.bridge-inspector   滚动区（预览/标题/字段/媒体列表）
│   │           └── footer#bridgeCandidateFooter.bridge-footer 85.5px
│   │               ├── button.bridge-primary-button           228×36
│   │               └── p.bridge-legal-note
│   ├── section#bridgePanel-tasks.bridge-panel[data-panel=tasks]
│   │   └── .bridge-section-view
│   │       ├── .bridge-section-header         46px（h2 + p + .bridge-section-actions#bridgeTaskActions）
│   │       ├── .bridge-sync-warning#bridgeSyncWarning[hidden]
│   │       └── .bridge-list-viewport > div#bridgeTaskList.bridge-task-list
│   └── section#bridgeSettingsOverlay.bridge-panel.bridge-settings-overlay[hidden]
│       └── section.bridge-settings-panel      只覆盖右列（x=344，宽 256）；左侧候选保持可见
│           ├── header.bridge-settings-head → .bridge-settings-heading(h2 + .bridge-settings-note) + button#bridgeSettingsClose
│           ├── div#bridgeSettingsBody.bridge-settings-body（h2.bridge-sect 分组 + .bridge-setting-row）
│           └── footer.bridge-settings-foot
└── div#bridgeToast.bridge-toast
```

## 候选行（PF-A7：渲染窗口内每行 ≤ 3 个节点）

```text
div.bridge-row[role=option][data-group-id][data-index]
├──（缩略图 = 行自身 background-image，`data-row-image`；96×54 @ x=12/y=13）
├── span.bridge-row-text       data-title / data-meta → ::before 两行标题 / ::after 摘要
└── span.bridge-row-count      资源条数 pill（≤1 条隐藏；批量模式下改为「已选」）
```

- 行高 `80px`；文本区左 `120`、右 `120`（给条数 pill 让位）。
- 选中：`aria-selected=true` + `.bridge-row-selected`（浅蓝底 + 左侧 3px 竖条）。
- 技术/分片行：`.bridge-row-technical`（虚线框 + 灰底）。

## 尺寸基线（与 `design/spec-v2.json` 一致，±2px）

| 元素 | 值 | 元素 | 值 |
| --- | --- | --- | --- |
| 画布 | 600×574 | 左列 | 344 |
| 标题栏 | 48 | 右列 | 256 |
| 标签栏 | 37 | 列表头 | 46 |
| 候选行 | 80 | 缩略图 | 96×54（x=12） |
| 列表底栏 | 38 | 批量条 | 38 |
| 详情预览 | 228×100（双轨）/ 228×128.3（单轨） | 详情内边距 | 14 |
| 详情底栏 | 85.5 | 主按钮 | 228×36 |
| 设置抽屉 | 256（x=344，只盖右列） | 任务行 | 104 |
| 设置头/脚 | 48 / 36 | 关闭按钮 | 26×26 |

## 与参考图的已知差异（有意为之）

1. **任务行 104 而非 88**：真实任务行要同时放「标题 / 状态+进度 / 已处理或路径或错误」三行，88 会截断错误文案。
2. **双轨预览压矮到 100**：视频+音频分组多一个「音频」下拉，128 高度会让「文件名」被底栏裁掉。
3. **详情里不再重复「将在本机下载…」**：底栏已有一句同样的话，重复只占高度（桌面端不可用时才补一句原因）。
4. **窄视口（≤559px）上下堆叠**：Chrome 在窄窗口里会把弹窗压到 600 以下，此时双栏改成「候选在上 46% / 详情在下」，预览块隐藏、详情自身滚动（`design/screens/actual-narrow.png`）。
5. **设置是右列抽屉（256，不是参考图的 372 全屏浮层）**：参考图把设置画成盖住整块内容区；2026-12-05 用户明确要求「设置底下应该是当前正在显示的页面」，所以改成只覆盖右列、左侧候选保持可见可点，点外面或 Esc 关闭。
6. **详情面板按内容签名跳过重绘**：候选在无限流里持续增长时不再重建详情 DOM，轮播帖的「视频 1/N」列表因此保持滚动位置（`shoot.py` 的 60/60/60 断言）。
