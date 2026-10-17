import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useSettingsStore } from './settings';
import {
  InitialSettingsState,
  makeAppStatus,
  makeCacheStatus,
  makeClearResult,
  makeSettings,
  settingsDataState,
  unrecognizedSettings,
} from '../test/settingsFixture';

/**
 * 打桩方式与 `bindings/index.test.ts` 完全一致：**不动** `../bindings` 模块，
 * 只把 `globalThis.go.ui.UI` 摆出来（Wails 生成的就是这个形状）。这样测到的是
 * 真实的绑定层 + store，而不是被替换掉的假绑定层。
 */
interface FakeWindow {
  go?: { ui?: { UI?: Record<string, unknown> } };
  runtime?: { EventsOn: (name: string, cb: (...args: unknown[]) => void) => () => void };
}

const globals = globalThis as unknown as FakeWindow;

const settingsUpdate = vi.fn();
const cacheClear = vi.fn();
const settingsGet = vi.fn();
const cacheStatus = vi.fn();
const appStatus = vi.fn();

/** 装上一个"设置接口齐全"的假后端；每个方法都能被单独覆盖。 */
function setBackend(overrides: Record<string, unknown> = {}): void {
  globals.go = {
    ui: {
      UI: {
        SettingsGet: settingsGet,
        SettingsUpdate: settingsUpdate,
        CacheStatus: cacheStatus,
        CacheClear: cacheClear,
        AppStatus: appStatus,
        ...overrides,
      },
    },
  };
  globals.runtime = { EventsOn: vi.fn(() => () => {}) };
}

/**
 * 复位 store 并给出一份"能读通"的默认后端。
 *
 * ⚠ 假后端返回的是**载荷本身**（`SettingsView`/`CacheStatus`/…），不是 `Result`：
 * `Result` 由绑定层（`bindings/index.ts`）负责包，这正是要一并测到的部分。
 */
function resetStore(): void {
  settingsGet.mockResolvedValue(makeSettings());
  settingsUpdate.mockResolvedValue(makeSettings());
  cacheStatus.mockResolvedValue(makeCacheStatus());
  cacheClear.mockResolvedValue(makeClearResult());
  appStatus.mockResolvedValue(makeAppStatus());
  setBackend();
  useSettingsStore.setState(settingsDataState(InitialSettingsState));
}

beforeEach(() => {
  vi.resetAllMocks();
  resetStore();
});

afterEach(() => {
  // 卸载监听（[16 §4.1] P-109），并把全局桩清掉，避免串到别的用例。
  useSettingsStore.getState().detach();
  delete globals.go;
  delete globals.runtime;
});

describe('读取设置', () => {
  it('读成功：留下权威值与缓存统计', async () => {
    settingsGet.mockResolvedValue(makeSettings({ proxyUrl: 'http://127.0.0.1:7890' }));
    cacheStatus.mockResolvedValue(makeCacheStatus({ tempBytes: 1024, tempPlans: 2 }));

    await useSettingsStore.getState().load();

    const state = useSettingsStore.getState();
    expect(state.status).toBe('ready');
    expect(state.loadError).toBeNull();
    expect(state.missingBindings).toBe(false);
    expect(state.view?.proxyUrl).toBe('http://127.0.0.1:7890');
    expect(state.cache?.tempBytes).toBe(1024);
  });

  // 读失败必须留下中文原因——不得假装成"这就是一份正常设置"（[16 §3.1]：`ok:false` 不当成功）。
  it('读失败：状态为 error、留下中文原因、权威值为 null', async () => {
    settingsGet.mockRejectedValue('数据库被占用');

    await useSettingsStore.getState().load();

    const state = useSettingsStore.getState();
    expect(state.status).toBe('error');
    expect(state.loadError).toBe('数据库被占用');
    expect(state.view).toBeNull();
  });

  it('绑定层缺席（没有 go.ui.UI）：明确报「桌面端未连接」，不是空白设置', async () => {
    delete globals.go;

    await useSettingsStore.getState().load();

    const state = useSettingsStore.getState();
    expect(state.missingBindings).toBe(true);
    expect(state.status).toBe('error');
    expect(state.loadError).toBe('桌面端未连接');
    expect(state.view).toBeNull();
  });

  it('后端返回无法识别的设置（缺 proxyMode）：按失败呈现，不投影半成品', async () => {
    settingsGet.mockResolvedValue(unrecognizedSettings());

    await useSettingsStore.getState().load();

    const state = useSettingsStore.getState();
    expect(state.status).toBe('error');
    expect(state.loadError).toBe('桌面端返回了无法识别的设置');
    expect(state.view).toBeNull();
  });
});

describe('B-806：刷新不得覆盖未保存的输入', () => {
  it('重新读取（窗口聚焦/启动对齐）后，草稿仍是用户输入的那份', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:9999');
    const userInput = useSettingsStore.getState().draft.proxyUrl;

    // 后端在这期间换了权威值（可能是别处改的，也可能是同值回读）。
    settingsGet.mockResolvedValue(makeSettings({ proxyUrl: 'http://10.0.0.1:8080' }));
    await useSettingsStore.getState().load();

    const state = useSettingsStore.getState();
    expect(state.draft.proxyUrl).toBe(userInput);
    expect(state.draft.proxyUrl).toBe('http://127.0.0.1:9999');
    // 权威值确实更新了：说明不是"没刷新"，而是刷新时**没有把草稿一起换掉**。
    expect(state.view?.proxyUrl).toBe('http://10.0.0.1:8080');
  });

  it('界面投影优先用草稿（用户没保存的地址不会被权威值顶掉）', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editProxyMode('manual');
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:9999');

    settingsGet.mockResolvedValue(makeSettings({ proxyMode: 'direct', proxyUrl: '' }));
    await useSettingsStore.getState().load();

    const { draft, view } = useSettingsStore.getState();
    expect(draft.proxyMode ?? view?.proxyMode).toBe('manual');
    expect(draft.proxyUrl ?? view?.proxyUrl).toBe('http://127.0.0.1:9999');
  });

  it('用户改过之后，上一次的「已保存」成功提示立即失效（不许继续说"已保存"）', async () => {
    await useSettingsStore.getState().load();
    settingsUpdate.mockResolvedValue(
      makeSettings({ proxyMode: 'manual', proxyUrl: 'http://127.0.0.1:7890' }),
    );
    useSettingsStore.getState().editProxyMode('manual');
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:7890');
    await useSettingsStore.getState().saveProxy();
    expect(useSettingsStore.getState().proxyNotice?.text).toBe('代理设置已保存');

    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:9999');

    expect(useSettingsStore.getState().proxyNotice).toBeNull();
  });

  // [04 §4.1] 的 `settingsChanged{}` → 重新 `SettingsGet()`。
  // 重点不是"会刷新"，而是"刷新来自事件时同样不许碰草稿"——B-806 不认刷新来源。
  it('后端推来 settingsChanged 时重读权威值，未保存的输入仍是用户那份', async () => {
    const handlers = new Map<string, (...args: unknown[]) => void>();
    globals.runtime = {
      EventsOn: (name, callback) => {
        handlers.set(name, callback);
        return () => {};
      },
    };
    settingsGet.mockResolvedValue(makeSettings({ proxyUrl: 'http://127.0.0.1:7890' }));

    useSettingsStore.getState().start();
    await vi.waitFor(() => {
      expect(useSettingsStore.getState().view?.proxyUrl).toBe('http://127.0.0.1:7890');
    });

    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:9999');

    // 别处改的设置（例如扩展弹窗开浏览器下载模式）由后端广播给这里。
    settingsGet.mockResolvedValue(
      makeSettings({ proxyUrl: 'http://10.0.0.1:8080', browserDownloadMode: true }),
    );
    handlers.get('settingsChanged')?.({});

    await vi.waitFor(() => {
      expect(useSettingsStore.getState().view?.browserDownloadMode).toBe(true);
    });
    const state = useSettingsStore.getState();
    expect(state.draft.proxyUrl).toBe('http://127.0.0.1:9999');
    expect(state.view?.proxyUrl).toBe('http://10.0.0.1:8080');
  });
});

describe('保存代理设置', () => {
  it('保存失败（后端 reject）：草稿不丢，提示是"可恢复"的', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editProxyMode('manual');
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:7890');
    settingsUpdate.mockRejectedValue('端口已被占用');

    await useSettingsStore.getState().saveProxy();

    const state = useSettingsStore.getState();
    expect(state.draft.proxyUrl).toBe('http://127.0.0.1:7890');
    expect(state.draft.proxyMode).toBe('manual');
    expect(state.view?.proxyUrl).toBe('');
    expect(state.proxyNotice?.tone).toBe('error');
    expect(state.proxyNotice?.text).toContain('端口已被占用');
    expect(state.proxyNotice?.text).toContain('输入已保留');
    expect(state.saving).toBe(false);
  });

  it('保存失败（后端返回无法识别的设置）：同样视为失败，不把草稿当成已保存', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:7890');
    settingsUpdate.mockResolvedValue(unrecognizedSettings());

    await useSettingsStore.getState().saveProxy();

    const state = useSettingsStore.getState();
    expect(state.proxyNotice?.tone).toBe('error');
    expect(state.proxyNotice?.text).toContain('无法识别的设置');
    expect(state.draft.proxyUrl).toBe('http://127.0.0.1:7890');
  });

  it('没有改动就不发请求，只提示"没有需要保存的改动"', async () => {
    await useSettingsStore.getState().load();

    await useSettingsStore.getState().saveProxy();

    expect(settingsUpdate).not.toHaveBeenCalled();
    expect(useSettingsStore.getState().proxyNotice?.text).toBe('没有需要保存的改动');
  });

  it('手动模式空地址在本页就被拦下，不打扰后端', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editProxyMode('manual');

    await useSettingsStore.getState().saveProxy();

    expect(settingsUpdate).not.toHaveBeenCalled();
    expect(useSettingsStore.getState().proxyNotice?.text).toBe('手动代理模式必须填写地址');
  });

  it('保存成功：提交最小补丁，随后用后端返回值刷新权威值', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editProxyMode('manual');
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:7890');
    settingsUpdate.mockResolvedValue(
      makeSettings({ proxyMode: 'manual', proxyUrl: 'http://127.0.0.1:7890' }),
    );

    await useSettingsStore.getState().saveProxy();

    expect(settingsUpdate).toHaveBeenCalledWith({
      proxyMode: 'manual',
      proxyUrl: 'http://127.0.0.1:7890',
    });
    expect(useSettingsStore.getState().proxyNotice?.text).toBe('代理设置已保存');
    expect(useSettingsStore.getState().view?.proxyMode).toBe('manual');
  });
});

describe('保存保留期', () => {
  // [09 §3.4] :139：0 = 关闭自动清理，且不影响手动清理。
  it('保存 0：成功文案必须说明「自动清理已关闭」', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editRetentionDays('0');
    settingsUpdate.mockResolvedValue(makeSettings({ cacheRetentionDays: 0 }));

    await useSettingsStore.getState().saveRetention();

    expect(settingsUpdate).toHaveBeenCalledWith({ cacheRetentionDays: 0 });
    const notice = useSettingsStore.getState().retentionNotice;
    expect(notice?.tone).toBe('info');
    expect(notice?.text).toContain('自动清理已关闭');
    expect(notice?.text).toContain('手动');
  });

  it('保存非 0：文案给出天数，且不谎称关闭自动清理', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editRetentionDays('365');
    settingsUpdate.mockResolvedValue(makeSettings({ cacheRetentionDays: 365 }));

    await useSettingsStore.getState().saveRetention();

    const notice = useSettingsStore.getState().retentionNotice;
    expect(notice?.text).toContain('365');
    expect(notice?.text).not.toContain('自动清理已关闭');
  });

  it('非法输入（366）本地拦下并给出中文原因，不发请求', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editRetentionDays('366');

    await useSettingsStore.getState().saveRetention();

    expect(settingsUpdate).not.toHaveBeenCalled();
    const notice = useSettingsStore.getState().retentionNotice;
    expect(notice?.tone).toBe('error');
    expect(notice?.text).toBe('自动保留期最多 365 天');
  });
});

describe('清理缓存', () => {
  it('失败：`clearResult` 保持 null，只留中文错误（绝不显示"已清理"）', async () => {
    await useSettingsStore.getState().load();
    cacheClear.mockRejectedValue('缓存目录被占用');

    await useSettingsStore.getState().clearCache('manual');

    const state = useSettingsStore.getState();
    expect(state.clearError).toBe('缓存目录被占用');
    expect(state.clearResult).toBeNull();
    expect(state.clearing).toBeNull();
  });

  it('成功：留下清理结果，并重新读一次缓存统计', async () => {
    await useSettingsStore.getState().load();
    cacheClear.mockResolvedValue(makeClearResult({ freedBytes: 2048, removedFiles: 3 }));
    cacheStatus.mockResolvedValue(makeCacheStatus({ tempBytes: 0 }));

    await useSettingsStore.getState().clearCache('manual');

    const state = useSettingsStore.getState();
    expect(state.clearResult?.freedBytes).toBe(2048);
    expect(state.clearError).toBeNull();
    // 读一次（load）+ 清理后刷新一次
    expect(cacheStatus).toHaveBeenCalledTimes(2);
  });
});

describe('保留保存失败时的失败语义', () => {
  it('保存保留期失败：`retentionNotice` 是可恢复提示，输入字符串不丢', async () => {
    await useSettingsStore.getState().load();
    useSettingsStore.getState().editRetentionDays('7');
    settingsUpdate.mockRejectedValue('数据库被占用');

    await useSettingsStore.getState().saveRetention();

    const state = useSettingsStore.getState();
    expect(state.retentionNotice?.tone).toBe('error');
    expect(state.retentionNotice?.text).toContain('数据库被占用');
    expect(state.retentionNotice?.text).toContain('输入已保留');
    expect(state.draft.retentionText).toBe('7');
  });
});

describe('绑定层缺席时的保存', () => {
  it('没有绑定层就保存：提示「桌面端未连接」并置 missingBindings', async () => {
    delete globals.go;
    useSettingsStore.setState(settingsDataState({ ...InitialSettingsState, view: makeSettings() }));
    useSettingsStore.getState().editProxyUrl('http://127.0.0.1:7890');

    await useSettingsStore.getState().saveProxy();

    const state = useSettingsStore.getState();
    expect(state.missingBindings).toBe(true);
    expect(state.proxyNotice?.text).toContain('桌面端未连接');
    expect(settingsUpdate).not.toHaveBeenCalled();
  });
});

describe('部分接口缺席', () => {
  it('缺 CacheClear：整体按"未连接"呈现（少一个就会出现点不动的按钮）', async () => {
    setBackend();
    const ui = globals.go?.ui?.UI;
    if (ui) {
      delete ui.CacheClear;
    }

    await useSettingsStore.getState().load();

    const state = useSettingsStore.getState();
    expect(state.missingBindings).toBe(true);
    expect(state.loadError).toBe('桌面端未连接');
  });
});
