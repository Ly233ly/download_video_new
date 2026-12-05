/**
 * 应用顶栏——对应设计稿 `design/mockup.html` 的 `.titlebar`。
 *
 * 2026-12-05（用户要求，参考 FlClash）：窗口改为无边框（`Frameless: true`），
 * 系统标题栏不再提供窗口控制键——由本组件自绘：置顶 / 最小化 / 最大化 / 关闭。
 * 整条顶栏是拖拽区（`--wails-draggable: drag`），按钮区必须 `no-drag`，否则点击会被拖拽吃掉；
 * 双击拖拽区切换最大化（与 Windows 标题栏一致）。
 *
 * 结构照设计稿：logo · 品牌 · 版本号 · 撑开 · 连接状态 pill · 窗口控制键。
 * B-809 要求顶部状态说明 Eagle 可用性。2026-12-05 起读 `AppStatus.eagleAvailable` 的真实探测结果
 * （此前写死"未连接"，Eagle 开着也显示未连接——用户实测报的 bug），三态：检测中/已连接/未连接。
 */
import { useEffect, useState } from 'react';

import { useHealthStore } from '../stores/health';
import appLogo from '../assets/app-logo.png';

type WindowRuntime = {
  WindowMinimise?: () => void;
  WindowToggleMaximise?: () => void;
  // 注意：当前 Wails 版本的 `window.runtime` **没有** WindowClose（runtime.d.ts
  // 只导出 WindowHide/WindowMinimise/WindowToggleMaximise 等）。早期版本这里调用
  // 一个不存在的 WindowClose，可选链静默失败，导致关闭键"点了没反应"（2026-12-05
  // 用户实测）。按 B-813 的语义，关闭 = 隐藏到托盘，因此这里以 WindowHide 为主。
  WindowHide?: () => void;
  WindowClose?: () => void;
  WindowIsMaximised?: () => boolean;
  WindowSetAlwaysOnTop?: (value: boolean) => void;
};

function runtime(): WindowRuntime | null {
  const w = window as unknown as { runtime?: WindowRuntime };
  return w.runtime ?? null;
}

/** 窗口控制键（FlClash 同款：细线图标、右侧排布、hover 才出底色）。 */
export function WindowControls() {
  const [pinned, setPinned] = useState(false);
  const [maximised, setMaximised] = useState(false);

  useEffect(() => {
    const r = runtime();
    if (r?.WindowIsMaximised !== undefined) {
      setMaximised(r.WindowIsMaximised());
    }
  }, []);

  const minimise = () => {
    runtime()?.WindowMinimise?.();
  };
  const toggleMax = () => {
    const r = runtime();
    if (r?.WindowToggleMaximise === undefined) {
      return;
    }
    r.WindowToggleMaximise();
    // 最大化状态由窗口异步更新，下一帧再读一次（读不到就按取反兜底）。
    window.setTimeout(() => {
      const now = r.WindowIsMaximised?.();
      setMaximised(now === undefined ? (value) => !value : now);
    }, 32);
    setMaximised((value) => !value);
  };
  const close = () => {
    // 关闭 = 隐藏到托盘（B-813）：优先 WindowHide；只有它缺失时才退回 WindowClose。
    const r = runtime();
    if (r?.WindowHide !== undefined) {
      r.WindowHide();
      return;
    }
    r?.WindowClose?.();
  };
  const togglePin = () => {
    const next = !pinned;
    setPinned(next);
    runtime()?.WindowSetAlwaysOnTop?.(next);
  };

  return (
    <div
      className="flex flex-none items-center gap-0.5"
      style={{ ['--wails-draggable' as string]: 'no-drag' }}
    >
      <button
        type="button"
        aria-label={pinned ? '取消置顶' : '窗口置顶'}
        aria-pressed={pinned}
        title={pinned ? '取消置顶' : '窗口置顶'}
        onClick={togglePin}
        className="grid h-7 w-8 place-items-center rounded-[6px] text-content-3 transition-colors hover:bg-surface-2 hover:text-content"
      >
        <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden>
          <path
            d="M9.6 1.8 14.2 6.4l-1.7.5-2.4 2.4.2 2.6-1.2 1.2-2.6-2.6-2.9 2.9-.9-.9 2.9-2.9L3.3 6.9l1.2-1.2 2.6.2L9.5 3.5l.1-1.7Z"
            fill="currentColor"
            opacity={pinned ? '0.95' : '0.55'}
          />
        </svg>
      </button>
      <button
        type="button"
        aria-label="最小化"
        title="最小化"
        onClick={minimise}
        className="grid h-7 w-8 place-items-center rounded-[6px] text-content-3 transition-colors hover:bg-surface-2 hover:text-content"
      >
        <svg width="12" height="12" viewBox="0 0 12 12" aria-hidden>
          <path d="M2 6h8" stroke="currentColor" strokeWidth="1.2" />
        </svg>
      </button>
      <button
        type="button"
        aria-label={maximised ? '还原' : '最大化'}
        title={maximised ? '还原' : '最大化'}
        onClick={toggleMax}
        className="grid h-7 w-8 place-items-center rounded-[6px] text-content-3 transition-colors hover:bg-surface-2 hover:text-content"
      >
        {maximised ? (
          <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden>
            <rect x="2.2" y="3.4" width="6.2" height="6.2" stroke="currentColor" strokeWidth="1.1" />
            <path d="M4.2 3.4V2.2h5.6v5.6H8.6" stroke="currentColor" strokeWidth="1.1" />
          </svg>
        ) : (
          <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden>
            <rect x="2.4" y="2.4" width="7.2" height="7.2" stroke="currentColor" strokeWidth="1.1" />
          </svg>
        )}
      </button>
      <button
        type="button"
        aria-label="关闭"
        title="关闭"
        onClick={close}
        className="grid h-7 w-8 place-items-center rounded-[6px] text-content-3 transition-colors hover:bg-danger-soft hover:text-danger"
      >
        <svg width="12" height="12" viewBox="0 0 12 12" aria-hidden>
          <path d="M2.8 2.8l6.4 6.4M9.2 2.8l-6.4 6.4" stroke="currentColor" strokeWidth="1.2" />
        </svg>
      </button>
    </div>
  );
}

/** 顶栏的 Eagle 状态 pill：读真实健康快照，点一下重新探测。 */
function EagleStatusPill() {
  const eagle = useHealthStore((state) => state.eagle);
  const loading = useHealthStore((state) => state.loading);
  const refresh = useHealthStore((state) => state.refresh);

  useEffect(() => {
    void refresh();
    const onFocus = () => void refresh();
    const onVisible = () => {
      if (document.visibilityState === 'visible') void refresh();
    };
    window.addEventListener('focus', onFocus);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      window.removeEventListener('focus', onFocus);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [refresh]);

  const tone =
    eagle === 'connected'
      ? { dot: 'bg-ok', text: 'Eagle 已连接' }
      : eagle === 'disconnected'
        ? { dot: 'bg-warn', text: 'Eagle 未连接 · 下载可用' }
        : { dot: 'bg-content-3', text: loading ? '正在检测 Eagle…' : 'Eagle 状态未知' };

  return (
    <button
      type="button"
      onClick={() => void refresh()}
      title={eagle === 'connected' ? 'Eagle 已连接，点击重新检测' : '点击重新检测 Eagle 连接'}
      // 顶栏整条是拖拽区（B-809 之外还要能点），按钮必须退出拖拽，否则点击被吃掉。
      style={{ ['--wails-draggable' as string]: 'no-drag' }}
      className="inline-flex items-center gap-1.5 rounded-pill border border-line bg-surface px-2.5 py-1 text-[12px] text-content-2 shadow-[0_1px_2px_rgba(16,24,40,.04)] hover:bg-surface-2"
    >
      <span className={`h-[7px] w-[7px] flex-none rounded-full ${tone.dot}`} aria-hidden />
      {tone.text}
    </button>
  );
}

export function TopBar() {
  const onDoubleClick = () => {
    runtime()?.WindowToggleMaximise?.();
  };

  return (
    <header
      className="flex h-12 flex-none items-center gap-2.5 border-b border-line px-4 select-none"
      style={{
        backgroundImage: 'var(--liudi-titlebar-bg)',
        ['--wails-draggable' as string]: 'drag',
      }}
      onDoubleClick={onDoubleClick}
    >
      {/* 应用图标（2026-12-05 换成用户提供的蓝色下箭头，与 exe/任务栏同一张图）。 */}
      <img
        src={appLogo}
        alt=""
        aria-hidden
        className="h-5 w-5 flex-none rounded-[6px] shadow-[0_2px_6px_rgba(47,109,246,.32)]"
      />
      <span className="font-[650] tracking-[0.2px]">留底下载器</span>
      <span className="text-[12px] text-content-3">{__APP_VERSION__}</span>

      <span className="flex-1" />

      <EagleStatusPill />

      <WindowControls />
    </header>
  );
}
