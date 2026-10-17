import { describe, expect, it } from 'vitest';

import type { SettingsPatch } from '../bindings';
import {
  RETENTION_MAX_DAYS,
  SUBMITTABLE_KEYS,
  changedPatch,
  formatDateTime,
  parseRetentionDays,
  patchIsEmpty,
  proxyProblem,
  retentionHint,
} from './settings';
import { makeSettings } from '../test/settingsFixture';

describe('changedPatch：只提交真正改动过的键', () => {
  // 同值不提交：`SettingsUpdate` 的补丁必须"最小"，否则 30 天没动过的保留期也会被写一次。
  it('同值不提交（只挑出真正改了的那一个键）', () => {
    const view = makeSettings({ proxyUrl: 'http://127.0.0.1:7890' });

    const patch = changedPatch(view, {
      proxyMode: view.proxyMode,
      proxyUrl: 'http://127.0.0.1:7890',
      cacheRetentionDays: view.cacheRetentionDays,
    });

    expect(patch).toEqual({});
  });

  it('草稿里没出现的键不提交', () => {
    const view = makeSettings({ proxyUrl: '' });

    const patch = changedPatch(view, { proxyUrl: 'http://127.0.0.1:7890' });

    expect(patch).toEqual({ proxyUrl: 'http://127.0.0.1:7890' });
    expect('proxyMode' in patch).toBe(false);
    expect('cacheRetentionDays' in patch).toBe(false);
  });

  it('改动过的键逐条出现，`0` 这种"假值"也不能被漏掉（B-215 同款）', () => {
    const view = makeSettings({ proxyMode: 'auto', proxyUrl: '', cacheRetentionDays: 30 });

    const patch = changedPatch(view, {
      proxyMode: 'manual',
      proxyUrl: 'http://127.0.0.1:7890',
      cacheRetentionDays: 0,
    });

    expect(patch).toEqual({
      proxyMode: 'manual',
      proxyUrl: 'http://127.0.0.1:7890',
      cacheRetentionDays: 0,
    });
  });

  // `changedPatch` 只认 `SUBMITTABLE_KEYS` 里的键：页面输入框的 `retentionText` **不在**其中，
  // 混进来也会被无视（store 先 `parseRetentionDays()` 转成数字再调用）。这里把这条边界钉住。
  it('只认 `SUBMITTABLE_KEYS`：草稿里多出的键一律不进补丁', () => {
    const view = makeSettings({ cacheRetentionDays: 30 });
    // 故意混进一个不属于 `SettingsPatch` 的键，模拟"调用方传了多余字段"（类型层不允许，故断言）。
    const extraDraft = {
      retentionText: '7',
      cacheRetentionDays: 7,
    } as unknown as Partial<SettingsPatch>;

    expect(changedPatch(view, extraDraft)).toEqual({ cacheRetentionDays: 7 });
  });

  it('`SUBMITTABLE_KEYS` 不含后端只读的键（B-220：桌面端不回写扩展设置）', () => {
    expect(SUBMITTABLE_KEYS).not.toContain('browserDownloadMode');
    expect(SUBMITTABLE_KEYS).not.toContain('extensionOrigin');
    expect(SUBMITTABLE_KEYS).not.toContain('lastUpdateCheck');
  });
});

describe('patchIsEmpty', () => {
  it('空对象为真，哪怕只带一个键也为假', () => {
    expect(patchIsEmpty({})).toBe(true);
    expect(patchIsEmpty({ proxyUrl: '' })).toBe(false);
  });

  // 实现是 `Object.keys(patch).length === 0`：**键存在**就不算空，哪怕值是 `undefined`。
  // 这条边界值得钉住——store 判断"有没有改动"靠的就是它。
  it('键存在就不算空（`{proxyUrl: undefined}` 仍为假）', () => {
    const patch: SettingsPatch = { proxyUrl: undefined };

    expect(patchIsEmpty(patch)).toBe(false);
  });
});

describe('proxyProblem：代理模式的三个分支', () => {
  // manual 是唯一要求填地址的模式。
  it('手动模式空地址 → 报错', () => {
    expect(proxyProblem('manual', '')).toBe('手动代理模式必须填写地址');
    expect(proxyProblem('manual', '   ')).toBe('手动代理模式必须填写地址');
  });

  it('非 http(s) 地址 → 报错（含 socks5 与漏写协议的写法）', () => {
    expect(proxyProblem('manual', 'socks5://127.0.0.1:1080')).toBe(
      '代理地址必须以 http:// 或 https:// 开头',
    );
    expect(proxyProblem('manual', '127.0.0.1:7890')).toBe(
      '代理地址必须以 http:// 或 https:// 开头',
    );
  });

  // auto / direct 不需要地址：留空是正常状态，不能拦下来。
  it('自动与直连模式下空地址 → 通过', () => {
    expect(proxyProblem('auto', '')).toBeNull();
    expect(proxyProblem('direct', '')).toBeNull();
  });

  it('合法的 http(s) 地址 → 通过（大小写不敏感）', () => {
    expect(proxyProblem('manual', 'http://127.0.0.1:7890')).toBeNull();
    expect(proxyProblem('manual', 'HTTPS://proxy.example.com:8080')).toBeNull();
  });
});

describe('parseRetentionDays：0–365 的整数', () => {
  it('边界值 0 与 365 合法（0 = 关闭自动清理）', () => {
    expect(parseRetentionDays('0')).toEqual({ ok: true, value: 0 });
    expect(parseRetentionDays(String(RETENTION_MAX_DAYS))).toEqual({
      ok: true,
      value: RETENTION_MAX_DAYS,
    });
    expect(RETENTION_MAX_DAYS).toBe(365);
  });

  it('366 超出上限 → 报错', () => {
    expect(parseRetentionDays('366')).toEqual({ ok: false, message: '自动保留期最多 365 天' });
  });

  it('空串与纯空白 → 报错（不能静默当成 0）', () => {
    expect(parseRetentionDays('')).toEqual({
      ok: false,
      message: '请填写自动保留期（0–365 天）',
    });
    expect(parseRetentionDays('   ')).toEqual({
      ok: false,
      message: '请填写自动保留期（0–365 天）',
    });
  });

  it('小数 / 非数字 / 负数 → 报错，且不把它们截断成整数', () => {
    for (const raw of ['3.5', 'abc', '-1']) {
      expect(parseRetentionDays(raw)).toEqual({
        ok: false,
        message: '自动保留期只能是 0–365 的整数',
      });
    }
  });

  it('前导零与多余空白按整数解析（"030" 就是 30）', () => {
    expect(parseRetentionDays('030')).toEqual({ ok: true, value: 30 });
    expect(parseRetentionDays(' 7 ')).toEqual({ ok: true, value: 7 });
  });
});

describe('formatDateTime：没有时间就给空串', () => {
  // 0 是"从未检查更新"的哨兵值，不能渲染成 1970 年。
  it('0 / null / undefined 都返回空串', () => {
    expect(formatDateTime(0)).toBe('');
    expect(formatDateTime(null)).toBe('');
    expect(formatDateTime(undefined)).toBe('');
  });

  it('负数与非有限值也返回空串（不显示坏时间）', () => {
    expect(formatDateTime(-1)).toBe('');
    expect(formatDateTime(Number.NaN)).toBe('');
    expect(formatDateTime(Number.POSITIVE_INFINITY)).toBe('');
  });

  it('有效秒级时间戳给出非空且区分度正确的文案', () => {
    const one = formatDateTime(1_700_000_000);
    const two = formatDateTime(1_700_000_060);

    expect(one).not.toBe('');
    expect(two).not.toBe('');
    expect(two).not.toBe(one);
  });
});

describe('retentionHint：0 天必须改口径', () => {
  // B-215 的同类要求：0 不是"保留 0 天"，而是"关闭自动清理"。
  it('0 与 30 是两句不同的话', () => {
    const zero = retentionHint(0);
    const thirty = retentionHint(30);

    expect(zero).not.toBe(thirty);
    expect(zero).toContain('关闭自动清理');
    expect(zero).toContain('手动');
    expect(thirty).toContain('30');
  });

  it('0 那句明确说明"手动清理仍可用"，避免被读成关掉一切清理', () => {
    const zero = retentionHint(0);

    expect(zero).toContain('关闭自动清理');
    expect(zero).toContain('不会按保留期删除');
    expect(zero).toContain('手动');
    expect(zero).toContain('仍然可用');
  });
});
