import { useLayoutEffect, useId, useState } from 'react';
import type { KeyboardEvent, MouseEvent } from 'react';

import {
  CANDIDATE_METRICS,
  candidateMeta,
  candidateRowHeight,
  candidateTechnical,
  canSubmit,
  isActiveCandidate,
  titleLineCount,
  variantParts,
  variantTechnical,
} from '../lib/wechat';
import { useWechatStore } from '../stores/wechat';
import { Button } from './Button';

export interface CandidateRowProps {
  id: string;
  /** 技术信息是否展开（由列表持有，行本身不存——行高要由列表统一重排）。 */
  expanded: boolean;
  /** 虚拟滚动分支的行偏移（绝对定位）。 */
  offset?: number;
  onToggle(id: string): void;
  /** 行高变了就通知列表（确定性行高，不测量 DOM）。 */
  onHeightChange?(id: string, height: number): void;
}

/** 档位行里的小徽标（[09 §4.7]：全圆角、11.5px/600、语义色 10–12% 透明底）。 */
function Tag({ tone, children }: { tone: 'mute' | 'ok'; children: string }) {
  const color = tone === 'ok' ? 'bg-ok/12 text-ok' : 'bg-track text-content-2';
  return (
    <span
      className={`flex-none rounded-pill px-1.5 text-[11px] font-semibold leading-[16px] ${color}`}
    >
      {children}
    </span>
  );
}

/**
 * 一行候选。**独立组件**（[16 §4.2] R1）：只有本行的数据变化才重渲染它，兄弟行与
 * 列表容器都不受影响（R4）。
 *
 * 渲染纪律：
 *
 *  - **不渲染封面**（B-722、[09 §3.2]）：页面里没有 `<img>`；
 *  - 只呈现 [04 §3.3.7] 的字段；地址、解密键、签名参数不在视图里，界面也无从显示；
 *  - 提交只传 `candidateId` 与 `variantId`（[09 §3.2]）；
 *  - 每一块都写死高度，行高 = 各块之和（见 `lib/wechat` 的 `CANDIDATE_METRICS`）。
 */
export function CandidateRow({
  id,
  expanded,
  offset,
  onToggle,
  onHeightChange,
}: CandidateRowProps) {
  // 订阅粒度到行：本行的记录换了引用才重渲染（[16 §4.6]）。
  const candidate = useWechatStore((state) => state.byId[id]);
  const capture = useWechatStore((state) => state.state);
  const pending = useWechatStore((state) => state.pending[id] === true);
  const rowError = useWechatStore((state) => state.rowErrors[id]);
  const rowNotice = useWechatStore((state) => state.rowNotices[id]);
  const download = useWechatStore((state) => state.download);

  const [chosen, setChosen] = useState<string | null>(null);
  const detailId = useId();

  const variants = candidate?.variants ?? [];
  // 默认选中后端顺序里的第一档：桌面默认档与页内默认档因此是同一个（[06 §4.1]）。
  const selected = variants.find((variant) => variant.id === chosen) ?? variants[0] ?? null;
  const height =
    candidate === undefined ? 0 : candidateRowHeight(variants.length, candidate.title, expanded);

  useLayoutEffect(() => {
    onHeightChange?.(id, height);
  }, [id, height, onHeightChange]);

  if (candidate === undefined) {
    // 行已被移除（order 与 byId 同步更新，这里只是防御）。
    return null;
  }

  const m = CANDIDATE_METRICS;
  const active = isActiveCandidate(capture, candidate);
  const submittable = canSubmit(capture, candidate);
  const titleLines = titleLineCount(candidate.title, expanded);
  const titleText = candidate.title === '' ? '（未提供标题）' : candidate.title;

  const onKeyDown = (event: KeyboardEvent<HTMLLIElement>) => {
    // 行内按钮自己处理 Enter / Space；只有焦点落在行本身时才切换展开（B-807）。
    if (event.target !== event.currentTarget) {
      return;
    }
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      onToggle(id);
    }
  };

  const onClick = (event: MouseEvent<HTMLLIElement>) => {
    const target = event.target as HTMLElement;
    if (target.closest('button, a, input, textarea, select, [role="button"]') !== null) {
      return;
    }
    // 正在选中文本（想复制标题）时不切换。
    if (typeof window.getSelection === 'function' && window.getSelection()?.toString() !== '') {
      return;
    }
    onToggle(id);
  };

  return (
    <li
      aria-label={candidate.title}
      data-active={active ? 'true' : 'false'}
      tabIndex={0}
      onKeyDown={onKeyDown}
      onClick={onClick}
      style={
        offset === undefined
          ? { height }
          : {
              height,
              position: 'absolute',
              top: 0,
              left: 0,
              width: '100%',
              transform: `translateY(${offset}px)`,
            }
      }
      className={[
        'flex gap-3 overflow-hidden border-b border-line border-l-[3px] pr-[17px] pl-[14px] last:border-b-0',
        'transition-colors duration-100 hover:bg-surface-2',
        'focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-accent',
        // 「当前视频」用左侧 3px 强调色条标识（[09 §4.7] 的列表行选中取向），其余保持中性。
        active ? 'border-l-accent' : 'border-l-transparent',
      ].join(' ')}
    >
      <div
        className="flex min-w-0 flex-1 flex-col"
        style={{ paddingTop: m.padY / 2, paddingBottom: m.padY / 2 }}
      >
        {/* 标题：折叠时最多 2 行截断；展开时显示完整内容（超出 6 行在块内滚动）。 */}
        <p
          style={{ height: titleLines * m.titleLine, lineHeight: `${m.titleLine}px` }}
          className={[
            'text-[13.5px] font-semibold text-content',
            expanded
              ? 'overflow-y-auto whitespace-normal'
              : titleLines === 1
                ? 'line-clamp-1'
                : 'line-clamp-2',
          ].join(' ')}
        >
          {titleText}
        </p>

        <p
          style={{ height: m.metaLine, lineHeight: `${m.metaLine}px`, marginTop: m.titleMetaGap }}
          className="flex items-center gap-1.5 truncate text-[11.5px] text-content-3"
        >
          {active && (
            <span className="flex-none rounded-pill bg-accent-soft px-2 font-semibold text-accent">
              当前视频
            </span>
          )}
          <span className="truncate">{candidateMeta(candidate)}</span>
        </p>

        {/* 档位：行内紧凑 chip；点选即选中该档（单选语义用 aria-pressed）。 */}
        <div
          role="group"
          aria-label={`${candidate.title} 的档位`}
          className="flex flex-col"
          style={{ marginTop: m.variantsGap, gap: m.variantGap }}
        >
          {variants.length === 0 ? (
            <p
              style={{ height: m.variantLine, lineHeight: `${m.variantLine}px` }}
              className="truncate text-[12px] text-content-3"
            >
              当前视频没有可用的下载质量
            </p>
          ) : (
            variants.map((variant) => {
              const parts = variantParts(variant);
              const on = selected?.id === variant.id;
              return (
                <button
                  key={variant.id}
                  type="button"
                  aria-pressed={on}
                  onClick={() => setChosen(variant.id)}
                  style={{ height: m.variantLine }}
                  className={[
                    'flex w-full items-center gap-1.5 overflow-hidden rounded-ctl border px-2 text-left text-[12px]',
                    'transition-colors duration-100',
                    'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
                    on
                      ? 'border-accent bg-accent-soft text-content'
                      : 'border-line bg-surface text-content-2 hover:bg-surface-2',
                  ].join(' ')}
                >
                  <span
                    aria-hidden
                    className={[
                      'h-[10px] w-[10px] flex-none rounded-full border',
                      on ? 'border-accent bg-accent' : 'border-content-3',
                    ].join(' ')}
                  />
                  <span className="flex-none font-semibold">
                    {parts.label === '' ? '自动质量' : parts.label}
                  </span>
                  {[parts.resolution, parts.size, parts.format]
                    .filter((part) => part !== '')
                    .map((part) => (
                      <span key={part} className="flex-none text-content-3">
                        {part}
                      </span>
                    ))}
                  {variant.encrypted && <Tag tone="mute">加密</Tag>}
                  {/* 只有后端明确声明 isOriginal 才出现「原画」（B-714、B-723、[06 §6.7]）。 */}
                  {variant.isOriginal && <Tag tone="ok">原画</Tag>}
                </button>
              );
            })
          )}
        </div>

        {/* 技术信息：只在展开时可见（[09 §3.2]：deliverySpec / bitrate / 精确字节 / 作者 ID / 时间）。 */}
        <div
          id={detailId}
          hidden={!expanded}
          className="flex flex-col border-line"
          style={{
            marginTop: m.detailGap,
            borderTopWidth: m.detailBorder,
            paddingTop: m.detailPadTop,
            gap: m.detailLineGap,
          }}
        >
          {variants.length === 0 ? (
            <p
              style={{ height: m.detailLine, lineHeight: `${m.detailLine}px` }}
              className="truncate font-mono text-[11.5px] text-content-3"
            >
              档位：无
            </p>
          ) : (
            variants.map((variant, index) => (
              <p
                key={variant.id}
                style={{ height: m.detailLine, lineHeight: `${m.detailLine}px` }}
                className="truncate font-mono text-[11.5px] text-content-3"
              >
                <span className="text-content-2">
                  {`档位 ${index + 1} · ${variantParts(variant).label || '自动质量'}`}
                </span>
                {' · '}
                {variantTechnical(variant)}
              </p>
            ))
          )}
          <p
            style={{ height: m.detailLine, lineHeight: `${m.detailLine}px` }}
            className="truncate font-mono text-[11.5px] text-content-3"
          >
            {candidateTechnical(candidate)}
          </p>
        </div>
      </div>

      {/* 操作固定在右侧：行高由数据确定，按钮位置不随内容多少漂移。 */}
      <div
        className="flex w-[108px] flex-none flex-col items-end gap-1.5"
        style={{ paddingTop: m.padY / 2, paddingBottom: m.padY / 2 }}
      >
        <Button
          variant={submittable ? 'primary' : 'plain'}
          disabled={!submittable || pending || selected === null}
          onClick={() => {
            if (selected !== null) {
              void download(id, selected.id);
            }
          }}
        >
          {pending ? '正在提交…' : '下载'}
        </Button>
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={detailId}
          onClick={() => onToggle(id)}
          className={[
            'inline-flex items-center gap-1 rounded-ctl px-1.5 py-1 text-[11.5px] text-content-3',
            'transition-colors duration-100 hover:bg-surface-2 hover:text-content',
            'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
          ].join(' ')}
        >
          <svg
            width="16"
            height="16"
            viewBox="0 0 16 16"
            fill="none"
            aria-hidden="true"
            className={expanded ? 'rotate-180 transition-transform' : 'transition-transform'}
          >
            <path
              d="M4 6.2 8 10l4-3.8"
              stroke="currentColor"
              strokeWidth="1.4"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
          {expanded ? '收起' : '展开'}
        </button>
        {rowError !== undefined && (
          <p role="status" className="max-w-full truncate text-[11px] text-err">
            {rowError}
          </p>
        )}
        {rowNotice !== undefined && (
          <p role="status" className="max-w-full truncate text-[11px] text-ok">
            {rowNotice}
          </p>
        )}
      </div>
    </li>
  );
}
