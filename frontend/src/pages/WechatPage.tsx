import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';

import type { CaptureState } from '../bindings';
import { Button } from '../components/Button';
import { CandidateList } from '../components/CandidateList';
import { NoticeBar } from '../components/NoticeBar';
import { PageHeading } from '../components/PageHeading';
import { InfoTip } from '../components/Tooltip';
import {
  bindingKind,
  captureHint,
  CERT_CONFIRM_TEXT,
  candidateEmpty,
  certText,
  CONFLICT_TEXT,
  fingerprintText,
  localTime,
  mainAction,
  OBSERVATION_TIP,
  phaseLabel,
  phaseTone,
  PROXY_STAT_FIELDS,
  proxyStatus,
  SCRIPT_UPGRADE_NOTICE,
  tailOf,
  UNCONFIRMED_STEPS,
  UNCONFIRMED_TITLE,
  type CaptureTone,
  type ProxyTone,
} from '../lib/wechat';
import { useWechatStore, type WechatState } from '../stores/wechat';

/** 状态徽标配色（设计稿 `.b-run` / `.b-wait` / `.b-err` / `.b-mute`）。 */
const TONE_CLASS: Record<CaptureTone, string> = {
  run: 'bg-accent-soft text-accent',
  wait: 'bg-warn/12 text-warn',
  err: 'bg-err/10 text-err',
  mute: 'bg-track text-content-2',
};

/** 系统代理状态点（[09 §3.2] 三态：成功色 / 危险色 / 中性；不新增 token）。 */
const PROXY_DOT: Record<ProxyTone, string> = {
  ok: 'bg-ok',
  err: 'bg-err',
  mute: 'bg-content-3',
};

/** 「已绑定但候选列表里还没有对应条目」：只读状态，不订阅整张表。 */
function selectActiveMissing(state: WechatState): boolean {
  const capture = state.state;
  if (capture === null || bindingKind(capture) !== 'bound') {
    return false;
  }
  return !state.order.some((id) => state.byId[id]?.objectId === capture.activeObjectId);
}

/**
 * 视频号页（[09 §3.2]，页面键 `wechat`）。
 *
 * 自上而下六块，每块一张卡、一件事：**状态与主操作 → 证书 → 代理诊断 → 候选 → 提示 → 错误**。
 * 状态全部来自 `stores/wechat`——它订阅 [04 §4.1] 的两个事件，**不轮询**
 * （[09 `PF-1`]）；本页只做投影，不自行拼装字段名。
 *
 * 红线落在哪里：
 *
 *  - **不显示媒体地址、签名参数、`decode_key`、`encfilekey`、封面**（B-722、[03 §6]）：
 *    视图里没有这些字段，界面也无从显示；候选区没有 `<img>`；
 *  - **只有当前视频可提交**（[06 §5]、[11 T-UI-13]）：`activeObjectId` 为空或证据冲突时
 *    全部候选的「下载」禁用，并给出处置文案；
 *  - **画质标签如实**（B-714、B-723）：`isOriginal=false` 的档位不出现「原画」字样；
 *  - **本页没有任何开关型设置项**（[11 T-UI-14]：`role="switch"` 与 `input[type=checkbox]` 节点数为 0）。
 */
export function WechatPage() {
  const status = useWechatStore((state) => state.status);
  const missingBindings = useWechatStore((state) => state.missingBindings);
  const capture = useWechatStore((state) => state.state);
  const stateError = useWechatStore((state) => state.stateError);
  const cert = useWechatStore((state) => state.cert);
  const certError = useWechatStore((state) => state.certError);
  const candidatesError = useWechatStore((state) => state.candidatesError);
  const candidateRows = useWechatStore((state) => state.order.length);
  const activeMissing = useWechatStore(selectActiveMissing);
  const busy = useWechatStore((state) => state.busy);
  const actionError = useWechatStore((state) => state.actionError);
  const actionErrorCode = useWechatStore((state) => state.actionErrorCode);
  const start = useWechatStore((state) => state.start);
  const detach = useWechatStore((state) => state.detach);
  const startCapture = useWechatStore((state) => state.startCapture);
  const stopCapture = useWechatStore((state) => state.stopCapture);
  const reacquire = useWechatStore((state) => state.reacquire);
  const installCert = useWechatStore((state) => state.installCert);

  // 启动对齐 + 事件订阅；卸载时取消（[04 §4.4]、[16 §4.1] `P-109`）。这里没有任何定时器。
  useEffect(() => {
    start();
    return () => {
      detach();
    };
  }, [start, detach]);

  const phase = capture?.phase ?? null;
  const action = mainAction(phase);
  const kind = bindingKind(capture);
  // 停止态下候选上下文已被后端清空：不渲染任何候选行（[11 T-UI-11]）。
  const showRows = capture !== null && phase !== 'stopped' && candidateRows > 0;
  const unknown = status === 'loading' ? '读取中…' : '未接入';
  // 证书是否已安装：优先证书接口，接口读不到时用状态里的摘要（两者同源）。
  const installed = cert?.installed ?? capture?.certInstalled ?? null;
  const notice = capture?.browserModeNotice ?? null;
  // 系统代理现场三态 + 次按钮出现条件（[09 §3.2]：只在 proxyLost 时出现，B-724）。
  const proxy = proxyStatus(capture);
  const proxyLost = capture?.proxyLost === true;
  // 后端文案逐字显示；为 null 时不渲染节点（[09 §3.2]）。
  const proxyNotice = capture?.proxyNotice ?? null;
  const hint = captureHint(capture);
  const lastErrorCode = capture?.lastErrorCode ?? null;
  const lastErrorMessage = capture?.lastErrorMessage ?? null;

  return (
    <div className="flex flex-col">
      <PageHeading title="视频号" sub="捕获默认关闭，只能由你明确启动" />

      {missingBindings && (
        <NoticeBar tone="error">
          桌面端未连接：视频号捕获接口尚不可用，下面的内容都是占位，捕获不会被启动。
        </NoticeBar>
      )}
      {!missingBindings && stateError !== null && (
        <NoticeBar tone="error">捕获状态未能读取：{stateError}</NoticeBar>
      )}

      {/* ===== ① 状态与主操作（[09 §3.2] 状态区：CaptureState 全部字段）===== */}
      <Card>
        <div className="flex flex-wrap items-center gap-3 px-[17px] py-[14px]">
          <h2 className="text-[14px] font-semibold">捕获状态</h2>
          <span
            className={`rounded-pill px-2 py-[2px] text-[11.5px] font-semibold ${TONE_CLASS[phaseTone(phase)]}`}
          >
            {phaseLabel(phase)}
          </span>
          <span className="flex-1" />
          {/* 主操作与「重新接管流量」是同一组按钮（[09 §3.2]、[11 T-UI-15]）。 */}
          <div role="group" aria-label="捕获操作" className="flex flex-wrap items-center gap-2">
            <Button
              variant={action.action === 'start' ? 'primary' : 'plain'}
              disabled={action.action === 'none' || busy || missingBindings}
              onClick={() => {
                void (action.action === 'start' ? startCapture() : stopCapture());
              }}
            >
              {action.label}
            </Button>
            {proxyLost && (
              <Button
                variant="plain"
                disabled={busy || missingBindings}
                onClick={() => {
                  void reacquire();
                }}
              >
                重新接管流量
              </Button>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-start gap-[8px] border-t border-line px-[17px] py-[13px]">
          <Chip label="候选" value={capture === null ? unknown : String(capture.candidateCount)} />
          <Chip
            label="观察"
            value={capture === null ? unknown : String(capture.observationCount)}
            tip={OBSERVATION_TIP}
          />
          <BoundChip capture={capture} unknown={unknown} />
        </div>

        <div className="flex flex-wrap items-center gap-x-5 gap-y-1 border-t border-line px-[17px] py-[12px] text-[12px] text-content-2">
          <span>
            证书：
            <span className="font-semibold text-content">
              {capture === null ? unknown : certText(capture.certInstalled)}
            </span>
          </span>
          <span>
            指纹：
            <span className="font-mono text-content">
              {capture === null ? unknown : fingerprintText(capture.certFingerprint)}
            </span>
          </span>
          <span className="flex items-center gap-1.5">
            系统代理：
            <span
              aria-hidden="true"
              className={`h-1.5 w-1.5 flex-none rounded-pill ${PROXY_DOT[proxy.tone]}`}
            />
            <span className={`font-semibold ${proxy.tone === 'err' ? 'text-err' : 'text-content'}`}>
              {capture === null ? unknown : proxy.label}
            </span>
          </span>
        </div>

        {proxyNotice !== null && (
          <p className="border-t border-line px-[17px] py-[11px] text-[12px] leading-[1.6] text-content-2">
            {proxyNotice}
          </p>
        )}
        {hint !== null && (
          <p className="border-t border-line px-[17px] py-[11px] text-[12px] leading-[1.6] text-content-2">
            {hint}
          </p>
        )}
      </Card>

      {/* ===== ② 证书（[09 §3.2] 证书区：CertStatus + 安装入口）===== */}
      <Card>
        <div className="flex flex-wrap items-center gap-3 px-[17px] py-[14px]">
          <h2 className="text-[14px] font-semibold">根证书</h2>
          <span
            className={[
              'rounded-pill px-2 py-[2px] text-[11.5px] font-semibold',
              installed === true
                ? 'bg-ok/12 text-ok'
                : installed === false
                  ? 'bg-warn/12 text-warn'
                  : 'bg-track text-content-2',
            ].join(' ')}
          >
            {installed === null ? unknown : installed ? '已安装' : '未安装'}
          </span>
          <span className="flex-1" />
          {installed === false && (
            <Button
              variant="primary"
              disabled={busy || missingBindings}
              onClick={() => {
                void installCert();
              }}
            >
              安装证书
            </Button>
          )}
        </div>

        <dl className="grid grid-cols-1 gap-x-4 gap-y-2 border-t border-line px-[17px] py-[12px] text-[12px] sm:grid-cols-3">
          <div className="min-w-0">
            <dt className="text-content-3">指纹</dt>
            <dd className="truncate font-mono text-content">
              {cert !== null
                ? fingerprintText(cert.fingerprint)
                : capture !== null
                  ? fingerprintText(capture.certFingerprint)
                  : unknown}
            </dd>
          </div>
          <div className="min-w-0">
            <dt className="text-content-3">主体</dt>
            <dd className="truncate text-content">
              {cert === null ? unknown : cert.subject || '未提供'}
            </dd>
          </div>
          <div className="min-w-0">
            <dt className="text-content-3">到期</dt>
            <dd className="truncate text-content">
              {cert === null
                ? unknown
                : cert.notAfter === null
                  ? '未提供'
                  : localTime(cert.notAfter)}
            </dd>
          </div>
        </dl>

        <p className="border-t border-line px-[17px] py-[11px] text-[12px] leading-[1.6] text-content-3">
          {installed === false
            ? CERT_CONFIRM_TEXT
            : installed === true
              ? '已安装且指纹匹配，捕获时直接复用。'
              : '未接入：桌面端尚未提供证书状态接口。'}
        </p>
        {certError !== null && (
          <p
            role="status"
            className="border-t border-line px-[17px] py-[11px] text-[12px] text-err"
          >
            证书状态读取失败：{certError}
          </p>
        )}
      </Card>

      {/* ===== ③ 代理诊断（[09 §3.2]：proxyStats 十项计数，只读，不加任何交互）===== */}
      <Card label="代理诊断">
        <div className="flex flex-wrap items-center gap-2 px-[17px] py-[14px]">
          <h2 className="text-[14px] font-semibold">代理诊断</h2>
          <span className="text-[12px] text-content-3">只读</span>
        </div>
        <dl className="grid grid-cols-1 gap-x-4 gap-y-2 border-t border-line px-[17px] py-[12px] text-[12px] sm:grid-cols-5">
          {PROXY_STAT_FIELDS.map((field) => (
            <div key={field.key} className="min-w-0">
              <dt className="text-content-3">{field.label}</dt>
              <dd className="truncate font-mono text-content">
                {capture === null ? unknown : String(capture.proxyStats[field.key])}
              </dd>
            </div>
          ))}
        </dl>
      </Card>

      {/* ===== ④ 候选（[09 §3.2] 候选列表）===== */}
      <Card>
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-[17px] py-[12px]">
          <h2 className="text-[14px] font-semibold">候选</h2>
          <span className="rounded-pill bg-track px-2 text-[11.5px] font-semibold leading-[18px] text-content-2">
            {capture === null ? unknown : capture.candidateCount}
          </span>
          <span className="flex-1" />
          {candidatesError !== null && (
            <span role="status" className="text-[12px] text-err">
              候选列表未能读取：{candidatesError}
            </span>
          )}
        </div>

        {showRows && kind !== 'bound' && <Unconfirmed conflict={kind === 'conflict'} />}
        {showRows && kind === 'bound' && activeMissing && (
          <p className="border-b border-line bg-surface-2 px-[17px] py-[12px] text-[12.5px] leading-[1.6] text-content-2">
            已绑定当前视频，但候选列表里还没有对应条目；它到达后会自动出现。
          </p>
        )}

        {showRows ? (
          <CandidateList />
        ) : (
          <CandidateEmptyState
            phase={phase}
            disabled={busy || missingBindings}
            onStart={() => {
              void startCapture();
            }}
          />
        )}
      </Card>

      {/* ===== ⑤ 提示（两条：[06 §4.2] 常驻 + browserModeNotice 非空即渲染）===== */}
      <NoticeBar>{SCRIPT_UPGRADE_NOTICE}</NoticeBar>
      {notice !== null && notice !== '' && <NoticeBar>{notice}</NoticeBar>}

      {/* ===== ⑥ 错误（等宽错误码 + 文案，危险色左条；无错误时不渲染）===== */}
      {(lastErrorCode !== null || lastErrorMessage !== null || actionError !== null) && (
        <NoticeBar tone="error">
          <div className="flex flex-col gap-1">
            {lastErrorCode !== null && (
              <span className="font-mono text-[12px]">{lastErrorCode}</span>
            )}
            {lastErrorMessage !== null && <span>{lastErrorMessage}</span>}
            {actionError !== null && (
              <span>
                {actionErrorCode !== null && (
                  <span className="font-mono text-[12px]">{actionErrorCode} · </span>
                )}
                最近一次操作失败：{actionError}
              </span>
            )}
          </div>
        </NoticeBar>
      )}
    </div>
  );
}

/** 卡片——设计稿 `.card`（主表面 + 1px 描边 + 圆角 12 + 极轻阴影）。 */
function Card({ children, label }: { children: ReactNode; label?: string }) {
  return (
    <section
      aria-label={label}
      className="mb-[14px] rounded-card border border-line bg-surface shadow-card"
    >
      {children}
    </section>
  );
}

/** 紧凑 chip：标签 + 值（+ 可选 ⓘ 说明）。 */
function Chip({ label, value, tip }: { label: string; value: string; tip?: string }) {
  return (
    <span className="inline-flex items-center gap-1.5 rounded-pill border border-line bg-surface-2 px-2.5 py-1 text-[12px]">
      <span className="text-content-3">{label}</span>
      <span className="font-semibold text-content">{value}</span>
      {tip !== undefined && <InfoTip text={tip} label={`${label}：${tip}`} />}
    </span>
  );
}

/**
 * 当前绑定 chip（[09 §3.2]：`activeObjectId` 不显示原值，只露尾 6 位；`activeTitle`
 * 安全截断、可展开完整；未绑定时不显示占位「—」）。
 */
function BoundChip({ capture, unknown }: { capture: CaptureState | null; unknown: string }) {
  const [open, setOpen] = useState(false);
  if (capture === null) {
    return <Chip label="当前绑定" value={unknown} />;
  }
  const kind = bindingKind(capture);
  if (kind !== 'bound') {
    return <Chip label="当前绑定" value={kind === 'conflict' ? '已拒绝绑定' : '未绑定'} />;
  }
  const title = capture.activeTitle ?? '';
  const long = Array.from(title).length > 20;
  return (
    <span
      className={[
        'flex max-w-full items-center gap-1.5 border border-line bg-surface-2 px-2.5 py-1 text-[12px]',
        open ? 'rounded-card' : 'rounded-pill',
      ].join(' ')}
    >
      <span className="flex-none text-content-3">当前绑定</span>
      {title !== '' && (
        <span
          className={
            open
              ? 'min-w-0 break-words font-semibold whitespace-normal text-content'
              : 'min-w-0 truncate font-semibold text-content'
          }
          style={open ? undefined : { maxWidth: 260 }}
        >
          {title}
        </span>
      )}
      <span className="flex-none font-mono text-content-2">
        {'…' + tailOf(capture.activeObjectId, 6)}
      </span>
      {long && (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((value) => !value)}
          className={[
            'flex-none rounded-ctl px-1 text-[11.5px] text-content-3',
            'transition-colors duration-100 hover:bg-surface hover:text-content',
            'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
          ].join(' ')}
        >
          {open ? '收起' : '展开'}
        </button>
      )}
    </span>
  );
}

/** 未绑定 / 证据冲突的处置文案（[09 §3.2] 四情形表、[06 §10] 第 1 步）。 */
function Unconfirmed({ conflict }: { conflict: boolean }) {
  return (
    <div className="border-b border-line bg-surface-2 px-[17px] py-[12px]">
      <p className="text-[13px] font-semibold text-content">{UNCONFIRMED_TITLE}</p>
      {conflict && <p className="mt-1 text-[12.5px] leading-[1.6] text-err">{CONFLICT_TEXT}</p>}
      <ol className="mt-1.5 flex flex-col gap-0.5 text-[12.5px] leading-[1.6] text-content-2">
        {UNCONFIRMED_STEPS.map((step) => (
          <li key={step}>{step}</li>
        ))}
      </ol>
    </div>
  );
}

/** 空态：内联 SVG 描边图标 + 一句话 + （主操作确实是「开始」时）主按钮。 */
function CandidateEmptyState({
  phase,
  disabled,
  onStart,
}: {
  phase: CaptureState['phase'] | null;
  disabled: boolean;
  onStart(): void;
}) {
  const empty = candidateEmpty(phase);
  return (
    <div className="flex flex-col items-center justify-center px-[17px] py-12 text-center">
      <svg
        width="28"
        height="28"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        className="text-content-3"
      >
        <rect x="3" y="5" width="18" height="14" rx="2.5" />
        <path d="M10 9.3v5.4l4.6-2.7z" />
      </svg>
      <p className="mt-3 text-[14px] font-semibold">{empty.title}</p>
      <p className="mt-1 max-w-[380px] text-[12.5px] text-content-2">{empty.text}</p>
      {empty.start && (
        <Button variant="primary" className="mt-3" disabled={disabled} onClick={onStart}>
          开始捕获
        </Button>
      )}
    </div>
  );
}
