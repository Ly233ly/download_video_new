/**
 * **唯一**调用 Wails 的地方（[16 §3.1] 的 S1）。
 *
 * 组件与 store **不得**直接访问 `window.go` 或 Wails 运行时——否则绑定层一变，
 * 全仓都要改。所有方法在这里做三件事：
 *   1. 类型化包装；
 *   2. 把后端的失败转成 `Result`（**不得**把失败静默当成功，[16 §3.1]）；
 *   3. 后端缺席（例如纯浏览器里跑测试）时给出明确结果，而不是抛未捕获异常。
 *
 * 本文件只搬数据，**不做业务判断**：完成与否、能不能重试，判断在 Go 侧
 * （[02 B-313]：界面只投影真实状态；[16 §3.1]）。
 */
import { isTheme, type Theme } from '../theme/theme';

/**
 * 绑定层结果（[04 §3.1]）。
 *
 * `code` 只在**新接入**的域（视频号捕获、诊断）上出现：那两处要把「接口未接线」
 * 与「调用失败」分开呈现（[09 §3.5] 要求卡片写「未接入」而不是编数字）。既有方法
 * 保持原来的两个字段，避免既有断言与调用点无谓改动。
 */
export type Result<T> = { ok: true; value: T } | { ok: false; message: string; code?: string };

/* ------------------------------------------------------------------ *
 * 计划的线上类型
 *
 * 字段**逐条对齐 Go 侧的投影**：`internal/service/plans.go` 的 `PlanView` / `Paged`
 * 与 `plans_validate.go` 的 `CreatePlanRequest`（[04 §7] 的 I2 已由那边定稿）。
 * 命名即 Go 的 json tag；没有 tag 的结构体（`CreatePlanRequest`）按字段名的大小写
 * 不敏感匹配，所以这里用 camelCase。
 * ------------------------------------------------------------------ */

/** 计划状态（[03 §3.1]、[05 §2]）。终态：completed / failed / canceled。 */
export type PlanStatus = 'queued' | 'running' | 'completed' | 'failed' | 'canceled';

/** 阶段，只在 `running` 内推进（[05 §2.1]）。 */
export type PlanPhase = '' | 'downloading' | 'merging' | 'validating';

/** 媒体类型（[03 §3.3]）。 */
export type MediaKind = 'direct' | 'hls' | 'dash' | 'page' | 'wechat' | 'browser';

/** 合并方式（[03 §3.3]）。 */
export type MergeMode = 'single' | 'av' | 'subtitles';

/** 输出容器（[03 §3.3]）。 */
export type OutputContainer = 'mp4' | 'mkv' | 'webm' | 'm4a' | 'mp3' | 'ts';

/**
 * 计划视图（[04 §3.2] 各计划方法的返回值）。
 *
 * 带 `?` 的字段在 Go 侧是 `omitempty`（空值时整个键不出现），因此**必须**按
 * "可能不存在"处理，不能用 `=== null` 判空。
 */
export interface PlanView {
  id: string;
  /** 归一化且去敏感后的来源地址（[03 §2.1]）；媒体地址不落库（B-722）。 */
  sourceUrl: string;
  sourceTitle: string;
  mediaKind: MediaKind;
  /**
   * **实际执行的路径**（B-316、[05 §4.0]）。`null` = 尚未确定（还没开始执行）。
   *
   * 与 `mediaKind` 不同即说明发生过自动降级——创建时给的类型只是提示。
   */
  resolvedKind: MediaKind | null;
  outputName: string;
  outputContainer: OutputContainer;
  mergeMode: MergeMode;
  qualityLabel: string;

  status: PlanStatus;
  phase: PlanPhase;
  /** 0–100。**只有 `completed` 允许是 100**（B-312）。 */
  progress: number;
  downloadedBytes: number;
  /** `null` 表示长度未知，**不得**当成 0（[03 §2.1]）。 */
  totalBytes: number | null;
  phaseDetail: string;

  /** `completed` 时必须非空（B-309、[03 §2]）。 */
  finalPath?: string;
  previewPath?: string;

  attemptCount: number;
  nextAttemptAt?: number;
  errorCode?: string;
  errorMessage?: string;

  importToEagle: boolean;
  deleteAfterImport: boolean;
  createdAt: number;
  updatedAt: number;
  completedAt?: number;

  /**
   * 后端派生布尔（[02 B-313]：判断逻辑**只存在于 Go 侧**，界面只投影）。
   *
   * 按钮可用性一律用它们，界面**不得**再从 `status` 自行推断：例如 `canRetry`
   * 还取决于错误码是否可重试、媒体地址能否重建，这些前端都不知道。
   */
  canRetry: boolean;
  canStop: boolean;
  /** `completed` 且最终路径非空——对应 B-309 的「打开所在文件夹」。 */
  canOpen: boolean;
  /** 补导 Eagle（B-211：Eagle 不可用时为 false）。阶段 4 用。 */
  canImport: boolean;
  /**
   * Eagle 导入任务状态（A2，2026-12-05）：空/缺失表示没有导入记录；
   * 其余取 `jobs` 表状态（queued/waiting/running/imported/failed/skipped）。
   */
  eagleImport?: EagleImportStatus;
  /** 导入失败的短原因（可直接展示）。 */
  eagleImportError?: string;
}

/** Eagle 导入状态（Go 侧 `store.Job` 的状态白名单）。 */
export type EagleImportStatus =
  'queued' | 'waiting' | 'running' | 'imported' | 'failed' | 'skipped';

/**
 * 分页信封（[04 §3.2] 的 `Paged<T>`）。
 *
 * `limit` 是**实际生效**的值：后端会把它夹进 [03 §4.5] 的上限并回显（单次最多 200 条）。
 */
export interface Paged<T> {
  items: T[];
  total: number;
  offset: number;
  limit: number;
}

/**
 * `PlansList` 入参（[04 §3.2]、Go 侧 `PlansListRequest`）。
 *
 * B-310 禁止分页控件，但绑定层必须显式给 `offset`/`limit`（[16 §3.1] 的 B3）。
 */
export interface PlansListQuery {
  /** 空数组表示不按状态过滤。 */
  statuses: PlanStatus[];
  offset: number;
  limit: number;
}

/** 轨道选择（[05 §3.1]、Go 侧 `StreamTrack`）。 */
export interface StreamTrack {
  kind: 'video' | 'audio' | 'subtitle';
  index: number;
  quality?: string;
  bitrate?: number;
}

/**
 * `PlanCreate` 入参（[05 §3.1]、Go 侧 `CreatePlanRequest`）。
 *
 * **刻意不暴露 `headers` 与 `wechat`**：那是会话凭据与视频号解密上下文（B-303、B-722），
 * 桌面界面永远不持有它们——走那条路的是捕获链路自己。`url` 同样只在内存使用，
 * 落库的是后端归一化且去敏感后的 `sourceUrl`。
 */
export interface CreatePlanRequest {
  /** 媒体地址或页面地址，按 `mediaKind` 解释。 */
  url: string;
  pageUrl?: string;
  mediaKind: MediaKind;
  sourceTitle?: string;
  outputName: string;
  outputContainer: OutputContainer;
  mergeMode: MergeMode;
  qualityLabel?: string;
  /** 省略表示由下载引擎自行解析；显式空数组会被后端按 `missing_media` 拒绝。 */
  tracks?: StreamTrack[];
  importToEagle?: boolean;
  deleteAfterImport?: boolean;
}

/* ------------------------------------------------------------------ *
 * 事件名与载荷（[04 §4.1]/[04 §4.2]，同名常量在 Go 侧 `internal/ui/events.go`）
 * ------------------------------------------------------------------ */

const EventPlanChanged = 'planChanged';
const EventPlansChanged = 'plansChanged';
const EventPlanProgress = 'planProgress';
const EventSettingsChanged = 'settingsChanged';

/** Go 侧 `window.go.ui.UI`（Wails 绑定路径）。方法可能缺席——后端未落地时就是如此。 */
interface UiBinding {
  GetTheme(): Promise<string>;
  SetTheme(theme: string): Promise<void>;
  PlansList(query: PlansListQuery): Promise<unknown>;
  PlanGet(id: string): Promise<unknown>;
  PlanCreate(request: CreatePlanRequest): Promise<unknown>;
  PlanStop(id: string): Promise<unknown>;
  PlanRetry(id: string): Promise<unknown>;
  PlanRemove(id: string): Promise<void>;
  PlanOpenOutput(id: string): Promise<void>;
  /** A4：把一条已完成计划补导进 Eagle。 */
  PlanImportEagle(id: string): Promise<void>;
  SettingsGet(): Promise<unknown>;
  SettingsUpdate(patch: SettingsPatch): Promise<unknown>;
  CacheStatus(): Promise<unknown>;
  CacheClear(mode: CacheClearMode): Promise<unknown>;
  AppStatus(): Promise<unknown>;
  /** 媒体健康（[04 §3.2]）。拍摄/下载工具的就绪状态，诊断页的「媒体工具」卡片用。 */
  MediaHealth(): Promise<unknown>;
  /** 站点规则（[04 §3.2]、[04 §3.2] 的 `SiteRuleView[]`）。诊断页的「站点适配器」卡片用。 */
  SitesList(): Promise<unknown>;
  /* ===== 视频号捕获（[04 §3.2]）===== */
  CaptureState(): Promise<unknown>;
  CaptureStart(): Promise<unknown>;
  CaptureStop(): Promise<unknown>;
  /**
   * 重新接管流量（[04 §3.2]）：**无入参**，返回 `CaptureState`。
   *
   * 刻意**不**进 `hasWechatBindings()`：老后端缺这个方法时整页仍必须可用。
   */
  CaptureReacquire(): Promise<unknown>;
  CaptureCandidates(): Promise<unknown>;
  CaptureCertStatus(): Promise<unknown>;
  CaptureCertInstall(): Promise<unknown>;
  /** 从候选创建计划：**只传两个 ID**（[04 §3.2]、[06 §5]）。 */
  PlanCreateFromCandidate(request: CandidatePlanRequest): Promise<unknown>;
  /* ===== 诊断（[04 §3.2]：只有这两个方法，日志尾部只在导出文件的 I 组里）===== */
  DiagnosticsExport(): Promise<unknown>;
  DiagnosticsOpenDir(): Promise<void>;
}

/** Wails 注入的事件通道（`frontend/wailsjs/runtime/runtime.js` 用的就是 `window.runtime`）。 */
interface WailsRuntime {
  EventsOn(eventName: string, callback: (...args: unknown[]) => void): () => void;
}

function backend(): Partial<UiBinding> | null {
  const wails = (globalThis as { go?: { ui?: { UI?: Partial<UiBinding> } } }).go;
  return wails?.ui?.UI ?? null;
}

function wailsRuntime(): WailsRuntime | null {
  return (globalThis as { runtime?: WailsRuntime }).runtime ?? null;
}

/** 后端是否可用（纯前端调试与测试时为 false）。 */
export function hasBackend(): boolean {
  return backend() !== null;
}

/**
 * 本轮新接入的两个域（视频号捕获、诊断）的稳定机器码形状：全小写、下划线分词。
 *
 * Wails 把 Go 侧 `error` 直接当拒绝原因抛出，码与可读消息混在同一个字符串里；
 * 界面需要把码单独摘出来等宽显示（[09 §3.2]、[09 §3.5]）。**只认这两个前缀**：
 * 既有方法的失败消息保持原样（不带 `code`），不改变它们的返回形状。
 */
const STABLE_CODE = /(?:^|[^a-z0-9_])((?:capture|diagnostics)_[a-z0-9]+(?:_[a-z0-9]+)*)/;

function failure(error: unknown): Result<never> {
  // Wails 把 Go 侧 `error` 直接当拒绝原因抛出，可能不是 Error 实例。
  const message =
    typeof error === 'string' && error.trim() !== ''
      ? error
      : error instanceof Error
        ? error.message
        : '后端调用失败';
  const code = STABLE_CODE.exec(message)?.[1];
  return code === undefined ? { ok: false, message } : { ok: false, message, code };
}

/** 方法是否已在绑定对象上就绪。后端未落地时 Wails 不会生成这些方法，调用会抛 TypeError。 */
function method<K extends keyof UiBinding>(name: K): UiBinding[K] | null {
  const api = backend();
  const fn = api?.[name];
  return typeof fn === 'function' ? (fn as UiBinding[K]) : null;
}

/**
 * 计划接口是否可用。
 *
 * 两样东西缺一不可：方法本身与事件通道。缺方法（后端未落地）时界面只能说明
 * "未连接"；缺事件通道时列表拉一次就再也不会更新，同样不可用。
 */
export function hasPlanBindings(): boolean {
  return backend() !== null && method('PlansList') !== null && wailsRuntime() !== null;
}

/* ------------------------------------------------------------------ *
 * 主题
 * ------------------------------------------------------------------ */

/** 读取持久化的主题。后端不可用或取值非法时，分别给出明确结果。 */
export async function getTheme(): Promise<Result<Theme>> {
  const call = method('GetTheme');
  if (!call) {
    return { ok: false, message: '桌面端未连接' };
  }
  try {
    const value = await call();
    if (!isTheme(value)) {
      return { ok: false, message: '桌面端返回了未知的主题值' };
    }
    return { ok: true, value };
  } catch (error) {
    return failure(error);
  }
}

/** 持久化主题；失败必须让调用方知道（B-804 的持久值要与界面一致）。 */
export async function setTheme(theme: Theme): Promise<Result<void>> {
  const call = method('SetTheme');
  if (!call) {
    return { ok: false, message: '桌面端未连接，主题未保存' };
  }
  try {
    await call(theme);
    return { ok: true, value: undefined };
  } catch (error) {
    return failure(error);
  }
}

/* ------------------------------------------------------------------ *
 * 计划（[04 §3.2]）
 * ------------------------------------------------------------------ */

function notConnected(what: string): Result<never> {
  return { ok: false, message: `桌面端未提供${what}接口` };
}

/** 校验一个来自后端的计划视图：只认关键判别字段，认不出就明确报错（不返回半成品）。 */
function parsePlan(value: unknown): Result<PlanView> {
  if (typeof value !== 'object' || value === null) {
    return { ok: false, message: '桌面端返回了无法识别的任务记录' };
  }
  const plan = value as Partial<PlanView>;
  if (typeof plan.id !== 'string' || plan.id === '' || !isPlanStatus(plan.status)) {
    return { ok: false, message: '桌面端返回了无法识别的任务记录' };
  }
  return { ok: true, value: plan as PlanView };
}

function isPlanStatus(value: unknown): value is PlanStatus {
  return (
    value === 'queued' ||
    value === 'running' ||
    value === 'completed' ||
    value === 'failed' ||
    value === 'canceled'
  );
}

/** 计划列表（[04 §3.2]）。B-310 不分页，但入参必须显式给出 `offset`/`limit`（[16 §3.1] B3）。 */
export async function plansList(query: PlansListQuery): Promise<Result<Paged<PlanView>>> {
  const call = method('PlansList');
  if (!call) {
    return notConnected('任务列表');
  }
  try {
    const raw = await call(query);
    const items = (raw as Partial<Paged<unknown>> | null)?.items;
    if (!Array.isArray(items)) {
      return { ok: false, message: '桌面端返回了无法识别的任务列表' };
    }
    return { ok: true, value: { ...(raw as Paged<PlanView>), items: items as PlanView[] } };
  } catch (error) {
    return failure(error);
  }
}

/** 单个计划（[04 §3.2]）。 */
export async function planGet(id: string): Promise<Result<PlanView>> {
  const call = method('PlanGet');
  if (!call) {
    return notConnected('任务详情');
  }
  try {
    return parsePlan(await call(id));
  } catch (error) {
    return failure(error);
  }
}

/** 创建下载计划（[04 §3.2]）。重复提交由调用方禁止连点（[04 §3.2] 幂等性一节）。 */
export async function planCreate(request: CreatePlanRequest): Promise<Result<PlanView>> {
  const call = method('PlanCreate');
  if (!call) {
    return notConnected('创建任务');
  }
  try {
    return parsePlan(await call(request));
  } catch (error) {
    return failure(error);
  }
}

/** 停止（[05 §10]：非终态 → `canceled`）。 */
export async function planStop(id: string): Promise<Result<PlanView>> {
  const call = method('PlanStop');
  if (!call) {
    return notConnected('停止任务');
  }
  try {
    return parsePlan(await call(id));
  } catch (error) {
    return failure(error);
  }
}

/** 重试（[05 §2.2]：只有 `failed` 能手动重试，且取决于错误码与地址能否重建）。 */
export async function planRetry(id: string): Promise<Result<PlanView>> {
  const call = method('PlanRetry');
  if (!call) {
    return notConnected('重试任务');
  }
  try {
    return parsePlan(await call(id));
  } catch (error) {
    return failure(error);
  }
}

/** 删除记录（[04 §3.2]）。只删数据库记录，文件归属判定在 Go 侧（B-402/B-403）。 */
export async function planRemove(id: string): Promise<Result<void>> {
  const call = method('PlanRemove');
  if (!call) {
    return notConnected('删除任务记录');
  }
  try {
    await call(id);
    return { ok: true, value: undefined };
  } catch (error) {
    return failure(error);
  }
}

/**
 * 打开计划的输出所在目录（B-309 要求的入口）。
 *
 * 后端已落地：`internal/ui/plans.go` 的 `PlanOpenOutput` → `Service.PlanOpen`，
 * 归属校验与错误码与 HTTP `/api/plan/open` 共用同一实现。
 */
export async function planOpenOutput(id: string): Promise<Result<void>> {
  const call = method('PlanOpenOutput');
  if (!call) {
    return notConnected('打开所在文件夹');
  }
  try {
    await call(id);
    return { ok: true, value: undefined };
  } catch (error) {
    return failure(error);
  }
}

/**
 * 把已完成计划补导进 Eagle（A4）。
 *
 * 失败原因直接来自后端（Eagle 未连接 / 文件已不在原位置 / 已导入过），
 * 界面原样展示，不猜测。
 */
export async function planImportEagle(id: string): Promise<Result<void>> {
  const call = method('PlanImportEagle');
  if (!call) {
    return notConnected('补导到 Eagle');
  }
  try {
    await call(id);
    return { ok: true, value: undefined };
  } catch (error) {
    return failure(error);
  }
}

/* ------------------------------------------------------------------ *
 * 设置与缓存（[04 §3.3]）
 *
 * 字段逐条对齐 Go 侧的投影：`SettingsView` 覆盖 `settings` 表全部键（[04 §3.3.5]），
 * `SettingsPatch` 是它的**子集**——没出现的键后端保持不变。
 * ------------------------------------------------------------------ */

/** 代理模式（[03 §2.4]：`auto` / `direct` / `manual`）。 */
export type ProxyMode = 'auto' | 'direct' | 'manual';

/** 缓存清理方式：手动清理，或按保留期清理（[04 §3.3]、B-405）。 */
export type CacheClearMode = 'manual' | 'auto';

/**
 * 设置视图（[04 §3.3.5]）。**13 个键全部存在**，不是 `omitempty`。
 *
 * 桌面设置页只呈现其中一部分（见 `SettingsPage`）；`browserDownloadMode` /
 * `extensionOrigin` 的写入方是扩展弹窗（B-220），桌面端只读、不回写。
 *
 * `autostart` 不在 `settings` 表里：它是**系统状态**（HKCU 的 Run 键），
 * 后端每次读设置都现场查询，见 [09 §3.5] 与 `platform.Autostart`。
 */
export interface SettingsView {
  theme: Theme;
  proxyMode: ProxyMode;
  proxyUrl: string;
  cacheRetentionDays: number;
  downloadConcurrency: number;
  retryMax: number;
  progressThrottleMs: number;
  uploadSessionLimit: number;
  outputDir: string;
  browserDownloadMode: boolean;
  extensionOrigin: string;
  lastUpdateCheck: number;
  autostart: boolean;
}

/**
 * 设置补丁（[04 §3.3.5]）：只含要改的键。**未知键与非法取值由后端拒绝**。
 *
 * 这里刻意只声明桌面端允许提交的键：`browserDownloadMode` / `extensionOrigin` /
 * `lastUpdateCheck` 不在其中（B-220 的写入方只有扩展弹窗），类型层面就挡住。
 * `autostart` 虽然可写，但写的是系统启动项而不是 `settings` 表。
 */
export interface SettingsPatch {
  theme?: Theme;
  proxyMode?: ProxyMode;
  proxyUrl?: string;
  cacheRetentionDays?: number;
  downloadConcurrency?: number;
  retryMax?: number;
  progressThrottleMs?: number;
  uploadSessionLimit?: number;
  outputDir?: string;
  autostart?: boolean;
}

/**
 * 缓存统计（[04 §3.3]）。
 *
 * `debugBytes` / `debugFiles` 是开发者调试采集（`debug\capture-*.jsonl`，2026-10-17 起）。
 * `logBytes` / `logFiles` 统计**全部日志**（含正在写入的 `liudi.log`，口径 2026-10-17 调整）。
 */
export interface CacheStatus {
  tempBytes: number;
  tempPlans: number;
  previewBytes: number;
  previewFiles: number;
  debugBytes: number;
  debugFiles: number;
  logBytes: number;
  logFiles: number;
  retentionDays: number;
}

/** 缓存清理结果（[04 §3.3]）。`skippedActive` 是 B-405 要求跳过的活动任务目录数。 */
export interface CacheClearResult {
  mode: CacheClearMode;
  freedBytes: number;
  removedFiles: number;
  skippedActive: number;
  failed: number;
}

/**
 * `AppStatus` 返回的 `service.HealthView`（json tag 见 `internal/service/plans.go`）。
 *
 * 只用于「更新 / 关于」组显示版本；健康细节（Eagle、媒体工具）阶段 4 才用得上。
 */
export interface AppStatusView {
  service: string;
  version: string;
  apiProtocol: number;
  eagleAvailable: boolean;
  mediaToolsReady: boolean;
}

function isProxyMode(value: unknown): value is ProxyMode {
  return value === 'auto' || value === 'direct' || value === 'manual';
}

function isCacheClearMode(value: unknown): value is CacheClearMode {
  return value === 'manual' || value === 'auto';
}

/** 校验设置视图：只认关键判别字段，认不出就明确报错（不返回半成品）。 */
function parseSettings(value: unknown): Result<SettingsView> {
  if (typeof value !== 'object' || value === null) {
    return { ok: false, message: '桌面端返回了无法识别的设置' };
  }
  const view = value as Partial<SettingsView>;
  const usable =
    isTheme(view.theme) &&
    isProxyMode(view.proxyMode) &&
    typeof view.proxyUrl === 'string' &&
    typeof view.cacheRetentionDays === 'number' &&
    typeof view.lastUpdateCheck === 'number' &&
    typeof view.autostart === 'boolean';
  if (!usable) {
    return { ok: false, message: '桌面端返回了无法识别的设置' };
  }
  return { ok: true, value: view as SettingsView };
}

function parseCacheStatus(value: unknown): Result<CacheStatus> {
  if (typeof value !== 'object' || value === null) {
    return { ok: false, message: '桌面端返回了无法识别的缓存统计' };
  }
  const status = value as Partial<CacheStatus>;
  const usable =
    typeof status.tempBytes === 'number' &&
    typeof status.tempPlans === 'number' &&
    typeof status.previewBytes === 'number' &&
    typeof status.previewFiles === 'number' &&
    typeof status.debugBytes === 'number' &&
    typeof status.debugFiles === 'number' &&
    typeof status.logBytes === 'number' &&
    typeof status.logFiles === 'number';
  if (!usable) {
    return { ok: false, message: '桌面端返回了无法识别的缓存统计' };
  }
  return { ok: true, value: status as CacheStatus };
}

function parseCacheClearResult(value: unknown): Result<CacheClearResult> {
  if (typeof value !== 'object' || value === null) {
    return { ok: false, message: '桌面端返回了无法识别的清理结果' };
  }
  const result = value as Partial<CacheClearResult>;
  const usable =
    isCacheClearMode(result.mode) &&
    typeof result.freedBytes === 'number' &&
    typeof result.removedFiles === 'number' &&
    typeof result.skippedActive === 'number' &&
    typeof result.failed === 'number';
  if (!usable) {
    return { ok: false, message: '桌面端返回了无法识别的清理结果' };
  }
  return { ok: true, value: result as CacheClearResult };
}

function parseAppStatus(value: unknown): Result<AppStatusView> {
  if (typeof value !== 'object' || value === null) {
    return { ok: false, message: '桌面端返回了无法识别的应用状态' };
  }
  const status = value as Partial<AppStatusView>;
  // 版本是唯一被界面投影的字段；空串留给界面显示「未知」，不算解析失败。
  if (typeof status.version !== 'string') {
    return { ok: false, message: '桌面端返回了无法识别的应用状态' };
  }
  return { ok: true, value: status as AppStatusView };
}

/**
 * 设置与缓存接口是否可用。
 *
 * 四件事缺一不可：读设置、存设置、读缓存统计、清缓存——少任何一个，页面上就会
 * 出现读不出的数字或点不动的按钮，所以整体按"未连接"呈现。逐次调用的失败仍由各
 * 包装函数如实报出（这里**不**做业务判断）。
 *
 * 与 `hasPlanBindings()` 的差别：设置走的是请求/响应，没有事件通道要求。
 */
export function hasSettingsBindings(): boolean {
  return (
    backend() !== null &&
    method('SettingsGet') !== null &&
    method('SettingsUpdate') !== null &&
    method('CacheStatus') !== null &&
    method('CacheClear') !== null
  );
}

/** 读取设置（[04 §3.3.5]）。 */
export async function settingsGet(): Promise<Result<SettingsView>> {
  const call = method('SettingsGet');
  if (!call) {
    return notConnected('设置');
  }
  try {
    return parseSettings(await call());
  } catch (error) {
    return failure(error);
  }
}

/**
 * 保存设置补丁（[04 §3.3.5]）。
 *
 * 后端保存成功后返回**最新**设置，失败会 reject 并带中文可展示文案——这里一律转成
 * `Result`，**不得**把失败当成功（[16 §3.1]；B-806 要求保存失败留在当前页并提示）。
 */
export async function settingsUpdate(patch: SettingsPatch): Promise<Result<SettingsView>> {
  const call = method('SettingsUpdate');
  if (!call) {
    return notConnected('保存设置');
  }
  try {
    return parseSettings(await call(patch));
  } catch (error) {
    return failure(error);
  }
}

/** 缓存统计（[04 §3.3]）。 */
export async function cacheStatus(): Promise<Result<CacheStatus>> {
  const call = method('CacheStatus');
  if (!call) {
    return notConnected('缓存统计');
  }
  try {
    return parseCacheStatus(await call());
  } catch (error) {
    return failure(error);
  }
}

/** 清理缓存（B-405：不得进入「已完成」目录，不得删除活动任务缓存）。 */
export async function cacheClear(mode: CacheClearMode): Promise<Result<CacheClearResult>> {
  const call = method('CacheClear');
  if (!call) {
    return notConnected('清理缓存');
  }
  try {
    return parseCacheClearResult(await call(mode));
  } catch (error) {
    return failure(error);
  }
}

/** 应用健康视图（`AppStatus`），用于「更新 / 关于」组显示版本。 */
export async function appStatus(): Promise<Result<AppStatusView>> {
  const call = method('AppStatus');
  if (!call) {
    return notConnected('应用状态');
  }
  try {
    return parseAppStatus(await call());
  } catch (error) {
    return failure(error);
  }
}

/* ------------------------------------------------------------------ *
 * 计划事件（[04 §4]）
 *
 * 每个事件一个订阅函数，**返回取消函数**（[16 §3.1]；卸载必须调用，见 §4.1 `P-109`）。
 * 载荷非法时忽略这一次，不让一个坏载荷打断订阅——事件不是数据库，权威在 Go 侧。
 * ------------------------------------------------------------------ */

function subscribe<T>(
  eventName: string,
  parse: (payload: unknown) => T | null,
  handler: (value: T) => void,
): () => void {
  const runtime = wailsRuntime();
  if (!runtime) {
    return () => {};
  }
  const off = runtime.EventsOn(eventName, (payload) => {
    const parsed = parse(payload);
    if (parsed !== null) {
      handler(parsed);
    }
  });
  // 取消函数必须真的可调用：调用方在卸载时会无差别地调用它（[16 §4.1] `P-109`）。
  return typeof off === 'function' ? off : () => {};
}

function parsePlanId(payload: unknown): string | null {
  if (typeof payload !== 'object' || payload === null) {
    return null;
  }
  const id = (payload as { id?: unknown }).id;
  return typeof id === 'string' && id !== '' ? id : null;
}

/** `planChanged`（载荷 `{id}`）：前端重新 `PlanGet(id)`（[04 §4.1]）。 */
export function subscribePlanChanged(handler: (id: string) => void): () => void {
  return subscribe(EventPlanChanged, parsePlanId, handler);
}

/** `plansChanged`（载荷 `{}`）：前端重新 `PlansList()`（[04 §4.1]）。 */
export function subscribePlansChanged(handler: () => void): () => void {
  return subscribe(EventPlansChanged, () => true, handler);
}

/** `planProgress`（载荷为**完整** `PlanView`）：前端直接覆盖该条（[04 §4.2]）。 */
export function subscribePlanProgress(handler: (view: PlanView) => void): () => void {
  return subscribe(
    EventPlanProgress,
    (payload) => {
      const parsed = parsePlan(payload);
      return parsed.ok ? parsed.value : null;
    },
    handler,
  );
}

/**
 * `settingsChanged`（载荷 `{}`）：前端重新 `SettingsGet()`（[04 §4.1]）。
 *
 * 设置不只有桌面设置页会改——扩展弹窗改 `browser_download_mode` 也走后端写入，
 * 所以权威值变了必须由后端推事件，前端不能靠"自己改过才知道"。
 */
export function subscribeSettingsChanged(handler: () => void): () => void {
  return subscribe(EventSettingsChanged, () => true, handler);
}

/* ================================================================== *
 * 视频号捕获（[04 §3.2] 的方法 + [04 §3.3.6]~[04 §3.3.9] 的视图类型）
 *
 * 字段名逐字对齐文档里的表，不改名、不加派生字段。视图本身不含媒体地址、
 * 解密键与签名参数（B-721/B-722），所以这里也没有任何装地址的字段——
 * 提交时只传 candidateId 与 variantId，地址与解密上下文由后端从内存会话取。
 * ================================================================== */

/** 捕获阶段（[04 §3.3.6]；与 [04 §5.2] 的 state.result.phase 同一套取值）。 */
export type CapturePhase =
  'stopped' | 'starting' | 'waiting_wechat' | 'capturing' | 'stopping' | 'failed';

/**
 * 代理侧计数（[04 §3.3.6.1]）：十项整数，JSON 名逐字取自该表。
 *
 * **只计数**，不含主机名、地址、URL、路径与秘密；未运行时十项全 0。
 */
export interface CaptureProxyStats {
  /** 已处理的代理请求数。 */
  connectionsHandled: number;
  /** 当前活动连接数。 */
  activeConnections: number;
  /** 峰值连接数。 */
  peakConnections: number;
  /** 因为超过连接上限被拒的连接数。 */
  rejectedConnections: number;
  /** 成功终止 TLS 并解析出请求的次数。 */
  tlsIntercepted: number;
  /** 终止 TLS 握手失败的次数。 */
  tlsFailed: number;
  /** 识别脚本投递次数。 */
  bridgeServed: number;
  /** 已注入识别脚本的 HTML 响应数。 */
  htmlInjected: number;
  /** 已插桩的 JS 响应数。 */
  scriptsInstrumented: number;
  /** 上游或隧道建立失败次数。 */
  upstreamFailures: number;
}

/** 捕获状态（[04 §3.3.6]）。14 个字段全部呈现，不得省略（[09 §3.2]）。 */
export interface CaptureState {
  phase: CapturePhase;
  /** 当前会话登记过的候选数。 */
  candidateCount: number;
  /** 页面内部观察计数（诊断用，解释放 ⓘ）。 */
  observationCount: number;
  /** 当前绑定的内容；无 active 时为 null（不得用空串冒充）。 */
  activeObjectId: string | null;
  /** 当前绑定标题；未绑定时为 null（界面不显示占位「—」）。 */
  activeTitle: string | null;
  certInstalled: boolean;
  /** 已安装根证书的 SHA-1（大写十六进制）。 */
  certFingerprint: string | null;
  /** 本程序当前是否持有并写入了系统代理（**写入事实**，启动快照）。 */
  proxyApplied: boolean;
  /**
   * 运行期现场核对发现系统代理已不是本程序写入的值（**现场事实**，[06 §7.6]）。
   *
   * 与 `proxyApplied` 不互斥：同时为 true = 持有凭据但现场已被改写。未运行时恒 false。
   */
  proxyLost: boolean;
  /** `proxyLost = true` 时后端给出的固定文案，界面逐字显示；否则为 null。 */
  proxyNotice: string | null;
  /** 代理侧计数（[04 §3.3.6.1]）；未运行时十项全 0。 */
  proxyStats: CaptureProxyStats;
  /** 稳定机器码；phase 为 failed 时必须非空。 */
  lastErrorCode: string | null;
  /** 可直接展示的中文短文案，不含路径、URL 或秘密。 */
  lastErrorMessage: string | null;
  /** 浏览器下载模式下的提示文案；其他情况为 null。 */
  browserModeNotice: string | null;
}

/** 档位（[04 §3.3.7] 的 Variant）。 */
export interface Variant {
  /** 档位 ID（提交时作 variantId）。 */
  id: string;
  /** 可读档位标签，必须如实（B-723）。 */
  qualityLabel: string;
  width: number;
  height: number;
  fileSize: number;
  /** spec[].fileFormat 原样字符串。 */
  format: string;
  /** 明确档的 X-snsvideoflag；原画候选为空串。 */
  deliverySpec: string;
  /** 是否走原画路径；feature-gate 关闭时不出现 true（[06 §6.7]）。 */
  isOriginal: boolean;
  /** 声明码率（b/s），未知为 0。 */
  bitrate: number;
  /** 是否需要前缀解密。 */
  encrypted: boolean;
}

/** 候选视图（[04 §3.3.7]）。不含任何 URL（含封面）、decodeKey、token、encfilekey。 */
export interface CaptureCandidateView {
  /** 候选 ID（会话内唯一；提交时用它）。 */
  id: string;
  objectId: string;
  title: string;
  author: string;
  authorId: string;
  durationMs: number;
  /** RFC 3339。 */
  createdAt: string;
  /** RFC 3339。 */
  updatedAt: string;
  /** variants 长度（列表页用，避免前端再算）。 */
  variantCount: number;
  variants: Variant[];
}

/** 根证书状态（[04 §3.3.8]）。 */
export interface CertStatus {
  /** 是否已安装且指纹匹配。 */
  installed: boolean;
  /** 根证书 DER 的 SHA-1（大写十六进制）；无证书时为 null。 */
  fingerprint: string | null;
  /** 证书主体名（CN）。 */
  subject: string;
  /** 到期时间（RFC 3339）；无证书时为 null。 */
  notAfter: string | null;
  /** 安装时是否还需要用户亲自确认 Windows 警告（B-702）。 */
  needsUserConfirm: boolean;
}

/** 从候选建计划的入参：只有两个 ID（[04 §3.2]、[09 §3.2]）。 */
export interface CandidatePlanRequest {
  candidateId: string;
  /** 为空串表示由后端按 [06 §6.2] 选默认档。 */
  variantId: string;
}

/** 截断明细（[09 §3.5]：每项写明哪一组、截到多少字节）。 */
export interface DiagnosticsTruncation {
  group: string;
  bytes: number;
}

/**
 * 诊断导出结果（[04 §3.3.9]）。不含绝对路径：路径会泄露用户名。
 *
 * truncated / truncations 不在 [04 §3.3.9] 的字段表里，但 [09 §3.5] 要求界面呈现
 * 「超过 2 MiB 已截断」与截断明细。这两个字段按可选解析：后端给了就渲染，
 * 没给就不编（不在前端臆造截断结论）。
 */
export interface DiagnosticsExportResult {
  /** 导出文件名（不含目录）。 */
  fileName: string;
  /** 生成时间（RFC 3339）。 */
  createdAt: string;
  /** 文件字节数。 */
  bytes: number;
  truncated?: boolean;
  truncations?: DiagnosticsTruncation[];
}

/** 工具版本的新鲜度（[04 §3.3.10]）。 */
export interface MediaToolFreshness {
  /** 版本发布日期距今天数。 */
  ageDays: number;
  /** 已超过阈值天数；**只是提示，不阻断下载**。 */
  stale: boolean;
  /** 本次判断用的阈值天数（后端给，界面不写死）。 */
  staleAfterDays: number;
}

/** 媒体工具健康（MediaHealth，[04 §3.2]）。 */
export interface MediaToolHealth {
  name: string;
  version: string;
  ready: boolean;
  /** 版本新鲜度；缺失 = 判断不了（版本号里没有日期），界面既不写「新鲜」也不写「过期」。 */
  freshness?: MediaToolFreshness | null;
}

/**
 * 媒体工具健康（MediaHealth，[04 §3.2]）。
 *
 * ⚠ 文档只登记了方法名与返回类型名，没有字段表（[04 §3.3] 未覆盖它）。这里按
 * [09 §3.5]「媒体工具」卡片所需（名称 / 版本 / 是否就绪）与 [11 T-DIAG-01] 的
 * mediaTools 组形态定义；解析时 tools 与 items 两种键名都认，形状不符即报错。
 *
 * 「系统代理」卡片要的三项（是否启用 / 本次取字节的代理路径 / 重定向策略）也在这个
 * 载荷里，按**可选**解析：后端没给就写「未接入」，不编造。
 */
export interface MediaHealth {
  /** 全部外部工具是否就绪（与 Health.mediaToolsReady 同义）。 */
  ready: boolean;
  tools: MediaToolHealth[];
  /** Windows 系统代理是否启用；后端没给就不解析（界面写「未接入」）。 */
  systemProxyEnabled?: boolean;
  /** 本次取字节的代理路径（`system` / `direct`）；缺失即「未接入」。 */
  fetchProxyMode?: string;
  /** 本次取字节的重定向策略（当前只有 `same_registrable_domain`）；缺失即「未接入」。 */
  fetchRedirectPolicy?: string;
}

/**
 * 站点规则视图（SiteRuleView，[04 §3.2]）。
 *
 * ⚠ 同上：文档只登记了类型名。字段取自 SiteSet 的入参（domain / enabled /
 * includeSubdomains）与 [09 §3.5]「站点适配器」卡片所需的核对状态
 * （id / updatedFor / isGeneric）。全部按可选解析——后端没给就显示「未接入」，
 * 不编「已核对」。
 */
/** 适配器核对状态（Go 侧 `diagnostics.AdapterReviewed` 等三个投影取值）。 */
export type AdapterReviewStatus = 'reviewed' | 'unreviewed' | 'maybe_stale';

export interface SiteRuleView {
  id?: string;
  name?: string;
  /** 适配器覆盖的主机规则（域名）。 */
  domain?: string;
  /** 最后按真实页面核对的时间（YYYY-MM）；从未核对为 null 或缺失。 */
  updatedFor?: string | null;
  /** 是否为 generic（通用声明）。 */
  isGeneric?: boolean;
  /** 主机规则数（[09 §3.5] 的 D 组）；后端没给就不显示。 */
  hostRuleCount?: number;
  /**
   * 后端给出的核对状态。**给了就用它**——[09 §3.5] 要求判定规则以 [14] 为准、
   * 界面不另定阈值；没给时界面才按 `updatedFor` 兜底。
   */
  reviewStatus?: AdapterReviewStatus;
  enabled?: boolean;
  includeSubdomains?: boolean;
}

const EventCaptureState = 'captureState';
const EventCaptureCandidate = 'captureCandidate';

function unresolvable(what: string): Result<never> {
  return { ok: false, message: '桌面端返回了无法识别的' + what };
}

/** 该域的方法根本没接线：界面据此写「未接入」，而不是「读取失败」（[09 §3.5]）。 */
function unwired(what: string): Result<never> {
  return { ok: false, message: '桌面端未提供' + what + '接口', code: 'backend_missing' };
}

/**
 * 某个绑定方法是否已在后端就绪。
 *
 * 诊断页必须把「未接入」与「读取失败」分开呈现（[09 §3.5] 明确要求），而既有
 * 失败分支只有消息、没有码——所以在这里先问一次有没有该方法。
 */
export function isBindingAvailable(name: keyof UiBinding): boolean {
  return method(name) !== null;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function stringOrNull(value: unknown): string | null {
  return typeof value === 'string' && value !== '' ? value : null;
}

function isCapturePhase(value: unknown): value is CapturePhase {
  return (
    value === 'stopped' ||
    value === 'starting' ||
    value === 'waiting_wechat' ||
    value === 'capturing' ||
    value === 'stopping' ||
    value === 'failed'
  );
}

/**
 * 计数：只认非负整数，其余一律按 0（[04 §3.3.6.1]：十项全 0 是有效事实）。
 *
 * 缺失、非数字与小数都不冒充成数字——界面照实显示 0，不抛异常。
 */
function countOrZero(value: unknown): number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0 ? value : 0;
}

/**
 * 代理侧计数（[04 §3.3.6.1]）。键名逐字取自该表，不改名、不加派生字段。
 *
 * 老后端还没有这个字段：整页必须继续可用，所以**缺失按十项全 0** 解析（未运行时
 * 十项全 0 本就是有效事实），而不是把整个状态判成无法识别。载荷不是对象时同理。
 */
function parseProxyStats(value: unknown): CaptureProxyStats {
  const raw: Record<string, unknown> = isRecord(value) ? value : {};
  return {
    connectionsHandled: countOrZero(raw.connectionsHandled),
    activeConnections: countOrZero(raw.activeConnections),
    peakConnections: countOrZero(raw.peakConnections),
    rejectedConnections: countOrZero(raw.rejectedConnections),
    tlsIntercepted: countOrZero(raw.tlsIntercepted),
    tlsFailed: countOrZero(raw.tlsFailed),
    bridgeServed: countOrZero(raw.bridgeServed),
    htmlInjected: countOrZero(raw.htmlInjected),
    scriptsInstrumented: countOrZero(raw.scriptsInstrumented),
    upstreamFailures: countOrZero(raw.upstreamFailures),
  };
}

function parseCaptureState(value: unknown): Result<CaptureState> {
  if (!isRecord(value) || !isCapturePhase(value.phase)) {
    return unresolvable('捕获状态');
  }
  // 两个计数是状态区的统计卡，缺了就没法呈现——判为无法识别，不拿 0 冒充。
  if (typeof value.candidateCount !== 'number' || typeof value.observationCount !== 'number') {
    return unresolvable('捕获状态');
  }
  return {
    ok: true,
    value: {
      phase: value.phase,
      candidateCount: value.candidateCount,
      observationCount: value.observationCount,
      activeObjectId: stringOrNull(value.activeObjectId),
      activeTitle: stringOrNull(value.activeTitle),
      // 布尔缺失即「不成立」：证书与代理没被确认过时不得显示成已装/已应用。
      certInstalled: value.certInstalled === true,
      certFingerprint: stringOrNull(value.certFingerprint),
      proxyApplied: value.proxyApplied === true,
      // 现场事实同样「缺失即不成立」：老后端没有该字段时不得显示成已被改写。
      proxyLost: value.proxyLost === true,
      proxyNotice: stringOrNull(value.proxyNotice),
      proxyStats: parseProxyStats(value.proxyStats),
      lastErrorCode: stringOrNull(value.lastErrorCode),
      lastErrorMessage: stringOrNull(value.lastErrorMessage),
      browserModeNotice: stringOrNull(value.browserModeNotice),
    },
  };
}

function parseVariant(value: unknown): Variant | null {
  if (!isRecord(value) || typeof value.id !== 'string' || value.id === '') {
    return null;
  }
  return {
    id: value.id,
    qualityLabel: typeof value.qualityLabel === 'string' ? value.qualityLabel : '',
    width: typeof value.width === 'number' ? value.width : 0,
    height: typeof value.height === 'number' ? value.height : 0,
    fileSize: typeof value.fileSize === 'number' ? value.fileSize : 0,
    format: typeof value.format === 'string' ? value.format : '',
    deliverySpec: typeof value.deliverySpec === 'string' ? value.deliverySpec : '',
    // B-714：原画只能是后端明确声明的 true，缺字段一律按 false。
    isOriginal: value.isOriginal === true,
    bitrate: typeof value.bitrate === 'number' ? value.bitrate : 0,
    encrypted: value.encrypted === true,
  };
}

function parseCandidate(value: unknown): CaptureCandidateView | null {
  if (!isRecord(value) || typeof value.id !== 'string' || value.id === '') {
    return null;
  }
  const variants = Array.isArray(value.variants)
    ? value.variants.map(parseVariant).filter((item): item is Variant => item !== null)
    : [];
  return {
    id: value.id,
    objectId: typeof value.objectId === 'string' ? value.objectId : '',
    title: typeof value.title === 'string' ? value.title : '',
    author: typeof value.author === 'string' ? value.author : '',
    authorId: typeof value.authorId === 'string' ? value.authorId : '',
    durationMs: typeof value.durationMs === 'number' ? value.durationMs : 0,
    createdAt: typeof value.createdAt === 'string' ? value.createdAt : '',
    updatedAt: typeof value.updatedAt === 'string' ? value.updatedAt : '',
    variantCount: typeof value.variantCount === 'number' ? value.variantCount : variants.length,
    variants,
  };
}

function parseCertStatus(value: unknown): Result<CertStatus> {
  if (!isRecord(value) || typeof value.installed !== 'boolean') {
    return unresolvable('证书状态');
  }
  return {
    ok: true,
    value: {
      installed: value.installed,
      fingerprint: stringOrNull(value.fingerprint),
      subject: typeof value.subject === 'string' ? value.subject : '',
      notAfter: stringOrNull(value.notAfter),
      needsUserConfirm: value.needsUserConfirm === true,
    },
  };
}

function parseTruncations(value: unknown): DiagnosticsTruncation[] | undefined {
  if (!Array.isArray(value)) {
    return undefined;
  }
  const items = value
    .map((item) => {
      if (!isRecord(item)) {
        return null;
      }
      const group = typeof item.group === 'string' ? item.group : '';
      const bytes = typeof item.bytes === 'number' ? item.bytes : 0;
      return group === '' ? null : { group, bytes };
    })
    .filter((item): item is DiagnosticsTruncation => item !== null);
  return items.length > 0 ? items : undefined;
}

function parseDiagnosticsResult(value: unknown): Result<DiagnosticsExportResult> {
  if (!isRecord(value) || typeof value.fileName !== 'string' || value.fileName === '') {
    return unresolvable('导出结果');
  }
  const result: DiagnosticsExportResult = {
    fileName: value.fileName,
    createdAt: typeof value.createdAt === 'string' ? value.createdAt : '',
    bytes: typeof value.bytes === 'number' ? value.bytes : 0,
  };
  if (value.truncated === true) {
    result.truncated = true;
    const truncations = parseTruncations(value.truncations);
    if (truncations !== undefined) {
      result.truncations = truncations;
    }
  }
  return { ok: true, value: result };
}

function parseMediaHealth(value: unknown): Result<MediaHealth> {
  if (!isRecord(value)) {
    return unresolvable('媒体工具状态');
  }
  // 后端可能叫 tools（卡片要的那四项），也可能直接给 items：两种都认，其余报错。
  const raw = Array.isArray(value.tools)
    ? value.tools
    : Array.isArray(value.items)
      ? value.items
      : null;
  if (raw === null) {
    return unresolvable('媒体工具状态');
  }
  const tools = raw
    .map((item) => {
      if (!isRecord(item) || typeof item.name !== 'string') {
        return null;
      }
      return {
        name: item.name,
        version: typeof item.version === 'string' ? item.version : '',
        ready: item.ready === true || item.ok === true,
      };
    })
    .filter((item): item is MediaToolHealth => item !== null);
  const health: MediaHealth = { ready: value.ready === true, tools };
  // 三项系统代理字段按可选解析：缺失或类型不符一律不写进结果（界面写「未接入」）。
  if (typeof value.systemProxyEnabled === 'boolean') {
    health.systemProxyEnabled = value.systemProxyEnabled;
  }
  if (typeof value.fetchProxyMode === 'string' && value.fetchProxyMode !== '') {
    health.fetchProxyMode = value.fetchProxyMode;
  }
  if (typeof value.fetchRedirectPolicy === 'string' && value.fetchRedirectPolicy !== '') {
    health.fetchRedirectPolicy = value.fetchRedirectPolicy;
  }
  return { ok: true, value: health };
}

function isAdapterReviewStatus(value: unknown): value is AdapterReviewStatus {
  return value === 'reviewed' || value === 'unreviewed' || value === 'maybe_stale';
}

function parseSites(value: unknown): Result<SiteRuleView[]> {
  if (!Array.isArray(value)) {
    return unresolvable('站点规则');
  }
  // 全字段可选：后端只给一部分时照实呈现，缺的部分界面写「未接入」。
  return {
    ok: true,
    value: value.filter(isRecord).map((item) => ({
      id: typeof item.id === 'string' ? item.id : undefined,
      name: typeof item.name === 'string' ? item.name : undefined,
      domain: typeof item.domain === 'string' ? item.domain : undefined,
      updatedFor: typeof item.updatedFor === 'string' ? item.updatedFor : null,
      // 两种键名都认（isGeneric / generic）：后端投影用哪个，界面不猜。
      isGeneric: item.isGeneric === true || item.generic === true,
      hostRuleCount: typeof item.hostRuleCount === 'number' ? item.hostRuleCount : undefined,
      reviewStatus: isAdapterReviewStatus(item.reviewStatus) ? item.reviewStatus : undefined,
      enabled: item.enabled === true,
      includeSubdomains: item.includeSubdomains === true,
    })),
  };
}

/**
 * 视频号捕获接口是否可用。
 *
 * 方法齐 + 事件通道在：缺事件通道时状态拉一次就再也不会更新，等于界面在撒谎
 * （[09 PF-1] 明确不轮询，权威状态只能靠推送）。与 hasPlanBindings() 同一取向。
 *
 * **不含 `CaptureReacquire`**：老后端缺这个方法时整页仍必须可用——「重新接管流量」
 * 只在 `proxyLost = true` 时出现（老后端没有该字段，恒为 false），真被调用时
 * `captureReacquire()` 会给出明确的「未提供接口」结果。
 */
export function hasWechatBindings(): boolean {
  return (
    backend() !== null &&
    method('CaptureState') !== null &&
    method('CaptureCandidates') !== null &&
    method('CaptureStart') !== null &&
    method('CaptureStop') !== null &&
    wailsRuntime() !== null
  );
}

/** 诊断导出的两个方法是否都在（[04 §3.2]：诊断只走绑定）。 */
export function hasDiagnosticsBindings(): boolean {
  return (
    backend() !== null &&
    method('DiagnosticsExport') !== null &&
    method('DiagnosticsOpenDir') !== null
  );
}

export async function captureState(): Promise<Result<CaptureState>> {
  const call = method('CaptureState');
  if (!call) {
    return unwired('视频号捕获状态');
  }
  try {
    return parseCaptureState(await call());
  } catch (error) {
    return failure(error);
  }
}

export async function captureCandidates(): Promise<Result<CaptureCandidateView[]>> {
  const call = method('CaptureCandidates');
  if (!call) {
    return unwired('视频号候选列表');
  }
  try {
    const raw = await call();
    if (!Array.isArray(raw)) {
      return unresolvable('视频号候选列表');
    }
    return {
      ok: true,
      value: raw.map(parseCandidate).filter((item): item is CaptureCandidateView => item !== null),
    };
  } catch (error) {
    return failure(error);
  }
}

/** 开始捕获（[04 §3.2]）。返回后端给出的权威状态，界面不自己拼阶段。 */
export async function captureStart(): Promise<Result<CaptureState>> {
  const call = method('CaptureStart');
  if (!call) {
    return unwired('开始捕获');
  }
  try {
    return parseCaptureState(await call());
  } catch (error) {
    return failure(error);
  }
}

export async function captureStop(): Promise<Result<CaptureState>> {
  const call = method('CaptureStop');
  if (!call) {
    return unwired('停止捕获');
  }
  try {
    return parseCaptureState(await call());
  } catch (error) {
    return failure(error);
  }
}

/**
 * 重新接管流量（[04 §3.2]、[06 §7.6]）：**无入参**，返回 `CaptureState`。
 *
 * 只由用户点击「重新接管流量」触发——检测本身不得自动调用它（B-724）。成功后界面
 * 按返回的状态整体覆盖，不自行推断。未运行时后端返回 `capture_bad_request`，
 * 上游无法安全解析时返回 `capture_upstream_unresolvable` 且不改系统代理。
 */
export async function captureReacquire(): Promise<Result<CaptureState>> {
  const call = method('CaptureReacquire');
  if (!call) {
    return unwired('重新接管流量');
  }
  try {
    return parseCaptureState(await call());
  } catch (error) {
    return failure(error);
  }
}

export async function captureCertStatus(): Promise<Result<CertStatus>> {
  const call = method('CaptureCertStatus');
  if (!call) {
    return unwired('证书状态');
  }
  try {
    return parseCertStatus(await call());
  } catch (error) {
    return failure(error);
  }
}

/** 安装根证书。Windows 的确认框由用户亲自点（B-702），界面只引导。 */
export async function captureCertInstall(): Promise<Result<CertStatus>> {
  const call = method('CaptureCertInstall');
  if (!call) {
    return unwired('安装证书');
  }
  try {
    return parseCertStatus(await call());
  } catch (error) {
    return failure(error);
  }
}

/**
 * 从候选创建下载计划（[04 §3.2]）。
 *
 * 入参只有 candidateId 与 variantId：媒体地址、解密键与请求头一律不经前端
 * （B-721/B-722），由后端从当前内存会话取。本层因此没有、也不该有别的参数。
 */
export async function planCreateFromCandidate(
  request: CandidatePlanRequest,
): Promise<Result<PlanView>> {
  const call = method('PlanCreateFromCandidate');
  if (!call) {
    return unwired('从候选创建任务');
  }
  try {
    return parsePlan(await call(request));
  } catch (error) {
    return failure(error);
  }
}

/** 导出诊断文件（[04 §3.2]）：返回值不含绝对路径。 */
export async function diagnosticsExport(): Promise<Result<DiagnosticsExportResult>> {
  const call = method('DiagnosticsExport');
  if (!call) {
    return unwired('诊断导出');
  }
  try {
    return parseDiagnosticsResult(await call());
  } catch (error) {
    return failure(error);
  }
}

/** 打开导出目录（无参）。成功与否只看「进程是否成功启动」（[09 §3.5]）。 */
export async function diagnosticsOpenDir(): Promise<Result<void>> {
  const call = method('DiagnosticsOpenDir');
  if (!call) {
    return unwired('打开导出目录');
  }
  try {
    await call();
    return { ok: true, value: undefined };
  } catch (error) {
    return failure(error);
  }
}

export async function mediaHealth(): Promise<Result<MediaHealth>> {
  const call = method('MediaHealth');
  if (!call) {
    return unwired('媒体工具状态');
  }
  try {
    return parseMediaHealth(await call());
  } catch (error) {
    return failure(error);
  }
}

export async function sitesList(): Promise<Result<SiteRuleView[]>> {
  const call = method('SitesList');
  if (!call) {
    return unwired('站点规则');
  }
  try {
    return parseSites(await call());
  } catch (error) {
    return failure(error);
  }
}

/** captureState（[04 §4.1]）：载荷就是 CaptureState，前端直接覆盖。 */
export function subscribeCaptureState(handler: (state: CaptureState) => void): () => void {
  return subscribe(
    EventCaptureState,
    (payload) => {
      const parsed = parseCaptureState(payload);
      return parsed.ok ? parsed.value : null;
    },
    handler,
  );
}

/** captureCandidate（[04 §4.1]）：载荷是新的 CaptureCandidateView，前端追加。 */
export function subscribeCaptureCandidate(
  handler: (view: CaptureCandidateView) => void,
): () => void {
  return subscribe(EventCaptureCandidate, parseCandidate, handler);
}
