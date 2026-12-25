# AGENTS.md — AI 助手在本项目的强制规则

> 本文件是**硬性约定**，与 `CONTEXT.md`（项目现状）、`docs/12-CONVENTIONS.md`（工程约定）同级。
> 与它们冲突时以本文件为准（因为它约束的是助手的工作方式，不是产品行为）。

## 1. 必须使用 CodeGraph（不是可选）

本项目已建立 CodeGraph 索引（`.codegraph/`，见 §2 的同步命令）。

**任何「这是什么 / 在哪 / 怎么工作 / 改它会怎样」的问题，先查 CodeGraph，再考虑读文件或 grep。**

| 意图 | 用哪个 |
| --- | --- |
| 功能、架构、bug/任务的上下文 | **`codegraph_context`（首选）**——一次调用就返回入口点、相关符号与关键代码 |
| 看若干相关符号的源码 | **`codegraph_explore`**——一次调用按文件分组返回，别循环调 `codegraph_node` |
| 按名字找符号 | `codegraph_search` |
| 单个符号的签名/文档/实现 | `codegraph_node` |
| 谁调用它 | `codegraph_callers` |
| 它调用谁 | `codegraph_callees` |
| 改动的影响面 | `codegraph_impact` |
| 目录/文件结构 | `codegraph_files` |
| 索引是否新鲜 | `codegraph_status` |

**每一次调用都必须显式传 `projectPath`：**

```text
projectPath = E:\AIWork\DSH\download_refactor
```

CodeGraph MCP 是**全局单实例、不绑定项目**；省略 `projectPath` 会报 `No CodeGraph project is loaded`，或查到别的项目（本机还有 `codex_download`、`codex_daily`、`codex_yunjian`、`codex_test\free-code`、`houdini_chs` 等索引）。

### 什么时候才用 grep / read

只在以下情况绕过 CodeGraph（这是允许的，不是违规）：

- CodeGraph 不索引或索引不到的内容：JSON/声明文件（如 `adapters/*/adapter.json`、`extension/site-adapters.json`）、Markdown 文档、构建脚本、`wails.json` 等配置；
- 需要逐字节确认细节（行尾、BOM、哈希、编码）；
- CodeGraph 的跨文件解析是**按名字尽力匹配**，结果含糊时需要人工验证（它会返回多个候选）；
- 索引刚被破坏或明显过期、而用户正等着结论时的临时兜底（同时必须按 §2 修好索引）。

### 不要做的事

- 不要在能用 CodeGraph 一次回答的问题上，先跑 grep/read 摸索一圈——那是在重复索引已经做过的工作。
- 不要用 `codegraph_node` 逐个抓多个符号（每次都重读全部上下文），用一次 `codegraph_explore`。
- CodeGraph **不做正确性校验**：它给的是结构上下文，结论仍要由 `go build` / `go test` / `pnpm test` / 门禁脚本证明。

## 2. 必须随时更新 CodeGraph

**改完代码就同步索引**（新增/删除/重命名文件或符号、成片修改之后）：

```powershell
$cg = 'C:\Users\MSI\AppData\Local\codegraph\current\bin\codegraph.cmd'
& $cg sync 'E:\AIWork\DSH\download_refactor'     # 增量同步，通常 1~2 秒
```

| 情况 | 命令 |
| --- | --- |
| 日常增量 | `& $cg sync 'E:\AIWork\DSH\download_refactor'` |
| 大批量变更、索引明显过期、或 `sync` 结果可疑 | `& $cg index 'E:\AIWork\DSH\download_refactor'` |
| 报索引被锁（stale lock） | `& $cg unlock 'E:\AIWork\DSH\download_refactor'` |
| 看统计 | `& $cg status 'E:\AIWork\DSH\download_refactor'` |
| 命令行查符号（`query` 只吃位置参数是搜索词，路径必须用 `-p`） | `& $cg query <名字> -p 'E:\AIWork\DSH\download_refactor'` |

**自检索引是否新鲜（每次改完代码都要做一次）：** 对刚改动的符号名调用 `codegraph_search`——**搜不到就说明索引过期**，必须 sync。

**实测教训（务必记住）**：MCP 侧虽然有文件 watcher（写入后约 1 秒入索引），但**不能依赖它**。2026-10-16 实测本项目索引停在 10/7：`internal/service/service.go` 新增的 `SetSettingInt` 在索引里完全搜不到，而 `codegraph_status` 仍显示"正常"。手动 `sync` 后补上 64 个变更文件（+26 新增 / 38 修改）。

**索引基线**（2026-12-25 `status` 读数，供判断是否落后）：

```text
Files 340 · Nodes 8,622 · Edges 26,376 · DB 37.85 MB
go 227 · javascript 52 · typescript 31 · tsx 25 · python 3 · yaml 2
```

节点/文件数长期不动而代码在改，就是该 sync 的信号。

## 3. 交付前仍走项目既有门禁

CodeGraph 不替代验证。改完代码按 `docs/12-CONVENTIONS.md` §6.2 与本仓库习惯跑：

```powershell
gofmt -l internal ; go vet ./... ; go build ./... ; go test -count=1 ./...
& '.\tools\Check-ContractCoverage.ps1'      # 期望 RESULT: OK
& '.\tools\Check-BrandVersion.ps1'          # 期望 OK - all 4 sources report 2.0.0
& '.\build\gen-site-adapters.ps1' -Check    # 期望 up to date with adapters/
& '.\tools\Check-Docs.ps1'                  # 期望 RESULT: OK（文档卫生：断链/孤儿/索引/API 一致性）
& '.\tools\Check-All.ps1'                   # 统一入口：上面全部 + markdownlint + 扩展 34 个测试
```

前端（在 `frontend\`）：先 `$env:CI='true'` 再 `pnpm install`（否则 `ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY`），然后 `pnpm test`。

扩展（在仓库根）：`node tests\js\<file>.js` 逐个跑（34 个文件、CommonJS、无框架、不需装依赖）。**`pnpm test` 不包含它们**——它只跑 `frontend\` 的 vitest。改过 `extension/`、`adapters/` 或 `build\gen-site-adapters.ps1` 之后必须跑这一组。

**本机注意**：没有 `pwsh` 可执行名，用 `& '.\tools\X.ps1'` 直接调；PowerShell 读文件一律加 `-Encoding UTF8`（默认 ANSI 会把中文读成乱码且行号不可信）；用 .NET API 时传**绝对路径**（`[Environment]::CurrentDirectory` 是进程启动目录，不等于 `$PWD`）。

## 4. 其他硬约束

- **不要提交 git**：本仓库的工作区改动由用户自己决定何时提交（历史会话明确要求）。
- 改 Go 源码只用编辑工具（`read`/`edit`/`write`），**不要用 PowerShell 读写源码**——`Get-Content -Raw` + `Set-Content -Encoding utf8` 会注入 BOM、把中文变乱码、粘连注释行（本项目已因此毁过一次未纳入 git 的测试文件）。

## 5. 文档生命周期（硬规则）

**判断流（每次任务收尾前执行）：**

1. **是否改变已有的架构事实、模块职责或开发规则？**
   - 没有 → **不创建新文档**；需要时只更新 `CONTEXT.md` 的状态行。
   - 有 → 找到已有的权威文档，**优先修改原文档**（更新优先于新增）。
2. **是否属于重要且需要长期保留的设计决策？**
   - 是 → 新建 `docs/adr/ADR-00x.md`（背景 / 决策 / 影响 / 替代方案）。
   - 否 → 更新相关资料，或者不保存。
3. **检查重复、过期、失效和互相矛盾的知识**，并运行相关验证（`tools\Check-All.ps1`）。

**三铁律**：更新优先于新增；替代优先于叠加；删除优先于无意义的归档。

**任务过程文档不永久化**：阶段报告、排查笔记、临时测试脚本不属于永久知识；值得留下的只有架构决策（`docs/adr/`）、重要经验与操作流程（项目级 skill `.dsh/skills/liudi-verification/`）、必要开发规则（`docs/` 规范）。删除前确认引用清零（`tools\Check-Docs.ps1` 会查断链）。

**收尾动作（不可跳过）：**

1. 更新 `CONTEXT.md` 的「最后更新」与 §2/§3；
2. 有未验边界或失败记录 → 写进 `docs/17-VERIFICATION.md` §3.8（`K-xx`），不隐藏；
3. 跑 `tools\Run-Finish-Task.ps1`（= Check-All + 收尾检查；或至少 `tools\Check-Docs.ps1` + 相关门禁），全绿才算完成。任务收尾时优先加载 `doc-governance` skill 按流程执行。

> 判断流、目录规范、门禁命令与自检清单的完整展开见 [`docs/18-DOC-GOVERNANCE.md`](docs/18-DOC-GOVERNANCE.md)。
