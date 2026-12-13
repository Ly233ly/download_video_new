import { beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  isBindingAvailable: vi.fn(),
  hasDiagnosticsBindings: vi.fn(),
  appStatus: vi.fn(),
  mediaHealth: vi.fn(),
  settingsGet: vi.fn(),
  cacheStatus: vi.fn(),
  sitesList: vi.fn(),
  captureState: vi.fn(),
  captureCertStatus: vi.fn(),
  plansList: vi.fn(),
  diagnosticsExport: vi.fn(),
  diagnosticsOpenDir: vi.fn(),
}));

vi.mock('../bindings', () => mocks);

import { makeAppStatus, makeCacheStatus, makeSettings } from '../test/settingsFixture';
import { makeCaptureState, makeCertStatus } from '../test/wechatFixture';
import { PLAN_SAMPLE_LIMIT, useDiagnosticsStore } from './diagnostics';

const MISSING = { value: null, error: null, code: null, missing: true };

function prime(): void {
  mocks.appStatus.mockResolvedValue({ ok: true, value: makeAppStatus({ version: '2.0.0' }) });
  mocks.mediaHealth.mockResolvedValue({
    ok: true,
    value: {
      ready: false,
      tools: [
        { name: 'FFmpeg', version: '7.1', ready: true },
        { name: 'yt-dlp', version: '2026.1', ready: false },
      ],
    },
  });
  mocks.settingsGet.mockResolvedValue({ ok: true, value: makeSettings({ proxyMode: 'manual' }) });
  mocks.cacheStatus.mockResolvedValue({ ok: true, value: makeCacheStatus({ tempBytes: 2048 }) });
  mocks.sitesList.mockResolvedValue({
    ok: true,
    value: [{ id: 'bilibili', reviewStatus: 'reviewed' }],
  });
  mocks.captureState.mockResolvedValue({ ok: true, value: makeCaptureState() });
  mocks.captureCertStatus.mockResolvedValue({ ok: true, value: makeCertStatus() });
  mocks.plansList.mockResolvedValue({
    ok: true,
    value: {
      items: [
        { id: 'p1', status: 'failed', errorCode: 'download_failed' },
        { id: 'p2', status: 'completed' },
      ],
      total: 2,
      offset: 0,
      limit: PLAN_SAMPLE_LIMIT,
    },
  });
  mocks.diagnosticsExport.mockResolvedValue({
    ok: true,
    value: { fileName: 'liudi-diagnostics.json', createdAt: '2026-12-13T10:15:00Z', bytes: 1024 },
  });
  mocks.diagnosticsOpenDir.mockResolvedValue({ ok: true, value: undefined });
}

function reset(): void {
  useDiagnosticsStore.getState().detach();
  useDiagnosticsStore.setState({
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
  });
}

beforeEach(() => {
  vi.resetAllMocks();
  mocks.isBindingAvailable.mockReturnValue(true);
  mocks.hasDiagnosticsBindings.mockReturnValue(true);
  prime();
  reset();
});

describe('快照读取：未接入 ≠ 读取失败 ≠ 读到 0（[09 §3.5]）', () => {
  it('全部可读时各项落地，计划计数只读 status 与 errorCode', async () => {
    await useDiagnosticsStore.getState().load();

    const state = useDiagnosticsStore.getState();
    expect(state.status).toBe('ready');
    expect(state.app.value?.version).toBe('2.0.0');
    expect(state.tools.value?.tools).toHaveLength(2);
    expect(state.settings.value?.proxyMode).toBe('manual');
    expect(state.cache.value?.tempBytes).toBe(2048);
    expect(state.sites.value).toHaveLength(1);
    expect(state.plans.value?.byStatus.failed).toBe(1);
    expect(state.plans.value?.byStatus.completed).toBe(1);
    expect(state.plans.value?.topErrors).toEqual([['download_failed', 1]]);
    expect(state.exportAvailable).toBe(true);
  });

  it('列表方法显式传 offset/limit（[16 §3.1] B3）', async () => {
    await useDiagnosticsStore.getState().load();

    expect(mocks.plansList).toHaveBeenCalledWith({
      statuses: [],
      offset: 0,
      limit: PLAN_SAMPLE_LIMIT,
    });
  });

  it('方法没接线时写「未接入」，不显示 0', async () => {
    mocks.isBindingAvailable.mockImplementation((name: string) => name !== 'MediaHealth');

    await useDiagnosticsStore.getState().load();

    expect(useDiagnosticsStore.getState().tools).toEqual(MISSING);
    expect(mocks.mediaHealth).not.toHaveBeenCalled();
  });

  it('调用失败时带原因，missing 仍为 false', async () => {
    mocks.cacheStatus.mockResolvedValue({ ok: false, message: '统计接口超时' });

    await useDiagnosticsStore.getState().load();

    expect(useDiagnosticsStore.getState().cache).toEqual({
      value: null,
      error: '统计接口超时',
      code: null,
      missing: false,
    });
  });

  it('绑定层报 backend_missing 时按「未接入」处理', async () => {
    mocks.sitesList.mockResolvedValue({
      ok: false,
      message: '桌面端未提供站点规则接口',
      code: 'backend_missing',
    });

    await useDiagnosticsStore.getState().load();

    expect(useDiagnosticsStore.getState().sites).toEqual(MISSING);
  });

  it('绑定层直接抛异常时也给出可读原因', async () => {
    mocks.captureState.mockRejectedValue(new Error('捕获服务崩了'));

    await useDiagnosticsStore.getState().load();

    expect(useDiagnosticsStore.getState().capture.error).toBe('捕获服务崩了');
  });

  it('导出的两个方法缺一个时 exportAvailable 为 false', async () => {
    mocks.hasDiagnosticsBindings.mockReturnValue(false);

    await useDiagnosticsStore.getState().load();

    expect(useDiagnosticsStore.getState().exportAvailable).toBe(false);
  });
});

describe('导出单飞与失败呈现（[09 §3.5]、[12 §3.4]）', () => {
  it('导出中重复调用复用同一次，不产生第二个文件', async () => {
    // 导出在一个微任务后完成：这样「进行中」的窗口足以验证重复调用被复用。
    mocks.diagnosticsExport.mockImplementation(
      () =>
        new Promise((resolve) => {
          queueMicrotask(() => {
            resolve({
              ok: true,
              value: {
                fileName: 'liudi-diagnostics.json',
                createdAt: '2026-12-13T10:15:00Z',
                bytes: 1024,
              },
            });
          });
        }),
    );

    const first = useDiagnosticsStore.getState().exportDiagnostics();
    const second = useDiagnosticsStore.getState().exportDiagnostics();

    expect(second).toBe(first);
    expect(mocks.diagnosticsExport).toHaveBeenCalledTimes(1);
    expect(useDiagnosticsStore.getState().exportPhase).toBe('exporting');

    await first;

    expect(mocks.diagnosticsExport).toHaveBeenCalledTimes(1);
    expect(useDiagnosticsStore.getState().exportPhase).toBe('success');
  });

  it('导出成功后动作触发刷新一次', async () => {
    await useDiagnosticsStore.getState().exportDiagnostics();

    const state = useDiagnosticsStore.getState();
    expect(state.exportPhase).toBe('success');
    expect(state.lastExport?.fileName).toBe('liudi-diagnostics.json');
    expect(mocks.cacheStatus).toHaveBeenCalledTimes(1);
  });

  it('稳定码失败用固定文案，不转发后端原文，也不自动重试', async () => {
    mocks.diagnosticsExport.mockResolvedValue({
      ok: false,
      message: '无法写入 /Users/MSI/export/diag.json',
      code: 'diagnostics_export_failed',
    });

    await useDiagnosticsStore.getState().exportDiagnostics();

    const state = useDiagnosticsStore.getState();
    expect(state.exportPhase).toBe('failed');
    expect(state.exportError).toEqual({
      code: 'diagnostics_export_failed',
      text: '导出失败，请确认导出目录可写后重试',
    });
    expect(state.lastExport).toBeNull();
    expect(mocks.diagnosticsExport).toHaveBeenCalledTimes(1);
  });

  it('绑定层抛异常时同样落到失败态，不假装成功', async () => {
    mocks.diagnosticsExport.mockRejectedValue(new Error('导出进程崩了'));

    await useDiagnosticsStore.getState().exportDiagnostics();

    expect(useDiagnosticsStore.getState().exportPhase).toBe('failed');
    expect(useDiagnosticsStore.getState().exportError?.text).toBe('导出进程崩了');
  });

  it('打开导出目录：失败给出原因，成功后清空错误', async () => {
    mocks.diagnosticsOpenDir.mockResolvedValue({ ok: false, message: '无法启动资源管理器' });
    await useDiagnosticsStore.getState().openDir();
    expect(useDiagnosticsStore.getState().openDirError).toBe('无法启动资源管理器');

    mocks.diagnosticsOpenDir.mockResolvedValue({ ok: true, value: undefined });
    await useDiagnosticsStore.getState().openDir();
    expect(useDiagnosticsStore.getState().openDirError).toBeNull();
  });
});
