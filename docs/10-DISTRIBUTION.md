# 10 · 安装与发行

本文定义安装器职责、升级回滚、卸载、自动更新与载荷边界。

## 1. 安装

```text
1. （代理残留由程序自身在启动/退出时处理，见 [01 §5.1](01-ARCHITECTURE.md)）
2. Inno 安装器启动：`[Code]` 解析参数、检查旧版安装记录、确定安装目录
3. 覆盖安装：Inno 关闭占用安装目录文件的应用（CloseApplications=yes），把载荷解到目标目录
4. 写入注册表：`HKCU\Software\LiudiDownloader\InstallDirectory`（**不写扩展 Origin**——扩展 ID 由 manifest 固定 `key` 决定，内置在程序常量中）与 Inno 自动生成的卸载键
5. 创建开始菜单/桌面快捷方式；启动桌面端（`/nolaunch` 关闭）
```

| 项 | 规定 |
| --- | --- |
| 形态 / 技术 | 单个自解压 exe 安装包；由 Inno Setup 6 编译（`installer/setup.iss`），不再是 Go 自研外壳（见 §9） |
| 权限 | 默认仅当前用户（HKCU、免管理员）；所有用户安装走 `/ALLUSERS`（管理员、触发 UAC） |
| 测试/自动化 | 静默安装与卸载走 §9.2 契约（`/S`、`/dir=`、`/nolaunch`、`/noshortcut`、`/REMOVEDATA`、退出码）；不再有 `--test-install` / `--test-uninstall` 测试模式 |

**浏览器扩展边界**：安装器只能**打开目录**并提示，**禁止**绕过浏览器安全边界自动安装。用户必须亲自完成"加载已解压的扩展程序"。

## 2. 升级

### 2.1 流程

```text
1. Inno 安装器启动，[Code] 解析参数、检查旧版安装记录
2. 已安装则沿用注册表 InstallDirectory（覆盖升级），重新运行 Setup 即升级、无需先卸载
3. Inno 关闭占用安装目录文件的应用（CloseApplications=yes），覆盖安装全部载荷
4. 写 HKCU\Software\LiudiDownloader\InstallDirectory，创建快捷方式
5. 启动新版本（/nolaunch 时跳过）
```

> **覆盖安装即升级（2026-12-05 方案 A 定案，2026-12-06 方案 B 沿用）**：用户在已安装状态下直接运行新版本 Setup 就是升级，**不需要先卸载**。目标目录沿用 `HKCU\Software\LiudiDownloader` 里记录的 `InstallDirectory`，本次 `/dir=` 只在没有既有安装时生效；Inno 安装包**支持重复运行**，检测到该目录里有自己的 `unins000.exe` 时走覆盖升级分支，**不得**弹「已安装，请先卸载」。这也是应用内更新（§4.2）与用户手动重跑安装器共用的唯一升级路径。

### 2.2 失败恢复

**第一版不做自动健康检查与自动回滚。** 这里的"不做回滚"指**启动健康检查之后的自动回滚**（需要额外状态与判据，先不做）；安装事务内部的即时回滚仍要做——见下一条。

| 情况 | 用户可做 |
| --- | --- |
| 新版本启动失败 | 重跑安装包重新安装；仍不行时手动删除安装目录后重装（数据目录不受影响） |
| 安装中途失败 | 重跑安装包；Inno 会保留卸载与已装记录，不破坏已装文件的一致性校验 |

> **Inno 安装事务的边界**：覆盖安装由 Inno 完成（关闭占用进程 → 覆盖文件 → 更新安装记录），失败时不会留下"两个目录都不完整"的状态；旧的 Go 安装器「旧目录改名 `*.bak-<时间戳>` + 失败改名回滚」机制已随方案 B 移除（K32），因此本版**不提供** `*.bak-*` 手动回滚台阶。
>
> **关于数据库**：结构版本为 `2`，**不从旧实现迁移任何数据**（[03](03-DATA.md)、[ADR-004](adr/ADR-004-no-migration.md)）。首次安装时新建库；若目标目录已存在**旧实现**的数据库，安装器**不读取也不删除**它。程序自身的结构变更（如 v1→v2 加列）走一次性迁移（[03 §1](03-DATA.md)）；**回滚到更早的程序版本时，程序会因库版本更高而拒绝打开**（[01 §5.1](01-ARCHITECTURE.md)），需删除库文件——刻意选择「宁可拒绝，也不读错结构」。

## 3. 卸载

### 3.1 删除范围

| 删除 | 说明 |
| --- | --- |
| 程序文件 | Inno 卸载器按自己的安装清单删除安装目录 `{app}` 下的已安装文件（含 `media-tools/`、`licenses/`、`extension/`、`unins000.exe` 自身）；不会碰安装目录里不属于本安装包的文件 |
| 快捷方式 | Inno 创建的开始菜单与桌面快捷方式 |
| 注册表项 | Inno 卸载键 `…\Uninstall\{B4C8E2A1-…}_is1`；状态键 `HKCU\Software\LiudiDownloader` 的 `InstallDirectory`（`uninsdeletevalue` / `uninsdeletekeyifempty`） |
| 视频号证书 | 由应用自身按**指纹精确**处理（B-702）；Inno 卸载器不修改证书存储 |
| 代理设置 | 由应用自身只恢复本程序拥有的（B-719）；Inno 卸载器不修改代理 |

### 3.2 明确不删除

> **"保留数据"到底保留什么（本节曾写错，2026-12-05 按方案 A 改写）**：保留的是**数据目录** `%LOCALAPPDATA%\LiudiDownloader\`（见 [01 §8](01-ARCHITECTURE.md)），不是安装目录的一部分。安装目录 `%LOCALAPPDATA%\Programs\LiudiDownloader`（含 `media-tools/`、`licenses/`、`extension/`、exe 与 `.liudi-install.json`）在卸载时**整体删除**——`media-tools/` 与 `licenses/` 是程序运行文件，不是用户数据，留在盘上只会变成无人认领的可执行文件。旧版 §3.2 的「若用户选择"保留数据"则保留 `media-tools/` 与 `licenses/`」一句**作废**。

| 保留 | 理由 |
| --- | --- |
| 用户下载的视频 | 用户资产（B-401） |
| IDM 原文件 | 用户资产 |
| Eagle 内容 | 第三方资产 |
| 其他软件的代理设置 | 他人资产（B-719） |
| **数据目录** `%LOCALAPPDATA%\LiudiDownloader\`：数据库中的历史记录与规则、缓存、设置、日志 | 默认保留。交互式卸载询问「是否同时删除下载记录与设置？」（默认**否**）；静默卸载一律保留数据目录。用户选「是」或显式传 `/REMOVEDATA`（别名 `--removedata`）时**删除整个数据目录**（数据库/缓存/日志）；Inno 卸载器位于安装目录，不受影响 |
| 浏览器里已加载的扩展副本 | 属浏览器配置，安装器不得代删（见 §3.3） |

### 3.3 用户需自行完成

浏览器中手动加载的扩展需用户在扩展管理页自行移除。安装器**不得**代劳。

## 4. 更新

### 4.1 定位

**第一版不做后台静默自动更新，也不做原子回滚。** 流程：检查新版本 → 有新版本则提示用户 → 用户点击「下载更新」→ 下载安装器 → 用户确认后运行，覆盖安装。

### 4.2 直接下载安装器，不解 ZIP

Release 同时发布两个资产：

| 资产 | 使用者 | 形式 |
| --- | --- | --- |
| `LiudiDownloader-Setup-<版本>.exe` | **应用内更新** | Inno Setup 6 单文件安装包（当前版本即 `LiudiDownloader-Setup-2.0.0.exe`） |
| `LiudiDownloader-<版本>-win-x64.zip` | 用户手动下载 | 完整包（含说明、许可证；**资产名用 ASCII**，GitHub 对中文资产名不可靠） |

应用内更新：GitHub Release → 下载 Setup.exe → 校验来源 / 大小 / SHA-256 → 用户确认后运行。**完全不需要**：ZIP 解压、ZipSlip 防护、条目数上限、压缩比上限、大小写冲突检测、路径类型冲突检测、解压后定位安装器。

### 4.3 保留的安全校验

| 项 | 规定 |
| --- | --- |
| 来源 / 传输 | 固定仓库的 GitHub **正式** Release（B-904）；HTTPS |
| 资产唯一性 | Windows 资产必须唯一，且名称匹配固定规则 |
| 跳转 | 元数据禁止跳转；资产只允许一次跳转到官方资产域名 |
| 摘要 | 校验 GitHub 官方 `sha256` |
| 大小 | 声明大小为**正整数**且 ≤ 250 MB；实际字节数必须与声明一致 |
| 失败 | 清理临时文件 |

> **升级失败后怎么办**：见 §2.2。第一版不用自动健康检查与自动回滚；Inno 覆盖安装失败时重跑安装包即可（本版不再有 `*.bak-*` 备份，见 K32），等产品稳定后再考虑自动化。本文不重复那张恢复表。

## 5. 载荷边界

### 5.1 用户 ZIP 内容

**只能包含**（B-901）：① 单文件安装器（Inno Setup 安装包） ② 使用说明 ③ 许可证 ④ 二进制清单 ⑤ 源码获取说明。

### 5.2 必须包含的运行时资产

| 资产 | 来源 |
| --- | --- |
| FFmpeg / FFprobe | `media-tools/` |
| yt-dlp / Deno | `media-tools/` |
| 扩展运行文件（JS/HTML/CSS/图标） | `extension/` |
| 许可证文本 | `licenses/` |

### 5.3 禁止暴露

用户可见发行目录**不得**包含（B-902）：Go / TypeScript 源码、构建配置、source map、临时构建目录、开发机数据、配对令牌、站点规则、任务记录、用户路径。

> **注意**：浏览器扩展的 JS 是**运行必需品**，不属于"源码暴露"范围。载荷扫描规则必须区分"扩展运行文件"与"开发源码"，避免误删。

### 5.4 合规

**全部上游来源、许可证义务与三类边界统一登记在 [15 · 上游来源与第三方合规](15-UPSTREAM.md)**，本节不重复。发行前必须确认：

| # | 要求 |
| --- | --- |
| 1 | 组合发行许可为 **GPL-3.0**（因复用 cat-catch，见 [15 §2.2](15-UPSTREAM.md) 的传染性说明） |
| 2 | **对应源码必须与二进制发行同时可得** |
| 3 | 固定版本 + SHA-256 与许可证通知齐备（[15 §4](15-UPSTREAM.md)、[15 §5](15-UPSTREAM.md)） |

**ISAAC-64** 依据公共领域算法说明独立实现，以公共领域测试向量验证（[15 §3.3](15-UPSTREAM.md)）。

## 6. IDM 保护

| 情况 | 允许的动作 |
| --- | --- |
| IDM 病毒检查设置为**空** | 可以配置本程序 hook |
| IDM 已指向本程序的**旧安装位置** | 可以更新为当前路径 |
| IDM 已指向**其他杀毒软件**或**无法确认归属**的程序 | **不得覆盖**（B-606） |

**卸载时**：只有当前设置仍指向本程序，才恢复安装前的值。

## 7. 证书

| 阶段 | 安装器职责 |
| --- | --- |
| 安装 | **不主动安装**证书；由用户在首次捕获时确认（B-702） |
| 升级 | 指纹匹配则**保留**，不重复要求确认 |
| 卸载 | 按**指纹精确**删除本程序证书 |

**禁止**：修改机器级根证书存储；删除非本程序证书。

## 8. 待确认

| # | 项 | 何时确认 |
| --- | --- | --- |
| ~~V1~~ | ~~目标安装目录的精确路径~~ **已定**：`%LOCALAPPDATA%\Programs\LiudiDownloader`。**必须与数据目录 `%LOCALAPPDATA%\LiudiDownloader\`（[01 §8](01-ARCHITECTURE.md)）分开**——否则"卸载保留数据"会误伤程序文件，数据目录里也会混入程序运行文件。全 `HKCU`、免管理员，与旧版一致（满足"下载安装就能用"）。2026-12-06 方案 B：Inno 卸载器位于安装目录 `{app}\unins000.exe`，**数据目录不再放任何可执行文件**（K31 的轻量卸载器已随 Go 安装器移除） | 已解决 |
| ~~V2~~ | ~~注册表键与值~~ **已定**：状态 `HKCU\Software\LiudiDownloader`（`InstallDirectory`、`Version`，以及 IDM 备份值 `HadProgram` / `PreviousProgram` / `HadParameters` / `PreviousParameters` / `BackupSaved`）；卸载入口 `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\LiudiDownloader`（`DisplayName`=`留底下载器`、`DisplayVersion`、`Publisher`、`InstallLocation`、`UninstallString`、`NoModify`=1、`NoRepair`=0）；IDM 自己的键 `HKCU\Software\DownloadManager`（`VScannerProgram` / `VScannerParameters`）**只按 §6 的归属规则改写**。旧品牌残留（键 `IDMEagleAutoImport`、目录 `IDM-Eagle自动导入助手`）**不认领也不清理**——ADR-004 不做迁移，且认领范围若含旧版路径需在 V7 的安装器 UI 里询问用户 | 已解决 |
| ~~V4~~ | ~~卸载时数据库与用户目录的保留/询问策略~~ **已定案（2026-12-05 方案 A；2026-12-06 方案 B 微调）**：默认保留数据目录 `%LOCALAPPDATA%\LiudiDownloader\`（数据库历史记录、缓存、设置、日志）；交互式卸载询问「是否同时删除下载记录与设置？」（默认**否**），静默卸载一律保留。用户选「是」或传 `/REMOVEDATA`（别名 `--removedata`）时**删除整个数据目录**（不再有「保留卸载器本体」的例外——Inno 卸载器在安装目录）。程序目录（含 `media-tools/`、`licenses/`、`extension/`）随卸载整体删除，语义见 §3.2 | 已解决 |
| V5 | 安装器是否需要代码签名以避免 SmartScreen 与杀软误报。**方案已定、结论待实测**：阶段 1 按 [13 §4](13-ROADMAP.md) 的 `V4` 实测——判据：① 未签名 `LiudiDownloader-Setup-<版本>.exe` 带 Mark-of-the-Web 运行时 SmartScreen 是否拦截；② Windows Defender / 火绒是否报毒；③ 用户选"仍要运行"后能否装完。退路：被拦则二选一——买代码签名证书，或在发行说明给出图文绕过指引并**如实告知**。**拿到实测数据前不得宣称"不会被拦"** | 阶段 1 实测 |
| ~~V6~~ | ~~单文件载荷的嵌入与自解压实现方式~~ **已定案（2026-12-06，方案 B）**：安装包由 **Inno Setup 6** 编译（`installer/setup.iss`，载荷由 `[Files] Source: "{#StageDir}\*"` 整体打入 lzma2 压缩流），**不再是** Go 内嵌 payload 的自解压；构建入口 `tools/Build-Installer.ps1`（staging → ISCC 编译 → 校验产物），实现契约见 §9.1 | 已解决 |
| ~~V7~~ | ~~安装器 UI 的最小交互集合~~ **已定案（2026-12-05 方案 A；2026-12-06 方案 B 重定）**：采用 Inno 6 标准中文向导（欢迎、许可、目录、任务[桌面快捷方式默认勾选]、安装、完成时可选运行），`WizardStyle=modern`；注册表只写 `HKCU\Software\LiudiDownloader\InstallDirectory` 与 Inno 自动生成的卸载键（键值见 §9.1）；快捷方式由 Inno 创建；卸载由 `unins000.exe` 与「设置 → 应用」入口触发；不再有自定义 MessageBox 外壳 | 已解决 |
| ~~V8~~ | ~~覆盖安装即升级；卸载可选清数据~~ **已定案（2026-12-05 方案 A；2026-12-06 方案 B 重定）**：覆盖安装走 §9.3 的 Inno 升级分支（沿用注册表 `InstallDirectory`；旧的 `*.bak-<ts>` 备份与 `--test-*` 测试模式随 Go 安装器移除，K32）；卸载默认保留数据目录，交互式卸载询问是否删除（默认否），静默保留，传 `/REMOVEDATA` 时删除整个数据目录 | 已解决 |

> **编号 `V3` 空缺**：本表自建立时起就没有 `V3`（不是漏删），全仓也没有任何地方引用它。该编号**不复用**——新增待确认项从 `V9` 续编，以免与 [13 §7](13-ROADMAP.md) 中按号引用 `V1`、`V2`、`V4`~`V8` 的地方错位。

## 9. 安装器（Inno Setup 6，方案 B）

> **2026-12-06 定案**：原 Go 自研安装器（方案 A：`cmd/setup` 单文件 + `internal/setup` 解包引擎 + 数据目录轻量卸载器）已整体移除，改用 [Inno Setup 6](https://jrsoftware.org/isinfo.php) 编译的正式 Windows 安装向导（用户界面与交互对齐 Arduino IDE 这类成熟安装器）。旧方案的故障与教训见 [17 §3.8](17-VERIFICATION.md) 的 K30/K31，迁移记录见 K32。安装器脚本只有 `installer/setup.iss` 一个文件（UTF-8 带 BOM），编译器由构建脚本调用。

### 9.1 产物与构建

| 项 | 规定 |
| --- | --- |
| 产物 | `dist\release\LiudiDownloader-Setup-<版本>.exe`（当前为 `LiudiDownloader-Setup-2.0.0.exe`；输出目录由脚本 `-OutDir` 决定） |
| 构建入口 | `tools/Build-Installer.ps1`：三处版本号一致（`internal/app/version.go` / `wails.json` / `frontend/package.json`）→ `wails build -clean -trimpath -ldflags "-s -w"`（`-SkipBuild` 可复用 `build\bin` 里现有 exe）→ 组装 staging（`$env:TEMP\liudi-installer-stage-<时间戳>`）→ 调用 `ISCC.exe /DStageDir=… /DAppVersion=… /DOutputDir=… installer\setup.iss` → 产物 + `SHA256SUMS-<版本>.txt` |
| 编译前提 | 本机安装 Inno Setup 6（脚本依次探测 `$env:INNO_SETUP_DIR`、`C:\Program Files (x86)\Inno Setup 6\ISCC.exe`、`C:\Program Files\Inno Setup 6\ISCC.exe`，找不到直接失败并提示）；官方安装包**不带**简体中文，语言文件 `installer/ChineseSimplified.isl`（官方 issrc 的 6.5.0+ 版本）随仓库提供 |
| 载荷内容 | 主 exe、`media-tools/`（7 个）、`adapters/`、`extension/`、`licenses/`、`LICENSE`、`使用说明.txt`、`SOURCE.txt`、`RELEASE-NOTES.md`；2.0.0 共 **75 个载荷文件**（≈327 MB），不得含开发源码、站点规则源码、构建配置（§5.3）。Inno 用 `lzma2/ultra64` + `SolidCompression=yes` 压缩，2.0.0 安装包约 **102 MB** |
| 完整性 | 由 Inno 安装包内建的校验（压缩流校验/解压校验）保证；**不再有** `manifest.json` 逐文件 SHA-256 清单与 `SHA256SUMS.txt` 载荷清单（随旧 Go 安装器移除）。发布物仍提供安装包自身的 `SHA256SUMS-<版本>.txt` |
| 默认安装目录 | 用户级默认 `%LOCALAPPDATA%\Programs\LiudiDownloader`（权威定义见 §8 V1；用户可在向导中修改）。数据目录固定为 `%LOCALAPPDATA%\LiudiDownloader\`，**不随安装目录变化** |
| 权限与安装范围 | 默认 `PrivilegesRequired=lowest` + `PrivilegesRequiredOverridesAllowed=dialog`：普通用户双击时，第一个界面就是 Inno 的「选择安装模式」——「仅为我安装（推荐，免管理员）」或「为所有用户安装」（自动 UAC 提权，程序装到 `C:\Program Files\LiudiDownloader`、注册表与卸载项落 HKLM）。静默安装规则见 §9.2：**已安装机器**沿用上次安装模式（不弹对话框）；**干净机器**必须显式传 `/CURRENTUSER` 或 `/ALLUSERS`（Inno 认为模式已明确时不弹框） |
| 卸载项 | Inno 自动写 `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\{B4C8E2A1-…}_is1`（`DisplayName`=`留底下载器`、`DisplayVersion`、`Publisher`、`InstallLocation`、`UninstallString` 指向安装目录 `unins000.exe`）；本安装器额外写 `HKCU\Software\LiudiDownloader\InstallDirectory` = `{app}`（升级与卸载复用） |
| 卸载程序 | Inno 自带的 `unins000.exe`，位于安装目录（`{app}\unins000.exe`，约 1 MB）。**数据目录里不再有卸载器**——旧方案把它放数据目录是为了「卸载器删安装目录而不删自身」，Inno 的卸载器天然在安装目录，`/REMOVEDATA` 直接删数据目录即可（K31 的 3.2 MB 残留例外随之消失） |
| 语言与外观 | 简体中文（`installer/ChineseSimplified.isl`）；`WizardStyle=modern`（Inno 6 默认现代风格）；`SetupIconFile` 用 `build\windows\icon.ico`；窗口标题「安装 - 留底下载器 版本 <版本>」 |
| 版本资源 | Inno 编译时由 `VersionInfoVersion={#AppVersion}` 写入安装包版本资源；`AppVersion` 从 `internal/app/version.go` 经构建脚本 `-DAppVersion` 注入，与主 exe、前端、两份扩展清单一致（B-103） |

### 9.2 CLI 契约（阶段 8 应用内更新依赖，**不得随意改**）

| 参数 | 行为 |
| --- | --- |
| `/S`、`/silent`、`/quiet` | 静默安装：不弹向导、不等待交互；应用内更新使用（大小写不敏感）。**干净机器首装**会先撞 Inno 的安装模式对话框（见 §9.1），因此干净机器上静默首装必须同时传 `/CURRENTUSER` 或 `/ALLUSERS`；**已安装机器**（升级/重装）沿用既有安装模式，不需要额外参数 |
| `/dir=<路径>` | 指定安装目录；**已安装时忽略**（沿用注册表 `InstallDirectory`），避免更新把文件装到第二处 |
| `/noshortcut` | 不创建开始菜单与桌面快捷方式 |
| `/nolaunch` | 安装完成后不自动启动程序 |
| `/ALLUSERS` / `/CURRENTUSER` | 安装范围（Inno 原生）：所有用户安装需管理员；默认当前用户。同时也是**干净机器静默首装的必传参数**（二者之一），用于跳过安装模式对话框 |
| `/REMOVEDATA`（别名 `--removedata`） | **仅卸载**：删除数据目录 `%LOCALAPPDATA%\LiudiDownloader\`（数据库/缓存/日志）。不带此参数时整个数据目录保留（见 §3.2） |
| 原生 Inno 参数 | `/VERYSILENT`、`/SILENT`、`/SUPPRESSMSGBOXES`、`/SP-`、`/LOG`、`/LOG="路径"`、`/DIR=`、`/NOICONS` 等由 Inno 直接处理，一并通过 |
| 未知参数 | **只写日志并以非 0 退出，绝不弹模态框**（`[Code] InitializeSetup` 校验） |

约定：参数**大小写不敏感**、可组合（如 `/S /dir=D:\Apps\Liudi /nolaunch`）；`--xxx` 与 `/xxx` 等价；退出码 `0` = 成功、非 `0` = 失败，阶段 8 只依赖「0 / 非 0」这一层。**阶段 8 的应用内更新只允许按本表调用**，不得依赖安装器的内部实现或文件布局。**静默安装的安装范围**：干净机器必须显式 `/CURRENTUSER` 或 `/ALLUSERS`，已安装机器沿用既有模式（Inno 行为，非本工具自造）。

> **参数错误一律不弹模态框**（沿用 2026-12-05 定案）：无论是否带 `/S`，参数解析失败都只写日志并以非 0 退出。否则应用内更新误传参数时会挂起一个等人点掉的对话框，无人值守的升级流程会永远卡住。实现位置：`installer/setup.iss` 的 `[Code] InitializeSetup`（`CmdUnknown` 非空 → `Result := False`，退出码 1）。
>
> **与旧 Go 安装器契约的差异（方案 B 移除的参数）**：`--uninstall`（卸载改走 Inno 的 `unins000.exe` /「应用和功能」）、`--test-install` / `--test-uninstall`（测试模式随 `internal/setup` 移除，改由安装包真机验证覆盖）、`--version`（版本改由文件名与「应用和功能」的 `DisplayVersion` 表达）、`--force`（Inno 安装到非空目录不会误删他人文件，参数失去意义）。阶段 8 只依赖上表列出的参数，`/S`、`/dir=`、`/nolaunch`、`/noshortcut` 的语义与旧契约**保持一致**。

### 9.3 升级与回滚（覆盖安装 = 升级）

- 触发：用户在已安装机器上直接运行新版本 Setup（或阶段 8 用 `/S /dir=<原目录> /nolaunch` 调用）。已安装机器不会弹安装模式对话框（沿用上次模式），契约成立。
- 目标目录：优先注册表 `InstallDirectory`（本安装器自己写、卸载时清除）；`/dir=` 只在没有既有安装时生效；已安装时显式传不同的 `/dir=` 会被忽略并沿用原目录（避免更新装到第二处）。
- 步骤：Inno 启动 →（`[Code]`）解析参数、检查旧版迁移、确定目录 → Inno 关闭占用文件的应用（`CloseApplications=yes`，重启管理器）→ 覆盖安装 → 写 `HKCU\Software\LiudiDownloader\InstallDirectory` → 建快捷方式 →（可）启动。
- 回滚：**不再有**旧方案的「旧目录改名 `*.bak-<ts>` / 失败改名回滚」（随 Go 安装器移除，见 K32）。Inno 的覆盖安装失败时保留卸载与已装记录，用户可重跑安装包修复；**不提供自动回滚到上一版本**，与 §2.2 的定位一致。
- 旧版（Go 安装器）迁移：`[Code]` 检测 `HKCU\Software\LiudiDownloader\InstallDirectory`；若该目录**没有**本安装器的 `unins000.exe`，视为旧 Go 安装器安装，自动执行旧卸载器 `%LOCALAPPDATA%\LiudiDownloader\uninstall.exe --uninstall --quiet`（PowerShell 包装、30 秒超时；旧卸载器缺失或失败则中止安装并提示手动卸载）。旧卸载器所在的 `%LOCALAPPDATA%\LiudiDownloader\` 数据目录随后保留，新安装器写回同一安装目录。
- **不得**在检测到已安装时弹「已安装，请先卸载」——本安装器通过 `unins000.exe` 识别自己的安装并直接走覆盖升级分支，否则应用内更新与用户手动重跑都会卡住。

### 9.4 二 / 三阶影响

| # | 影响 | 处置 |
| --- | --- | --- |
| 1 | **扩展路径随安装目录变化**：`extension/` 在安装目录内，升级换了目录或位置后，浏览器里已加载的旧扩展仍指向旧副本，用户会以为"扩展没更新" | 完成页明确提示「请在扩展管理页重新加载/重新选择安装目录下的 `extension/`」；程序启动时校验扩展 ID 与版本，不匹配给提示（§3.3 仍由用户亲自完成） |
| 2 | **阶段 8 应用内更新依赖 §9.2 契约**：下载 Setup → 校验 SHA-256 → `/S /dir=<原目录> /nolaunch`（应用内更新发生在已安装机器，不会弹安装模式对话框；干净机器部署需再带 `/CURRENTUSER` 或 `/ALLUSERS`） | Inno 安装器的参数与退出码一旦变化，更新链路必须同步改；本契约因此冻结（参数解析的回归验证在 `docs/17 §3.8` K32 的真机矩阵里） |
| 3 | **未签名易被 SmartScreen / 杀软拦截**：安装包是一个自解压 exe，误报概率高于绿色包 | 方案与判据见 §8 V5；Inno 安装包不额外落临时 exe（载荷在安装事务内解到目标目录），减少二次扫描面；不得宣称"不会被拦" |
| 4 | **卸载器自删除是否触发安全软件**：Inno 的 `unins000.exe` 卸载完会删掉安装目录与自身 | 旧 Go 安装器曾因「重命名自身 exe」触发火绒 `ADV:Trojan/SelfRemove.BA`（K31）；Inno 是标准安装器、长期被大量软件使用，火绒日志实测卸载/升级后**零新增**该风险记录（K32）。仍属"带行为监控时待观察"项，不宣称绝对安全 |
| 5 | **非默认盘时程序与数据分离**：程序在 `D:\...\LiudiDownloader`，数据仍在 `%LOCALAPPDATA%\LiudiDownloader` | 卸载只删安装目录（Inno 按安装清单删，不会误删他人文件）；数据目录保留不动，仅在用户显式选择「同时删除」或传 `/REMOVEDATA` 时删除 |
| 6 | **安装器自身也要能被静默升级**：应用内更新重跑的就是安装器本体 | Inno 安装包天然支持重复运行：`/S /dir=` 已安装时沿用 `InstallDirectory`、覆盖升级；**不能**弹「已安装，请先卸载」；卸载后重装路径与首次安装一致 |
