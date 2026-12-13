import { fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// 外壳只用到主题相关的绑定；设置页接线后还会问一次「设置接口是否可用」，
// 这里让它返回 false：本文件只验证路由，不验证设置数据（[16 §3.1] S1）。
vi.mock('../bindings', () => ({
  setTheme: vi.fn(async () => ({ ok: true, value: undefined })),
  getTheme: vi.fn(),
  hasBackend: vi.fn(() => true),
  hasSettingsBindings: vi.fn(() => false),
  // 顶栏的 Eagle pill 读真实健康快照（B-809）；这里给「没连上」，验证它不假装可用。
  appStatus: vi.fn(async () => ({
    ok: true,
    value: {
      service: 'liudi-desktop',
      version: '2.0.0',
      apiProtocol: 1,
      eagleAvailable: false,
      mediaToolsReady: true,
    },
  })),
}));

import { useThemeStore } from '../stores/theme';
import { applyTheme } from '../theme/theme';
import { AppShell } from './AppShell';

describe('应用外壳', () => {
  beforeEach(() => {
    applyTheme('light');
    useThemeStore.setState({ theme: 'light', pending: false, error: null });
  });

  // 顺序与文案来自 [09 §2.1]，任何增删都是规范变更。
  it('按 [09 §2.1] 渲染五项主导航', () => {
    render(<AppShell />);

    for (const label of ['下载任务', '视频号', '设置', '导出诊断信息']) {
      expect(screen.getByRole('button', { name: label })).toBeInTheDocument();
    }
  });

  // 设计稿把品牌放在应用顶栏（.titlebar），不是侧栏。
  it('应用顶栏含品牌与版本号（对应设计稿 .titlebar）', () => {
    render(<AppShell />);

    const banner = screen.getByRole('banner');
    expect(banner).toHaveTextContent('留底下载器');
    expect(banner).toHaveTextContent(__APP_VERSION__);
  });

  it('默认页是下载任务，并显示空列表状态', () => {
    render(<AppShell />);

    expect(screen.getByRole('heading', { name: '下载任务' })).toBeInTheDocument();
    expect(screen.getByText('还没有下载任务')).toBeInTheDocument();
  });

  it('切页只换内容，外壳不重建（[09 §2.3]、[16 §4.7]）', () => {
    render(<AppShell />);
    const navBefore = screen.getByRole('navigation', { name: '主导航' });

    fireEvent.click(screen.getByRole('button', { name: '设置' }));

    expect(screen.getByRole('heading', { name: '设置' })).toBeInTheDocument();
    expect(screen.queryByText('还没有下载任务')).not.toBeInTheDocument();
    // 同一个 DOM 节点 = 外壳没有被重建
    expect(screen.getByRole('navigation', { name: '主导航' })).toBe(navBefore);
  });

  // 反向断言：设置页不再是占位页，`PAGE_STAGE` 里也不该再留着 settings 条目。
  it('设置页渲染真实实现而非占位页（[09 §3.4]）', () => {
    render(<AppShell />);

    fireEvent.click(screen.getByRole('button', { name: '设置' }));

    expect(screen.getByRole('button', { name: '保存代理设置' })).toBeInTheDocument();
    expect(screen.queryByText('功能尚未实现。')).not.toBeInTheDocument();
    expect(screen.queryByText(/^该页面属于/)).not.toBeInTheDocument();
  });

  it('侧边栏底部的主题切换文案随主题变化，并作用于根元素（[09 §2.2]）', async () => {
    render(<AppShell />);

    fireEvent.click(screen.getByRole('button', { name: '切换到深色主题' }));

    expect(await screen.findByRole('button', { name: '切换到浅色主题' })).toBeInTheDocument();
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark');
  });

  it('顶部状态如实说明 Eagle 可用性，不假装可用（B-809）', async () => {
    render(<AppShell />);

    // 状态要等一次真实探测回来，不能首帧就断言（首帧是「正在检测」）。
    expect(await screen.findByText('Eagle 未连接 · 下载可用')).toBeInTheDocument();
    expect(screen.queryByText('Eagle 已连接')).not.toBeInTheDocument();
  });

  // 反向断言：视频号页不再是占位页（[09 §3.2]）。绑定被整体替换成只有主题相关的五个导出，
  // 所以这里只验证「渲染的是真实实现」，不验证数据。
  it('视频号页渲染真实实现而非占位页（[09 §3.2]）', () => {
    render(<AppShell />);

    fireEvent.click(screen.getByRole('button', { name: '视频号' }));

    expect(screen.getByRole('heading', { name: '视频号' })).toBeInTheDocument();
    expect(screen.getByText('捕获状态')).toBeInTheDocument();
    expect(screen.queryByText('功能尚未实现。')).not.toBeInTheDocument();
    expect(screen.queryByText(/^该页面属于/)).not.toBeInTheDocument();
  });

  it('导出诊断信息页渲染真实实现而非占位页（[09 §3.5]）', () => {
    render(<AppShell />);

    fireEvent.click(screen.getByRole('button', { name: '导出诊断信息' }));

    expect(screen.getByRole('heading', { name: '导出诊断信息' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '复制诊断' })).toBeInTheDocument();
    expect(screen.queryByText('功能尚未实现。')).not.toBeInTheDocument();
    expect(screen.queryByText(/^该页面属于/)).not.toBeInTheDocument();
  });
});
