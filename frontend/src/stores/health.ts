/**
 * 应用健康状态（zustand，按领域切分，[16 §7] 的 F2）。
 *
 * 2026-12-05：顶栏那个 Eagle 状态 pill 原先写死「未连接」——即使 Eagle 开着也显示未连接。
 * 现在改成**读真实健康快照**：`AppStatus` 的 `eagleAvailable` 由桌面端现场探测
 * （[02 B-502/B-503]、[04 §2.3]），桌面端侧有 3s 缓存与 single-flight，界面高频读不会打爆下游。
 *
 * 2026-12-05（K33）：`/health` 的语义是「报告能力」——Eagle 那一下探测超时（它要读自己的
 * 大索引）也会如实报 `false`，**不返回错误**。如果界面直接采信一次 `false`，就会出现
 * 「Eagle 明明开着，pill 却翻成未连接并一直挂着，直到用户再次聚焦/点击」的假阴性。
 * 因此这里加了**双重确认**：上一轮是「已连接」时，一次 `false` 只当成可疑，隔一会儿再探
 * 一次，两次都 `false` 才翻转。宁可多一次 200ms 的探测，也不要让用户看到自相矛盾的状态。
 *
 * 刷新纪律与 `stores/settings.ts` 一致（[16 §4.3] PF-1 禁止组件内 `setInterval`）：
 * 只在启动、窗口重新聚焦、页面可见性恢复和用户点击 pill 时读一次。
 */
import { create } from 'zustand';

import * as bindings from '../bindings';

/** Eagle 的三态：还没探过 / 探到连上 / 探到没连上（不把「没探过」显示成「未连接」）。 */
export type EagleState = 'unknown' | 'connected' | 'disconnected';

/** 一次探测的结论：`state` 为 `null` 表示这次没读到（保留上一轮结论）。 */
interface ProbeOutcome {
  state: 'connected' | 'disconnected' | null;
  message: string;
}

/** 复探前的等待时间：够避开一次瞬时超时，又不至于让用户觉得点不动。 */
const RECHECK_DELAY_MS = 1200;

interface HealthState {
  eagle: EagleState;
  /** 上一次探测的中文失败原因；成功时清空。 */
  error: string;
  loading: boolean;
  refresh: () => Promise<void>;
}

async function probeOnce(): Promise<ProbeOutcome> {
  const result = await bindings.appStatus();
  if (!result.ok) return { state: null, message: result.message };
  return {
    state: result.value.eagleAvailable ? 'connected' : 'disconnected',
    message: '',
  };
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

export const useHealthStore = create<HealthState>((set, get) => ({
  eagle: 'unknown',
  error: '',
  loading: false,

  refresh: async () => {
    if (get().loading) return;
    set({ loading: true });

    const first = await probeOnce();
    if (first.state === null) {
      // 读失败不改写上一轮结论：宁可显示上一次的真状态，也不要因为一次超时把「已连接」翻成「未连接」。
      set({ error: first.message, loading: false });
      return;
    }

    let next = first.state;
    if (first.state === 'disconnected' && get().eagle === 'connected') {
      // 双重确认：Eagle 探测超时也会报 false（不报错），不能让一次抖动把已连接翻掉。
      await delay(RECHECK_DELAY_MS);
      const second = await probeOnce();
      if (second.state === null) {
        set({ error: second.message, loading: false });
        return;
      }
      next = second.state;
    }

    set({ eagle: next, error: '', loading: false });
  },
}));
