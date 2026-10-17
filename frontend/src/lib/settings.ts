/**
 * 设置页的**纯函数**层（[16 §3] 的 S3：`lib/` 无 DOM、无副作用、无网络，便于单测）。
 *
 * 这里只做"界面先行校验 + 把用户改动拼成补丁"两件事，**不做业务判断**：
 * 合法范围来自 [03 §2.4] 与 [04 §3.3.5]，最终判定权仍在 Go 侧——
 * 本页的提示只是让用户少跑一趟往返（[09 §3.4] :139 要求"本页先行提示"）。
 */
import type { ProxyMode, SettingsPatch, SettingsView } from '../bindings';

/**
 * 桌面端允许提交的键（[04 §3.3.5]，9 个）。
 *
 * `browserDownloadMode` / `extensionOrigin` / `lastUpdateCheck` **不在其中**：
 * 前两个的写入方只有扩展弹窗（B-220），最后一个由后端在检查更新时写。
 * `SettingsPatch` 的类型已挡住它们，这里再挡一次运行期（补丁可能由对象展开拼出来）。
 */
export const SUBMITTABLE_KEYS: readonly (keyof SettingsPatch)[] = [
  'theme',
  'proxyMode',
  'proxyUrl',
  'cacheRetentionDays',
  'downloadConcurrency',
  'retryMax',
  'progressThrottleMs',
  'uploadSessionLimit',
  'outputDir',
];

/** 保留期上限（[09 §3.4] :127：`0–365` 整数，`0` 表示关闭自动清理）。 */
export const RETENTION_MAX_DAYS = 365;

/**
 * 把用户的草稿拼成补丁：**只含真的改动过的键**。
 *
 * 未出现过的键 = 没改 = 不提交——这样后端不必区分"没给"与"给了同值"，
 * 也避免把用户在别处（扩展弹窗）改过的值覆盖回去。
 */
export function changedPatch(view: SettingsView, draft: Partial<SettingsPatch>): SettingsPatch {
  const patch: Record<string, unknown> = {};
  for (const key of SUBMITTABLE_KEYS) {
    const next = draft[key];
    if (next === undefined) {
      continue;
    }
    if (next !== view[key]) {
      patch[key] = next;
    }
  }
  return patch as SettingsPatch;
}

export function patchIsEmpty(patch: SettingsPatch): boolean {
  return Object.keys(patch).length === 0;
}

function isHttpUrl(value: string): boolean {
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    return false;
  }
  return parsed.protocol === 'http:' || parsed.protocol === 'https:';
}

/**
 * 代理设置的先行校验（[03 §2.4]：`proxyMode` ∈ auto/direct/manual；`proxyUrl` 非空时
 * 必须是 http/https 地址，手动模式必须填地址）。
 *
 * 返回 `null` = 本页看不出问题（**不等于**后端会接受）。返回中文错误串 = 本页先拦下。
 */
export function proxyProblem(mode: ProxyMode, url: string): string | null {
  const trimmed = url.trim();
  if (mode === 'manual' && trimmed === '') {
    return '手动代理模式必须填写地址';
  }
  if (trimmed !== '' && !isHttpUrl(trimmed)) {
    return '代理地址必须以 http:// 或 https:// 开头';
  }
  return null;
}

/** 保留期输入的先行校验：`0–365` 的整数（`0` 关闭自动清理）。 */
export function parseRetentionDays(
  raw: string,
): { ok: true; value: number } | { ok: false; message: string } {
  const trimmed = raw.trim();
  if (trimmed === '') {
    return { ok: false, message: '请填写自动保留期（0–365 天）' };
  }
  if (!/^\d+$/.test(trimmed)) {
    return { ok: false, message: '自动保留期只能是 0–365 的整数' };
  }
  const value = Number(trimmed);
  if (value > RETENTION_MAX_DAYS) {
    return { ok: false, message: '自动保留期最多 365 天' };
  }
  return { ok: true, value };
}

/**
 * Unix 秒（[03 §2] 的 `REAL` 列）→ 本地日期时间。
 *
 * 空串 = 没有可用时间（`0` 表示从未检查过，[03 §2.4]），由调用方另给文案。
 * 与 `planView.formatClock` 分开：这里要日期，避免用户把"上次检查"看成今天。
 */
export function formatDateTime(seconds: number | null | undefined): string {
  if (typeof seconds !== 'number' || !Number.isFinite(seconds) || seconds <= 0) {
    return '';
  }
  const date = new Date(seconds * 1000);
  if (Number.isNaN(date.getTime())) {
    return '';
  }
  return date.toLocaleString('zh-CN', { hour12: false });
}

/** 保留期说明：`0` 与其它取值在界面上必须是两句不同的话（[09 §3.4] :141）。 */
export function retentionHint(days: number): string {
  return days === 0
    ? '0 = 关闭自动清理：不会按保留期删除任何缓存，手动「清理缓存」仍然可用'
    : `超过 ${days} 天的缓存会在清理时删除；手动「清理缓存」始终可用`;
}
