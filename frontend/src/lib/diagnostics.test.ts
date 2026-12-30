import { describe, expect, it } from 'vitest';

import { makeCacheStatus } from '../test/settingsFixture';
import {
  ADAPTER_STALE_MONTHS,
  ADAPTER_STALE_TIP,
  adapterCheck,
  adapterCheckOf,
  adapterCheckText,
  adapterSummary,
  cacheRows,
  DIAGNOSTIC_GROUPS,
  EXPORT_BYTE_LIMIT,
  EXPORT_FAILED_CODE,
  EXPORT_FAILED_TEXT,
  exportFailure,
  exportLimitText,
  EXTENSION_COPY_NOTE,
  formatTimestamp,
  mediaToolRows,
  PLAN_STATUS_ORDER,
  planCounts,
  proxyEnabledText,
  proxyModeText,
  proxyValueText,
  reviewStatusToCheck,
  SENSITIVE_NOTE,
  summaryText,
} from './diagnostics';

const NOW = new Date(2026, 11, 15);

describe('导出内容清单（A~N）', () => {
  it('恰好 14 组，字母 A~N 齐全，键名唯一', () => {
    expect(DIAGNOSTIC_GROUPS).toHaveLength(14);
    expect(DIAGNOSTIC_GROUPS.map((group) => group.letter).join('')).toBe('ABCDEFGHIJKLMN');
    expect(new Set(DIAGNOSTIC_GROUPS.map((group) => group.key)).size).toBe(14);
    for (const group of DIAGNOSTIC_GROUPS) {
      expect(group.title).not.toBe('');
      expect(group.content).not.toBe('');
    }
  });

  it('I 组写明日志尾部的口径，J 组不含目录路径', () => {
    const logs = DIAGNOSTIC_GROUPS.find((group) => group.key === 'logs');
    const cache = DIAGNOSTIC_GROUPS.find((group) => group.key === 'cache');

    expect(logs?.content).toContain('500');
    expect(cache?.content).toContain('不含目录路径');
  });
});

describe('导出体积与失败文案', () => {
  it('硬上限是 2 MiB（2097152 字节）', () => {
    expect(EXPORT_BYTE_LIMIT).toBe(2_097_152);
    expect(exportLimitText()).toContain('2.0 MB');
    expect(exportLimitText()).toContain('2097152');
  });

  it('稳定码用固定文案，不转发后端原文（[12 §3.4] E2/E3）', () => {
    const failure = exportFailure(EXPORT_FAILED_CODE, '无法写入 /Users/MSI/export/diag.json');

    expect(failure.code).toBe('diagnostics_export_failed');
    expect(failure.text).toBe(EXPORT_FAILED_TEXT);
    expect(failure.text).not.toContain('/Users/MSI');
  });

  it('其它失败原样显示消息；没有码就不编一个码出来', () => {
    expect(exportFailure('backend_missing', '桌面端未提供诊断导出接口')).toEqual({
      code: 'backend_missing',
      text: '桌面端未提供诊断导出接口',
    });
    expect(exportFailure(null, '导出目录不可写')).toEqual({ code: null, text: '导出目录不可写' });
  });

  it('常驻敏感说明不折叠', () => {
    expect(SENSITIVE_NOTE).toContain('Cookie');
    expect(SENSITIVE_NOTE).toContain('只发给可信的人');
  });
});

describe('适配器核对状态', () => {
  it('后端给了 reviewStatus 就以它为准（界面不另定阈值）', () => {
    expect(reviewStatusToCheck('reviewed')).toBe('checked');
    expect(reviewStatusToCheck('maybe_stale')).toBe('stale');
    expect(reviewStatusToCheck('unreviewed')).toBe('unchecked');
    expect(reviewStatusToCheck('别的值')).toBeNull();
    expect(reviewStatusToCheck(undefined)).toBeNull();

    expect(adapterCheckOf({ reviewStatus: 'maybe_stale', updatedFor: '2026-12' }, NOW)).toBe(
      'stale',
    );
    expect(adapterCheckOf({ reviewStatus: 'reviewed', updatedFor: null }, NOW)).toBe('checked');
  });

  it('后端没给时按 updatedFor 兜底：从未核对 / 12 个月内 / 超过即可能过期', () => {
    expect(adapterCheck(null, NOW)).toBe('unchecked');
    expect(adapterCheck('', NOW)).toBe('unchecked');
    expect(adapterCheck('2026-11', NOW)).toBe('checked');
    expect(adapterCheck('2025-12', NOW)).toBe('checked');
    expect(adapterCheck('2025-11', NOW)).toBe('stale');
    expect(adapterCheck('2024-01', NOW)).toBe('stale');
  });

  it('无效月份与乱码都按「尚未核对」，不猜', () => {
    expect(adapterCheck('2026-13', NOW)).toBe('unchecked');
    expect(adapterCheck('乱码', NOW)).toBe('unchecked');
    expect(adapterCheck('2026-06-01', NOW)).toBe('checked');
  });

  it('三态文案与 ⓘ 说明', () => {
    expect(adapterCheckText('checked')).toBe('已核对');
    expect(adapterCheckText('stale')).toBe('可能过期');
    expect(adapterCheckText('unchecked')).toBe('尚未核对');
    expect(ADAPTER_STALE_TIP).toContain(String(ADAPTER_STALE_MONTHS));
  });

  it('概览：总数 / 通用数 / 三态分布', () => {
    const summary = adapterSummary(
      [
        { id: 'a', reviewStatus: 'reviewed', isGeneric: false },
        { id: 'b', updatedFor: '2024-01', isGeneric: true },
        { id: 'c', updatedFor: null },
      ],
      NOW,
    );

    expect(summary.total).toBe(3);
    expect(summary.generic).toBe(1);
    expect(summary.checked).toBe(1);
    expect(summary.stale).toBe(1);
    expect(summary.unchecked).toBe(1);
    expect(summary.text).toBe('共 3 个 · 通用 1 个 · 已核对 1 · 可能过期 1 · 尚未核对 1');
  });
});

describe('卡片投影', () => {
  it('媒体工具固定四行；后端没给的那一行是「未接入」而不是「未就绪」', () => {
    const rows = mediaToolRows({
      ready: false,
      tools: [
        { name: 'ffmpeg', version: '7.1', ready: true },
        { name: 'yt-dlp', version: '', ready: false },
      ],
    });

    expect(rows.map((row) => row.name)).toEqual(['FFmpeg', 'FFprobe', 'yt-dlp', 'Deno']);
    expect(rows[0]).toEqual({
      name: 'FFmpeg',
      version: '7.1',
      ready: true,
      stale: null,
      ageDays: null,
      staleAfterDays: null,
    });
    expect(rows[1].ready).toBeNull();
    expect(rows[2].ready).toBe(false);
    expect(rows[3].ready).toBeNull();
    expect(mediaToolRows(null).every((row) => row.ready === null)).toBe(true);
  });

  it('版本新鲜度：后端给了才判「可能过期」，没给就是判断不了（不写「新鲜」）', () => {
    const rows = mediaToolRows({
      ready: true,
      tools: [
        {
          name: 'yt-dlp',
          version: '2026.06.09',
          ready: true,
          freshness: { ageDays: 200, stale: true, staleAfterDays: 90 },
        },
        { name: 'deno', version: '2.8.1', ready: true },
      ],
    });

    const ytdlp = rows.find((row) => row.name === 'yt-dlp');
    expect(ytdlp?.stale).toBe(true);
    expect(ytdlp?.ageDays).toBe(200);
    expect(ytdlp?.staleAfterDays).toBe(90);

    const deno = rows.find((row) => row.name === 'Deno');
    expect(deno?.stale).toBeNull();
    expect(deno?.ageDays).toBeNull();
  });

  it('缓存四组：临时 / 预览 / 调试素材 / 日志；读不到就整张卡不编数字', () => {
    const rows = cacheRows(makeCacheStatus({ tempBytes: 2048, tempPlans: 1, logFiles: 4 }));

    expect(rows.map((row) => row.label)).toEqual(['临时', '预览', '调试素材', '日志']);
    expect(rows[0]).toEqual({ label: '临时', bytes: 2048, files: 1, unit: '个计划目录' });
    expect(rows[3].files).toBe(4);
    expect(cacheRows(null)).toEqual([]);
  });

  it('代理模式中文；未知取值原样，未接入写「未接入」', () => {
    expect(proxyModeText('auto')).toBe('自动');
    expect(proxyModeText('direct')).toBe('直连');
    expect(proxyModeText('manual')).toBe('手动');
    expect(proxyModeText('pac')).toBe('pac');
    expect(proxyModeText(null)).toBe('未接入');
  });

  it('系统代理三项：是否启用 / 本次取字节的代理路径 / 重定向策略', () => {
    expect(proxyEnabledText(true)).toBe('已启用');
    expect(proxyEnabledText(false)).toBe('未启用');
    expect(proxyEnabledText(undefined)).toBe('未接入');
    // 取值原样显示，界面不另编中文名
    expect(proxyValueText('system')).toBe('system');
    expect(proxyValueText('direct')).toBe('direct');
    expect(proxyValueText('same_registrable_domain')).toBe('same_registrable_domain');
    expect(proxyValueText(undefined)).toBe('未接入');
    expect(proxyValueText('')).toBe('未接入');
  });

  it('导出时间：无效值给空串，不显示 Invalid Date', () => {
    expect(formatTimestamp('')).toBe('');
    expect(formatTimestamp(null)).toBe('');
    expect(formatTimestamp('不是时间')).toBe('');
    expect(formatTimestamp('2026-12-13T10:15:00Z')).not.toBe('');
  });
});

describe('计划计数与错误码前五', () => {
  it('五种状态键齐全；错误码只统计 failed 且有码的', () => {
    const counts = planCounts(
      [
        { status: 'failed', errorCode: 'download_failed' },
        { status: 'failed', errorCode: 'download_failed' },
        { status: 'failed', errorCode: 'context_expired' },
        { status: 'failed' },
        { status: 'completed' },
        { status: 'running' },
      ],
      6,
    );

    expect(Object.keys(counts.byStatus).sort()).toEqual([...PLAN_STATUS_ORDER].sort());
    expect(counts.byStatus.failed).toBe(4);
    expect(counts.byStatus.completed).toBe(1);
    expect(counts.byStatus.queued).toBe(0);
    expect(counts.sampled).toBe(6);
    expect(counts.total).toBe(6);
    expect(counts.topErrors).toEqual([
      ['download_failed', 2],
      ['context_expired', 1],
    ]);
  });

  it('错误码按次数降序，最多给五条', () => {
    const items = Array.from({ length: 8 }, (_, index) => ({
      status: 'failed',
      errorCode: 'code_' + index,
    }));
    items.push({ status: 'failed', errorCode: 'code_0' });

    const counts = planCounts(items, null);

    expect(counts.topErrors).toHaveLength(5);
    expect(counts.topErrors[0]).toEqual(['code_0', 2]);
    expect(counts.total).toBeNull();
  });
});

describe('复制摘要文本', () => {
  const base = {
    version: '2.0.0',
    apiProtocol: 1,
    connection: '已连接',
    eagle: '可用',
    tools: [
      {
        name: 'FFmpeg',
        version: '7.1',
        ready: true,
        stale: null,
        ageDays: null,
        staleAfterDays: null,
      },
      {
        name: 'FFprobe',
        version: '',
        ready: null,
        stale: null,
        ageDays: null,
        staleAfterDays: null,
      },
    ],
    adapters: '共 1 个 · 通用 0 个 · 已核对 1 · 可能过期 0 · 尚未核对 0',
    capture: '捕获中 · 候选 2 · 证书已安装',
    missing: ['日志尾部'],
    plans: planCounts([{ status: 'failed', errorCode: 'download_failed' }], 1),
  };

  it('含版本、连接、工具、适配器、捕获、计划计数与错误码前五', () => {
    const text = summaryText(base);

    expect(text).toContain('留底下载器诊断摘要');
    expect(text).toContain('版本：2.0.0（API 协议 1）');
    expect(text).toContain('连接：已连接 · Eagle：可用');
    expect(text).toContain('FFmpeg 7.1 就绪');
    expect(text).toContain('FFprobe 未接入');
    expect(text).toContain('站点适配器：共 1 个');
    expect(text).toContain('捕获：捕获中 · 候选 2 · 证书已安装');
    expect(text).toContain('计划计数（1 条）');
    expect(text).toContain('错误码前五（1 条）：download_failed × 1');
    expect(text).toContain('未接入：日志尾部');
    expect(text).toContain(EXTENSION_COPY_NOTE);
  });

  it('解析器过期时摘要如实写出天数', () => {
    const text = summaryText({
      ...base,
      tools: [
        {
          name: 'yt-dlp',
          version: '2026.06.09',
          ready: true,
          stale: true,
          ageDays: 200,
          staleAfterDays: 90,
        },
      ],
    });

    expect(text).toContain('yt-dlp 2026.06.09 就绪 可能过期（已 200 天）');
  });

  it('不含任何地址、路径与凭据', () => {
    const text = summaryText(base);

    expect(text).not.toMatch(/https?:\/\//);
    expect(text).not.toContain('sourceUrl');
    expect(text).not.toContain('Cookie');
  });

  it('读不到的项目如实写「未接入」/「未读取」，不编 0', () => {
    const text = summaryText({
      ...base,
      version: '',
      apiProtocol: null,
      tools: [],
      adapters: null,
      capture: '未接入',
      plans: null,
      missing: [],
    });

    expect(text).toContain('版本：未知（API 协议 未知）');
    expect(text).toContain('媒体工具：未接入');
    expect(text).toContain('站点适配器：未接入');
    expect(text).toContain('计划计数：未读取');
    expect(text).not.toContain('未接入：');
  });
});
