/**
 * 自定义 tooltip（[09 §4.7] 的「详细说明 / tooltip」一行）。
 *
 * 规定逐条落在这里：
 *
 *  - 深底白字、宽 262px、自动换行、`position: fixed`；**禁止**用原生 `title` 承载正文说明；
 *  - 悬停与键盘 focus 都触发；自动判断显示在上方或下方并夹在视口内；箭头对准图标；
 *  - `Esc`、滚动、点击或指针离开图标时关闭；
 *  - **全局只允许存在一个气泡**：气泡挂在 `document.body` 上，用模块变量持有，
 *    在「离开锚点 / 视图切换 / 面板重绘 / 窗口失焦」时显式移除（2026-12-05 实测：
 *    用 `root.querySelector` 去删 body 上的节点是永远删不到的）。
 *
 * 气泡在 React 根之外（#root 的兄弟节点），所以它**不归 React 管**，必须自己移除。
 * 这是 [16 §4.3]「不得用 `document.createElement` / `appendChild` 操作应用区域」的
 * 明确例外：应用区域仍由 React 独占，这里只往 body 上挂一个脱离应用树的浮层。
 */
import { useEffect, useRef } from 'react';

const TOOLTIP_ID = 'liudi-tooltip';
const WIDTH = 262;
const GAP = 8;
const EDGE = 8;
/** 气泡底色：设计稿的深色气泡（[09 §4.7]「深底白字」），两套主题下都是深底。 */
const BUBBLE_BG = '#1a1d21';
const BUBBLE_INK = '#ffffff';
const BUBBLE_LINE = 'rgba(255,255,255,.14)';

/** 全局唯一的气泡与它的锚点（模块变量：[09 §4.7] 的硬要求）。 */
let bubble: HTMLDivElement | null = null;
let anchor: HTMLElement | null = null;
let offs: Array<() => void> = [];

function listen(
  target: EventTarget,
  type: string,
  handler: EventListener,
  options?: AddEventListenerOptions,
): () => void {
  target.addEventListener(type, handler, options);
  return () => {
    target.removeEventListener(type, handler, options);
  };
}

/** 移除气泡（幂等）。任何「该关了」的场合都走它。 */
export function hideTooltip(): void {
  for (const off of offs) {
    off();
  }
  offs = [];
  if (bubble !== null) {
    bubble.remove();
    bubble = null;
  }
  if (anchor !== null) {
    anchor.removeAttribute('aria-describedby');
    anchor = null;
  }
}

function place(target: HTMLElement, el: HTMLDivElement, arrow: HTMLDivElement): void {
  const rect = target.getBoundingClientRect();
  const viewW = window.innerWidth || WIDTH + EDGE * 2;
  const viewH = window.innerHeight || 0;
  const height = el.offsetHeight;
  const above = rect.top - GAP - height >= EDGE;
  const top = above ? rect.top - GAP - height : rect.bottom + GAP;
  const left = Math.min(
    Math.max(EDGE, rect.left + rect.width / 2 - WIDTH / 2),
    Math.max(EDGE, viewW - WIDTH - EDGE),
  );
  el.style.top = `${Math.max(EDGE, Math.min(top, Math.max(EDGE, viewH - height - EDGE)))}px`;
  el.style.left = `${left}px`;
  // 箭头对准图标中心，并夹在气泡宽度内。
  const center = rect.left + rect.width / 2 - left - 4;
  arrow.style.left = `${Math.min(Math.max(10, center), WIDTH - 18)}px`;
  if (above) {
    arrow.style.top = '';
    arrow.style.bottom = '-5px';
    arrow.style.borderTop = 'none';
    arrow.style.borderLeft = 'none';
    arrow.style.borderRight = `1px solid ${BUBBLE_LINE}`;
    arrow.style.borderBottom = `1px solid ${BUBBLE_LINE}`;
  } else {
    arrow.style.bottom = '';
    arrow.style.top = '-5px';
    arrow.style.borderBottom = 'none';
    arrow.style.borderRight = 'none';
    arrow.style.borderLeft = `1px solid ${BUBBLE_LINE}`;
    arrow.style.borderTop = `1px solid ${BUBBLE_LINE}`;
  }
}

/** 显示气泡；已有气泡时先移除——全局只允许一个。 */
export function showTooltip(target: HTMLElement, text: string): void {
  hideTooltip();
  const el = document.createElement('div');
  el.id = TOOLTIP_ID;
  el.setAttribute('role', 'tooltip');
  el.textContent = text;
  el.style.cssText = [
    'position:fixed',
    'z-index:60',
    `width:${WIDTH}px`,
    'box-sizing:border-box',
    `background:${BUBBLE_BG}`,
    `color:${BUBBLE_INK}`,
    `border:1px solid ${BUBBLE_LINE}`,
    'border-radius:7px',
    'padding:8px 10px',
    'font-size:12px',
    'line-height:1.55',
    'box-shadow:0 16px 48px rgba(16,24,40,.22)',
    'pointer-events:none',
    'white-space:normal',
    'word-break:break-word',
  ].join(';');
  const arrow = document.createElement('div');
  arrow.style.cssText = [
    'position:absolute',
    'width:8px',
    'height:8px',
    `background:${BUBBLE_BG}`,
    'transform:rotate(45deg)',
  ].join(';');
  el.appendChild(arrow);
  document.body.appendChild(el);
  bubble = el;
  anchor = target;
  target.setAttribute('aria-describedby', TOOLTIP_ID);
  place(target, el, arrow);
  offs = [
    listen(document, 'keydown', (event) => {
      if ((event as KeyboardEvent).key === 'Escape') {
        hideTooltip();
      }
    }),
    listen(window, 'scroll', () => hideTooltip(), { capture: true, passive: true }),
    listen(window, 'blur', () => hideTooltip()),
    listen(document, 'pointerdown', () => hideTooltip(), { capture: true }),
  ];
}

/** 当前的锚点（测试用：确认「只移自己的气泡」）。 */
export function tooltipAnchor(): HTMLElement | null {
  return anchor;
}

/**
 * ⓘ 说明图标（15px，内联 SVG、`currentColor` 描边；[09 §4.7]）。
 *
 * 本身是按钮：键盘可达（Tab 聚焦即显示说明），读屏器直接读 `aria-label`。
 * 说明文字只在气泡里，不占页面空间（[09 §4.8] 的「详细解释」）。
 */
export function InfoTip({ text, label }: { text: string; label?: string }) {
  const ref = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    const el = ref.current;
    // 视图切换 / 面板重绘 / 文案变化导致卸载或重挂时，显式移除自己打开的气泡。
    return () => {
      if (el !== null && anchor === el) {
        hideTooltip();
      }
    };
  }, [text]);

  const show = () => {
    if (ref.current !== null) {
      showTooltip(ref.current, text);
    }
  };
  const hide = () => {
    if (ref.current !== null && anchor === ref.current) {
      hideTooltip();
    }
  };

  return (
    <button
      ref={ref}
      type="button"
      aria-label={label ?? text}
      onMouseEnter={show}
      onMouseLeave={hide}
      onFocus={show}
      onBlur={hide}
      onClick={hide}
      className={[
        'inline-flex h-[15px] w-[15px] flex-none items-center justify-center rounded-full',
        'text-content-3 transition-colors duration-100 hover:text-accent',
        'focus-visible:text-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
      ].join(' ')}
    >
      <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
        <circle cx="8" cy="8" r="6.6" stroke="currentColor" strokeWidth="1.2" />
        <path d="M8 7.4v3.9" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        <circle cx="8" cy="5.1" r="0.85" fill="currentColor" />
      </svg>
    </button>
  );
}
