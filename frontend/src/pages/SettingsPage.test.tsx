import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useSettingsStore } from '../stores/settings';
import { useThemeStore } from '../stores/theme';
import {
  InitialSettingsState,
  makeAppStatus,
  makeCacheStatus,
  makeClearResult,
  makeSettings,
  settingsDataState,
} from '../test/settingsFixture';
import { SettingsPage } from './SettingsPage';

/**
 * 打桩方式与 `bindings/index.test.ts` / `stores/settings.test.ts` 一致：
 * 只摆出 `globalThis.go.ui.UI`（Wails 生成的真实形状），不替换 `../bindings` 模块，
 * 这样页面 → store → 绑定层整条链路都是真的。
 */
interface FakeWindow {
  go?: { ui?: { UI?: Record<string, unknown> } };
  runtime?: { EventsOn: (name: string, cb: (...args: unknown[]) => void) => () => void };
}

const globals = globalThis as unknown as FakeWindow;

const settingsGet = vi.fn();
const settingsUpdate = vi.fn();
const cacheStatus = vi.fn();
const cacheClear = vi.fn();
const appStatus = vi.fn();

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
  settingsGet.mockResolvedValue(
    makeSettings({ proxyMode: 'auto', proxyUrl: '', cacheRetentionDays: 3 }),
  );
  settingsUpdate.mockResolvedValue(makeSettings());
  cacheStatus.mockResolvedValue(makeCacheStatus());
  cacheClear.mockResolvedValue(makeClearResult());
  appStatus.mockResolvedValue(makeAppStatus());
  setBackend();
  useSettingsStore.setState(settingsDataState(InitialSettingsState));
}

beforeEach(() => {
  vi.resetAllMocks();
  useThemeStore.setState({ theme: 'light', pending: false, error: null });
  resetStore();
});

afterEach(() => {
  useSettingsStore.getState().detach();
  // 让页面卸载时调用的 `detach` 不会再碰到已删除的全局桩
  delete globals.go;
  delete globals.runtime;
});

/** 渲染并等到权威值落地（`start()` 是异步的）。 */
async function renderLoaded(): Promise<void> {
  render(<SettingsPage />);
  await waitFor(() => {
    expect(useSettingsStore.getState().view).not.toBeNull();
  });
}

describe('设置页渲染', () => {
  it('渲染缓存清理入口与保留期输入（[09 §3.4] 文件管理组）', async () => {
    await renderLoaded();

    expect(screen.getByRole('button', { name: '清理缓存' })).toBeEnabled();
    expect(screen.getByRole('button', { name: '按保留期清理' })).toBeEnabled();
    expect(screen.getByLabelText('自动保留期（天）')).toHaveValue('3');
  });

  it('缓存统计四项与手动清理说明都在（[09 §3.4] :127）', async () => {
    cacheStatus.mockResolvedValue(makeCacheStatus({ tempBytes: 2048, tempPlans: 1 }));
    await renderLoaded();

    // `formatBytes(2048)` 是 `2.0 KB`；2026-12-05 起统计按「标签 / 数值 / 计数」三行瓦片呈现。
    expect(screen.getByText('临时')).toBeInTheDocument();
    expect(screen.getByText('2.0 KB')).toBeInTheDocument();
    expect(screen.getByText('1 个计划目录')).toBeInTheDocument();
    expect(screen.getByText(/预览/)).toBeInTheDocument();
    expect(screen.getByText(/调试素材/)).toBeInTheDocument();
    expect(screen.getByText(/日志/)).toBeInTheDocument();
    expect(screen.getByText(/手动清理不碰「已完成」目录/)).toBeInTheDocument();
  });

  // 2026-12-05 按要求删除「Eagle 导入」卡片：它与任务行的「补导到 Eagle」重复。
  it('不存在「Eagle 导入」设置卡片（2026-12-05 删除重复入口）', async () => {
    await renderLoaded();

    expect(screen.queryByText('Eagle 导入')).not.toBeInTheDocument();
    // 页面只剩三段分段控件：代理模式 / 开机自启 / 外观；Eagle 卡片的同名按钮不再存在。
    expect(screen.getAllByRole('group')).toHaveLength(3);
    expect(screen.getByRole('group', { name: '开机自启' })).toBeInTheDocument();
  });

  // B-220（验收 T-UI-08）：桌面设置页**没有**「浏览器下载模式」开关。
  it('不存在「浏览器下载模式」开关（B-220）', async () => {
    await renderLoaded();

    // 没有任何开关类控件——整个页面只有按钮与文本框；
    // 「为什么没有」的说明文案已于 2026-12-05 按要求删除，这里断言它不再出现。
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);
    expect(screen.queryAllByRole('switch')).toHaveLength(0);
    expect(screen.queryByLabelText('浏览器下载模式')).toBeNull();
    expect(screen.queryByLabelText(/下载模式/)).toBeNull();
    expect(screen.queryByText(/这里没有「浏览器下载模式」开关/)).toBeNull();
  });

  // 2026-12-05 新增：开机自启写系统启动项（HKCU Run），不落 settings 表。
  it('开机自启：切到「开启」提交 { autostart: true }', async () => {
    await renderLoaded();
    settingsUpdate.mockResolvedValue(makeSettings({ autostart: true }));

    const group = screen.getByRole('group', { name: '开机自启' });
    fireEvent.click(within(group).getByRole('button', { name: '开启' }));

    await waitFor(() => {
      expect(settingsUpdate).toHaveBeenCalledWith({ autostart: true });
    });
    expect(await screen.findByText(/已开启：登录 Windows 后自动在后台启动/)).toBeInTheDocument();
  });

  it('开机自启：后端报告已开启时选中「开启」', async () => {
    settingsGet.mockResolvedValue(makeSettings({ autostart: true }));
    await renderLoaded();

    const group = screen.getByRole('group', { name: '开机自启' });
    expect(within(group).getByRole('button', { name: '开启' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
  });

  it('绑定层缺席：显示「桌面端未连接」，且不装作读到了设置（B-809 同款）', async () => {
    delete globals.go;

    render(<SettingsPage />);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('桌面端未连接');
    expect(alert).toHaveTextContent('改动不会被保存');
    // 没有权威值：输入框与保存按钮不可编辑，缓存统计也不编造 0
    expect(screen.getByLabelText('自动保留期（天）')).toBeDisabled();
    expect(screen.getByRole('button', { name: '保存代理设置' })).toBeDisabled();
    expect(screen.queryByText(/临时 .*个计划目录/)).toBeNull();
  });

  it('接口缺一个（缺 CacheClear）：同样按「桌面端未连接」呈现', async () => {
    setBackend();
    const ui = globals.go?.ui?.UI;
    if (ui) {
      delete ui.CacheClear;
    }

    render(<SettingsPage />);

    expect(await screen.findByRole('alert')).toHaveTextContent('桌面端未连接');
  });

  it('读取失败：显示中文原因，不显示一份"正常设置"', async () => {
    settingsGet.mockRejectedValue('数据库被占用');

    render(<SettingsPage />);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('设置未能从桌面端读取：数据库被占用');
  });

  it('缓存统计读取失败：显示失败原因，不显示过期数字', async () => {
    cacheStatus.mockRejectedValue('统计接口超时');
    await renderLoaded();

    expect(await screen.findByText(/缓存统计未能读取：统计接口超时/)).toBeInTheDocument();
  });
});

describe('B-806：窗口重新聚焦刷新时界面不覆盖未保存的输入', () => {
  it('用户输入的手动代理地址在后台刷新后仍然是用户那份', async () => {
    await renderLoaded();

    fireEvent.click(screen.getByRole('button', { name: '手动' }));
    const url = screen.getByLabelText('手动代理地址');
    fireEvent.change(url, { target: { value: 'http://127.0.0.1:9999' } });
    expect(url).toHaveValue('http://127.0.0.1:9999');

    // 后端这期间换了权威值；随后窗口重新聚焦触发一次刷新（[09 PF-1]：动作触发，不是轮询）
    settingsGet.mockResolvedValue(
      makeSettings({ proxyMode: 'direct', proxyUrl: 'http://10.0.0.1:8080' }),
    );
    fireEvent.focus(window);

    await waitFor(() => {
      expect(useSettingsStore.getState().view?.proxyUrl).toBe('http://10.0.0.1:8080');
    });
    expect(screen.getByLabelText('手动代理地址')).toHaveValue('http://127.0.0.1:9999');
    expect(useSettingsStore.getState().draft.proxyUrl).toBe('http://127.0.0.1:9999');
  });
});

describe('保存与清理的界面反馈', () => {
  it('保存保留期 0：提示「自动清理已关闭」，且提示里含手动清理仍可用', async () => {
    await renderLoaded();
    settingsUpdate.mockResolvedValue(makeSettings({ cacheRetentionDays: 0 }));
    cacheStatus.mockResolvedValue(makeCacheStatus({ retentionDays: 0 }));

    fireEvent.change(screen.getByLabelText('自动保留期（天）'), { target: { value: '0' } });
    fireEvent.click(screen.getByRole('button', { name: '保存保留期' }));

    expect(await screen.findByText(/自动清理已关闭/)).toBeInTheDocument();
    expect(screen.getByText(/手动「清理缓存」不受影响/)).toBeInTheDocument();
  });

  it('清理缓存失败：显示失败原因，绝不显示「清理完成」', async () => {
    await renderLoaded();
    cacheClear.mockRejectedValue('缓存目录被占用');

    fireEvent.click(screen.getByRole('button', { name: '清理缓存' }));

    expect(await screen.findByText(/缓存清理失败：缓存目录被占用/)).toBeInTheDocument();
    expect(screen.queryByText(/清理完成/)).toBeNull();
  });

  it('清理缓存成功：显示结果，且不谎报失败项（B-405 字段全在）', async () => {
    await renderLoaded();
    cacheClear.mockResolvedValue(
      makeClearResult({ mode: 'manual', freedBytes: 2048, removedFiles: 3, skippedActive: 1 }),
    );

    fireEvent.click(screen.getByRole('button', { name: '清理缓存' }));

    const done = await screen.findByText(/清理完成/);
    expect(done).toHaveTextContent('删除 3');
    expect(done).toHaveTextContent('跳过 1 个活动任务目录');
    expect(done).toHaveTextContent('失败 0 项');
  });

  it('保存代理失败：留在当前页，提示可恢复且输入仍在输入框里', async () => {
    await renderLoaded();
    settingsUpdate.mockRejectedValue('端口已被占用');

    fireEvent.click(screen.getByRole('button', { name: '手动' }));
    fireEvent.change(screen.getByLabelText('手动代理地址'), {
      target: { value: 'http://127.0.0.1:7890' },
    });
    fireEvent.click(screen.getByRole('button', { name: '保存代理设置' }));

    expect(await screen.findByText(/输入已保留/)).toBeInTheDocument();
    expect(screen.getByLabelText('手动代理地址')).toHaveValue('http://127.0.0.1:7890');
  });

  it('保存代理成功：提交最小补丁并给出成功提示', async () => {
    await renderLoaded();
    settingsUpdate.mockResolvedValue(
      makeSettings({ proxyMode: 'manual', proxyUrl: 'http://127.0.0.1:7890' }),
    );

    fireEvent.click(screen.getByRole('button', { name: '手动' }));
    fireEvent.change(screen.getByLabelText('手动代理地址'), {
      target: { value: 'http://127.0.0.1:7890' },
    });
    fireEvent.click(screen.getByRole('button', { name: '保存代理设置' }));

    expect(await screen.findByText('代理设置已保存')).toBeInTheDocument();
    expect(settingsUpdate).toHaveBeenCalledWith({
      proxyMode: 'manual',
      proxyUrl: 'http://127.0.0.1:7890',
    });
  });

  it('版本区在应用状态读取失败时显示「未知」并说明原因', async () => {
    appStatus.mockRejectedValue('健康接口未就绪');

    render(<SettingsPage />);

    // 「版本」在「更新」组与「关于」组各出现一次，所以用 `getAllByText` 而不是单数断言。
    await waitFor(() => {
      expect(screen.getAllByText('未知').length).toBeGreaterThan(0);
    });
    expect(screen.getByText(/未能从桌面端读取版本（健康接口未就绪）/)).toBeInTheDocument();
  });
});
