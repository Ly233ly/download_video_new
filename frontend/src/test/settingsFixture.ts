import type {
  AppStatusView,
  CacheClearMode,
  CacheClearResult,
  CacheStatus,
  Result,
  SettingsView,
} from '../bindings';
import type { SettingsDraft, SettingsNotice } from '../stores/settings';

/**
 * 设置视图工厂——测试里只写关心的字段，其余取稳定默认值。
 *
 * 默认值刻意选成"有内容"的那种（保留期 3、代理自动），这样断言里出现的数字
 * 一定是测试自己写进去的，不会被默认值蒙对。
 */
export function makeSettings(overrides: Partial<SettingsView> = {}): SettingsView {
  return {
    theme: 'light',
    proxyMode: 'auto',
    proxyUrl: '',
    cacheRetentionDays: 3,
    downloadConcurrency: 2,
    retryMax: 3,
    progressThrottleMs: 200,
    uploadSessionLimit: 3,
    outputDir: 'D:\\下载',
    browserDownloadMode: false,
    extensionOrigin: '',
    lastUpdateCheck: 0,
    autostart: false,
    ...overrides,
  };
}

/** 缓存统计工厂：默认全 0（空缓存），覆盖项按需给。 */
export function makeCacheStatus(overrides: Partial<CacheStatus> = {}): CacheStatus {
  return {
    tempBytes: 0,
    tempPlans: 0,
    previewBytes: 0,
    previewFiles: 0,
    debugBytes: 0,
    debugFiles: 0,
    logBytes: 0,
    logFiles: 0,
    retentionDays: 3,
    ...overrides,
  };
}

/** 清理结果工厂：默认"什么都没删"，覆盖项按需给。 */
export function makeClearResult(overrides: Partial<CacheClearResult> = {}): CacheClearResult {
  return {
    mode: 'manual',
    freedBytes: 0,
    removedFiles: 0,
    skippedActive: 0,
    failed: 0,
    ...overrides,
  };
}

/** 应用状态工厂：页面只拿它显示版本。 */
export function makeAppStatus(overrides: Partial<AppStatusView> = {}): AppStatusView {
  return {
    service: 'liudi',
    version: '0.0.0-test',
    apiProtocol: 1,
    eagleAvailable: false,
    mediaToolsReady: false,
    ...overrides,
  };
}

/** 成功结果（少打点字，同时避免各处手写 `{ ok: true }` 写歪）。 */
export function ok<T>(value: T): Result<T> {
  return { ok: true, value };
}

/** 失败结果：`message` 就是界面要显示的中文原因。 */
export function fail(message: string): Result<never> {
  return { ok: false, message };
}

/**
 * 故意缺字段的"设置"，用来走绑定层的 `parseSettings` 失败分支。
 *
 * 类型上它必须还是 `SettingsView`（假后端的方法签名如此），运行时却少了 `proxyMode`
 * 等键——这正是"后端返回了无法识别的设置"要测的场景，所以这里必须断言。
 */
export function unrecognizedSettings(): SettingsView {
  return { theme: 'light', proxyUrl: '', cacheRetentionDays: 30 } as unknown as SettingsView;
}

/**
 * 设置 store 的**数据**状态项（不含 actions）。
 *
 * `SettingsState` 没有 export（store 的 actions 不该被外部复刻），所以这里逐键对齐；
 * 任何一列写错类型都会在 `settingsDataState()` 的断言处编译失败。
 */
export interface SettingsDataState {
  status: 'idle' | 'loading' | 'ready' | 'error';
  missingBindings: boolean;
  loadError: string | null;
  view: SettingsView | null;
  draft: SettingsDraft;
  saving: boolean;
  proxyNotice: SettingsNotice | null;
  retentionNotice: SettingsNotice | null;
  eagleNotice: SettingsNotice | null;
  cache: CacheStatus | null;
  cacheError: string | null;
  clearing: CacheClearMode | null;
  clearResult: CacheClearResult | null;
  clearError: string | null;
  app: AppStatusView | null;
  appError: string | null;
}

/** 复位用的初始数据状态：每个用例前套一层 `settingsDataState` 即可。 */
export const InitialSettingsState: SettingsDataState = {
  status: 'idle',
  missingBindings: false,
  loadError: null,
  view: null,
  draft: {},
  saving: false,
  proxyNotice: null,
  retentionNotice: null,
  eagleNotice: null,
  cache: null,
  cacheError: null,
  clearing: null,
  clearResult: null,
  clearError: null,
  app: null,
  appError: null,
};

/**
 * 把数据状态标记成 zustand `setState` 能接受的入参。
 *
 * `SettingsState` 没有 export，`useSettingsStore.setState` 的入参类型在外部写不出来，
 * 所以在这里把返回值断言成 `never`（`never` 可赋给任何类型）。被抹掉的只是"未导出的
 * 那个类型名"，形状本身仍由 `SettingsDataState` 的逐键声明约束：多一个键、少一个键、
 * 类型不符都会在调用处直接编译报错。`setState` 是浅合并，actions 由 zustand 的初始化
 * 函数保留，不会被这里覆盖。
 */
export function settingsDataState(next: Partial<SettingsDataState>): never {
  return next as never;
}
