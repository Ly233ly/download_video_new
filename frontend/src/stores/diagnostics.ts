/**
 * 诊断页状态（zustand，按领域切分，[16 §7] 的 F2）。
 *
 * 页面**不直接调绑定层**（[16 §3] 的 S2），全部经这里。三条硬约束：
 *
 *  1. **不轮询**（[09 `PF-1`]）：挂载、窗口重新聚焦、导出成功后各读一次。
 *  2. **未接入 ≠ 读取失败 ≠ 读到 0**（[09 §3.5]）：每项读数带 `missing` 与
 *     `error`，界面据此写「未接入」或「读取失败 + 原因」，不显示旧值冒充当前值。
 *  3. **导出单飞**（[09 §3.5] 三态表）：重复点击复用进行中的那一次，不产生第二个文件。
 */
import { create } from 'zustand';

import * as bindings from '../bindings';
import type {
  AppStatusView,
  CacheStatus,
  CaptureState,
  CertStatus,
  DiagnosticsExportResult,
  MediaHealth,
  SettingsView,
  SiteRuleView,
} from '../bindings';
import { exportFailure, planCounts, type ExportFailure, type PlanCounts } from '../lib/diagnostics';

/** 一项快照读数。 */
export interface Reading<T> {
  /** 读到的值；未接入或失败时为 `null`（不拿旧值冒充当前值）。 */
  value: T | null;
  /** 读取失败的原因（可直接展示）。 */
  error: string | null;
  /** 读取失败的稳定机器码（后端给了才有；没有就不编一个码出来）。 */
  code: string | null;
  /** 绑定方法根本没接线：界面写「未接入」。 */
  missing: boolean;
}

/** 读取计划计数用的样本上限（[16 §3.1] 的 B3：列表方法必须显式传 offset/limit）。 */
export const PLAN_SAMPLE_LIMIT = 200;

type LoadStatus = 'idle' | 'loading' | 'ready';

interface DiagnosticsState {
  status: LoadStatus;
  app: Reading<AppStatusView>;
  tools: Reading<MediaHealth>;
  settings: Reading<SettingsView>;
  cache: Reading<CacheStatus>;
  sites: Reading<SiteRuleView[]>;
  capture: Reading<CaptureState>;
  cert: Reading<CertStatus>;
  plans: Reading<PlanCounts>;

  /** 导出的两个绑定方法是否都在（[04 §3.2]：诊断只走绑定）。缺了就不给点。 */
  exportAvailable: boolean;
  /** 导出三态（[09 §3.5]）：空闲 / 导出中 / 成功 / 失败。 */
  exportPhase: 'idle' | 'exporting' | 'success' | 'failed';
  /** 上一次成功导出的结果（[04 §3.3.9]：不含绝对路径）。 */
  lastExport: DiagnosticsExportResult | null;
  exportError: ExportFailure | null;
  openDirError: string | null;

  start(): void;
  detach(): void;
  /** 读全部快照项（互不依赖，并发拉）。 */
  load(): Promise<void>;
  /** 导出诊断文件：单飞，重复调用复用进行中的结果。 */
  exportDiagnostics(): Promise<void>;
  /** 打开导出目录（无参）。 */
  openDir(): Promise<void>;
}

const MISSING: Reading<never> = { value: null, error: null, code: null, missing: true };

type BindingName =
  | 'AppStatus'
  | 'MediaHealth'
  | 'SettingsGet'
  | 'CacheStatus'
  | 'SitesList'
  | 'CaptureState'
  | 'CaptureCertStatus'
  | 'PlansList';

function available(name: BindingName): boolean {
  return 'isBindingAvailable' in bindings && bindings.isBindingAvailable(name);
}

/**
 * 读一项。
 *
 * 方法没接线（`isBindingAvailable` 为假，或绑定层返回 `backend_missing`）→ `missing`；
 * 调用失败 → `error` + 原因；成功 → 值。三者互不冒充。
 */
async function read<T>(
  name: BindingName,
  call: () => Promise<bindings.Result<T>>,
): Promise<Reading<T>> {
  if (!available(name)) {
    return MISSING;
  }
  let result: bindings.Result<T>;
  try {
    result = await call();
  } catch (error) {
    const message = error instanceof Error ? error.message : '后端调用失败';
    return { value: null, error: message, code: null, missing: false };
  }
  if (!result.ok) {
    return result.code === 'backend_missing'
      ? MISSING
      : { value: null, error: result.message, code: result.code ?? null, missing: false };
  }
  return { value: result.value, error: null, code: null, missing: false };
}

/** 读取请求防乱序：两次读取并发返回时，旧的不得覆盖新的（[04 §4.3] 的同一手法）。 */
let loadSeq = 0;

/** 导出单飞：同一时刻只允许一次导出（[09 §3.5]、[12 §4.6.5]）。 */
let inflight: Promise<void> | null = null;

let installed: Array<() => void> = [];

function onWindowFocus(): void {
  void useDiagnosticsStore.getState().load();
}

export const useDiagnosticsStore = create<DiagnosticsState>((set, get) => ({
  status: 'idle',
  app: MISSING,
  tools: MISSING,
  settings: MISSING,
  cache: MISSING,
  sites: MISSING,
  capture: MISSING,
  cert: MISSING,
  plans: MISSING,
  exportAvailable: false,
  exportPhase: 'idle',
  lastExport: null,
  exportError: null,
  openDirError: null,

  start() {
    if (installed.length === 0) {
      window.addEventListener('focus', onWindowFocus);
      installed = [() => window.removeEventListener('focus', onWindowFocus)];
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
    const seq = (loadSeq += 1);
    if (get().status === 'idle') {
      set({ status: 'loading' });
    }
    const [app, tools, settings, cache, sites, capture, cert, plans] = await Promise.all([
      read('AppStatus', () => bindings.appStatus()),
      read('MediaHealth', () => bindings.mediaHealth()),
      read('SettingsGet', () => bindings.settingsGet()),
      read('CacheStatus', () => bindings.cacheStatus()),
      read('SitesList', () => bindings.sitesList()),
      read('CaptureState', () => bindings.captureState()),
      read('CaptureCertStatus', () => bindings.captureCertStatus()),
      read('PlansList', () =>
        bindings.plansList({ statuses: [], offset: 0, limit: PLAN_SAMPLE_LIMIT }),
      ),
    ]);
    if (seq !== loadSeq) {
      return;
    }
    set({
      status: 'ready',
      exportAvailable: 'hasDiagnosticsBindings' in bindings && bindings.hasDiagnosticsBindings(),
      app,
      tools,
      settings,
      cache,
      sites,
      capture,
      cert,
      // 计划计数只读 status 与 errorCode，来源地址不参与（[09 §3.5] 的 G/H 组口径）。
      // 读不到时照抄失败 / 未接入标记，不把「读取失败」改写成「计数为 0」。
      plans:
        plans.value === null
          ? { value: null, error: plans.error, code: plans.code, missing: plans.missing }
          : {
              value: planCounts(
                plans.value.items,
                typeof plans.value.total === 'number' ? plans.value.total : null,
              ),
              error: null,
              code: null,
              missing: false,
            },
    });
  },

  exportDiagnostics() {
    if (inflight !== null) {
      // 单飞：重复点击复用进行中的结果，不产生第二个文件。
      return inflight;
    }
    const run = (async () => {
      set({ exportPhase: 'exporting', exportError: null });
      let result: bindings.Result<DiagnosticsExportResult>;
      try {
        result = await bindings.diagnosticsExport();
      } catch (error) {
        const message = error instanceof Error ? error.message : '后端调用失败';
        set({ exportPhase: 'failed', exportError: exportFailure(null, message) });
        return;
      }
      if (!result.ok) {
        // 失败不自动重试（[12 §3.4]：不可重试，用户修好目录后手动再点一次）。
        set({ exportPhase: 'failed', exportError: exportFailure(result.code, result.message) });
        return;
      }
      set({ exportPhase: 'success', lastExport: result.value, exportError: null });
      // 导出后刷新卡片（动作触发）：只换数据，不重建容器，滚动位置不变（B-206）。
      await get().load();
    })().finally(() => {
      if (inflight === run) {
        inflight = null;
      }
    });
    inflight = run;
    return run;
  },

  async openDir() {
    set({ openDirError: null });
    let result: bindings.Result<void>;
    try {
      result = await bindings.diagnosticsOpenDir();
    } catch (error) {
      const message = error instanceof Error ? error.message : '后端调用失败';
      set({ openDirError: message });
      return;
    }
    if (!result.ok) {
      set({ openDirError: result.message });
    }
  },
}));
