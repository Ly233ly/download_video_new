/**
 * 视频号页的**纯函数**层（[16 §3] 的 S3：`lib/` 无 DOM、无副作用，便于单测）。
 *
 * 这里只把后端投影过来的字段翻译成界面文案，**不做业务判断**：
 *
 *  - 阶段、计数、指纹都照 [04 §3.3.6] 的原值呈现，界面不自己拼阶段；
 *  - 「当前视频」只认 `activeObjectId` 与候选 `objectId` 的相等（[06 §5]），
 *    作者、时长、到达顺序、候选数量一概不参与（B-707 ~ B-709）；
 *  - 档位标签原样取自后端（B-723），前端**不**把任何档位改写成「高清」；
 *  - 不做二次脱敏：后端投影里没有的字段，这里也不编（[12 §4.6]）。
 */
import type {
  CaptureCandidateView,
  CapturePhase,
  CaptureProxyStats,
  CaptureState,
  Variant,
} from '../bindings';
import { formatBytes } from './planView';

/** 阶段中文（[09 §3.2] 状态区：逐字取自文档）。 */
export const CAPTURE_PHASE_LABEL: Record<CapturePhase, string> = {
  stopped: '已停止',
  starting: '正在启动',
  waiting_wechat: '等待微信播放',
  capturing: '捕获中',
  stopping: '正在停止',
  failed: '失败',
};

/** 徽标语义（与 [09 §4.4] 的状态色一一对应）。 */
export type CaptureTone = 'run' | 'wait' | 'err' | 'mute';

export function phaseLabel(phase: CapturePhase | null): string {
  return phase === null ? '未接入' : CAPTURE_PHASE_LABEL[phase];
}

export function phaseTone(phase: CapturePhase | null): CaptureTone {
  switch (phase) {
    case 'capturing':
      return 'run';
    case 'starting':
    case 'waiting_wechat':
    case 'stopping':
      return 'wait';
    case 'failed':
      return 'err';
    default:
      return 'mute';
  }
}

/**
 * 主操作（[09 §3.2] 的四态）。
 *
 * | 阶段 | 按钮 |
 * | --- | --- |
 * | stopped / failed | 「开始捕获」可用 |
 * | starting / waiting_wechat / capturing | 「停止捕获」可用 |
 * | stopping | disabled，文案含「正在停止」 |
 * | 未接入（`null`） | disabled，不假装可以开始 |
 *
 * `stopping` 是**进行中**而不是破坏性操作，因此用次按钮样式（危险色只留给
 * 真正的破坏性动作，[09 §4.7]）。
 */
export interface MainAction {
  label: string;
  action: 'start' | 'stop' | 'none';
}

export function mainAction(phase: CapturePhase | null): MainAction {
  switch (phase) {
    case 'starting':
    case 'waiting_wechat':
    case 'capturing':
      return { label: '停止捕获', action: 'stop' };
    case 'stopping':
      return { label: '正在停止…', action: 'none' };
    case null:
      return { label: '开始捕获', action: 'none' };
    default:
      // stopped / failed：都回到「开始捕获」。
      return { label: '开始捕获', action: 'start' };
  }
}

/** 毫秒 → mm:ss（向下取整到秒，[09 §3.2]）。分钟不折成小时，长视频照样 72:05。 */
export function durationText(ms: number): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) {
    return '00:00';
  }
  const total = Math.floor(ms / 1000);
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  return String(minutes).padStart(2, '0') + ':' + String(seconds).padStart(2, '0');
}

/** 值尾若干位（对象 ID 只露尾 6 位，不显示原值：[09 §3.2]）。 */
export function tailOf(value: string | null, length: number): string {
  if (typeof value !== 'string' || value === '') {
    return '';
  }
  return value.length <= length ? value : value.slice(-length);
}

/**
 * 证书指纹：等宽字体 + **尾 8 位分组**（[09 §3.2]「指纹不是秘密」）。
 * 空值显示「无」，不显示空串。
 */
export function fingerprintText(fingerprint: string | null): string {
  if (typeof fingerprint !== 'string' || fingerprint.trim() === '') {
    return '无';
  }
  const compact = fingerprint.replace(/[^0-9A-Fa-f]/g, '').toUpperCase();
  if (compact === '') {
    return '无';
  }
  const tail = compact.slice(-8);
  const grouped = tail.length > 4 ? tail.slice(0, 4) + ' ' + tail.slice(4) : tail;
  return '…' + grouped;
}

/** 绑定状态（[09 §3.2] 的四情形表）。 */
export type BindingKind = 'bound' | 'unbound' | 'conflict';

/**
 * 证据冲突的判定。
 *
 * [04 §3.3.6] 的 `CaptureState` **没有**独立的冲突布尔字段，所以界面只能认后端
 * 给出的信号：`lastErrorCode` 是协议里登记的歧义原因 `current_video_ambiguous`
 * （`internal/wechat` 的 `DiagCurrentVideoAmbiguous`）或含 conflict / ambiguous 的
 * 稳定码，或者 `lastErrorMessage` 明说「矛盾 / 拒绝绑定」。除此之外一律按
 * `activeObjectId` 是否为空判断——绝不从作者、时长、到达顺序去猜绑定（B-707）。
 *
 * ⚠ 后端若在证据冲突时不写 `lastErrorCode`/`lastErrorMessage`，界面就只能看到
 * 「未绑定」这一种情形（处置文案相同，全部候选不可提交），冲突那句专门文案不会出现。
 */
const CONFLICT_CODE = /(?:^|[^a-z0-9_])[a-z0-9_]*(?:conflict|ambiguous)[a-z0-9_]*/i;

export function isConflict(state: CaptureState | null): boolean {
  if (state === null) {
    return false;
  }
  const code = state.lastErrorCode ?? '';
  const message = state.lastErrorMessage ?? '';
  return CONFLICT_CODE.test(code) || message.includes('矛盾') || message.includes('拒绝绑定');
}

export function bindingKind(state: CaptureState | null): BindingKind {
  if (state === null) {
    return 'unbound';
  }
  if (isConflict(state)) {
    return 'conflict';
  }
  return state.activeObjectId !== null && state.activeObjectId !== '' ? 'bound' : 'unbound';
}

/** 该候选是不是「当前视频」：只比 objectId（[06 §5]）。 */
export function isActiveCandidate(
  state: CaptureState | null,
  candidate: CaptureCandidateView,
): boolean {
  return (
    state !== null &&
    state.activeObjectId !== null &&
    state.activeObjectId !== '' &&
    candidate.objectId === state.activeObjectId
  );
}

/**
 * 能否提交（[09 §3.2]：只有当前视频可以提交）。
 *
 * 未绑定与证据冲突都是「一律拒绝」，所以两者都禁点；「已绑定但候选列表里还没有
 * 对应条目」同样不可提交——没有 candidateId 就无从提交。
 */
export function canSubmit(state: CaptureState | null, candidate: CaptureCandidateView): boolean {
  return bindingKind(state) === 'bound' && isActiveCandidate(state, candidate);
}

/** 绑定摘要：已绑定时只露尾 6 位，不显示原值（[09 §3.2]）。 */
export function bindingText(state: CaptureState | null): string {
  if (state === null) {
    return '未接入';
  }
  const kind = bindingKind(state);
  if (kind === 'conflict') {
    return '已拒绝绑定';
  }
  if (kind === 'unbound') {
    return '未绑定';
  }
  return '已绑定 · …' + tailOf(state.activeObjectId, 6);
}

/** 证书摘要（[09 §3.2]：状态区只做摘要，详情在证书卡）。 */
export function certText(installed: boolean | null): string {
  return installed === null ? '未接入' : installed ? '已安装' : '未安装';
}

/** 系统代理（[09 §3.2]：B-703、B-704）。 */
export function proxyText(applied: boolean | null): string {
  return applied === null ? '未接入' : applied ? '已应用' : '未应用';
}

/** 系统代理现场三态的语义（[09 §4.4]：成功 / 危险 / 中性）。 */
export type ProxyTone = 'ok' | 'err' | 'mute';

export interface ProxyStatus {
  /** 「已被其他软件改写」/「已应用」/「未应用」/「未接入」。 */
  label: string;
  tone: ProxyTone;
}

/**
 * 系统代理的**现场三态**（[04 §3.3.6]、[09 §3.2]：判定顺序固定，不自行推断）。
 *
 * `proxyLost` 优先于 `proxyApplied`：后者只是启动快照，运行期现场已被改写时必须
 * 显示「已被其他软件改写」（B-724）。两者不互斥，同时为 true 也只认现场事实。
 */
export function proxyStatus(state: CaptureState | null): ProxyStatus {
  if (state === null) {
    return { label: '未接入', tone: 'mute' };
  }
  if (state.proxyLost) {
    return { label: '已被其他软件改写', tone: 'err' };
  }
  return state.proxyApplied ? { label: '已应用', tone: 'ok' } : { label: '未应用', tone: 'mute' };
}

/**
 * 代理诊断十项（[04 §3.3.6.1] 的 JSON 名 → [09 §3.2] 的中文标签）。
 *
 * 只读展示，顺序与文档一致；标签只写语义，不含地址、路径与 URL。
 */
export const PROXY_STAT_FIELDS: ReadonlyArray<{
  key: keyof CaptureProxyStats;
  label: string;
}> = [
  { key: 'connectionsHandled', label: '已处理请求' },
  { key: 'activeConnections', label: '当前连接' },
  { key: 'peakConnections', label: '峰值连接' },
  { key: 'rejectedConnections', label: '超限被拒' },
  { key: 'tlsIntercepted', label: 'TLS 已解析' },
  { key: 'tlsFailed', label: 'TLS 握手失败' },
  { key: 'bridgeServed', label: '识别脚本投递' },
  { key: 'htmlInjected', label: '已注入页面' },
  { key: 'scriptsInstrumented', label: '已插桩脚本' },
  { key: 'upstreamFailures', label: '上游失败' },
];

/** 状态卡提示一（[09 §3.2]：逐字；捕获运行中且 `bridgeServed == 0`、`candidateCount == 0`）。 */
export const BRIDGE_MISSING_NOTICE =
  '页面尚未加载识别脚本：请在微信中退出视频号页面后重新进入并播放';

/** 状态卡提示二（[09 §3.2]：逐字；捕获运行中且 `bridgeServed > 0`、`candidateCount == 0`）。 */
export const BRIDGE_IDLE_NOTICE = '识别脚本已加载，页面尚未上报视频，请播放一条视频号内容';

/**
 * 状态卡的数据驱动提示（[09 §3.2]：两条互斥，都不成立时不显示）。
 *
 * 只看后端给的阶段与两个数，界面不推断页面状态；文案不含地址、路径与 URL（[12 §3.3] E3）。
 *
 * **阶段守卫**（先判阶段，再判两个数）：只有捕获真正在跑（`waiting_wechat` / `capturing`）
 * 时才给提示。未运行时 `proxyStats` 十项全 0 是有效事实（[04 §3.3.6.1]），`bridgeServed == 0`
 * 说的只是「没在捕获」，不是「页面没加载识别脚本」——对着一页没启动的捕获报
 * 「请重新进入视频号页面」是在误导用户。
 */
export function captureHint(state: CaptureState | null): string | null {
  if (state === null || state.candidateCount !== 0) {
    return null;
  }
  if (state.phase !== 'waiting_wechat' && state.phase !== 'capturing') {
    return null;
  }
  return state.proxyStats.bridgeServed > 0 ? BRIDGE_IDLE_NOTICE : BRIDGE_MISSING_NOTICE;
}

/** 默认排序：`updatedAt` 降序，其次 `createdAt` 降序（[09 §3.2]）。无效时间排在后。 */
export function orderCandidates(list: readonly CaptureCandidateView[]): CaptureCandidateView[] {
  const stamp = (value: string): number => {
    const time = Date.parse(value);
    return Number.isFinite(time) ? time : -1;
  };
  return [...list].sort((left, right) => {
    const byUpdated = stamp(right.updatedAt) - stamp(left.updatedAt);
    if (byUpdated !== 0) {
      return byUpdated;
    }
    const byCreated = stamp(right.createdAt) - stamp(left.createdAt);
    return byCreated !== 0 ? byCreated : left.id.localeCompare(right.id);
  });
}

/** 码率（b/s）→ 可读文本；0 表示未知（[04 §3.3.7]）。 */
export function bitrateText(bps: number): string {
  if (typeof bps !== 'number' || !Number.isFinite(bps) || bps <= 0) {
    return '码率未知';
  }
  if (bps >= 1_000_000) {
    return (bps / 1_000_000).toFixed(1) + ' Mbps';
  }
  if (bps >= 1_000) {
    return Math.round(bps / 1_000) + ' kbps';
  }
  return bps + ' b/s';
}

/** 档位的一行紧凑信息（[09 §3.2] 候选行字段），逐项分开给界面排 chip。 */
export interface VariantParts {
  /** `qualityLabel` 原样（[04 §3.3.7]：必须如实，B-723）。 */
  label: string;
  /** `1920×1080`；声明值缺失时为空串。 */
  resolution: string;
  /** 人类可读大小（`82.4 MB`）。 */
  size: string;
  /** 扩展名，不带点。 */
  format: string;
}

export function variantParts(variant: Variant): VariantParts {
  const known = variant.width > 0 && variant.height > 0;
  return {
    label: variant.qualityLabel,
    resolution: known ? variant.width + '×' + variant.height : '',
    size: formatBytes(variant.fileSize),
    format: typeof variant.format === 'string' ? variant.format.replace(/^\./, '') : '',
  };
}

/** 档位副标题：`1920×1080 · 82.4 MB · mp4`（[09 §3.2] 候选行字段）。 */
export function variantMeta(variant: Variant): string {
  const parts = variantParts(variant);
  return joinParts([parts.resolution, parts.size, parts.format]);
}

/** 候选副标题：`作者 · mm:ss · N 个档位`。数字与 `variants.length` 必须一致（[09 §3.2]）。 */
export function candidateMeta(candidate: CaptureCandidateView): string {
  const count =
    typeof candidate.variantCount === 'number' && candidate.variantCount >= 0
      ? candidate.variantCount
      : candidate.variants.length;
  return joinParts([candidate.author, durationText(candidate.durationMs), count + ' 个档位']);
}

/** 本地时间（技术展开用：[09 §3.2] createdAt / updatedAt 不占主行）。 */
export function localTime(iso: string): string {
  if (typeof iso !== 'string' || iso === '') {
    return '未提供';
  }
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return '未提供';
  }
  return date.toLocaleString('zh-CN', { hour12: false });
}

/** 档位技术字段（只在展开区显示：[09 §3.2]）。 */
export function variantTechnical(variant: Variant): string {
  return joinParts([
    variant.deliverySpec === '' ? '交付标识 未声明' : '交付标识 ' + variant.deliverySpec,
    bitrateText(variant.bitrate),
    variant.fileSize >= 0 ? variant.fileSize + ' 字节' : '',
  ]);
}

/** 候选级技术字段（只在展开区显示）。 */
export function candidateTechnical(candidate: CaptureCandidateView): string {
  return joinParts([
    candidate.authorId === '' ? '作者 ID 未提供' : '作者 ID ' + candidate.authorId,
    '登记 ' + localTime(candidate.createdAt),
    '更新 ' + localTime(candidate.updatedAt),
  ]);
}

/** 未绑定 / 冲突时的处置文案（[09 §3.2] 四情形表 + [06 §10] 第 1 步）。 */
export const UNCONFIRMED_TITLE = '未能确认当前视频';
export const CONFLICT_TEXT = '页面信息互相矛盾，已拒绝绑定；请在微信中只播放一个视频后重试';
export const UNCONFIRMED_STEPS: readonly string[] = [
  '① 确认微信正在播放要留底的那个视频',
  '② 看「候选 N / 观察 N」是否在增长（增长说明页面数据已到，只差身份绑定）',
  '③ 仍无绑定时，重新进入视频号页面再试一次',
];

/** 常驻提示一（[06 §4.2]、[11 T-UI-14]：文案逐字含「脚本升级后必须重新进入本页」）。 */
export const SCRIPT_UPGRADE_NOTICE =
  '脚本升级后必须重新进入本页才能加载新版逻辑，仅拖动进度不会重新注入';

/** 证书确认提示（[11 T-UI-11]：逐字）。 */
export const CERT_CONFIRM_TEXT = 'Windows 会弹出证书确认框，需你亲自确认';

/** 「观察 N」的 ⓘ 说明（[09 §3.2]：解释放 ⓘ，不在主文案展开）。 */
export const OBSERVATION_TIP =
  '页面内部观察计数：捕获链路在微信页面里观察到的数据次数，用来判断页面数据是否到达本机。它不是候选数，也不代表能下载。';

/** 候选区的空态（[09 §3.2]：`stopped` 时不渲染任何候选行，只渲染空状态说明）。 */
export interface CandidateEmpty {
  title: string;
  text: string;
  /** 是否给出「开始捕获」主按钮（只有主操作确实是开始时才给）。 */
  start: boolean;
}

export function candidateEmpty(phase: CapturePhase | null): CandidateEmpty {
  switch (phase) {
    case null:
      return { title: '未接入', text: '桌面端尚未提供视频号捕获接口。', start: false };
    case 'starting':
      return {
        title: '正在启动捕获',
        text: '启动完成后，在微信里播放要留底的那个视频。',
        start: false,
      };
    case 'waiting_wechat':
      return {
        title: '等待微信播放',
        text: '在微信里打开视频号，播放要留底的那个视频。',
        start: false,
      };
    case 'capturing':
      return {
        title: '还没有登记到候选',
        text: '在微信里播放视频后，候选会出现在这里。',
        start: false,
      };
    case 'stopping':
      return { title: '正在停止捕获', text: '停止完成后候选会被清空。', start: false };
    case 'failed':
      return { title: '捕获失败', text: '错误详情在页面底部；处理后重新开始捕获。', start: true };
    default:
      return {
        title: '捕获未启动',
        text: '开始捕获后，在微信里播放要留底的那个视频，候选会出现在这里。',
        start: true,
      };
  }
}

/* ------------------------------------------------------------------ *
 * 候选行的确定性行高
 *
 * 候选行可以行内展开技术信息，所以行高不是常量；但它**完全由数据算出**
 * （标题长度、档位数、是否展开），不靠测量 DOM——[16 §4.5] 禁止测量式的理由
 * 是滚动抖动与滚动位置漂移，确定性行高没有这两个问题。每一块都写死高度，
 * 行高 = 各块之和，因此不会与真实渲染不一致。
 * ------------------------------------------------------------------ */

/** 候选行内部各块的像素度量（组件与行高函数共用同一份）。 */
export const CANDIDATE_METRICS = {
  /** 行上下内边距之和。 */
  padY: 26,
  /** 标题一行的高度。 */
  titleLine: 19,
  /** 折叠时标题最多几行（[09 §3.2]：最多 2 行截断）。 */
  titleLinesCollapsed: 2,
  /** 展开时标题最多几行；超出部分在标题块内滚动。 */
  titleLinesExpanded: 6,
  /** 一行大约能放下的字符数（按最窄可用宽度保守取值）。 */
  titleCharsPerLine: 30,
  /** 标题块与副标题之间的间距。 */
  titleMetaGap: 4,
  /** 副标题一行的高度。 */
  metaLine: 17,
  /** 副标题与档位列表之间的间距。 */
  variantsGap: 8,
  /** 一个档位行的高度。 */
  variantLine: 28,
  /** 档位行之间的间距。 */
  variantGap: 6,
  /** 展开区与档位列表之间的间距。 */
  detailGap: 10,
  /** 展开区顶部的分割线。 */
  detailBorder: 1,
  /** 展开区分割线下的内边距。 */
  detailPadTop: 8,
  /** 展开区一行的高度。 */
  detailLine: 20,
  /** 展开区行之间的间距。 */
  detailLineGap: 4,
} as const;

/** 标题占几行（折叠时最多 2 行，展开时最多 6 行）。 */
export function titleLineCount(title: string, expanded: boolean): number {
  const length = Array.from(typeof title === 'string' ? title : '').length;
  const needed = Math.max(1, Math.ceil(length / CANDIDATE_METRICS.titleCharsPerLine));
  const max = expanded
    ? CANDIDATE_METRICS.titleLinesExpanded
    : CANDIDATE_METRICS.titleLinesCollapsed;
  return Math.min(max, needed);
}

/**
 * 候选行的高度（像素）。
 *
 * `variantCount` 为 0 时仍保留一个档位行的高度——那一行放「没有可用档位」的说明，
 * 行高不随数据缺失而变矮。
 */
export function candidateRowHeight(variantCount: number, title: string, expanded: boolean): number {
  const m = CANDIDATE_METRICS;
  const lines = Math.max(1, variantCount);
  const base =
    m.padY +
    titleLineCount(title, expanded) * m.titleLine +
    m.titleMetaGap +
    m.metaLine +
    m.variantsGap +
    lines * m.variantLine +
    (lines - 1) * m.variantGap;
  if (!expanded) {
    return base;
  }
  const detailLines = lines + 1;
  return (
    base +
    m.detailGap +
    m.detailBorder +
    m.detailPadTop +
    detailLines * m.detailLine +
    (detailLines - 1) * m.detailLineGap
  );
}

function joinParts(parts: Array<string | null | undefined>): string {
  return parts.filter((part) => typeof part === 'string' && part !== '').join(' · ');
}
