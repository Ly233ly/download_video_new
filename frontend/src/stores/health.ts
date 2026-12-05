/**
 * 应用健康状态（zustand，按领域切分，[16 §7] 的 F2）。
 *
 * 2026-12-05：顶栏那个 Eagle 状态 pill 原先写死「未连接」——即使 Eagle 开着也显示未连接。
 * 现在改成**读真实健康快照**：`AppStatus` 的 `eagleAvailable` 由桌面端现场探测
 * （[02 B-502/B-503]、[04 §2.3]），桌面端侧有 3s 缓存与 single-flight，界面高频读不会打爆下游。
 *
 * 刷新纪律与 `stores/settings.ts` 一致（[16 §4.3] PF-1 禁止组件内 `setInterval`）：
 * 只在启动、窗口重新聚焦、页面可见性恢复和用户点击 pill 时读一次。
 */
import { create } from 'zustand';

import * as bindings from '../bindings';

/** Eagle 的三态：还没探过 / 探到连上 / 探到没连上（不把「没探过」显示成「未连接」）。 */
export type EagleState = 'unknown' | 'connected' | 'disconnected';

interface HealthState {
  eagle: EagleState;
  /** 上一次探测的中文失败原因；成功时清空。 */
  error: string;
  loading: boolean;
  refresh: () => Promise<void>;
}

export const useHealthStore = create<HealthState>((set, get) => ({
  eagle: 'unknown',
  error: '',
  loading: false,

  refresh: async () => {
    if (get().loading) return;
    set({ loading: true });
    const result = await bindings.appStatus();
    if (result.ok) {
      set({
        eagle: result.value.eagleAvailable ? 'connected' : 'disconnected',
        error: '',
        loading: false,
      });
      return;
    }
    // 读失败不改写上一轮结论：宁可显示上一次的真状态，也不要因为一次超时把「已连接」翻成「未连接」。
    set({ error: result.message, loading: false });
  },
}));
