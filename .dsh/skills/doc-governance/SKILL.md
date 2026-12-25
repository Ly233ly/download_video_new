---
name: doc-governance
description: 留底下载器 2.0 的任务收尾与文档治理流程。用于：任何任务完成前（改了代码/文档/扩展/前端之后）、新增或删除文档时、文档瘦身或重构时、准备提交前。按判断流决定"改不写文档、写到哪"，一键跑统一门禁（Check-All / Check-Docs），检查索引与引用、临时文件与过程报告，最后按模板汇报。触发词：收尾、更新文档、文档治理、瘦身、沉淀、提交前检查、门禁。
---

# 留底下载器：任务收尾与文档治理

> 项目根 `E:\AIWork\DSH\download_refactor`。本 skill 是**执行入口**；规范说明见 [`docs/18-DOC-GOVERNANCE.md`](../../../docs/18-DOC-GOVERNANCE.md)。规范与 skill 冲突时以 `docs/18` 和门禁脚本实际行为为准。

## 0. 何时用（触发时机）

- 任务完成前（无论改了代码、文档、扩展、前端还是配置）；
- 新增 / 删除 / 重命名文档之后；
- 文档瘦身、合并、重构之后；
- 准备提交前（在用户决定提交时）；
- 用户说"收尾 / 更新文档 / 文档治理 / 提交前检查"。

**不要**用它来做功能开发——它只负责"收尾与验证"。

## 1. 一键收尾（最快路径）

```powershell
# 项目根执行；全量（含 go test、前端、扩展，约 30 秒）
.\tools\Run-Finish-Task.ps1

# 日常快速（跳过 go test）
.\tools\Run-Finish-Task.ps1 -SkipSlow
```

脚本会：跑统一门禁 → 检查 CONTEXT 日期 / 过程报告 / 临时文件 → 打印收尾报告与需要人工确认的项。
**退出码 `0` 才允许说"完成"；非 0 必须修到 0，或明确报告为什么修不了。**

## 2. 判断流（回答 4 问，按答案执行）

### Q1 这次改了什么类型？

| 改动 | 至少跑 |
| --- | --- |
| Go 源码（`internal/`、`main.go`、`app.go`） | `go build ./...` + `go test -count=1 ./...` + 契约/品牌检查 |
| 扩展 / adapters / 生成器 | 扩展 34 个 node 测试 + `gen-site-adapters.ps1 -Check` |
| 前端 `frontend/` | `$env:CI='true'` + `pnpm test` |
| 仅文档（`.md`） | `Check-Docs.ps1` + markdownlint |
| 门禁脚本本身 | 先做负向测试（注入违规文件必须报错），再跑全量 |

### Q2 知识判断：改变架构事实 / 模块职责 / 开发规则了吗？

- **没有** → 不创建新文档，只在 `CONTEXT.md` 更新状态行。
- **有** → 找已有权威文档（`docs/18 §3` 职责表），**修改原文档**；不要新建平行文档。

### Q3 决策判断：是重要且长期保留的设计决策吗？

- 是 → 新建 `docs/adr/ADR-00x.md`（背景 / 决策 / 影响 / 替代方案）。
- 否 → 更新相关资料，或不保存。

### Q4 经验沉淀：是可复用的操作流程吗？

- 是 → 更新项目级 skill `.dsh/skills/liudi-verification/`；**不要**新建 `docs/NN-*.md`。
- 否 → 不保存（过程留在 git 历史）。

## 3. 检查清单（脚本之外的人工确认）

- [ ] 新增文档：`docs/NN-TITLE.md` 编号连续；已进 `README.md` 文档索引与 `CONTEXT.md` §5 文档地图；能被其他文档引用（Check-Docs 查孤儿/索引）。
- [ ] 删除文档：`git grep <文件名>` 引用清零，覆盖 `.md` / `.go` / `.js` / `.ps1`（含代码注释）。
- [ ] 改代码：`Finish-Task.ps1` 全绿；未验证边界写进 `docs/17-VERIFICATION.md` §3.8（`K-xx`）。
- [ ] 临时脚本/排查笔记：已删除或只放在 `%TEMP%`，没有留在仓库。
- [ ] 过程报告：没有新建 `phaseX-report.md` / 排查记录之类永久化文档。
- [ ] `CONTEXT.md`：「最后更新」是今天；§2 状态/§3 待办已刷新。
- [ ] git：不提交（提交时机由用户决定）。

## 4. 最常踩的 3 个坑

1. **PowerShell 5.1 + 无 BOM 的 .ps1**：中文解析失败、报假语法错。修：`[System.IO.File]::WriteAllText($p, $c, (New-Object System.Text.UTF8Encoding($true)))` 转 BOM。
2. **相对路径层级**：`docs/` 内互链用文件名；skill 在 `.dsh/skills/<name>/`，引用 docs 要 `../../../docs/`；README 引用 docs 用 `docs/NN-*.md`。
3. **契约表合并格式**：`docs/02` 定义行可能 `| B-101 · B-102 | ... |`；`docs/11` 覆盖单元格可能混编号与文字。编辑时保持分隔符（`·`、`、`）。

完整坑清单见 [`docs/18-DOC-GOVERNANCE.md`](../../../docs/18-DOC-GOVERNANCE.md) §7。

## 5. 收尾汇报模板

```text
改动：<一句话>
证据：<Finish-Task.ps1 的 RESULT / 关键门禁输出 / 测试数字 / 文件大小>
文档：<新增/修改/删除了哪些，进索引了吗>
未完成：<未验边界、阻塞项、需要用户配合的事>
git：<未提交（等用户决定）/ 已按用户要求提交并推送>
```

## 6. 与其它资产的关系

| 资产 | 作用 |
| --- | --- |
| `docs/18-DOC-GOVERNANCE.md` | 规范全文：判断流、目录规范、工具链、坑、自检清单 |
| `.dsh/skills/liudi-verification/` | 验证协议与站点攻克流程（不是文档治理） |
| `tools/Check-All.ps1` | 统一门禁入口（11 步） |
| `tools/Check-Docs.ps1` | 文档卫生 8 项 |
| `tools/Run-Finish-Task.ps1` | 本 skill 的一键收尾入口 |
