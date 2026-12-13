import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';

import { hideTooltip, InfoTip, showTooltip, tooltipAnchor } from './Tooltip';

/** 当前挂在页面上的气泡（全局只允许一个，[09 §4.7]）。 */
function bubbles(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>('[role="tooltip"]'));
}

afterEach(() => {
  hideTooltip();
});

describe('tooltip（[09 §4.7]）', () => {
  it('悬停显示气泡：挂在 document.body 上，不在应用树里', () => {
    const { container } = render(<InfoTip text="说明正文" />);
    const icon = screen.getByRole('button', { name: '说明正文' });

    fireEvent.mouseEnter(icon);

    expect(bubbles()).toHaveLength(1);
    const bubble = bubbles()[0];
    expect(bubble.parentElement).toBe(document.body);
    expect(container.contains(bubble)).toBe(false);
    expect(bubble).toHaveTextContent('说明正文');
    expect(icon).toHaveAttribute('aria-describedby', bubble.id);
  });

  it('深底白字、固定定位、262px 宽、不接管指针', () => {
    render(<InfoTip text="说明正文" />);

    fireEvent.mouseEnter(screen.getByRole('button', { name: '说明正文' }));

    const bubble = bubbles()[0];
    expect(bubble.style.position).toBe('fixed');
    expect(bubble.style.width).toBe('262px');
    expect(bubble.style.pointerEvents).toBe('none');
    expect(bubble.style.background).toBe('rgb(26, 29, 33)');
    expect(bubble.style.color).toBe('rgb(255, 255, 255)');
  });

  it('全局只允许一个气泡：第二个锚点出现时第一个被移除', () => {
    render(
      <>
        <InfoTip text="第一条" />
        <InfoTip text="第二条" />
      </>,
    );

    fireEvent.mouseEnter(screen.getByRole('button', { name: '第一条' }));
    fireEvent.mouseEnter(screen.getByRole('button', { name: '第二条' }));

    expect(bubbles()).toHaveLength(1);
    expect(bubbles()[0]).toHaveTextContent('第二条');
    expect(screen.getByRole('button', { name: '第一条' })).not.toHaveAttribute('aria-describedby');
    expect(tooltipAnchor()).toBe(screen.getByRole('button', { name: '第二条' }));
  });

  it('离开锚点即移除', () => {
    render(<InfoTip text="说明正文" />);
    const icon = screen.getByRole('button', { name: '说明正文' });

    fireEvent.mouseEnter(icon);
    fireEvent.mouseLeave(icon);

    expect(bubbles()).toHaveLength(0);
    expect(tooltipAnchor()).toBeNull();
    expect(icon).not.toHaveAttribute('aria-describedby');
  });

  it('离开别的锚点不会误删别人的气泡', () => {
    render(
      <>
        <InfoTip text="第一条" />
        <InfoTip text="第二条" />
      </>,
    );

    fireEvent.mouseEnter(screen.getByRole('button', { name: '第二条' }));
    fireEvent.mouseLeave(screen.getByRole('button', { name: '第一条' }));

    expect(bubbles()).toHaveLength(1);
    expect(bubbles()[0]).toHaveTextContent('第二条');
  });

  it('Esc 关闭', () => {
    render(<InfoTip text="说明正文" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '说明正文' }));

    fireEvent.keyDown(document, { key: 'Escape' });

    expect(bubbles()).toHaveLength(0);
  });

  it('滚动关闭（捕获阶段，任意后代滚动都算）', () => {
    render(<InfoTip text="说明正文" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '说明正文' }));

    fireEvent.scroll(document.body);

    expect(bubbles()).toHaveLength(0);
  });

  it('指针按下关闭', () => {
    render(<InfoTip text="说明正文" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '说明正文' }));

    fireEvent.pointerDown(document.body);

    expect(bubbles()).toHaveLength(0);
  });

  it('窗口失焦关闭', () => {
    render(<InfoTip text="说明正文" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '说明正文' }));

    fireEvent.blur(window);

    expect(bubbles()).toHaveLength(0);
  });

  it('键盘聚焦显示、失焦隐藏（B-807）', () => {
    render(<InfoTip text="说明正文" />);
    const icon = screen.getByRole('button', { name: '说明正文' });

    fireEvent.focus(icon);
    expect(bubbles()).toHaveLength(1);

    fireEvent.blur(icon);
    expect(bubbles()).toHaveLength(0);
  });

  it('点击图标关闭（避免点完还挂着一个气泡）', () => {
    render(<InfoTip text="说明正文" />);
    const icon = screen.getByRole('button', { name: '说明正文' });

    fireEvent.mouseEnter(icon);
    fireEvent.click(icon);

    expect(bubbles()).toHaveLength(0);
  });

  it('视图切换 / 面板重绘：锚点卸载时显式移除自己的气泡', () => {
    const { unmount } = render(<InfoTip text="说明正文" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '说明正文' }));
    expect(bubbles()).toHaveLength(1);

    unmount();

    expect(bubbles()).toHaveLength(0);
  });

  it('卸载的不是当前锚点时不误删别人的气泡', () => {
    const first = render(<InfoTip text="第一条" />);
    const second = render(<InfoTip text="第二条" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '第二条' }));

    first.unmount();
    expect(bubbles()).toHaveLength(1);

    second.unmount();
    expect(bubbles()).toHaveLength(0);
  });

  it('说明文案变化导致重挂时，旧气泡不留', () => {
    const { rerender } = render(<InfoTip text="旧文案" />);
    fireEvent.mouseEnter(screen.getByRole('button', { name: '旧文案' }));

    rerender(<InfoTip text="新文案" />);

    expect(bubbles()).toHaveLength(0);
  });

  it('hideTooltip 幂等，重复调用不抛错', () => {
    const el = document.createElement('button');
    document.body.appendChild(el);

    showTooltip(el, '直接调用');
    expect(bubbles()).toHaveLength(1);
    expect(tooltipAnchor()).toBe(el);

    hideTooltip();
    hideTooltip();

    expect(bubbles()).toHaveLength(0);
    expect(tooltipAnchor()).toBeNull();
    el.remove();
  });
});
