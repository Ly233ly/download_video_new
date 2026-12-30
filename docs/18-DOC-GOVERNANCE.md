# 18 · 文档治理与验证自动化（Agent 执行手册）

> **给接手的 agent。** 读完后你应该能回答四件事：一个任务要不要写文档、写到哪；怎么验证"真的成立"；经验怎么沉淀；哪里是坑。
>
> 产品行为与契约以 `docs/01–17` 为准；本手册只讲**治理文档、验证结果、沉淀经验**的流程。
> 执行细节的权威脚本是 `tools/` 下的检查器；本手册与脚本冲突时，以脚本实际行为为准（并顺手修文档）。

## 1. 快速上手

```text
接手项目 → 读 CONTEXT.md → 读 AGENTS.md → 读本手册 §2/§4 → 读对应规范 → 干活 → 跑 tools\Check-All.ps1 → 收尾
```

三条不可协商的底线：

1. **更新优先于新增，替代优先于叠加，删除优先于无意义的归档。**
2. **"我改完了"不算数，"门禁全绿 + 外部证据"才算数**（AGENTS.md §3 的脚本、git 历史、ffprobe 等第三方工具）。
3. **任务过程文档不永久化**：阶段报告、排查笔记、临时脚本不入库；值得留下的只有规范、ADR、skill、CONTEXT 状态。

## 2. 每轮任务收尾的判断流（5 分钟）

### 2.1 知识判断：改变架构事实 / 模块职责 / 开发规则了吗？

- **没有** → 不创建新文档；需要时只更新 `CONTEXT.md` 的状态行。
- **有** → 先找已有权威文档（§3 的职责表），**修改原文档**；不要新建平行文档。

### 2.2 决策判断：是重要且长期保留的设计决策吗？

- 是 → 新建 `docs/adr/ADR-00x.md`：背景 / 决策 / 影响 / 替代方案。
- 否 → 更新相关资料，或不保存。

### 2.3 一致性检查：与现存知识矛盾吗？

- 同一条知识只允许一个权威位置；其余位置引用它，不复制。
- 检查是否产生重复段落、过期描述、失效引用、互相矛盾的说法。
- 删除任何文档前：`git grep <文件名>` 确认引用清零（包括 `.go` / `.js` 注释里的引用），再跑 `tools\Check-Docs.ps1`。

### 2.4 经验沉淀：这是可复用的操作流程吗？

- 是 → 更新项目级 skill（§6）；**不要**为它新建 `docs/NN-*.md`。
- 否 → 不保存（过程留在 git 历史）。

### 2.5 验证收尾

- 跑 `tools\Check-All.ps1`；或至少 `tools\Check-Docs.ps1` + 与本次改动相关的门禁。
- 未验证的边界写进 `docs/17-VERIFICATION.md` §3.8（`K-xx`），不隐藏。

## 3. 文档体系与职责边界

| 类型 | 位置 | 写什么 | 不写什么 |
| --- | --- | --- | --- |
| 稳定规范 | `docs/NN-TITLE.md`（01–18） | 架构、行为契约、数据、接口、下载、扩展、验收、约定、文档治理 | 过程流水、临时结论 |
| 决策记录 | `docs/adr/ADR-00x.md` | 一次重要决策的背景/决策/影响/替代方案 | 产品行为细节（引用规范） |
| 当前状态 | `CONTEXT.md` | 现在在哪、下一步、环境、红线 | 规范内容（只引用） |
| 助手规则 | `AGENTS.md` | 助手必须遵守的硬规则（CodeGraph/门禁/文档生命周期） | 产品行为 |
| 操作手册 | `.dsh/skills/liudi-verification/SKILL.md` | 可执行的验证/攻克流程、门禁命令、实测坑 | 架构契约、决策理由 |
| 用户文档 | `README.md` | 用户需求、架构图、安装、文档索引、目录结构 | agent 内部规则 |
| 实测记录 | `docs/baseline.md`、`docs/handover.md` | 历史基线、交接现场手册 | 新规范（应回写规范） |
| 过程报告 | 不建文件 | — | `phaseX-report.md` 之类（git 历史可查） |

**判定口诀**：架构/契约 → `docs/`；决策 → `docs/adr/`；可执行流程 → skill；当前状态 → `CONTEXT.md`；其余不保存。

## 4. 目录结构规范

顶层目录与文件按**白名单**管理：新增顶层条目必须同时更新 `README.md` 的「目录结构」树与下表。**门禁实际能力（2026-12-30 核实）**：`tools/Check-Docs.ps1` 的第 8 项只校「必需目录存在（`docs` `tools` `internal` `extension` `adapters` `frontend` `build` `tests` `design` `media-tools`）+ docs 顶层命名 + tools 脚本命名（WARN）」，**不校顶层白名单、也不校 README 目录树**——新增顶层目录不会被门禁拦下，只能靠本表与 README 人工同步。

| 顶层 | 职责 | 入库 |
| --- | --- | --- |
| `internal/` | Go 业务代码（16 包，按职责分） | 是 |
| `frontend/` | React 19 前端工程 | 源码/锁文件是；`dist/`、`node_modules/` 否 |
| `extension/` | MV3 扩展源码（`site-adapters.json` 是生成物） | 是 |
| `adapters/` | 站点声明（唯一事实源） | 是 |
| `tools/` | 门禁脚本（`Check-*.ps1`、`verify/`） | 是 |
| `tests/js/` | 扩展测试（CommonJS，node 直跑） | 是 |
| `cmd/` | 捕获子进程入口（`liudi-capture/`） | 是 |
| `installer/` | Inno Setup 安装脚本（`setup.iss`、`ChineseSimplified.isl`） | 是 |
| `licenses/` | 第三方许可证文本（GPL-3.0 / FFmpeg / yt-dlp / Deno） | 是 |
| `media-tools/` | FFmpeg / FFprobe / yt-dlp / Deno 二进制 | 二进制否；3 个清单文本是 |
| `docs/` | 规范 01–18 + `adr/` + baseline/handover | 是 |
| `dist/` | 分发与验证产物（`release/` · `verify-installer/` · `verify-shots/` · `使用说明.txt`） | **否**（实测 `git ls-files dist` = 0 条：`.gitignore` 第 6 行的 `dist/` 未锚定、整目录被忽略，与 §7 第 9 条的要求不符，见 [17 K69](17-VERIFICATION.md)） |
| `design/` | 界面设计稿 | 是 |
| `build/` | 构建脚本与产物目录（产物 `bin/` 不入库） | 脚本是；`bin/`、`secrets/` 否 |
| `.dsh/skills/` | 项目级 skill | 是 |
| `.tmp/` | 本地临时目录（当前为空） | 否 |
| `.codegraph/` | CodeGraph 本地索引 | 否 |

命名规则：

- `docs/NN-TITLE.md`：NN 两位数字、**连续**；非编号文件只允许 `baseline.md` / `handover.md`。
- `tools/`：检查器 `Check-*.ps1`、生成器 `Gen-*.ps1`，只读不写文件；一次性排查脚本放 `%TEMP%`，不进仓库。
- 扩展测试 `tests/js/test_*.js`；夹具放 `tests/js/fixtures/`。

## 5. 验证自动化工具链

### 5.1 统一入口（收尾必跑）

**推荐**：`.\tools\Run-Finish-Task.ps1`（= 下面 11 步门禁 + 收尾附加检查：CONTEXT 日期 / 过程报告 / 临时文件 / docs 与 skill 变更 / skill frontmatter；退出码 0 才算完成）。等价门禁入口是 `Check-All.ps1`：

```powershell
.\tools\Run-Finish-Task.ps1      # 一键收尾（推荐）
.\tools\Check-All.ps1            # 仅门禁：全量 11 步（含 go test，约 30 秒）
.\tools\Check-All.ps1 -SkipSlow  # 跳过 go test，日常快速检查
```

| # | 步骤 | 期望 |
| --- | --- | --- |
| 1 | `gofmt -l internal` | 无输出（2026-12-24 起已全绿；历史 8 个 CRLF 基线文件见 [17 K54](17-VERIFICATION.md)） |
| 2 | `go vet ./...` | 退出码 0（若出现 `frontend/node_modules` 内包的报错，改用 `go vet ./ ./internal/...`，见 [12 §1.1](12-CONVENTIONS.md) 的历史坑） |
| 3 | `go build ./...` | 退出码 0 |
| 4 | `go test -count=1 ./...` | `internal/` 16 包全 ok（`go list ./...` 共 19 个包，另 3 个无测试文件） |
| 5 | `Check-ContractCoverage.ps1` | `RESULT: OK`（B 120/120 · P 10/10 · A 23/23） |
| 6 | `Check-BrandVersion.ps1` | `OK - all 4 sources report 2.0.0` |
| 7 | `gen-site-adapters.ps1 -Check` | `up to date with adapters/` |
| 8 | `Check-Docs.ps1` | `RESULT: OK`（0 FAIL；当前 1 条既有 WARN：`Build-Installer.ps1` 命名） |
| 9 | markdownlint（`frontend` 的 `markdownlint-cli2`） | 0 issues（当前 43 个 md） |
| 10 | 前端 `pnpm test`（`frontend/`） | 340 tests 全过（18 个文件，`$env:CI='true'`；2026-12-30 实测） |
| 11 | 扩展 `node tests\js\*.js` | 34 个文件全 PASS |

**按改动类型的最小检查集**（先跑这些，收尾再跑 Check-All）：

| 改动 | 至少跑 |
| --- | --- |
| Go 源码 | `go build ./...` + `go test -count=1 ./...` + 契约/品牌检查 |
| 扩展 / adapters / 生成器 | 扩展 34 个 node 测试 + `gen-site-adapters.ps1 -Check` |
| 前端 `frontend/` | `$env:CI='true'` + `pnpm test` |
| 文档（仅 md） | `Check-Docs.ps1` + markdownlint |
| 门禁脚本本身 | 负向测试（§5.4）后再跑一次全量 |

### 5.2 单项检查

```powershell
.\tools\Check-Docs.ps1                 # 文档卫生 8 项
.\tools\Check-ContractCoverage.ps1     # 契约编号定义/覆盖/引用
.\tools\Check-BrandVersion.ps1         # 4 处版本源一致
.\build\gen-site-adapters.ps1 -Check   # 适配器生成物最新
```

`Check-Docs.ps1` 的 8 项检查（FAIL 必须修，WARN 需判断）：断链、孤儿文档、README 索引、`CONTEXT.md` 最后更新日期、重复 `##` 标题、docs 编号连续、API 一致性（`internal/api/routes.go` ↔ `docs/04`）、目录结构（必需目录存在 + docs 顶层命名 + tools 脚本命名 WARN；**不校**顶层白名单与 README 目录树）。

### 5.3 退出码约定

`0` 通过；`1` 失败；`2` 有源读不到（**不得视为通过**）。不要用 `Write-Error` 让脚本中断——失败继续跑完、汇总后返回退出码。

### 5.4 负向测试：先证明检查器真的会报错

新增或修改检查器后，注入一个已知违规文件验证它能发现（例如在 `docs/` 放 `99-TEMP-SELFTEST.md` → 应报孤儿/未索引/编号缺号），删掉后恢复 `RESULT: OK`。没有负向测试的检查器不可信。

## 6. skill 沉淀

- **何时写 skill**：操作流程跨任务复用（验证协议、站点攻克、门禁、坑清单），且需要其他 agent 照着执行。
- **位置与格式**：`.dsh/skills/<name>/SKILL.md`；frontmatter 必须有 `name`（kebab-case）与 `description`（说明何时触发）；大内容拆 `references/`，脚本放 `scripts/`。
- **何时写 docs 而不是 skill**：架构事实、行为契约、数据/接口规格 → `docs/`；重要决策 → `docs/adr/`。
- **更新方式**：直接改 SKILL.md，保持"索引 + 渐进披露"结构；收尾清单在 skill §8。
- **现有 skill**：`liudi-verification`（验证协议与站点攻克）、`doc-governance`（本手册的执行入口：判断流 + 一键收尾 + 汇报模板）。DSH 会话技能目录会实时发现 `.dsh/skills/<name>/SKILL.md`，任务匹配时自动加载。

## 7. 常见坑（都是实测踩过的）

1. **PowerShell 5.1 + 无 BOM 的 .ps1**：`read`/`edit` 工具写出的脚本无 BOM，含中文会按 ANSI 解码，报「字符串缺少终止符」等假语法错。修：写完后用 `[System.IO.File]::WriteAllText($p, $c, (New-Object System.Text.UTF8Encoding($true)))` 转 BOM 再运行。
2. **相对路径层级**：`docs/` 内互链直接用文件名（`05-DOWNLOAD.md`）；skill 在 `.dsh/skills/<name>/`，引用 docs 要 `../../../docs/`；README 引用 docs 用 `docs/NN-*.md`。改完跑 `Check-Docs`。
3. **契约表合并格式**：`docs/02` 的定义行可能形如 `| B-101 · B-102 | ... |`；`docs/11` 的覆盖单元格可能混合编号与文字。编辑时保持这些分隔符（`·`、`、`），否则契约检查会误报。
4. **markdownlint**：表格前后要空行；围栏必须写语言（`text`/`powershell` 等）；blockquote 内的空行用 `>` 承接；重复标题只允许在同级不重复（`MD024 siblings_only`）。自动修复用 `--fix`，但表格空行需手工补。
5. **wails 构建用 pnpm**：`wails.json` 的 `frontend:*` 是 pnpm 命令；非 TTY 下先 `$env:CI='true'` 再构建，否则 `ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY`。`wails build -s` 会自动跑 install + build。
6. **删除文档的引用清理**：`git grep` 要覆盖 `.md`、`.go`、`.js`、`.ps1`；改代码注释也属于清理（否则 Check-Docs 断链会抓到，或者漏掉失效引用）。
7. **不要用 PowerShell 读写 Go/中文源码**：会注入 BOM、把中文变乱码、粘连注释行（本项目毁过一次测试文件）。源码用编辑工具。
8. **路径必须绝对**：.NET API 的 `[System.IO.File]` 用绝对路径（`[Environment]::CurrentDirectory` ≠ `$PWD`）。
9. **`.gitignore` 精确到子目录**：根 `dist/` 与 `frontend/dist/` 是两回事；写 `dist/` 会误伤根目录的分发说明。忽略规则要用 `/前缀` 锚定。（**现状与本条不符**：`.gitignore` 第 6 行就是未锚定的 `dist/`，根 `dist/` 整目录未入库，见 [17 K69](17-VERIFICATION.md)；本轮未改 `.gitignore`。）
10. **CodeGraph 不能替代验证**：改完代码要 `codegraph sync`，但结论只由 `go build` / `go test` / 门禁证明；索引过期时用 `codegraph query` 搜不到刚改的符号，先 sync 再判断。

## 8. Agent 自检清单（收尾逐项打勾）

```text
[ ] 知识判断流 4 问走完，没有为了记录而新建文档
[ ] 改动涉及的规范/ADR/skill 已更新，且没有平行重复
[ ] 删除的文档/脚本引用已清零（含代码注释）
[ ] 文档改动：Check-Docs 0 FAIL 0 WARN
[ ] 代码改动：Check-All 全绿；或有明确记录的未跑原因
[ ] 新文档已进 README 索引 + CONTEXT 文档地图（若新增）
[ ] 过程报告未入库；临时脚本已清理（%TEMP% 或删除）
[ ] 重要经验已沉淀进 skill（若适用）
[ ] CONTEXT.md 最后更新日期与状态行已刷新
[ ] 未验证边界已记 docs/17 §3.8（若有）
[ ] 未擅自提交 git（提交时机由用户决定）
```

## 9. 验证证据与边界

本手册的成立方式（"文档说的"不算，要能复现）：

- 每条命令都来自 `tools/` 脚本实际输出，期望值是最近一次全绿记录；
- 检查器本身做过负向测试（注入违规文件必须报错）；
- 文档间一致性由 `Check-Docs.ps1` 机械校验，不靠人工阅读；
- 外部证据：git 历史、第三方工具输出（ffprobe、markdownlint、CodeGraph）、上游权威源（`routes.go`、版本四源）。

**首次执行检验（2026-12-03，本手册落地的同一次任务）**：按本手册 §5 实跑——`Check-Docs.ps1` 扫描 38 个 md、0 FAIL / 0 WARN；`Check-All.ps1 -SkipSlow` 11 步中 10 步 PASS、`go test` 按设计跳过；markdownlint 36 个 md 0 issues；前端 142 tests、扩展 17/17。实跑发现并修正：①命令与 `Check-All.ps1` 实际不一致（原写 `go vet ./ ./internal/...`，脚本实际 `go vet ./...`）；②`markdownlint` 文件数过期（34→35→36，新增本手册与 `doc-governance` skill）；③补充「按改动类型的最小检查集」；④新增 `doc-governance` skill 与 `tools/Run-Finish-Task.ps1` 一键收尾入口。后续修正本手册时，请同步更新本段。

边界：

- 没有接 CI（本地手动跑）；`markdownlint` 覆盖 36 个 md（含本手册与两个 skill）；检查器只查"结构性"问题，语义正确性仍需人工判断；
- 本手册不重复 `docs/01–17` 的契约内容，遇到冲突以规范为准并修本手册。
