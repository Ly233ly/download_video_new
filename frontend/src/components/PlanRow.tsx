import {
  canRemove,
  eagleCaption,
  failureReason,
  progressCaption,
  progressPercent,
  routeNotice,
  rowMeta,
  showsImportEagle,
  showsProgressBar,
  statusLabel,
  statusTone,
  type StatusTone,
} from '../lib/planView';
import { usePlansStore } from '../stores/plans';
import { Button } from './Button';

/**
 * 固定行高（[16 §4.5]：`estimateSize` 必须是**常量函数**，禁止 `measureElement` 测量式）。
 *
 * 2026-12-05 按要求压到 104px（原来 200px 让单条任务孤零零地漂在卡片中间）：
 * 一行 = 标题 + 来源/路径 + 进度条 + 说明（含 Eagle 结果），操作固定在右侧。
 * 路径并进说明行并截断，不再单独占一行——固定行高下多一行就会挤掉操作。
 */
export const PLAN_ROW_HEIGHT = 104;

/** 状态徽标配色（设计稿 `.b-run` / `.b-ok` / `.b-err` / `.b-wait` / `.b-mute`）。 */
const TONE_CLASS: Record<StatusTone, string> = {
  run: 'bg-accent-soft text-accent',
  ok: 'bg-ok/12 text-ok',
  err: 'bg-err/10 text-err',
  wait: 'bg-warn/12 text-warn',
  mute: 'bg-track text-content-2',
};

/**
 * 一行下载计划。**独立组件**（[16 §4.2] R1）：只有本行的状态变化才重渲染它，
 * 兄弟行与列表容器都不受影响（R4）。
 *
 * `offset` 只有虚拟滚动分支才传（绝对定位的行内偏移）。
 */
export function PlanRow({ id, offset }: { id: string; offset?: number }) {
  // 订阅粒度到行：本行的记录换了引用才重渲染（[16 §4.6]）。
  const plan = usePlansStore((state) => state.byId[id]);
  const rowError = usePlansStore((state) => state.rowErrors[id]);
  const pending = usePlansStore((state) => state.pending[id]);
  // store 的 action 是稳定引用，直接取来用（[16 §4.2] R3）。
  const stop = usePlansStore((state) => state.stop);
  const retry = usePlansStore((state) => state.retry);
  const openFolder = usePlansStore((state) => state.openFolder);
  const importEagle = usePlansStore((state) => state.importEagle);
  const askRemove = usePlansStore((state) => state.askRemove);

  if (!plan) {
    // 行已被删除（order 与 byId 同步更新，这里只是防御）。
    return null;
  }

  const percent = progressPercent(plan);
  // 改道提示并进状态说明行：行高是固定常量（[16 §4.5]），加行会把操作挤出可视区。
  // 完整的实际路径要等阶段 6 的详情展开（B-316 在此之前由这一行承接可见性）。
  const caption = [progressCaption(plan), routeNotice(plan)]
    .filter((part) => part !== '')
    .join(' · ');
  const reason = failureReason(plan);
  const done = plan.status === 'completed';
  const eagleNote = eagleCaption(plan);

  return (
    <li
      aria-label={plan.outputName}
      style={
        offset === undefined
          ? { height: PLAN_ROW_HEIGHT }
          : {
              height: PLAN_ROW_HEIGHT,
              position: 'absolute',
              top: 0,
              left: 0,
              width: '100%',
              transform: `translateY(${offset}px)`,
            }
      }
      // 设计稿 .row：内边距 15px 17px、行间 1px 描边、hover 次级表面（不用反白）。
      // 2026-12-05 压成紧凑行（[16 §4.5] 固定行高）：内容左侧生长，操作固定在右侧，
      // 单条任务也不会漂在卡片中间。
      className="flex items-center gap-3 border-b border-line px-[17px] py-[11px] transition-colors duration-100 hover:bg-surface-2"
    >
      {/* 设计稿 .thumb（64×40、圆角 6）：本阶段没有预览图（[04 §7] 的 I7），
          只放占位。设计稿的微渐变取值未登记在 [09 §4.4] 的 token 里，
          这里只用既有 token 的底色 + 1px 描边，不新造颜色。 */}
      <span
        aria-hidden
        className="h-10 w-16 flex-none rounded-[6px] border border-line bg-surface-2"
      />

      <div className="flex min-w-0 flex-1 flex-col">
        <p className="truncate text-[13.5px] font-semibold leading-[1.35]">{plan.outputName}</p>
        <p className="mt-[1px] truncate text-[11.5px] leading-[1.4] text-content-3">
          {rowMeta(plan)}
        </p>

        {showsProgressBar(plan.status) && (
          <div
            role="progressbar"
            aria-label={`${plan.outputName} 的下载进度`}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={percent}
            // 设计稿 .bar：高 6、全圆角、轨道色底
            className="mt-[5px] mb-[3px] h-[5px] overflow-hidden rounded-pill bg-track"
          >
            <span
              className={`block h-full rounded-pill transition-[width] duration-300 ${done ? 'bg-ok' : 'bg-accent'}`}
              style={{ width: `${percent}%` }}
            />
          </div>
        )}

        {/* 状态说明行。操作失败的原因**并入这一行**（而不是另起一行）：
            行高是固定常量（[16 §4.5]），多一行就会把下面的操作挤出可视区。
            这一行**不是** live region——进度每 200 ms 更新一次，做成 live region
            会把读屏器刷屏；只有失败信息那个 span 带 role="status"。 */}
        {(caption !== '' || rowError) && (
          <p className="truncate text-[11.5px] leading-[1.4] text-content-3">
            {caption}
            {caption !== '' && rowError ? ' · ' : ''}
            {rowError && (
              <span className="text-err" role="status">
                {rowError}
              </span>
            )}
          </p>
        )}

        {reason !== null && (
          <p className="mt-[1px] truncate text-[11.5px] leading-[1.4] text-content-3">{reason}</p>
        )}

        {/* A2：Eagle 导入结果也并进固定行高里，不新增行。 */}
        {eagleNote !== '' && (
          <p
            className="mt-[1px] truncate text-[11.5px] leading-[1.4] text-content-3"
            data-eagle-import
          >
            {eagleNote}
          </p>
        )}

        {/* B-309：`completed` 必须显示最终路径（等宽、单行截断，不另起卡片）。 */}
        {done && plan.finalPath && (
          <p className="mt-[1px] truncate font-mono text-[11px] leading-[1.4] text-content-3">
            {plan.finalPath}
          </p>
        )}
      </div>

      {/* 操作固定在右侧：行高固定，内容多少都不改变按钮位置（[16 §4.5]）。
          可用性一律用后端派生字段（canStop/canRetry/canOpen，[02 B-313]）：
          重试还取决于错误码是否可重试、地址能否重建，前端无从判断，也不得猜。
          缺字段时按钮不显示——这是"只投影真实状态"的必然结果。 */}
      <div className="flex flex-none flex-wrap items-center justify-end gap-[6px]">
          {/* 可用性一律用后端派生字段（canStop/canRetry/canOpen，[02 B-313]）：
              重试还取决于错误码是否可重试、地址能否重建，前端无从判断，也不得猜。
              缺字段时按钮不显示——这是"只投影真实状态"的必然结果。 */}
          {plan.canStop && (
            <Button variant="danger" disabled={pending} onClick={() => void stop(id)}>
              停止
            </Button>
          )}
          {plan.canRetry && (
            <Button variant="primary" disabled={pending} onClick={() => void retry(id)}>
              重试
            </Button>
          )}
          {plan.canOpen && (
            <Button disabled={pending} onClick={() => void openFolder(id)}>
              打开所在文件夹
            </Button>
          )}
          {showsImportEagle(plan) && (
            <Button
              // B-211：Eagle 不可用时禁用并说明文件会保留（由 canImport 给出）。
              disabled={pending || !plan.canImport}
              onClick={() => void importEagle(id)}
            >
              补导到 Eagle
            </Button>
          )}
          {canRemove(plan.status) && (
            <Button variant="danger" disabled={pending} onClick={() => askRemove(id)}>
              删除记录
            </Button>
          )}
        <span
          className={`flex-none rounded-pill px-2 py-[2px] text-[11.5px] font-semibold ${TONE_CLASS[statusTone(plan.status)]}`}
        >
          {statusLabel(plan.status)}
        </span>
      </div>
    </li>
  );
}
