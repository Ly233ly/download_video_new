/**
 * 设置页状态（zustand，按领域切分，[16 §7] 的 F2）。
 *
 * 页面**不直接调绑定层**（[16 §3] 的 S2），全部经这里。
 *
 * 三条来自 [09 §3.4] :137-141 的硬约束，全部落在这里：
 *
 *  1. **周期刷新不得覆盖用户尚未保存的输入**（B-806）：用户改动放在 `draft`，
 *     界面读的是 `draft.xxx ?? view.xxx`。刷新**只替换权威的 `view`**，从不碰 `draft`，
 *     所以未保存的代理输入天然不会被覆盖——不是靠"刷新前比对一下"那种易漏的写法。
 *  2. **保存失败必须留在当前页并给出可恢复提示**：失败时 `view` 与 `draft` 都不动，
 *     只把中文原因放进 `proxyNotice` / `retentionNotice`，输入仍在，改完可重试。
 *  3. **`0` 关闭自动清理但不影响手动清理**：两个清理按钮都是显式动作，与保留期无关；
 *     界面文案由 `lib/settings.retentionHint` 如实表达。
 *
 * 刷新时机同样**不轮询**（[09 `PF-1`]、[16 §4.3] 禁止组件内 `setInterval`）：
 * 只在页面挂载、窗口重新聚焦、以及后端推来 `settingsChanged`（[04 §4.1]）时直接读一次
 * （与 `stores/plans.ts` 的既有做法一致，对应 [04 §4.4] 的启动/重连对齐），
 * 外加用户显式点击「刷新统计」。事件是必须的：扩展弹窗改 `browser_download_mode`
 * 也写同一份设置，只靠"窗口聚焦"会漏掉本窗口开着时的改动。
 */
import { create } from 'zustand';

import * as bindings from '../bindings';
import type {
  AppStatusView,
  CacheClearMode,
  CacheClearResult,
  CacheStatus,
  ProxyMode,
  SettingsPatch,
  SettingsView,
} from '../bindings';
import { changedPatch, parseRetentionDays, patchIsEmpty, proxyProblem } from '../lib/settings';

const BACKEND_MISSING = '桌面端未连接';

type LoadStatus = 'idle' | 'loading' | 'ready' | 'error';

/** 一条界面反馈（对应 `NoticeBar` 的 tone）。 */
export interface SettingsNotice {
  tone: 'info' | 'error';
  text: string;
}

/**
 * 用户改了但**还没保存**的键。
 *
 * 刻意与 `SettingsPatch` 分开：`retentionText` 是输入框的原始字符串，
 * 允许停在"30 天"与空串之间的中间态；解析与校验在保存时做（`lib/settings`）。
 */
export interface SettingsDraft {
  proxyMode?: ProxyMode;
  proxyUrl?: string;
  retentionText?: string;
}

interface SettingsState {
  status: LoadStatus;
  /**
   * 设置与缓存接口**根本没到位**（后端未落地，或纯浏览器里跑）。
   *
   * 与"读取失败"分开：前者界面显示「未连接」并只给占位内容，后者显示失败原因。
   * 页面不直接问绑定层（[16 §3] 的 S2），所以由 store 把它投影成一个布尔。
   */
  missingBindings: boolean;
  /** 读取失败的原因。界面据此显示提示条，不假装"这是一份正常设置"。 */
  loadError: string | null;
  /** 权威设置（后端返回的最新值）。刷新只换它。 */
  view: SettingsView | null;
  /** 未保存的改动（B-806）。 */
  draft: SettingsDraft;
  /** 保存中：禁用按钮防连点（[04 §3.2] 幂等性一节）。 */
  saving: boolean;
  proxyNotice: SettingsNotice | null;
  retentionNotice: SettingsNotice | null;
  /** 开机自启的保存结果（独立于代理/保留期，避免互相覆盖）。 */
  autostartNotice: SettingsNotice | null;

  cache: CacheStatus | null;
  /** 缓存统计读取失败的原因（读不到就显示失败，不显示过期数字）。 */
  cacheError: string | null;
  /** 正在执行的清理方式；非 `null` 时两个按钮都禁用。 */
  clearing: CacheClearMode | null;
  /** 上一次清理的结果（B-405 的 `skippedActive` 必须可见）。 */
  clearResult: CacheClearResult | null;
  clearError: string | null;

  /** 应用健康视图，用于「更新 / 关于」显示版本。 */
  app: AppStatusView | null;
  /** 版本读取失败的原因（界面显示「未知」）。 */
  appError: string | null;

  /** 挂载：读一次，并在窗口重新聚焦时再读一次（可重复调用）。 */
  start(): void;
  /** 卸载：取消窗口监听（[16 §4.1] `P-109`）。 */
  detach(): void;
  /** 读设置 + 缓存统计 + 应用状态（互不依赖，并发拉）。 */
  load(): Promise<void>;
  /** 只重新读缓存统计（清理之后调用；也是「刷新统计」按钮的实现）。 */
  refreshCache(): Promise<void>;
  editProxyMode(mode: ProxyMode): void;
  editProxyUrl(url: string): void;
  editRetentionDays(text: string): void;
  saveProxy(): Promise<void>;
  saveRetention(): Promise<void>;
  /** 切换开机自启（写系统启动项，不落 settings 表）。 */
  setAutostart(next: boolean): Promise<void>;
  clearCache(mode: CacheClearMode): Promise<void>;
}

/**
 * 绑定层是否可用。
 *
 * 与 `stores/plans.ts` 同样的理由：后端未落地时 `window.go.ui.UI` 上没有这些方法；
 * 绑定层也可能被整体替换（测试），未定义的导出是**不可访问**的，`in` 探测比 `typeof` 安全。
 */
function bindingsReady(): boolean {
  return 'hasSettingsBindings' in bindings && bindings.hasSettingsBindings();
}

/** 从草稿里摘掉已保存的键（保存成功后这些键重新以 `view` 为准）。 */
function dropKeys(draft: SettingsDraft, keys: readonly (keyof SettingsDraft)[]): SettingsDraft {
  const next: SettingsDraft = { ...draft };
  for (const key of keys) {
    delete next[key];
  }
  return next;
}

/**
 * 编辑之后保留哪条反馈。
 *
 * 成功提示会立刻过期（用户又改了，界面不该继续说"已保存"）；失败提示留着——
 * 它就是"可恢复提示"，用户改完还能看到上次为什么失败。
 */
function afterEdit(notice: SettingsNotice | null): SettingsNotice | null {
  return notice?.tone === 'info' ? null : notice;
}

/** 恢复中的提示语：让用户知道输入没有被丢掉。 */
function recoverable(message: string): SettingsNotice {
  return { tone: 'error', text: `保存失败：${message}（输入已保留，可修改后重试）` };
}

/** 读取请求防乱序：两次读取并发返回时，旧的不得覆盖新的（[04 §4.3] 的同一手法）。 */
let loadSeq = 0;

/** 已安装的取消函数（模块级：store 状态变化不该引起监听重建）。 */
let installed: Array<() => void> = [];

function onWindowFocus(): void {
  void useSettingsStore.getState().load();
}

/** `settingsChanged`（[04 §4.1]）：权威值在别处被改（如扩展弹窗），重读一次。 */
function onSettingsChanged(): void {
  void useSettingsStore.getState().load();
}

export const useSettingsStore = create<SettingsState>((set, get) => {
  /** 保存补丁的公共流程：占用中防连点 → 调用 → 结果落到对应分组。 */
  async function save(
    patch: SettingsPatch,
    key: 'proxy' | 'retention',
    onSaved: (view: SettingsView) => SettingsNotice,
  ): Promise<void> {
    if (!bindingsReady()) {
      set({
        missingBindings: true,
        ...(key === 'proxy'
          ? { proxyNotice: recoverable(BACKEND_MISSING) }
          : { retentionNotice: recoverable(BACKEND_MISSING) }),
      });
      return;
    }
    set({ saving: true });
    set(key === 'proxy' ? { proxyNotice: null } : { retentionNotice: null });
    const result = await bindings.settingsUpdate(patch);
    set({ saving: false });
    if (!result.ok) {
      // 失败留在当前页：`view` 与 `draft` 都不动（B-806）。
      set(
        key === 'proxy'
          ? { proxyNotice: recoverable(result.message) }
          : { retentionNotice: recoverable(result.message) },
      );
      return;
    }
    const notice = onSaved(result.value);
    set((state) => ({
      view: result.value,
      draft:
        key === 'proxy'
          ? dropKeys(state.draft, ['proxyMode', 'proxyUrl'])
          : dropKeys(state.draft, ['retentionText']),
      ...(key === 'proxy' ? { proxyNotice: notice } : { retentionNotice: notice }),
    }));
  }

  return {
    status: 'idle',
    missingBindings: false,
    loadError: null,
    view: null,
    draft: {},
    saving: false,
    proxyNotice: null,
    retentionNotice: null,
    autostartNotice: null,
    cache: null,
    cacheError: null,
    clearing: null,
    clearResult: null,
    clearError: null,
    app: null,
    appError: null,

    start() {
      if (!bindingsReady()) {
        set({ status: 'error', missingBindings: true, loadError: BACKEND_MISSING });
        return;
      }
      if (installed.length === 0) {
        window.addEventListener('focus', onWindowFocus);
        installed = [
          () => window.removeEventListener('focus', onWindowFocus),
          bindings.subscribeSettingsChanged(onSettingsChanged),
        ];
      }
      void get().load();
    },

    detach() {
      for (const off of installed) {
        off();
      }
      installed = [];
    },

    async load() {
      if (!bindingsReady()) {
        set({ status: 'error', missingBindings: true, loadError: BACKEND_MISSING });
        return;
      }
      // 只有第一次（还没有权威值）才切到"加载中"，重新聚焦不该让整页闪一下。
      if (get().view === null) {
        set({ status: 'loading' });
      }
      const seq = (loadSeq += 1);
      const [settings, cache, app] = await Promise.all([
        bindings.settingsGet(),
        bindings.cacheStatus(),
        bindings.appStatus(),
      ]);
      if (seq !== loadSeq) {
        return;
      }
      // ⚠ 这里**只**替换 view 与统计，绝不碰 draft——未保存的输入归用户所有（B-806）。
      set({
        status: settings.ok ? 'ready' : 'error',
        missingBindings: false,
        loadError: settings.ok ? null : settings.message,
        view: settings.ok ? settings.value : get().view,
        cache: cache.ok ? cache.value : null,
        cacheError: cache.ok ? null : cache.message,
        app: app.ok ? app.value : null,
        appError: app.ok ? null : app.message,
      });
    },

    async refreshCache() {
      if (!bindingsReady()) {
        set({ missingBindings: true, cacheError: BACKEND_MISSING });
        return;
      }
      const result = await bindings.cacheStatus();
      set(
        result.ok
          ? { cache: result.value, cacheError: null }
          : { cache: null, cacheError: result.message },
      );
    },

    editProxyMode(mode) {
      set((state) => ({
        draft: { ...state.draft, proxyMode: mode },
        proxyNotice: afterEdit(state.proxyNotice),
      }));
    },

    editProxyUrl(url) {
      set((state) => ({
        draft: { ...state.draft, proxyUrl: url },
        proxyNotice: afterEdit(state.proxyNotice),
      }));
    },

    editRetentionDays(text) {
      set((state) => ({
        draft: { ...state.draft, retentionText: text },
        retentionNotice: afterEdit(state.retentionNotice),
      }));
    },

    async saveProxy() {
      const { view, draft, saving } = get();
      if (saving) {
        return;
      }
      if (view === null) {
        set({ proxyNotice: recoverable(BACKEND_MISSING) });
        return;
      }
      const mode = draft.proxyMode ?? view.proxyMode;
      const url = draft.proxyUrl ?? view.proxyUrl;
      // 本页先行提示（[09 §3.4] :139）；最终仍以后端拒绝为准，这里不代替它下结论。
      const problem = proxyProblem(mode, url);
      if (problem !== null) {
        set({ proxyNotice: { tone: 'error', text: problem } });
        return;
      }
      const patch = changedPatch(view, { proxyMode: draft.proxyMode, proxyUrl: draft.proxyUrl });
      if (patchIsEmpty(patch)) {
        set((state) => ({
          draft: dropKeys(state.draft, ['proxyMode', 'proxyUrl']),
          proxyNotice: { tone: 'info', text: '没有需要保存的改动' },
        }));
        return;
      }
      await save(patch, 'proxy', () => ({ tone: 'info', text: '代理设置已保存' }));
    },

    async setAutostart(next) {
      if (get().saving) {
        return;
      }
      if (!bindingsReady()) {
        set({ missingBindings: true, autostartNotice: recoverable(BACKEND_MISSING) });
        return;
      }
      set({ saving: true, autostartNotice: null });
      const result = await bindings.settingsUpdate({ autostart: next });
      set({ saving: false });
      if (!result.ok) {
        // 失败不回滚界面：开关读的是后端返回的系统状态，下次 load 会显示真值。
        set({ autostartNotice: recoverable(result.message) });
        return;
      }
      set({
        view: result.value,
        autostartNotice: {
          tone: 'info',
          text: result.value.autostart
            ? '已开启：登录 Windows 后自动在后台启动'
            : '已关闭：不再随系统启动',
        },
      });
    },

    async saveRetention() {
      const { view, draft, saving } = get();
      if (saving) {
        return;
      }
      if (view === null) {
        set({ retentionNotice: recoverable(BACKEND_MISSING) });
        return;
      }
      const raw = draft.retentionText ?? String(view.cacheRetentionDays);
      const parsed = parseRetentionDays(raw);
      if (!parsed.ok) {
        set({ retentionNotice: { tone: 'error', text: parsed.message } });
        return;
      }
      const patch = changedPatch(view, { cacheRetentionDays: parsed.value });
      if (patchIsEmpty(patch)) {
        set((state) => ({
          draft: dropKeys(state.draft, ['retentionText']),
          retentionNotice: { tone: 'info', text: '没有需要保存的改动' },
        }));
        return;
      }
      await save(patch, 'retention', (saved) => ({
        tone: 'info',
        text:
          saved.cacheRetentionDays === 0
            ? '已保存：保留期 0，自动清理已关闭（手动「清理缓存」不受影响）'
            : `已保存：保留期 ${saved.cacheRetentionDays} 天`,
      }));
      // 保留期变了，缓存统计里的 retentionDays 也该同步（动作触发，不是轮询）。
      await get().refreshCache();
    },

    async clearCache(mode) {
      if (get().clearing !== null) {
        return;
      }
      if (!bindingsReady()) {
        set({ missingBindings: true, clearError: BACKEND_MISSING });
        return;
      }
      set({ clearing: mode, clearError: null, clearResult: null });
      const result = await bindings.cacheClear(mode);
      set({ clearing: null });
      if (!result.ok) {
        // 失败不得当成功：没有结果就显示原因，绝不显示"已清理"。
        set({ clearError: result.message });
        return;
      }
      set({ clearResult: result.value });
      await get().refreshCache();
    },
  };
});
