import { useVirtualizer } from '@tanstack/react-virtual';
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react';

import { candidateRowHeight } from '../lib/wechat';
import { useWechatStore } from '../stores/wechat';
import { CandidateRow } from './CandidateRow';

/** 行数**超过**它才启用虚拟滚动（[16 §4.5]，与 [07 `P-105`] 的阈值一致）。 */
export const CANDIDATE_VIRTUAL_THRESHOLD = 50;

/** 缓冲行用固定行数，禁止无限缓冲（[16 §4.5]）。 */
const OVERSCAN = 6;

/** 虚拟滚动分支里列表自己的最大高度（超过就在列表内滚动，DOM 节点数因此有上界）。 */
export const CANDIDATE_LIST_MAX_HEIGHT = 560;

/**
 * `estimateSize` 是**常量函数**（[16 §4.5]：禁止测量式），且引用稳定（[16 §5.3] M4）。
 *
 * 候选行可以展开，所以真实行高不是常量；但它由数据**确定性**算出（见
 * `lib/wechat.candidateRowHeight`），由下面的 effect 通过 `resizeItem` 告诉
 * 虚拟列表——全程不测量 DOM，滚动位置不会抖动。
 */
const estimateRowSize = () => 120;

/**
 * 候选列表容器。
 *
 * 两条渲染纪律（与 `PlanList` 同一取向）：
 *
 *  - 容器**只订阅 `order`**（[16 §4.2] R4）：单个候选更新不动 `order` 的引用，
 *    因此容器不重渲染，只有那一行重渲染（[16 §4.6]）；
 *  - 行数超过阈值时只挂可见区间的行（[16 §4.5]）：DOM 节点数有上界（[09 `PF-2`]）。
 *
 * 展开状态由列表持有：行高要由列表统一重排（展开一行会改变它下面所有行的偏移）。
 */
export function CandidateList() {
  const order = useWechatStore((state) => state.order);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [heightVersion, setHeightVersion] = useState(0);
  const scrollRef = useRef<HTMLDivElement>(null);
  // 列表按数据算出的行高；行上报的高度与它一致时不需要重排。
  const expectedRef = useRef(new Map<string, number>());

  const toggle = useCallback((id: string) => {
    setExpanded((prev) => ({ ...prev, [id]: !prev[id] }));
  }, []);

  const handleHeight = useCallback((id: string, height: number) => {
    if (expectedRef.current.get(id) === height) {
      return;
    }
    setHeightVersion((value) => value + 1);
  }, []);

  const virtual = order.length > CANDIDATE_VIRTUAL_THRESHOLD;

  // opts 对象必须稳定（[16 §5.3] M4）：只随 order 变化，不在每次渲染里新建。
  const options = useMemo(
    () => ({
      count: order.length,
      getScrollElement: () => scrollRef.current,
      estimateSize: estimateRowSize,
      overscan: OVERSCAN,
      getItemKey: (index: number) => order[index],
    }),
    [order],
  );
  const virtualizer = useVirtualizer(options);

  useLayoutEffect(() => {
    if (!virtual) {
      return;
    }
    // 刻意用 getState() 读候选真身：容器不订阅 byId（[16 §4.2] R4），行高变化由行上报触发。
    const { byId } = useWechatStore.getState();
    const next = new Map<string, number>();
    order.forEach((id, index) => {
      const candidate = byId[id];
      if (candidate === undefined) {
        return;
      }
      const height = candidateRowHeight(
        candidate.variants.length,
        candidate.title,
        expanded[id] === true,
      );
      next.set(id, height);
      // 行高变化时虚拟列表自己补偿「完全在视口上方」的行，展开不会让可见内容跳动（B-206）。
      virtualizer.resizeItem(index, height);
    });
    expectedRef.current = next;
  }, [virtual, virtualizer, order, expanded, heightVersion]);

  return (
    <div
      ref={scrollRef}
      className={virtual ? 'main-scroll overflow-y-auto' : undefined}
      style={virtual ? { maxHeight: CANDIDATE_LIST_MAX_HEIGHT } : undefined}
    >
      <ul
        className="relative"
        style={virtual ? { height: `${virtualizer.getTotalSize()}px` } : undefined}
      >
        {virtual
          ? virtualizer.getVirtualItems().map((item) => {
              const id = order[item.index];
              return (
                // key 用业务稳定 ID（[16 §4.2] R2），不用下标
                <CandidateRow
                  key={id}
                  id={id}
                  offset={item.start}
                  expanded={expanded[id] === true}
                  onToggle={toggle}
                  onHeightChange={handleHeight}
                />
              );
            })
          : order.map((id) => (
              <CandidateRow key={id} id={id} expanded={expanded[id] === true} onToggle={toggle} />
            ))}
      </ul>
    </div>
  );
}
