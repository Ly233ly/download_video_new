import { beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  hasWechatBindings: vi.fn(),
  captureState: vi.fn(),
  captureCertStatus: vi.fn(),
  captureCandidates: vi.fn(),
  captureStart: vi.fn(),
  captureStop: vi.fn(),
  captureCertInstall: vi.fn(),
  planCreateFromCandidate: vi.fn(),
  subscribeCaptureState: vi.fn(),
  subscribeCaptureCandidate: vi.fn(),
}));

vi.mock('../bindings', () => mocks);

import type { CaptureCandidateView, CaptureState, CertStatus } from '../bindings';
import { makeCandidate, makeCaptureState, makeCertStatus } from '../test/wechatFixture';
import { useWechatStore } from './wechat';

function prime(
  over: {
    state?: CaptureState;
    candidates?: CaptureCandidateView[];
    cert?: CertStatus;
  } = {},
): void {
  mocks.captureState.mockResolvedValue({ ok: true, value: over.state ?? makeCaptureState() });
  mocks.captureCertStatus.mockResolvedValue({ ok: true, value: over.cert ?? makeCertStatus() });
  mocks.captureCandidates.mockResolvedValue({ ok: true, value: over.candidates ?? [] });
}

function reset(): void {
  useWechatStore.getState().detach();
  useWechatStore.setState({
    status: 'idle',
    missingBindings: false,
    state: null,
    stateError: null,
    cert: null,
    certError: null,
    candidatesError: null,
    order: [],
    byId: {},
    pending: {},
    rowErrors: {},
    rowNotices: {},
    busy: false,
    actionError: null,
    actionErrorCode: null,
  });
}

beforeEach(() => {
  vi.resetAllMocks();
  mocks.hasWechatBindings.mockReturnValue(true);
  mocks.subscribeCaptureState.mockReturnValue(() => {});
  mocks.subscribeCaptureCandidate.mockReturnValue(() => {});
  reset();
});

describe('对齐（[04 §4.4]）', () => {
  it('一次读齐状态、证书与候选，并按 updatedAt 降序排', async () => {
    prime({
      candidates: [
        makeCandidate({ id: 'old', updatedAt: '2026-12-01T00:00:00Z' }),
        makeCandidate({ id: 'new', updatedAt: '2026-12-05T00:00:00Z' }),
      ],
    });

    await useWechatStore.getState().align();

    const state = useWechatStore.getState();
    expect(state.status).toBe('ready');
    expect(state.state?.phase).toBe('capturing');
    expect(state.cert?.installed).toBe(true);
    expect(state.order).toEqual(['new', 'old']);
    expect(state.byId.new.title).toBe('候选标题 new');
  });

  it('读取失败时不拿旧值冒充当前值', async () => {
    prime();
    await useWechatStore.getState().align();

    mocks.captureState.mockResolvedValue({ ok: false, message: '捕获服务未就绪' });
    await useWechatStore.getState().align();

    const state = useWechatStore.getState();
    expect(state.state).toBeNull();
    expect(state.stateError).toBe('捕获服务未就绪');
    expect(state.order).toEqual([]);
    expect(state.status).toBe('error');
  });

  it('stopped 时即使后端还返回旧候选也一律清空（B-721）', async () => {
    prime({
      state: makeCaptureState({ phase: 'stopped' }),
      candidates: [makeCandidate({ id: 'c1' })],
    });

    await useWechatStore.getState().align();

    expect(useWechatStore.getState().order).toEqual([]);
    expect(useWechatStore.getState().byId).toEqual({});
  });
});

describe('事件驱动的行级更新（[16 §4.2] R4）', () => {
  it('单个候选更新只换那一条：order 引用不变，兄弟行也不换引用', async () => {
    prime({
      state: makeCaptureState({ activeObjectId: 'obj-new' }),
      candidates: [
        makeCandidate({ id: 'old', updatedAt: '2026-12-01T00:00:00Z' }),
        makeCandidate({ id: 'new', updatedAt: '2026-12-05T00:00:00Z' }),
      ],
    });
    await useWechatStore.getState().align();

    const before = useWechatStore.getState();
    const orderBefore = before.order;
    const otherBefore = before.byId.old;

    useWechatStore.getState().applyCandidate(makeCandidate({ id: 'new', title: '改了标题' }));

    const after = useWechatStore.getState();
    expect(after.order).toBe(orderBefore);
    expect(after.byId.old).toBe(otherBefore);
    expect(after.byId.new.title).toBe('改了标题');
    expect(after.byId.new).not.toBe(before.byId.new);
  });

  it('新候选到达时追加并重新排序', async () => {
    prime({
      candidates: [makeCandidate({ id: 'old', updatedAt: '2026-12-01T00:00:00Z' })],
    });
    await useWechatStore.getState().align();

    useWechatStore
      .getState()
      .applyCandidate(makeCandidate({ id: 'fresh', updatedAt: '2026-12-09T00:00:00Z' }));

    expect(useWechatStore.getState().order).toEqual(['fresh', 'old']);
  });

  it('captureState 推 stopped 时候选立即清空', async () => {
    prime({ candidates: [makeCandidate({ id: 'c1' })] });
    await useWechatStore.getState().align();
    expect(useWechatStore.getState().order).toEqual(['c1']);

    useWechatStore.getState().applyState(makeCaptureState({ phase: 'stopped' }));

    expect(useWechatStore.getState().order).toEqual([]);
    expect(useWechatStore.getState().byId).toEqual({});
  });

  it('停止态下迟到的候选事件不接收', async () => {
    prime({ state: makeCaptureState({ phase: 'stopped' }) });
    await useWechatStore.getState().align();

    useWechatStore.getState().applyCandidate(makeCandidate({ id: 'late' }));

    expect(useWechatStore.getState().order).toEqual([]);
  });
});

describe('提交候选（[06 §5]）', () => {
  async function alignWithActive(): Promise<void> {
    prime({
      state: makeCaptureState({ activeObjectId: 'obj-c1' }),
      candidates: [
        makeCandidate({ id: 'c1' }),
        makeCandidate({ id: 'c2', updatedAt: '2026-12-01T00:00:00Z' }),
      ],
    });
    await useWechatStore.getState().align();
  }

  it('入参只有 candidateId 与 variantId', async () => {
    await alignWithActive();
    mocks.planCreateFromCandidate.mockResolvedValue({
      ok: true,
      value: { id: 'p1', status: 'queued' },
    });

    await useWechatStore.getState().download('c1', 'c1-v1');

    expect(mocks.planCreateFromCandidate).toHaveBeenCalledWith({
      candidateId: 'c1',
      variantId: 'c1-v1',
    });
    const state = useWechatStore.getState();
    expect(state.rowNotices.c1).toBe('已加入下载任务');
    expect(state.pending.c1).toBe(false);
    expect(state.rowErrors.c1).toBeUndefined();
  });

  it('非当前视频不可提交：绑定层不会被调用', async () => {
    await alignWithActive();

    await useWechatStore.getState().download('c2', 'c2-v1');

    expect(mocks.planCreateFromCandidate).not.toHaveBeenCalled();
    expect(useWechatStore.getState().rowErrors.c2).toBe('只有当前视频可以提交');
  });

  it('提交失败时把原因写在该行，不静默吞错', async () => {
    await alignWithActive();
    mocks.planCreateFromCandidate.mockResolvedValue({ ok: false, message: '候选已过期' });

    await useWechatStore.getState().download('c1', 'c1-v1');

    const state = useWechatStore.getState();
    expect(state.rowErrors.c1).toBe('候选已过期');
    expect(state.rowNotices.c1).toBeUndefined();
    expect(state.pending.c1).toBe(false);
  });

  it('候选不存在时什么都不做', async () => {
    await alignWithActive();

    await useWechatStore.getState().download('不存在', 'v1');

    expect(mocks.planCreateFromCandidate).not.toHaveBeenCalled();
  });
});

describe('启停与证书', () => {
  it('开始捕获成功后用后端返回的权威状态覆盖，并动作触发对齐一次', async () => {
    prime();
    await useWechatStore.getState().align();
    mocks.captureStart.mockResolvedValue({
      ok: true,
      value: makeCaptureState({ phase: 'starting' }),
    });

    await useWechatStore.getState().startCapture();

    expect(mocks.captureStart).toHaveBeenCalledTimes(1);
    // 挂载后对齐一次 + 动作后再对齐一次（不是轮询）
    expect(mocks.captureState).toHaveBeenCalledTimes(2);
    expect(useWechatStore.getState().busy).toBe(false);
    expect(useWechatStore.getState().actionError).toBeNull();
  });

  it('启停失败时把原因与稳定码落到错误区，且不再对齐', async () => {
    prime();
    mocks.captureStart.mockResolvedValue({
      ok: false,
      message: '端口被占用',
      code: 'capture_start_failed',
    });

    await useWechatStore.getState().startCapture();

    const state = useWechatStore.getState();
    expect(state.actionError).toBe('端口被占用');
    expect(state.actionErrorCode).toBe('capture_start_failed');
    expect(mocks.captureState).not.toHaveBeenCalled();
  });

  it('安装证书成功后更新证书状态并对齐一次；失败时状态不变', async () => {
    prime({ cert: makeCertStatus({ installed: false }) });
    mocks.captureCertInstall.mockResolvedValue({
      ok: true,
      value: makeCertStatus({ installed: true }),
    });

    await useWechatStore.getState().installCert();
    expect(mocks.captureCertInstall).toHaveBeenCalledTimes(1);
    expect(mocks.captureState).toHaveBeenCalledTimes(1);

    mocks.captureCertInstall.mockResolvedValue({ ok: false, message: '用户取消了确认框' });
    await useWechatStore.getState().installCert();
    expect(useWechatStore.getState().actionError).toBe('用户取消了确认框');
  });
});

describe('绑定缺失与订阅', () => {
  it('方法或事件通道缺席时如实标记「未接入」，不订阅也不假装已停止', () => {
    mocks.hasWechatBindings.mockReturnValue(false);

    useWechatStore.getState().start();

    const state = useWechatStore.getState();
    expect(state.missingBindings).toBe(true);
    expect(state.stateError).toBe('桌面端未连接');
    expect(state.state).toBeNull();
    expect(mocks.subscribeCaptureState).not.toHaveBeenCalled();
    expect(mocks.subscribeCaptureCandidate).not.toHaveBeenCalled();
  });

  it('挂载订阅两个事件，卸载时调用取消函数（[16 §4.1] P-109）', () => {
    prime();
    const offState = vi.fn();
    const offCandidate = vi.fn();
    mocks.subscribeCaptureState.mockReturnValue(offState);
    mocks.subscribeCaptureCandidate.mockReturnValue(offCandidate);

    useWechatStore.getState().start();
    expect(mocks.subscribeCaptureState).toHaveBeenCalledTimes(1);
    expect(mocks.subscribeCaptureCandidate).toHaveBeenCalledTimes(1);

    useWechatStore.getState().detach();
    expect(offState).toHaveBeenCalledTimes(1);
    expect(offCandidate).toHaveBeenCalledTimes(1);
  });

  it('绑定缺失时提交候选同样给出明确原因', async () => {
    prime({
      state: makeCaptureState({ activeObjectId: 'obj-c1' }),
      candidates: [makeCandidate({ id: 'c1' })],
    });
    await useWechatStore.getState().align();
    mocks.hasWechatBindings.mockReturnValue(false);

    await useWechatStore.getState().download('c1', 'c1-v1');

    expect(mocks.planCreateFromCandidate).not.toHaveBeenCalled();
    expect(useWechatStore.getState().rowErrors.c1).toBe('桌面端未连接');
  });
});
