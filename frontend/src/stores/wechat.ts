/**
 * 视频号页状态（zustand，按领域切分，[16 §7] 的 F2）。
 *
 * 页面**不直接调绑定层**（[16 §3] 的 S2），全部经这里。三条硬约束：
 *
 *  1. **不轮询**（[09 `PF-1`]）：状态由 `captureState` / `captureCandidate` 两个事件
 *     驱动（[04 §4.1]）；只在挂载、窗口重新聚焦、以及启停之后直接读一次对齐
 *     （[04 §4.4] 的同一取向）。
 *  2. **订阅粒度到行**（[16 §4.2] R4）：列表容器只订阅 `order`，每一行只订阅
 *     `byId[id]` 与自己那条 `pending` / `rowErrors` / `rowNotices`。
 *  3. **停止即清空**（B-721）：`phase = stopped` 时候选上下文已被后端清空，
 *     界面不得继续渲染旧候选（[11 T-UI-11]：`stopped` 时候选区不渲染任何候选行）。
 */
import { create } from 'zustand';

import * as bindings from '../bindings';
import type { CaptureCandidateView, CaptureState, CertStatus } from '../bindings';
import { canSubmit, orderCandidates } from '../lib/wechat';

const BACKEND_MISSING = '桌面端未连接';

type LoadStatus = 'idle' | 'loading' | 'ready' | 'error';

export interface WechatState {
  status: LoadStatus;
  /** 捕获方法或事件通道根本没到位：界面写「未接入」，不假装「已停止」。 */
  missingBindings: boolean;
  /** 权威状态（[04 §3.3.6]）。读不到时为 `null`——不拿旧值冒充当前值。 */
  state: CaptureState | null;
  stateError: string | null;
  cert: CertStatus | null;
  certError: string | null;
  candidatesError: string | null;
  /** 候选顺序（`updatedAt` 降序）。**只在增删时换引用**——列表容器订阅它。 */
  order: string[];
  /** 候选真身。单个候选更新只换这一条。 */
  byId: Record<string, CaptureCandidateView>;
  /** 正在提交的候选 id：禁用该行按钮，避免连点造成重复提交（[04 §3.2] 幂等性一节）。 */
  pending: Record<string, boolean>;
  /** 单行操作失败的原因（不静默吞错）。 */
  rowErrors: Record<string, string>;
  /** 单行操作成功的短反馈。 */
  rowNotices: Record<string, string>;
  /** 启停 / 安装证书 / 重新接管进行中。 */
  busy: boolean;
  /** 最近一次启停 / 安装 / 重新接管失败的原因与稳定码（[09 §3.2] 的错误区）。 */
  actionError: string | null;
  actionErrorCode: string | null;

  /** 挂载：订阅事件 + 对齐一次（可重复调用）。 */
  start(): void;
  /** 卸载：取消订阅与监听（[16 §4.1] `P-109`）。 */
  detach(): void;
  /** 直接读一次状态、证书与候选（[04 §4.4]）。 */
  align(): Promise<void>;
  startCapture(): Promise<void>;
  stopCapture(): Promise<void>;
  /**
   * 重新接管流量（[09 §3.2]）：**只由用户点击触发**（B-724）。
   *
   * 成功后按返回的 `CaptureState` 整体覆盖本地状态，不自行推断；因此也**不再对齐**
   * 一次——多读一次会把后端刚给的结果换成别的。失败时系统代理卡保持原样。
   */
  reacquire(): Promise<void>;
  installCert(): Promise<void>;
  /** 提交候选：**只传两个 ID**（[04 §3.2]、[09 §3.2]）。 */
  download(candidateId: string, variantId: string): Promise<void>;
  /** `captureState` 事件：直接覆盖（[04 §4.1]）。 */
  applyState(state: CaptureState): void;
  /** `captureCandidate` 事件：追加或覆盖该条（[04 §4.1]）。 */
  applyCandidate(view: CaptureCandidateView): void;
}

/**
 * 绑定层是否可用。
 *
 * 与 `stores/plans.ts` 同样的理由：后端未落地时 `window.go.ui.UI` 上没有这些方法；
 * 绑定层也可能被整体替换（测试），未定义的导出是**不可访问**的，`in` 探测比
 * `typeof` 安全。
 */
function bindingsReady(): boolean {
  return 'hasWechatBindings' in bindings && bindings.hasWechatBindings();
}

function without<T>(map: Record<string, T>, key: string): Record<string, T> {
  if (!Object.prototype.hasOwnProperty.call(map, key)) {
    return map;
  }
  const next = { ...map };
  delete next[key];
  return next;
}

const EMPTY_CANDIDATES = {
  order: [] as string[],
  byId: {} as Record<string, CaptureCandidateView>,
  pending: {} as Record<string, boolean>,
  rowErrors: {} as Record<string, string>,
  rowNotices: {} as Record<string, string>,
};

/** 读取请求防乱序：两次对齐并发返回时，旧的不得覆盖新的（[04 §4.3] 的同一手法）。 */
let alignSeq = 0;

/** 已安装的取消函数（模块级：store 状态变化不该引起订阅重建）。 */
let installed: Array<() => void> = [];

function onWindowFocus(): void {
  void useWechatStore.getState().align();
}

export const useWechatStore = create<WechatState>((set, get) => {
  /** 启停的公共流程：占用中防连点 → 调用 → 失败落到错误区 → 用后端返回的权威状态覆盖。 */
  async function runAction(call: () => Promise<bindings.Result<CaptureState>>): Promise<boolean> {
    if (!bindingsReady()) {
      set({ missingBindings: true, actionError: BACKEND_MISSING, actionErrorCode: null });
      return false;
    }
    if (get().busy) {
      return false;
    }
    set({ busy: true, actionError: null, actionErrorCode: null });
    const result = await call();
    set({ busy: false });
    if (!result.ok) {
      set({ actionError: result.message, actionErrorCode: result.code ?? null });
      return false;
    }
    get().applyState(result.value);
    return true;
  }

  return {
    status: 'idle',
    missingBindings: false,
    state: null,
    stateError: null,
    cert: null,
    certError: null,
    candidatesError: null,
    ...EMPTY_CANDIDATES,
    busy: false,
    actionError: null,
    actionErrorCode: null,

    start() {
      if (!bindingsReady()) {
        set({ status: 'error', missingBindings: true, stateError: BACKEND_MISSING });
        return;
      }
      if (installed.length === 0) {
        installed = [
          bindings.subscribeCaptureState((state) => {
            get().applyState(state);
          }),
          bindings.subscribeCaptureCandidate((view) => {
            get().applyCandidate(view);
          }),
          () => {
            window.removeEventListener('focus', onWindowFocus);
          },
        ];
        window.addEventListener('focus', onWindowFocus);
      }
      void get().align();
    },

    detach() {
      for (const off of installed) {
        off();
      }
      installed = [];
    },

    async align() {
      if (!bindingsReady()) {
        set({ status: 'error', missingBindings: true, stateError: BACKEND_MISSING });
        return;
      }
      const mine = (alignSeq += 1);
      // 只有第一次（还没有权威值）才切到「加载中」，重新聚焦不该让整页闪一下。
      if (get().state === null) {
        set({ status: 'loading' });
      }
      const [state, cert, candidates] = await Promise.all([
        bindings.captureState(),
        bindings.captureCertStatus(),
        bindings.captureCandidates(),
      ]);
      if (mine !== alignSeq) {
        return; // 更新的对齐请求已经发出，本次结果作废
      }
      const nextState = state.ok ? state.value : null;
      // 读不到就不显示旧值冒充当前值；停止态的候选上下文已被后端清空（B-721）。
      const list =
        candidates.ok && nextState !== null && nextState.phase !== 'stopped'
          ? orderCandidates(candidates.value)
          : null;
      set({
        status: state.ok ? 'ready' : 'error',
        missingBindings: false,
        state: nextState,
        stateError: state.ok ? null : state.message,
        cert: cert.ok ? cert.value : null,
        certError: cert.ok ? null : cert.message,
        candidatesError: candidates.ok ? null : candidates.message,
        ...(list === null
          ? EMPTY_CANDIDATES
          : {
              order: list.map((item) => item.id),
              byId: Object.fromEntries(list.map((item) => [item.id, item])),
              pending: {},
              rowErrors: {},
              rowNotices: {},
            }),
      });
    },

    async startCapture() {
      if (await runAction(() => bindings.captureStart())) {
        // 新会话的候选上下文是新的：动作触发对齐一次（不是轮询）。
        await get().align();
      }
    },

    async stopCapture() {
      if (await runAction(() => bindings.captureStop())) {
        await get().align();
      }
    },

    async reacquire() {
      // 与启停同一套流程（占用中防连点 → 失败落到错误区 → 用后端返回的权威状态覆盖），
      // 但不做动作后对齐：按返回的状态整体覆盖即可（[09 §3.2]）。
      await runAction(() => bindings.captureReacquire());
    },

    async installCert() {
      if (!bindingsReady()) {
        set({ missingBindings: true, actionError: BACKEND_MISSING, actionErrorCode: null });
        return;
      }
      if (get().busy) {
        return;
      }
      set({ busy: true, actionError: null, actionErrorCode: null });
      const result = await bindings.captureCertInstall();
      set({ busy: false });
      if (!result.ok) {
        // 用户在 Windows 确认框里点了取消也走这里：原因原样显示，状态不变。
        set({ actionError: result.message, actionErrorCode: result.code ?? null });
        return;
      }
      set({ cert: result.value, certError: null });
      // 证书状态同时出现在 `CaptureState.certInstalled` 里：动作触发再读一次。
      await get().align();
    },

    async download(candidateId, variantId) {
      const candidate = get().byId[candidateId];
      if (candidate === undefined) {
        return;
      }
      if (!bindingsReady()) {
        set((state) => ({
          missingBindings: true,
          rowErrors: { ...state.rowErrors, [candidateId]: BACKEND_MISSING },
        }));
        return;
      }
      // 界面已禁用非当前候选的按钮；这里再挡一次——提交规则只有这一条（[06 §5]）。
      if (!canSubmit(get().state, candidate)) {
        set((state) => ({
          rowErrors: { ...state.rowErrors, [candidateId]: '只有当前视频可以提交' },
        }));
        return;
      }
      set((state) => ({
        pending: { ...state.pending, [candidateId]: true },
        rowErrors: without(state.rowErrors, candidateId),
        rowNotices: without(state.rowNotices, candidateId),
      }));
      // 入参**只有**两个 ID：媒体地址、解密键与请求头一律不经前端（B-721、B-722）。
      const result = await bindings.planCreateFromCandidate({ candidateId, variantId });
      set((state) => ({
        pending: { ...state.pending, [candidateId]: false },
        rowErrors: result.ok
          ? state.rowErrors
          : { ...state.rowErrors, [candidateId]: result.message },
        rowNotices: result.ok
          ? { ...state.rowNotices, [candidateId]: '已加入下载任务' }
          : state.rowNotices,
      }));
    },

    applyState(state) {
      const stopped = state.phase === 'stopped';
      set({
        status: 'ready',
        state,
        stateError: null,
        // 停止后上下文已清空：不得继续渲染旧候选（B-721、[11 T-UI-11]）。
        ...(stopped ? EMPTY_CANDIDATES : {}),
      });
    },

    applyCandidate(view) {
      const current = get().state;
      // 停止态下迟到的候选事件不接收：与「停止即清空」保持一致。
      if (current === null || current.phase === 'stopped') {
        return;
      }
      set((state) => {
        const known = Object.prototype.hasOwnProperty.call(state.byId, view.id);
        const byId = { ...state.byId, [view.id]: view };
        if (known) {
          // 只换这一条：`order` 的引用不变，列表容器不重渲染（[16 §4.2] R4）。
          return { byId, candidatesError: null };
        }
        const order = orderCandidates(Object.values(byId)).map((item) => item.id);
        return { byId, order, candidatesError: null };
      });
    },
  };
});
