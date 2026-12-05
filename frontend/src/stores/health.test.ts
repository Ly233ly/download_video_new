import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useHealthStore } from './health';

/**
 * 打桩方式与 `stores/settings.test.ts` 一致：只摆 `globalThis.go.ui.UI`，
 * 测真实的绑定层 + store（`AppStatus` 的形状就是 `service.HealthView`）。
 */
interface FakeWindow {
  go?: { ui?: { UI?: Record<string, unknown> } };
}

const globals = globalThis as unknown as FakeWindow;
const appStatus = vi.fn();

function setBackend(): void {
  globals.go = { ui: { UI: { AppStatus: appStatus } } };
}

const health = (eagleAvailable: boolean) => ({
  service: 'liudi-downloader',
  version: '2.0.0',
  apiProtocol: 1,
  eagleAvailable,
  mediaToolsReady: true,
});

beforeEach(() => {
  appStatus.mockReset();
  setBackend();
  useHealthStore.setState({ eagle: 'unknown', error: '', loading: false });
});

afterEach(() => {
  delete globals.go;
});

describe('Eagle 健康状态', () => {
  it('探到 Eagle 在跑就显示已连接（这正是用户报的 bug：之前写死未连接）', async () => {
    appStatus.mockResolvedValue(health(true));
    await useHealthStore.getState().refresh();
    expect(useHealthStore.getState().eagle).toBe('connected');
    expect(useHealthStore.getState().error).toBe('');
  });

  it('探到没连接时显示未连接，下载仍可用', async () => {
    appStatus.mockResolvedValue(health(false));
    await useHealthStore.getState().refresh();
    expect(useHealthStore.getState().eagle).toBe('disconnected');
  });

  it('读失败不改写上一轮结论（一次超时不能把已连接翻成未连接）', async () => {
    appStatus.mockResolvedValue(health(true));
    await useHealthStore.getState().refresh();
    appStatus.mockRejectedValue(new Error('timeout'));
    await useHealthStore.getState().refresh();
    expect(useHealthStore.getState().eagle).toBe('connected');
    expect(useHealthStore.getState().error).not.toBe('');
    expect(useHealthStore.getState().loading).toBe(false);
  });
});
