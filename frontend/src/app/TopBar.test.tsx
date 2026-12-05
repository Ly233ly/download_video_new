import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { WindowControls } from './TopBar';

/**
 * 窗口控制键的回归测试。
 *
 * 背景（2026-12-05 用户实测）：关闭键调用的 `window.runtime.WindowClose` 在当前
 * Wails 版本里根本不存在，可选链静默失败 → "点了没反应"。这里锁定两点：
 * 1. 关闭键必须走 `WindowHide`（B-813：关闭 = 隐藏到托盘）；
 * 2. 最小化键走 `WindowMinimise`。
 */
interface FakeWindow {
  runtime?: Record<string, unknown>;
}

const globals = globalThis as unknown as FakeWindow;

function installRuntime(overrides: Record<string, unknown> = {}): {
  hide: ReturnType<typeof vi.fn>;
  minimise: ReturnType<typeof vi.fn>;
  close: ReturnType<typeof vi.fn>;
} {
  const hide = vi.fn();
  const minimise = vi.fn();
  const close = vi.fn();
  globals.runtime = {
    WindowHide: hide,
    WindowMinimise: minimise,
    WindowClose: close,
    WindowIsMaximised: () => false,
    WindowToggleMaximise: vi.fn(),
    WindowSetAlwaysOnTop: vi.fn(),
    ...overrides,
  };
  return { hide, minimise, close };
}

afterEach(() => {
  delete globals.runtime;
});

describe('WindowControls', () => {
  it('点击关闭键调用 WindowHide，而不是不存在的 WindowClose', async () => {
    const { hide, close } = installRuntime();
    render(<WindowControls />);

    fireEvent.click(screen.getByRole('button', { name: '关闭' }));

    expect(hide).toHaveBeenCalledTimes(1);
    expect(close).not.toHaveBeenCalled();
  });

  it('WindowHide 缺席时退回 WindowClose，保证老运行时也能关', async () => {
    const { close } = installRuntime({ WindowHide: undefined });
    render(<WindowControls />);

    fireEvent.click(screen.getByRole('button', { name: '关闭' }));

    expect(close).toHaveBeenCalledTimes(1);
  });

  it('点击最小化键调用 WindowMinimise', async () => {
    const { minimise } = installRuntime();
    render(<WindowControls />);

    fireEvent.click(screen.getByRole('button', { name: '最小化' }));

    expect(minimise).toHaveBeenCalledTimes(1);
  });
});
