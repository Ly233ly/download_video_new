import { useEffect, useId, useRef, useState } from 'react';
import type { KeyboardEvent } from 'react';

import { EXTENSION_COPY_NOTE } from '../lib/diagnostics';
import { Button } from './Button';

export type CopyOutcome = 'copied' | 'failed';

/**
 * 复制文本：先走 `navigator.clipboard`，失败或缺席时降级到「选中文本 +
 * `document.execCommand('copy')`」。
 *
 * ⚠ `navigator.clipboard` 在 WebView2 下的可用性**未验证**，所以降级路径不是可选项：
 * 两条路径都必须能走通。降级用的是界面里**已经渲染**的只读文本框（选中它即可），
 * 不往应用区域里手工造节点（[16 §4.3]）。
 */
export async function copyText(
  text: string,
  area: HTMLTextAreaElement | null,
): Promise<CopyOutcome> {
  const clipboard = typeof navigator === 'undefined' ? undefined : navigator.clipboard;
  if (clipboard !== undefined && typeof clipboard.writeText === 'function') {
    try {
      await clipboard.writeText(text);
      return 'copied';
    } catch {
      // 权限或宿主限制：落到降级路径。
    }
  }
  if (area === null) {
    return 'failed';
  }
  area.focus();
  area.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  return ok ? 'copied' : 'failed';
}

/**
 * 「复制诊断」说明框（[09 §3.5]：本页必须写明扩展侧诊断请用弹窗的「复制诊断」，
 * 不得伪造扩展侧数据）。
 *
 * 关闭时整块卸载：复制结果等局部状态在下次打开时自然归零，不需要在 effect 里 setState。
 */
export function CopyDialog({
  open,
  text,
  onClose,
}: {
  open: boolean;
  text: string;
  onClose(): void;
}) {
  if (!open) {
    return null;
  }
  return <CopyPanel text={text} onClose={onClose} />;
}

/** 模态本体：打开时焦点移入、Tab 留在框内、Esc 与点击遮罩关闭、关闭后焦点回到触发处。 */
function CopyPanel({ text, onClose }: { text: string; onClose(): void }) {
  const panelRef = useRef<HTMLDivElement>(null);
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const [outcome, setOutcome] = useState<'idle' | CopyOutcome>('idle');
  const titleId = useId();
  const areaId = useId();

  useEffect(() => {
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    panelRef.current?.querySelector<HTMLButtonElement>('[data-autofocus]')?.focus();
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') {
        onClose();
      }
    };
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('keydown', onKey);
      previous?.focus();
    };
  }, [onClose]);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== 'Tab') {
      return;
    }
    const focusable = panelRef.current?.querySelectorAll<HTMLElement>('button, textarea');
    if (focusable === undefined || focusable.length === 0) {
      return;
    }
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  };

  const copy = async () => {
    setOutcome(await copyText(text, areaRef.current));
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/30"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
    >
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        onKeyDown={onKeyDown}
        className="w-[440px] max-w-[calc(100vw-32px)] rounded-card border border-line bg-surface p-[17px] shadow-pop"
      >
        <h2 id={titleId} className="text-[14px] font-semibold">
          复制诊断
        </h2>
        <p className="mt-1.5 text-[12.5px] leading-[1.6] text-content-2">
          {EXTENSION_COPY_NOTE}。桌面端与扩展之间没有诊断通道，这里只提供本页已经读到的脱敏摘要。
        </p>
        <label htmlFor={areaId} className="mt-3 block text-[12px] text-content-3">
          本页摘要（不含地址、路径与凭据）
        </label>
        <textarea
          id={areaId}
          ref={areaRef}
          readOnly
          value={text}
          rows={9}
          className={[
            'mt-1 w-full resize-none rounded-ctl border border-line bg-surface-2 p-2',
            'font-mono text-[11.5px] leading-[1.55] text-content-2',
            'focus:border-accent focus:ring-[3px] focus:ring-accent-soft focus:outline-none',
          ].join(' ')}
        />
        {outcome === 'copied' && (
          <p role="status" className="mt-2 text-[12px] text-ok">
            已复制到剪贴板
          </p>
        )}
        {outcome === 'failed' && (
          <p role="status" className="mt-2 text-[12px] text-err">
            复制失败：已选中文本，请按 Ctrl+C 复制
          </p>
        )}
        <div className="mt-3 flex justify-end gap-2">
          <Button onClick={onClose}>关闭</Button>
          <Button variant="primary" data-autofocus onClick={() => void copy()}>
            复制本页摘要
          </Button>
        </div>
      </div>
    </div>
  );
}
