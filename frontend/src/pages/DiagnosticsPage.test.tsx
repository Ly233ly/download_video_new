import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { DIAGNOSTIC_GROUPS, EXTENSION_COPY_NOTE } from '../lib/diagnostics';
import { useDiagnosticsStore } from '../stores/diagnostics';
import { useHealthStore } from '../stores/health';
import { makeAppStatus, makeCacheStatus, makeSettings } from '../test/settingsFixture';
import { makeCaptureState, makeCertStatus } from '../test/wechatFixture';
import { DiagnosticsPage } from './DiagnosticsPage';

/**
 * 打桩方式与 `SettingsPage.test.tsx` 一致：只摆出 `globalThis.go.ui.UI`，
 * 不替换 `../bindings`——页面 → store → 绑定层整条链路都是真的（[16 §3.1] S1）。
 */
interface FakeGlobals {
  go?: { ui?: { UI?: Record<string, unknown> } };
  runtime?: { EventsOn: (name: string, cb: (...args: unknown[]) => void) => () => void };
}

const globals = globalThis as unknown as FakeGlobals;

const appStatus = vi.fn();
const mediaHealth = vi.fn();
const settingsGet = vi.fn();
const cacheStatus = vi.fn();
const sitesList = vi.fn();
const captureState = vi.fn();
const captureCertStatus = vi.fn();
const plansList = vi.fn();
const diagnosticsExport = vi.fn();
const diagnosticsOpenDir = vi.fn();

const EXPORT_FILE = 'liudi-diagnostics-20261213-101500.json';

function setBackend(): void {
  globals.go = {
    ui: {
      UI: {
        AppStatus: appStatus,
        MediaHealth: mediaHealth,
        SettingsGet: settingsGet,
        CacheStatus: cacheStatus,
        SitesList: sitesList,
        CaptureState: captureState,
        CaptureCertStatus: captureCertStatus,
        PlansList: plansList,
        DiagnosticsExport: diagnosticsExport,
        DiagnosticsOpenDir: diagnosticsOpenDir,
      },
    },
  };
  globals.runtime = { EventsOn: () => () => {} };
}

function backendMethods(): Record<string, unknown> {
  const ui = globals.go?.ui?.UI;
  if (ui === undefined) {
    throw new Error('假后端尚未就绪');
  }
  return ui;
}

function prime(): void {
  appStatus.mockResolvedValue(
    makeAppStatus({ version: '2.0.0', apiProtocol: 1, eagleAvailable: false }),
  );
  mediaHealth.mockResolvedValue({
    ready: false,
    tools: [
      { name: 'FFmpeg', version: '7.1', ready: true },
      { name: 'FFprobe', version: '7.1', ready: true },
      { name: 'yt-dlp', version: '2026.1', ready: false },
    ],
  });
  // outputDir 故意带路径：页面任何地方都不许把它显示出来
  settingsGet.mockResolvedValue(
    makeSettings({ proxyMode: 'manual', outputDir: '/Users/MSI/导出' }),
  );
  cacheStatus.mockResolvedValue(
    makeCacheStatus({ tempBytes: 2048, tempPlans: 1, retentionDays: 3 }),
  );
  sitesList.mockResolvedValue([
    {
      id: 'bilibili',
      domain: 'bilibili.com',
      updatedFor: '2026-11',
      hostRuleCount: 12,
      reviewStatus: 'reviewed',
    },
  ]);
  captureState.mockResolvedValue(makeCaptureState({ phase: 'capturing', candidateCount: 2 }));
  captureCertStatus.mockResolvedValue(makeCertStatus());
  plansList.mockResolvedValue({
    items: [
      { id: 'p1', status: 'failed', errorCode: 'download_failed' },
      { id: 'p2', status: 'completed' },
    ],
    total: 2,
    offset: 0,
    limit: 200,
  });
  diagnosticsExport.mockResolvedValue({
    fileName: EXPORT_FILE,
    createdAt: '2026-12-13T10:15:00Z',
    bytes: 1_048_576,
  });
  diagnosticsOpenDir.mockResolvedValue(undefined);
}

const MISSING = { value: null, error: null, code: null, missing: true };

function resetStores(): void {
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
  useHealthStore.setState({ eagle: 'unknown', error: '', loading: false });
}

beforeEach(() => {
  vi.resetAllMocks();
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get: () => 300,
  });
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
    configurable: true,
    get: () => 900,
  });
  setBackend();
  prime();
  resetStores();
});

afterEach(() => {
  useDiagnosticsStore.getState().detach();
  Reflect.deleteProperty(navigator, 'clipboard');
  Reflect.deleteProperty(document, 'execCommand');
  delete globals.go;
  delete globals.runtime;
});

async function renderPage(): Promise<void> {
  render(<DiagnosticsPage />);
  await waitFor(() => {
    expect(useDiagnosticsStore.getState().status).toBe('ready');
  });
}

describe('页面结构（[09 §3.5]）', () => {
  it('导出操作卡 + 六张只读快照卡 + A~N 导出内容清单；页面不预览日志尾部', async () => {
    await renderPage();

    for (const title of [
      '导出诊断文件',
      '连接与版本',
      '媒体工具',
      '系统代理',
      '缓存与磁盘',
      '站点适配器',
      '捕获与证书',
      '导出内容清单（A–N）',
    ]) {
      expect(screen.getByRole('heading', { name: title })).toBeInTheDocument();
    }
    // 日志尾部只在导出文件的 I 组里，页面上不预览（[09 §3.5]：诊断只有两个绑定方法）
    expect(screen.queryByRole('heading', { name: /日志尾部/ })).toBeNull();
    expect(screen.queryByRole('log')).toBeNull();
  });

  it('导出内容清单逐组列出 A~N', async () => {
    await renderPage();

    const groupList = document.querySelector('ol');
    expect(groupList?.querySelectorAll('li')).toHaveLength(DIAGNOSTIC_GROUPS.length);
    expect(groupList?.querySelectorAll('li')).toHaveLength(14);
    expect(groupList?.textContent).toContain('debugCapture');
    expect(groupList?.textContent).toContain('frontend');
    expect(screen.getByText(/硬上限 2.0 MB/)).toBeInTheDocument();
  });

  it('整页只读：没有开关、输入框与下拉', async () => {
    await renderPage();

    expect(document.querySelectorAll('[role="switch"]')).toHaveLength(0);
    expect(document.querySelectorAll('input')).toHaveLength(0);
    expect(document.querySelectorAll('select')).toHaveLength(0);
  });

  it('三个操作入口都在：导出诊断信息 / 打开导出目录 / 复制诊断', async () => {
    await renderPage();

    expect(screen.getByRole('button', { name: '导出诊断信息' })).toBeEnabled();
    expect(screen.getByRole('button', { name: '打开导出目录' })).toBeEnabled();
    expect(screen.getByRole('button', { name: '复制诊断' })).toBeEnabled();
  });
});

describe('快照卡片的投影', () => {
  it('媒体工具四行：就绪 / 未就绪 / 未接入各自如实', async () => {
    await renderPage();

    expect(screen.getByText('FFmpeg')).toBeInTheDocument();
    expect(screen.getByText('FFprobe')).toBeInTheDocument();
    expect(screen.getByText('yt-dlp')).toBeInTheDocument();
    expect(screen.getByText('Deno')).toBeInTheDocument();
    expect(screen.getAllByText('就绪')).toHaveLength(2);
    expect(screen.getAllByText('未就绪')).toHaveLength(1);
    // 后端没给 Deno：写「未接入」而不是「未就绪」
    expect(screen.getAllByText('未接入').length).toBeGreaterThan(0);
  });

  it('缓存四组与保留期', async () => {
    await renderPage();

    expect(screen.getByText('临时')).toBeInTheDocument();
    expect(screen.getByText('2.0 KB')).toBeInTheDocument();
    expect(screen.getByText('1 个计划目录')).toBeInTheDocument();
    expect(screen.getByText('3 天')).toBeInTheDocument();
  });

  it('适配器：以后端给出的核对状态为准，缺 ID 时如实写未提供', async () => {
    sitesList.mockResolvedValue([
      {
        id: 'bilibili',
        domain: 'bilibili.com',
        updatedFor: '2026-11',
        hostRuleCount: 12,
        reviewStatus: 'reviewed',
      },
      { domain: 'example.com', updatedFor: null },
    ]);

    await renderPage();

    expect(screen.getByText('bilibili')).toBeInTheDocument();
    expect(screen.getByText('12 条主机规则')).toBeInTheDocument();
    expect(screen.getByText('（未提供 ID）')).toBeInTheDocument();
    expect(screen.getByText('从未核对')).toBeInTheDocument();
    expect(screen.getAllByText('已核对')).toHaveLength(1);
    expect(screen.getAllByText('尚未核对')).toHaveLength(1);
  });

  it('捕获与证书：只投影状态字段，不含解密键', async () => {
    await renderPage();

    expect(screen.getByText('捕获阶段')).toBeInTheDocument();
    expect(screen.getByText('候选数')).toBeInTheDocument();
    expect(screen.getByText('证书指纹')).toBeInTheDocument();
    // 「系统代理」在卡片标题与这里的字段标签各出现一次
    expect(screen.getAllByText('系统代理').length).toBeGreaterThan(0);
  });

  it('连接状态如实投影健康快照，不假装已连接（B-809）', async () => {
    await renderPage();

    expect(await screen.findByText('未连接 · 下载可用')).toBeInTheDocument();
  });
});

describe('未接入 ≠ 读取失败 ≠ 读到 0（[09 §3.5]）', () => {
  it('接口未接线时写「未接入」，不显示 0', async () => {
    const ui = backendMethods();
    delete ui.MediaHealth;
    delete ui.SitesList;

    await renderPage();

    expect(screen.getByText(/未接入：桌面端尚未提供媒体工具状态接口/)).toBeInTheDocument();
    expect(screen.getAllByText('未接入').length).toBeGreaterThan(0);
    expect(screen.queryByText('0')).toBeNull();
  });

  it('读取失败时写「读取失败 + 原因」，不显示旧值', async () => {
    cacheStatus.mockRejectedValue('统计接口超时');

    await renderPage();

    expect(screen.getByText(/缓存统计读取失败/)).toBeInTheDocument();
    // 原因同时出现在「保留期」字段的读取失败提示里
    expect(screen.getAllByText(/统计接口超时/).length).toBeGreaterThan(0);
    expect(screen.queryByText('2.0 KB')).toBeNull();
  });

  it('导出的两个方法缺一个：顶部明确报错，两个按钮都不可点', async () => {
    const ui = backendMethods();
    delete ui.DiagnosticsExport;

    await renderPage();

    expect(screen.getByRole('alert')).toHaveTextContent('桌面端未连接');
    expect(screen.getByRole('button', { name: '导出诊断信息' })).toBeDisabled();
    expect(screen.getByRole('button', { name: '打开导出目录' })).toBeDisabled();
  });
});

describe('导出三态（[09 §3.5]）', () => {
  it('空闲 → 正在导出（按钮禁用）→ 成功显示文件名、时间与字节数', async () => {
    diagnosticsExport.mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(() => {
            resolve({ fileName: EXPORT_FILE, createdAt: '2026-12-13T10:15:00Z', bytes: 1_048_576 });
          }, 0);
        }),
    );

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));

    expect(screen.getByRole('button', { name: '正在导出…' })).toBeDisabled();

    expect(await screen.findByText(EXPORT_FILE)).toBeInTheDocument();
    expect(screen.getByText('已导出到程序导出目录：')).toBeInTheDocument();
    expect(screen.getByText(/1.0 MB/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '导出诊断信息' })).toBeEnabled();
  });

  it('导出中重复点击不会产生第二个文件', async () => {
    diagnosticsExport.mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(() => {
            resolve({ fileName: EXPORT_FILE, createdAt: '2026-12-13T10:15:00Z', bytes: 1_048_576 });
          }, 0);
        }),
    );

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));
    fireEvent.click(screen.getByRole('button', { name: '正在导出…' }));

    expect(await screen.findByText(EXPORT_FILE)).toBeInTheDocument();
    expect(diagnosticsExport).toHaveBeenCalledTimes(1);
  });

  it('失败：等宽稳定码 + 固定文案，不转发后端原文里的路径，也不自动重试', async () => {
    diagnosticsExport.mockRejectedValue(
      'diagnostics_export_failed: 无法写入 /Users/MSI/export/diag.json',
    );

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('diagnostics_export_failed');
    expect(alert).toHaveTextContent('导出失败，请确认导出目录可写后重试');
    expect(alert).not.toHaveTextContent('/Users/MSI');
    expect(screen.queryByText('已导出到程序导出目录：')).toBeNull();
    expect(diagnosticsExport).toHaveBeenCalledTimes(1);
  });

  it('后端给出 truncated 时说明截断并列出明细', async () => {
    diagnosticsExport.mockResolvedValue({
      fileName: EXPORT_FILE,
      createdAt: '2026-12-13T10:15:00Z',
      bytes: 2_200_000,
      truncated: true,
      truncations: [{ group: 'logs', bytes: 524_288 }],
    });

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));

    expect(await screen.findByText(/上限已截断/)).toBeInTheDocument();
    expect(screen.getByText('logs · 保留 524288 字节')).toBeInTheDocument();
  });

  it('后端没给 truncated 时不臆造截断结论', async () => {
    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));

    expect(await screen.findByText(EXPORT_FILE)).toBeInTheDocument();
    expect(screen.queryByText(/上限已截断/)).toBeNull();
  });

  it('打开导出目录失败时给出原因', async () => {
    diagnosticsOpenDir.mockRejectedValue('无法启动资源管理器');

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '打开导出目录' }));

    expect(await screen.findByText(/打开导出目录失败：无法启动资源管理器/)).toBeInTheDocument();
  });
});

describe('绝不显示路径（[04 §3.3.9]）', () => {
  it('结果里混进的 path 与设置里的 outputDir 都不出现在页面', async () => {
    diagnosticsExport.mockResolvedValue({
      fileName: EXPORT_FILE,
      createdAt: '2026-12-13T10:15:00Z',
      bytes: 1024,
      path: '/Users/MSI/export/' + EXPORT_FILE,
    });

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));
    await screen.findByText(EXPORT_FILE);

    const text = document.body.textContent ?? '';
    expect(text).not.toContain('/Users/MSI');
    expect(text).not.toMatch(/[A-Za-z]:\\/);
  });
});

describe('导出后刷新不重建容器（B-206）', () => {
  it('导出成功后再读一次快照，卡片容器是同一个 DOM 节点', async () => {
    await renderPage();

    const toolsCard = screen.getByRole('heading', { name: '媒体工具' }).closest('section');
    expect(cacheStatus).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));

    expect(await screen.findByText(EXPORT_FILE)).toBeInTheDocument();
    await waitFor(() => {
      expect(cacheStatus).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByRole('heading', { name: '媒体工具' }).closest('section')).toBe(toolsCard);
  });
});

describe('系统代理卡片（[09 §3.5] 的 E 组口径）', () => {
  it('是否启用 / 本次取字节的代理模式 / 重定向策略来自 MediaHealth，mode 仍取设置', async () => {
    mediaHealth.mockResolvedValue({
      ready: true,
      tools: [{ name: 'FFmpeg', version: '7.1', ready: true }],
      systemProxyEnabled: true,
      fetchProxyMode: 'system',
      fetchRedirectPolicy: 'same_registrable_domain',
    });

    await renderPage();

    expect(screen.getByText('是否启用')).toBeInTheDocument();
    expect(screen.getByText('已启用')).toBeInTheDocument();
    expect(screen.getByText('本次取字节的代理模式')).toBeInTheDocument();
    expect(screen.getByText('system')).toBeInTheDocument();
    expect(screen.getByText('本次取字节的重定向策略')).toBeInTheDocument();
    expect(screen.getByText('same_registrable_domain')).toBeInTheDocument();
    // 模式仍取 SettingsGet 的 proxyMode
    expect(screen.getByText('手动')).toBeInTheDocument();
  });

  it('后端没给这三项时写「未接入」，不编造', async () => {
    await renderPage();

    expect(screen.getByText('是否启用')).toBeInTheDocument();
    expect(screen.getByText('本次取字节的代理模式')).toBeInTheDocument();
    expect(screen.getByText('本次取字节的重定向策略')).toBeInTheDocument();
    expect(screen.getAllByText('未接入').length).toBeGreaterThanOrEqual(3);
  });

  it('不显示代理地址、PAC 地址与认证信息', async () => {
    mediaHealth.mockResolvedValue({
      ready: true,
      tools: [],
      systemProxyEnabled: true,
      fetchProxyMode: 'system',
      fetchRedirectPolicy: 'same_registrable_domain',
      proxyUrl: 'http://127.0.0.1:7890',
      pacUrl: 'http://127.0.0.1:7890/proxy.pac',
      proxyUser: 'alice',
      proxyPassword: 'secret',
    });
    settingsGet.mockResolvedValue(
      makeSettings({ proxyMode: 'manual', proxyUrl: 'http://127.0.0.1:7890' }),
    );

    await renderPage();

    const text = document.body.textContent ?? '';
    expect(text).not.toContain('127.0.0.1');
    expect(text).not.toContain('proxy.pac');
    expect(text).not.toContain('alice');
    expect(text).not.toContain('secret');
  });
});

describe('复制诊断（[09 §3.5]、[ADR-006] D6）', () => {
  async function openDialog(): Promise<HTMLElement> {
    await renderPage();
    fireEvent.click(screen.getByRole('button', { name: '复制诊断' }));
    return screen.findByRole('dialog');
  }

  function stubClipboard(writeText: (text: string) => Promise<void>) {
    const fn = vi.fn(writeText);
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: fn } });
    return fn;
  }

  function stubExecCommand(result: boolean) {
    const fn = vi.fn(() => result);
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      writable: true,
      value: fn,
    });
    return fn;
  }

  it('模态写明扩展侧诊断需在扩展弹窗内复制，并提供「复制本页摘要」', async () => {
    const dialog = await openDialog();

    const note = within(dialog).getByText(/桌面端与扩展之间没有诊断通道/);
    expect(note).toHaveTextContent(EXTENSION_COPY_NOTE);
    expect(within(dialog).getByRole('button', { name: '复制本页摘要' })).toBeInTheDocument();

    const area = within(dialog).getByRole('textbox') as HTMLTextAreaElement;
    expect(area.value).toContain('留底下载器诊断摘要');
    expect(area.value).toContain('版本：2.0.0');
    expect(area.value).not.toMatch(/https?:\/\//);
    expect(area.value).not.toContain('/Users/MSI');
  });

  it('navigator.clipboard 可用时走剪贴板路径', async () => {
    const writeText = stubClipboard(async () => {});
    const dialog = await openDialog();

    fireEvent.click(within(dialog).getByRole('button', { name: '复制本页摘要' }));

    expect(await within(dialog).findByText('已复制到剪贴板')).toBeInTheDocument();
    expect(writeText).toHaveBeenCalledTimes(1);
    const copied = writeText.mock.calls[0][0] as string;
    expect(copied).toContain('留底下载器诊断摘要');
  });

  it('剪贴板被拒时降级到 execCommand 路径', async () => {
    const writeText = stubClipboard(async () => {
      throw new Error('宿主不允许');
    });
    const exec = stubExecCommand(true);
    const dialog = await openDialog();

    fireEvent.click(within(dialog).getByRole('button', { name: '复制本页摘要' }));

    expect(await within(dialog).findByText('已复制到剪贴板')).toBeInTheDocument();
    expect(writeText).toHaveBeenCalledTimes(1);
    expect(exec).toHaveBeenCalledWith('copy');
  });

  it('剪贴板缺席时直接走 execCommand 路径', async () => {
    const exec = stubExecCommand(true);
    const dialog = await openDialog();

    fireEvent.click(within(dialog).getByRole('button', { name: '复制本页摘要' }));

    expect(await within(dialog).findByText('已复制到剪贴板')).toBeInTheDocument();
    expect(exec).toHaveBeenCalledWith('copy');
  });

  it('两条路径都失败时提示手动复制，不假装已复制', async () => {
    stubClipboard(async () => {
      throw new Error('宿主不允许');
    });
    stubExecCommand(false);
    const dialog = await openDialog();

    fireEvent.click(within(dialog).getByRole('button', { name: '复制本页摘要' }));

    expect(await within(dialog).findByText(/复制失败/)).toBeInTheDocument();
    expect(within(dialog).queryByText('已复制到剪贴板')).toBeNull();
  });

  it('Esc 关闭模态', async () => {
    await openDialog();

    fireEvent.keyDown(document, { key: 'Escape' });

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
  });
});
