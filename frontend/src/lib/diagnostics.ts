/**
 * 诊断页的**纯函数**层（[16 §3] 的 S3：`lib/` 无 DOM、无副作用，便于单测）。
 *
 * 职责只有四件：A~N 分组清单的静态文案、适配器核对状态的呈现、导出失败的固定
 * 文案、以及「复制摘要」的文本拼装。**不做脱敏**：脱敏是后端的责任（[12 §4.6]：
 * 界面只展示后端投影，不做二次脱敏），这里拼的是本页**已经拿到**的公开字段。
 */
import type { CacheStatus, MediaHealth, SiteRuleView } from '../bindings';
import { formatBytes } from './planView';

/** 导出文件的分组全集（[09 §3.5] 的 A~N，键名即导出 JSON 的顶层键）。 */
export interface DiagnosticGroup {
  /** 组字母（A~N）。 */
  letter: string;
  /** 导出 JSON 的顶层键。 */
  key: string;
  /** 中文组名。 */
  title: string;
  /** 内容与脱敏要点（界面清单逐组列出，[09 §3.5]）。 */
  content: string;
}

export const DIAGNOSTIC_GROUPS: readonly DiagnosticGroup[] = [
  {
    letter: 'A',
    key: 'app',
    title: '环境与版本',
    content: '产品版本、API 协议号、Go 版本、系统与架构、Wails 版本',
  },
  {
    letter: 'B',
    key: 'process',
    title: '进程与生命周期',
    content: '进程号、启动时刻、运行时长、启动警告、本地 API 端口、单实例状态',
  },
  {
    letter: 'C',
    key: 'mediaTools',
    title: '媒体工具',
    content: 'FFmpeg / FFprobe / yt-dlp / Deno 的名称、版本与就绪状态（不含安装路径）',
  },
  {
    letter: 'D',
    key: 'adapters',
    title: '站点适配器',
    content: '每个适配器的 ID、主机规则数、最后核对月份、核对状态、是否通用声明',
  },
  {
    letter: 'E',
    key: 'proxy',
    title: '系统代理',
    content: '模式、是否启用、本次取字节的代理模式与重定向策略（不含代理地址与 PAC 地址）',
  },
  {
    letter: 'F',
    key: 'storage',
    title: '数据库与存储',
    content: 'schema 版本、user_version、外键开关、库大小、各表行数（不含库路径）',
  },
  {
    letter: 'G',
    key: 'plans',
    title: '计划与任务',
    content: '五种状态计数、最近 200 条终态计划摘要、Eagle 导入分布（来源地址一律剔除）',
  },
  {
    letter: 'H',
    key: 'errors',
    title: '错误码分布',
    content: '错误码前 20 名与计数、最近一次时间（不含原始错误与堆栈）',
  },
  {
    letter: 'I',
    key: 'logs',
    title: '日志',
    content:
      '当前日志字节、备份数、尾部（当前文件 500 行 + 最近 1 个备份 500 行，合计最多 1000 行；逐行敏感过滤、地址剥 query、绝对路径替换为占位符，被过滤的行保留行号）',
  },
  {
    letter: 'J',
    key: 'cache',
    title: '缓存与磁盘',
    content: '临时 / 预览 / 调试素材 / 日志四组的字节与文件数、保留期、磁盘剩余（不含目录路径）',
  },
  {
    letter: 'K',
    key: 'debugCapture',
    title: '调试采集',
    content: '只报文件数、字节与最新文件名（原始采集内容永不进导出）',
  },
  {
    letter: 'L',
    key: 'eagle',
    title: 'Eagle',
    content: '可用性、本机地址常量、最近一次导入失败码（不含请求头与令牌）',
  },
  {
    letter: 'M',
    key: 'capture',
    title: '捕获与证书',
    content: '捕获状态与证书状态的全部字段；未接入时显式写「未接入」（不含解密键与会话密钥）',
  },
  {
    letter: 'N',
    key: 'frontend',
    title: '前端状态',
    content: '主题、连接三态、列表规模（计划数 / 候选数）',
  },
] as const;

/** 导出体积硬上限（[09 §3.5]：2 MiB = 2097152 字节）。 */
export const EXPORT_BYTE_LIMIT = 2097152;

/** 导出失败的稳定码与固定文案（[12 §3.4]：不可重试，消息不含路径）。 */
export const EXPORT_FAILED_CODE = 'diagnostics_export_failed';
export const EXPORT_FAILED_TEXT = '导出失败，请确认导出目录可写后重试';

/** 常驻的敏感说明（[09 §3.5]：不折叠）。 */
export const SENSITIVE_NOTE =
  '导出内容已剔除 Cookie、登录凭据、签名地址、解密密钥与本地路径；仍建议只发给可信的人。';

/** 扩展侧诊断的说明（[09 §3.5]、[ADR-006] D6：桌面端没有到扩展的诊断通道）。 */
export const EXTENSION_COPY_NOTE = '扩展侧诊断需在扩展弹窗内复制';

/** 代理模式中文（[03 §2.4]）。 */
export const PROXY_MODE_TEXT: Record<string, string> = {
  auto: '自动',
  direct: '直连',
  manual: '手动',
};

export function proxyModeText(mode: string | null | undefined): string {
  if (typeof mode !== 'string' || mode === '') {
    return '未接入';
  }
  return PROXY_MODE_TEXT[mode] ?? mode;
}

/** 系统代理是否启用（`MediaHealth.systemProxyEnabled`）；后端没给就写「未接入」。 */
export function proxyEnabledText(enabled: boolean | undefined): string {
  if (typeof enabled !== 'boolean') {
    return '未接入';
  }
  return enabled ? '已启用' : '未启用';
}

/**
 * 本次取字节的代理路径 / 重定向策略：**原样显示**后端给的取值（`system` / `direct` /
 * `same_registrable_domain`），界面不另编一套中文名；后端没给就写「未接入」。
 */
export function proxyValueText(value: string | undefined): string {
  return typeof value === 'string' && value !== '' ? value : '未接入';
}

/** 适配器核对状态（[09 §3.5]：已核对 / 尚未核对 / 可能过期）。 */
export type AdapterCheck = 'checked' | 'unchecked' | 'stale';

export function adapterCheckText(state: AdapterCheck): string {
  switch (state) {
    case 'checked':
      return '已核对';
    case 'stale':
      return '可能过期';
    default:
      return '尚未核对';
  }
}

/**
 * 「可能过期」的期限。
 *
 * ⚠ [14 §6.1] 的 SA4 只写「距今过久显示「可能过期」」，**没有给出数字**；[11] 的
 * `T-DIAG-*` 也不校验该阈值。后端给出 `reviewStatus` 时界面**直接用它**（见
 * `adapterCheckOf`），只有后端没给时才用这个界面阈值兜底，并在 ⓘ 里如实说明。
 */
export const ADAPTER_STALE_MONTHS = 12;

export const ADAPTER_STALE_TIP =
  '「可能过期」表示距上次按真实页面核对已超过 ' +
  ADAPTER_STALE_MONTHS +
  ' 个月；后端给出核对状态时以它为准。';

/** 后端给出的核对状态 → 界面三态；不认识的取值按「尚未核对」呈现（不猜）。 */
export function reviewStatusToCheck(status: string | null | undefined): AdapterCheck | null {
  switch (status) {
    case 'reviewed':
      return 'checked';
    case 'maybe_stale':
      return 'stale';
    case 'unreviewed':
      return 'unchecked';
    default:
      return null;
  }
}

/** 按 `updatedFor` 判定（`YYYY-MM` 或完整日期；空 = 尚未核对）。 */
export function adapterCheck(
  updatedFor: string | null | undefined,
  now: Date = new Date(),
): AdapterCheck {
  if (typeof updatedFor !== 'string' || updatedFor.trim() === '') {
    return 'unchecked';
  }
  const match = /^(\d{4})-(\d{2})$/.exec(updatedFor.trim());
  let checked: Date;
  if (match !== null) {
    const year = Number(match[1]);
    const month = Number(match[2]);
    if (month < 1 || month > 12) {
      return 'unchecked';
    }
    // 核对发生在那个月的任意一天：按月末算，避免「本月刚核对」被算成过期。
    checked = new Date(year, month, 0);
  } else {
    checked = new Date(updatedFor);
    if (Number.isNaN(checked.getTime())) {
      return 'unchecked';
    }
  }
  const months =
    (now.getFullYear() - checked.getFullYear()) * 12 + (now.getMonth() - checked.getMonth());
  return months > ADAPTER_STALE_MONTHS ? 'stale' : 'checked';
}

/** 一个适配器的核对状态：后端给了就用后端的，没给才按 `updatedFor` 兜底。 */
export function adapterCheckOf(site: SiteRuleView, now: Date = new Date()): AdapterCheck {
  return reviewStatusToCheck(site.reviewStatus) ?? adapterCheck(site.updatedFor, now);
}

/** 适配器列表的一行摘要（总数 / 通用数 / 核对状态分布）。 */
export interface AdapterSummary {
  total: number;
  generic: number;
  checked: number;
  stale: number;
  unchecked: number;
  text: string;
}

export function adapterSummary(
  sites: readonly SiteRuleView[],
  now: Date = new Date(),
): AdapterSummary {
  let generic = 0;
  let checked = 0;
  let stale = 0;
  let unchecked = 0;
  for (const site of sites) {
    if (site.isGeneric === true) {
      generic += 1;
    }
    switch (adapterCheckOf(site, now)) {
      case 'checked':
        checked += 1;
        break;
      case 'stale':
        stale += 1;
        break;
      default:
        unchecked += 1;
    }
  }
  const total = sites.length;
  return {
    total,
    generic,
    checked,
    stale,
    unchecked,
    text:
      '共 ' +
      total +
      ' 个 · 通用 ' +
      generic +
      ' 个 · 已核对 ' +
      checked +
      ' · 可能过期 ' +
      stale +
      ' · 尚未核对 ' +
      unchecked,
  };
}

/** RFC 3339 → 本地时间（导出结果的 `createdAt`）。无效值给空串，不显示 Invalid Date。 */
export function formatTimestamp(iso: string | null | undefined): string {
  if (typeof iso !== 'string' || iso.trim() === '') {
    return '';
  }
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return '';
  }
  return date.toLocaleString('zh-CN', { hour12: false });
}

/** 媒体工具的四行（[09 §3.5]：FFmpeg / FFprobe / yt-dlp / Deno）。 */
export const MEDIA_TOOL_NAMES = ['FFmpeg', 'FFprobe', 'yt-dlp', 'Deno'] as const;

export interface MediaToolRow {
  name: string;
  version: string;
  /** `null` = 未接入（后端没给这一项），界面写「未接入」而不是「未就绪」。 */
  ready: boolean | null;
  /** `true` = 可能过期；`false` = 在阈值内；`null` = 判断不了（后端没给，或版本号里没有日期）。 */
  stale: boolean | null;
  /** 版本发布至今的天数；`null` = 判断不了。 */
  ageDays: number | null;
  /** 后端给的阈值天数；`null` = 判断不了。界面不写死阈值。 */
  staleAfterDays: number | null;
}

export function mediaToolRows(health: MediaHealth | null): MediaToolRow[] {
  return MEDIA_TOOL_NAMES.map((name) => {
    const found = health?.tools.find((tool) => tool.name.toLowerCase() === name.toLowerCase());
    if (found === undefined) {
      return { name, version: '', ready: null, stale: null, ageDays: null, staleAfterDays: null };
    }
    const freshness = found.freshness ?? null;
    return {
      name,
      version: found.version,
      ready: found.ready,
      stale: freshness === null ? null : freshness.stale,
      ageDays: freshness === null ? null : freshness.ageDays,
      staleAfterDays: freshness === null ? null : freshness.staleAfterDays,
    };
  });
}

/** 缓存与磁盘的四组（[09 §3.5]）。 */
export interface CacheRow {
  label: string;
  bytes: number;
  files: number;
  unit: string;
}

export function cacheRows(cache: CacheStatus | null): CacheRow[] {
  if (cache === null) {
    return [];
  }
  return [
    { label: '临时', bytes: cache.tempBytes, files: cache.tempPlans, unit: '个计划目录' },
    { label: '预览', bytes: cache.previewBytes, files: cache.previewFiles, unit: '个文件' },
    { label: '调试素材', bytes: cache.debugBytes, files: cache.debugFiles, unit: '个文件' },
    { label: '日志', bytes: cache.logBytes, files: cache.logFiles, unit: '个文件' },
  ];
}

/** 导出失败时界面要显示的两样东西：等宽稳定码 + 可恢复文案。 */
export interface ExportFailure {
  /** 稳定机器码；后端没给码时为 `null`（不编一个码出来）。 */
  code: string | null;
  text: string;
}

/**
 * 导出失败的呈现（[09 §3.5] 的失败提示区、[12 §3.4]）。
 *
 * `diagnostics_export_failed` 用**固定文案**，不转发后端消息（E2/E3）；其它失败
 * （如接口未接线）原样显示绑定层给出的可读消息。
 */
export function exportFailure(code: string | null | undefined, message: string): ExportFailure {
  if (code === EXPORT_FAILED_CODE) {
    return { code, text: EXPORT_FAILED_TEXT };
  }
  return { code: code ?? null, text: message };
}

/** 计划计数与错误码前五（来自最近一批计划；拿不到时各项为 `null`）。 */
export interface PlanCounts {
  /** 读取到的条数。 */
  sampled: number;
  /** 后端给出的总数（没有则为 `null`）。 */
  total: number | null;
  /** 五状态计数，键是状态值。 */
  byStatus: Record<string, number>;
  /** 错误码前五：`[code, count]`。 */
  topErrors: Array<[string, number]>;
}

export const PLAN_STATUS_ORDER = ['queued', 'running', 'completed', 'failed', 'canceled'] as const;

/** 从一批计划投影出计数与错误码前五（只读 `status` 与 `errorCode`，不碰来源地址）。 */
export function planCounts(
  items: ReadonlyArray<{ status: string; errorCode?: string }>,
  total: number | null,
): PlanCounts {
  const byStatus: Record<string, number> = {};
  for (const status of PLAN_STATUS_ORDER) {
    byStatus[status] = 0;
  }
  const errors = new Map<string, number>();
  for (const item of items) {
    byStatus[item.status] = (byStatus[item.status] ?? 0) + 1;
    if (item.status === 'failed' && typeof item.errorCode === 'string' && item.errorCode !== '') {
      errors.set(item.errorCode, (errors.get(item.errorCode) ?? 0) + 1);
    }
  }
  const topErrors = [...errors.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  return { sampled: items.length, total, byStatus, topErrors: topErrors.slice(0, 5) };
}

/** 「复制摘要」的输入：全部来自本页已读到的公开字段。 */
export interface SummaryInput {
  version: string;
  apiProtocol: number | null;
  /** 连接三态（[09 §2.2]）：已连接 / 未连接·下载可用 / 正在检测 / 未接入。 */
  connection: string;
  /** Eagle 可用性。 */
  eagle: string;
  /** 媒体工具四行（与卡片同一份投影）。 */
  tools: MediaToolRow[];
  /** 适配器一行摘要；`null` = 未接入。 */
  adapters: string | null;
  /** 捕获一行摘要。 */
  capture: string;
  /** 本页读不到的项目（未接入 / 读取失败）。 */
  missing: readonly string[];
  /** 计划计数；`null` = 未读取。 */
  plans: PlanCounts | null;
}

/**
 * 脱敏摘要文本（[09 §3.5]：「复制摘要」只复制脱敏摘要文本）。
 *
 * 只含版本、连接三态、媒体工具就绪、适配器核对状态、捕获状态、计划计数与错误码
 * 前五；**不含**任何地址、路径、Cookie、解密键与签名参数——计划对象里只读
 * `status` 与 `errorCode`，来源地址字段不参与。
 */
export function summaryText(input: SummaryInput): string {
  const lines: string[] = [];
  lines.push('留底下载器诊断摘要（已脱敏，不含地址、路径与凭据）');
  const protocol = input.apiProtocol === null ? '未知' : String(input.apiProtocol);
  lines.push(
    '版本：' + (input.version === '' ? '未知' : input.version) + '（API 协议 ' + protocol + '）',
  );
  lines.push('连接：' + input.connection + ' · Eagle：' + input.eagle);
  lines.push(
    '媒体工具：' +
      (input.tools.length === 0
        ? '未接入'
        : input.tools
            .map((tool) => {
              if (tool.ready === null) {
                return tool.name + ' 未接入';
              }
              const version = tool.version === '' ? '' : ' ' + tool.version;
              const stale =
                tool.stale === true ? ' 可能过期（已 ' + String(tool.ageDays) + ' 天）' : '';
              return tool.name + version + (tool.ready ? ' 就绪' : ' 未就绪') + stale;
            })
            .join(' · ')),
  );
  lines.push('站点适配器：' + (input.adapters === null ? '未接入' : input.adapters));
  lines.push('捕获：' + input.capture);
  if (input.plans === null) {
    lines.push('计划计数：未读取');
  } else {
    const plans = input.plans;
    const scope =
      plans.total !== null && plans.total > plans.sampled
        ? '（最近 ' + plans.sampled + ' 条，共 ' + plans.total + ' 条）'
        : '（' + plans.sampled + ' 条）';
    const counts = PLAN_STATUS_ORDER.map(
      (status) => status + ' ' + (plans.byStatus[status] ?? 0),
    ).join(' · ');
    lines.push('计划计数' + scope + '：' + counts);
    lines.push(
      '错误码前五' +
        scope +
        '：' +
        (plans.topErrors.length === 0
          ? '无'
          : plans.topErrors.map(([code, count]) => code + ' × ' + count).join(' · ')),
    );
  }
  if (input.missing.length > 0) {
    lines.push('未接入：' + input.missing.join('、'));
  }
  lines.push(EXTENSION_COPY_NOTE);
  return lines.join('\n');
}

/** 导出体积说明（[09 §3.5] 的 2 MiB 硬上限）。 */
export function exportLimitText(): string {
  return (
    '单文件 JSON，硬上限 ' + formatBytes(EXPORT_BYTE_LIMIT) + '（' + EXPORT_BYTE_LIMIT + ' 字节）'
  );
}
