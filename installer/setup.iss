; ============================================================================
;  留底下载器 2.0 —— Inno Setup 6 安装脚本
;
;  编译（构建脚本调用约定）：
;    iscc /DStageDir=<载荷目录> /DAppVersion=<版本> /DOutputDir=<输出目录> "installer\setup.iss"
;
;  载荷目录（由构建脚本 stage）：留底下载器.exe、media-tools\、adapters\、
;  extension\、licenses\、LICENSE、SOURCE.txt、RELEASE-NOTES.md、使用说明.txt
;
;  命令行契约（docs/10-DISTRIBUTION.md §9.2，重跑安装器即升级，不得弹「请先卸载」）：
;    /S、/silent、/quiet        静默安装（大小写不敏感）
;    /dir=<路径>                指定安装目录（已安装时忽略，沿用注册表 InstallDirectory）
;    /noshortcut                不创建开始菜单与桌面快捷方式
;    /nolaunch                  安装完成后不自动启动程序
;    原生 Inno 参数（/SILENT、/VERYSILENT、/DIR=、/LOG 等）一并兼容
;    未知的 / 或 -- 参数：只写日志、以非 0 退出（绝不弹模态框）
;
;  设计取舍（详见交付报告）：
;  1. Inno 的 WizardSilent / WizardDirValue 是只读函数，脚本内不能赋值。
;     /S 的实现方式：InitializeSetup 用 cmd.exe 以 /VERYSILENT /SUPPRESSMSGBOXES
;     重新启动安装器（子进程完成后把退出码原样返回），效果等同静默安装。
;  2. 默认启用 Inno 的「选择安装模式」对话框：用户双击安装时第一个界面询问
;     「仅为我安装（推荐）/ 为所有用户安装」，满足产品要求（默认当前用户，所有用户走 UAC）。
;     该对话框在 [Code] InitializeSetup 之前弹出——干净机器上的静默首装必须显式传
;     /CURRENTUSER 或 /ALLUSERS（Inno 认为模式已明确，不再弹框）；已安装后的静默
;     重复安装/升级沿用上次安装模式，同样不弹框（契约见 docs/10 §9.2）。
;  3. 64 位寄存器视图：应用是 64 位程序，旧版安装器写的是 HKCU 64 位视图；
;     本安装器用 ArchitecturesInstallIn64BitMode=x64compatible 保证读写同一视图。
;  4. 旧版迁移：HKCU\Software\LiudiDownloader\InstallDirectory 存在时看情况处理；
;     若该目录里有本安装器的 unins000.exe（= 本安装器自己的安装记录），按覆盖升级
;     处理、不做迁移（这也是「安装器必须支持重复运行」的要求）。
; ============================================================================

#ifndef StageDir
  #error 未定义 StageDir：请用 iscc /DStageDir=<载荷目录> 编译
#endif
#ifndef AppVersion
  #error 未定义 AppVersion：请用 iscc /DAppVersion=<版本> 编译
#endif
#ifndef OutputDir
  #error 未定义 OutputDir：请用 iscc /DOutputDir=<输出目录> 编译
#endif

[Setup]
AppId={{B4C8E2A1-7F3D-4E9B-A6C5-1D2F8B9E0A73}
AppName=留底下载器
AppVersion={#AppVersion}
AppPublisher=Ly233ly
AppCopyright=Copyright (C) 2026 Ly233ly
DefaultDirName={code:GetInstallDir}
DefaultGroupName=留底下载器
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
; 默认启用「选择安装模式」对话框（第一个界面询问 仅为我 / 所有用户，满足产品要求）。
; dialog 模式不影响已安装后的静默重复安装/升级；仅「干净机器首次静默安装」需要显式
; /CURRENTUSER 或 /ALLUSERS（见文件头注释第 2 条与 docs/10 §9.2）。
PrivilegesRequiredOverridesAllowed=dialog
Compression=lzma2/ultra64
SolidCompression=yes
OutputBaseFilename=LiudiDownloader-Setup-{#AppVersion}
OutputDir={#OutputDir}
SetupIconFile=..\build\windows\icon.ico
UninstallDisplayIcon={app}\留底下载器.exe
UninstallDisplayName=留底下载器
VersionInfoVersion={#AppVersion}
VersionInfoCompany=Ly233ly
CloseApplications=yes
RestartApplications=no
WizardStyle=modern
UsePreviousAppDir=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible

[Languages]
Name: "chinesesimplified"; MessagesFile: "{#SourcePath}\ChineseSimplified.isl"

[Files]
Source: "{#StageDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Icons]
Name: "{group}\留底下载器"; Filename: "{app}\留底下载器.exe"; Check: ShortcutsAllowed
Name: "{group}\卸载 留底下载器"; Filename: "{uninstallexe}"; Check: ShortcutsAllowed
Name: "{autodesktop}\留底下载器"; Filename: "{app}\留底下载器.exe"; Tasks: desktopicon; Check: ShortcutsAllowed

[Run]
Filename: "{app}\留底下载器.exe"; Description: "{cm:LaunchProgram,留底下载器}"; Flags: nowait postinstall skipifsilent; Check: ShouldLaunchApp

[Registry]
Root: HKCU; Subkey: "Software\LiudiDownloader"; ValueType: string; ValueName: "InstallDirectory"; ValueData: "{app}"; Flags: uninsdeletevalue uninsdeletekeyifempty

[Code]
// ============================ Win32 ============================
procedure ExitProcessCode(uExitCode: Integer);
  external 'ExitProcess@kernel32.dll stdcall';

// ============================ 全局状态 ============================
var
  CmdSilent: Boolean;
  CmdNoShortcut: Boolean;
  CmdNoLaunch: Boolean;
  CmdRemoveData: Boolean;
  CmdRelaunched: Boolean;
  CmdLog: Boolean;
  CmdDir: String;
  CmdUnknown: String;
  MigratedOldDir: String;
  CmdTokens: TArrayOfString;

// ============================ 命令行分词 ============================
// Inno 会把自身内部参数注入命令行（/SL5=、/SPAWNWND=、/FIRSTWND=、/DEBUGWND=），
// 解析时必须把它们当透明参数跳过。
procedure SplitCmdTail;
var
  S: String;
  Ch: String;
  Cur: String;
  I: Integer;
  N: Integer;
  InQuote: Boolean;
begin
  S := GetCmdTail;
  SetArrayLength(CmdTokens, 0);
  Cur := '';
  N := 0;
  InQuote := False;
  for I := 1 to Length(S) do begin
    Ch := Copy(S, I, 1);
    if Ch = '"' then
      InQuote := not InQuote
    else if (not InQuote) and ((Ch = ' ') or (Ch = #9)) then begin
      if Cur <> '' then begin
        SetArrayLength(CmdTokens, N + 1);
        CmdTokens[N] := Cur;
        N := N + 1;
        Cur := '';
      end;
    end else
      Cur := Cur + Ch;
  end;
  if Cur <> '' then begin
    SetArrayLength(CmdTokens, N + 1);
    CmdTokens[N] := Cur;
  end;
end;

function ParamName(const Token: String): String;
var
  P: Integer;
begin
  P := Pos('=', Token);
  if P > 0 then
    Result := UpperCase(Copy(Token, 1, P - 1))
  else
    Result := UpperCase(Token);
end;

function ParamValue(const Token: String): String;
var
  P: Integer;
begin
  P := Pos('=', Token);
  if P > 0 then
    Result := Copy(Token, P + 1, Length(Token) - P)
  else
    Result := '';
end;

function IsInternalParam(const Name: String): Boolean;
begin
  Result := (Name = '/SL5') or (Name = '/SPAWNWND') or (Name = '/FIRSTWND')
    or (Name = '/DEBUGWND') or (Name = '/LOGID');
end;

// Inno 自己解析的原生命令行参数（不能当成未知参数）
function IsNativeParam(const Name: String): Boolean;
begin
  Result := (Name = '/HELP') or (Name = '/?') or (Name = '/SP-') or (Name = '/SILENT')
    or (Name = '/VERYSILENT') or (Name = '/NOSTYLE') or (Name = '/SUPPRESSMSGBOXES')
    or (Name = '/ALLUSERS') or (Name = '/CURRENTUSER') or (Name = '/LOG')
    or (Name = '/NOCANCEL') or (Name = '/NORESTART') or (Name = '/RESTARTEXITCODE')
    or (Name = '/CLOSEAPPLICATIONS') or (Name = '/NOCLOSEAPPLICATIONS')
    or (Name = '/FORCECLOSEAPPLICATIONS') or (Name = '/NOFORCECLOSEAPPLICATIONS')
    or (Name = '/LOGCLOSEAPPLICATIONS') or (Name = '/RESTARTAPPLICATIONS')
    or (Name = '/NORESTARTAPPLICATIONS') or (Name = '/REDIRECTIONGUARD')
    or (Name = '/NOREDIRECTIONGUARD') or (Name = '/LOADINF') or (Name = '/SAVEINF')
    or (Name = '/LANG') or (Name = '/DIR') or (Name = '/GROUP') or (Name = '/NOICONS')
    or (Name = '/TYPE') or (Name = '/COMPONENTS') or (Name = '/TASKS')
    or (Name = '/MERGETASKS') or (Name = '/PASSWORD');
end;

// --xxx 与 /xxx 等价（docs/10 §9.2 约定），统一成 /xxx 再判断
function NormalizeParamName(const Name: String): String;
begin
  if Copy(Name, 1, 2) = '--' then
    Result := '/' + Copy(Name, 3, Length(Name) - 2)
  else
    Result := Name;
end;

procedure ParseCmdLine;
var
  I: Integer;
  Name: String;
  Value: String;
begin
  CmdSilent := False;
  CmdNoShortcut := False;
  CmdNoLaunch := False;
  CmdRemoveData := False;
  CmdRelaunched := False;
  CmdLog := False;
  CmdDir := '';
  CmdUnknown := '';
  SplitCmdTail;
  if GetArrayLength(CmdTokens) > 0 then begin
    for I := 0 to GetArrayLength(CmdTokens) - 1 do begin
      Name := NormalizeParamName(ParamName(CmdTokens[I]));
      Value := ParamValue(CmdTokens[I]);
      if not IsInternalParam(Name) then begin
        if Name = '/S' then
          CmdSilent := True
        else if (Name = '/SILENT') or (Name = '/QUIET') then
          CmdSilent := True
        else if Name = '/DIR' then
          CmdDir := Trim(Value)
        else if Name = '/NOSHORTCUT' then
          CmdNoShortcut := True
        else if Name = '/NOLAUNCH' then
          CmdNoLaunch := True
        else if Name = '/REMOVEDATA' then
          CmdRemoveData := True
        else if Name = '/RELAUNCHED' then
          CmdRelaunched := True
        else if Name = '/LOG' then
          CmdLog := True
        else if IsNativeParam(Name) then begin
          // 原生命令行参数：Inno 自己处理
        end else if (Copy(Name, 1, 1) = '/') or (Copy(CmdTokens[I], 1, 2) = '--') then begin
          if CmdUnknown = '' then
            CmdUnknown := CmdTokens[I];
        end;
      end;
    end;
  end;
end;

// ============================ 目录与旧版 ============================
function IsSilentContext: Boolean;
begin
  Result := WizardSilent or CmdSilent;
end;

function RegistryInstallDir: String;
var
  Dir: String;
begin
  Result := '';
  if RegQueryStringValue(HKCU, 'Software\LiudiDownloader', 'InstallDirectory', Dir) then begin
    Dir := Trim(Dir);
    if Dir <> '' then
      Result := Dir;
  end;
end;

function HasOwnUninstaller(const Dir: String): Boolean;
begin
  Result := (Dir <> '') and FileExists(AddBackslash(Dir) + 'unins000.exe');
end;

// 默认安装目录：优先沿用已有安装（覆盖升级）/旧版记录目录，否则 {autopf}\LiudiDownloader。
// 用 {code:...} 而不是固定值，保证升级与旧版迁移落到同一目录。
function GetInstallDir(Param: String): String;
var
  Dir: String;
begin
  if MigratedOldDir <> '' then
    Result := MigratedOldDir
  else begin
    Dir := RegistryInstallDir;
    if Dir <> '' then
      Result := Dir
    else
      Result := ExpandConstant('{autopf}\LiudiDownloader');
  end;
end;

function SameDir(const A, B: String): Boolean;
var
  X: String;
  Y: String;
begin
  X := UpperCase(A);
  Y := UpperCase(B);
  if (Length(X) > 1) and (Copy(X, Length(X), 1) = '\') then
    X := Copy(X, 1, Length(X) - 1);
  if (Length(Y) > 1) and (Copy(Y, Length(Y), 1) = '\') then
    Y := Copy(Y, 1, Length(Y) - 1);
  Result := X = Y;
end;

// 静默重启时要显式传给子安装器的目录
function DirToPass: String;
var
  Dir: String;
begin
  Dir := RegistryInstallDir;
  if HasOwnUninstaller(Dir) then begin
    // 已安装：忽略 /dir=，沿用旧目录（docs/10 §9.2/§9.3）
    Result := Dir;
    Exit;
  end;
  if CmdDir <> '' then begin
    Result := CmdDir;
    Exit;
  end;
  if MigratedOldDir <> '' then
    Result := MigratedOldDir
  else
    Result := '';
end;

// 旧版卸载器：30 秒超时的同步调用（PowerShell 包装，避免旧卸载器卡死时安装器永久等待）
function RunOldUninstaller: Integer;
var
  Uninst: String;
  PsFile: String;
  PsScript: String;
  PsExe: String;
  Params: String;
  RC: Integer;
begin
  Result := -1;
  Uninst := ExpandConstant('{localappdata}\LiudiDownloader\uninstall.exe');
  if not FileExists(Uninst) then
    Exit;
  PsFile := ExpandConstant('{tmp}\liudi-run-old-uninstall.ps1');
  // 脚本内容保持纯 ASCII：卸载器完整路径通过命令行参数传入（支持中文用户目录）
  PsScript :=
    'param([string]$Exe)' + #13#10 +
    '$ErrorActionPreference = ''Stop''' + #13#10 +
    '$p = Start-Process -FilePath $Exe -ArgumentList ''--uninstall'',''--quiet'' -PassThru -WindowStyle Hidden' + #13#10 +
    'if ($null -eq $p) { exit 2 }' + #13#10 +
    'if (-not $p.WaitForExit(30000)) { try { $p.Kill() } catch { }; exit 124 }' + #13#10 +
    'exit $p.ExitCode' + #13#10;
  if not SaveStringToFile(PsFile, PsScript, False) then
    Exit;
  PsExe := ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe');
  Params := '-NoProfile -ExecutionPolicy Bypass -File "' + PsFile + '" "' + Uninst + '"';
  Log('执行旧版卸载器：' + Uninst);
  if Exec(PsExe, Params, '', SW_HIDE, ewWaitUntilTerminated, RC) then
    Result := RC;
end;

// 返回 False 表示必须中止安装（旧版残留无法自动清理）
function CheckLegacyInstallation: Boolean;
var
  Dir: String;
  OldUninst: String;
  RC: Integer;
begin
  Result := True;
  Dir := RegistryInstallDir;
  if Dir = '' then
    Exit;
  MigratedOldDir := Dir;
  if HasOwnUninstaller(Dir) then begin
    // 本安装器自己的安装记录：按覆盖升级处理，不迁移、不弹窗（可重复运行）
    Log('检测到已安装（覆盖升级）：' + Dir);
    Exit;
  end;
  OldUninst := ExpandConstant('{localappdata}\LiudiDownloader\uninstall.exe');
  Log('检测到旧版安装记录：' + Dir);
  if not FileExists(OldUninst) then begin
    if IsSilentContext then
      Log('检测到旧版残留但找不到旧版卸载器，静默模式中止安装。')
    else
      MsgBox('检测到旧版残留，请先手动卸载后重试。', mbError, MB_OK);
    Result := False;
    Exit;
  end;
  RC := RunOldUninstaller;
  Log('旧版卸载器退出码：' + IntToStr(RC));
  if RC <> 0 then begin
    if IsSilentContext then
      Log('旧版卸载失败（退出码 ' + IntToStr(RC) + '），静默模式中止安装。')
    else
      MsgBox('旧版卸载失败（退出码 ' + IntToStr(RC) + '），请先手动卸载后重试。', mbError, MB_OK);
    Result := False;
  end;
end;

// ============================ 静默安装（/S） ============================
// Inno 的 WizardSilent 只读，无法在脚本内切换；用 cmd.exe 以原生静默参数重启动自己
// （Inno 禁止 Exec/ShellExec 直接执行安装器自身，cmd.exe 转一层可绕过该保护）。
// ForceDir 非空时显式把 /DIR= 传给子安装器（用于沿用已安装目录 / 迁移旧目录）。
procedure RelaunchSetup(const ForceDir: String);
var
  Src: String;
  Params: String;
  CmdLine: String;
  RC: Integer;
  Ok: Boolean;
begin
  Src := ExpandConstant('{srcexe}');
  Params := '/VERYSILENT /SUPPRESSMSGBOXES /SP-';
  if IsAdminInstallMode then
    Params := Params + ' /ALLUSERS'
  else
    Params := Params + ' /CURRENTUSER';
  if ForceDir <> '' then
    Params := Params + ' /DIR="' + ForceDir + '"';
  if CmdNoShortcut then
    Params := Params + ' /NOSHORTCUT';
  if CmdNoLaunch then
    Params := Params + ' /NOLAUNCH';
  if CmdLog then
    Params := Params + ' /LOG';
  Params := Params + ' /RELAUNCHED';
  CmdLine := '/c ""' + Src + '" ' + Params + '"';
  Log('以静默模式重新启动安装器：' + Src + ' ' + Params);
  Ok := Exec(ExpandConstant('{cmd}'), CmdLine, '', SW_HIDE, ewWaitUntilTerminated, RC);
  if not Ok then begin
    Log('无法启动静默安装子进程，安装失败。');
    ExitProcessCode(1);
    Exit;
  end;
  Log('静默安装子进程退出码：' + IntToStr(RC));
  ExitProcessCode(RC);
end;

// ============================ Setup 入口 ============================
function InitializeSetup: Boolean;
var
  Dir: String;
begin
  Result := True;
  ParseCmdLine;
  if CmdUnknown <> '' then begin
    // 参数错误：只写日志，非 0 退出，绝不弹模态框（docs/10 §9.2）
    Log('未知命令行参数：' + CmdUnknown);
    Result := False;
    Exit;
  end;
  if CmdRelaunched then begin
    // 静默子进程：父进程已完成旧版迁移检查
    Exit;
  end;
  if not CheckLegacyInstallation then begin
    Result := False;
    Exit;
  end;
  // 原生静默（/SILENT 或 /VERYSILENT）升级时也遵守「已安装则忽略 /dir=」：
  // 目录在脚本里改不了，只能带正确目录重新启动为静默安装。
  if WizardSilent and (not CmdSilent) then begin
    Dir := RegistryInstallDir;
    if HasOwnUninstaller(Dir) and (CmdDir <> '') and (not SameDir(CmdDir, Dir)) then begin
      Log('已安装，忽略 /dir=，沿用安装目录：' + Dir);
      RelaunchSetup(Dir);  // 该过程不返回
    end;
  end;
  if CmdSilent and (not WizardSilent) then
    RelaunchSetup(DirToPass);  // 该过程不返回
end;

// [Icons] 的 Check 函数：/noshortcut 或 Inno 原生 /NOICONS 时跳过快捷方式
function ShortcutsAllowed: Boolean;
begin
  Result := (not CmdNoShortcut) and (not WizardNoIcons);
end;

// [Run] 的 Check 函数：/nolaunch 时不自动启动程序
function ShouldLaunchApp: Boolean;
begin
  Result := not CmdNoLaunch;
end;

// ============================ 卸载 ============================
function InitializeUninstall: Boolean;
var
  I: Integer;
  Name: String;
begin
  Result := True;
  CmdRemoveData := False;
  SplitCmdTail;
  if GetArrayLength(CmdTokens) > 0 then begin
    for I := 0 to GetArrayLength(CmdTokens) - 1 do begin
      Name := NormalizeParamName(ParamName(CmdTokens[I]));
      if Name = '/REMOVEDATA' then
        CmdRemoveData := True;
    end;
  end;
end;

// 卸载时默认保留数据目录（%LOCALAPPDATA%\LiudiDownloader）；
// 交互式卸载询问，默认「否」；静默卸载保留；/REMOVEDATA 显式删除。
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir: String;
begin
  if CurUninstallStep <> usUninstall then
    Exit;
  DataDir := ExpandConstant('{localappdata}\LiudiDownloader');
  if CmdRemoveData then begin
    Log('按 /REMOVEDATA 删除应用数据目录：' + DataDir);
    DelTree(DataDir, True, True, True);
    Exit;
  end;
  if UninstallSilent then begin
    Log('静默卸载，保留应用数据目录：' + DataDir);
    Exit;
  end;
  if MsgBox('是否同时删除下载记录与设置？（程序本身会被删除）', mbConfirmation, MB_YESNO or MB_DEFBUTTON2) = IDYES then begin
    Log('用户选择删除应用数据目录：' + DataDir);
    DelTree(DataDir, True, True, True);
  end;
end;
