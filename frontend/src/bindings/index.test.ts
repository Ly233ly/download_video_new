import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  captureCandidates,
  captureCertStatus,
  captureReacquire,
  captureStart,
  captureState,
  diagnosticsExport,
  getTheme,
  hasDiagnosticsBindings,
  hasPlanBindings,
  hasWechatBindings,
  isBindingAvailable,
  mediaHealth,
  planCreate,
  planCreateFromCandidate,
  planGet,
  planOpenOutput,
  planRemove,
  plansList,
  planStop,
  sitesList,
  subscribeCaptureCandidate,
  subscribeCaptureState,
  subscribePlanChanged,
  subscribePlanProgress,
  subscribePlansChanged,
  subscribeSettingsChanged,
} from './index';

/**
 * 绑定层是**唯一**调用 Wails 的地方（[16 §3.1] 的 S1），所以这里用假的
 * `window.go.ui.UI` 与 `window.runtime` 覆盖它，不需要真实后端。
 */
interface FakeRuntime {
  EventsOn(name: string, callback: (...args: unknown[]) => void): () => void;
}

interface FakeGlobals {
  go?: { ui?: { UI?: Record<string, unknown> } };
  runtime?: FakeRuntime;
}

const globals = globalThis as unknown as FakeGlobals;

function setBackend(methods: Record<string, unknown>): void {
  globals.go = { ui: { UI: methods } };
  globals.runtime = { EventsOn: vi.fn(() => () => {}) };
}

afterEach(() => {
  delete globals.go;
  delete globals.runtime;
});

describe('绑定层 · 计划方法', () => {
  it('后端缺席时给出明确结果，不抛未捕获异常', async () => {
    delete globals.go;

    expect(hasPlanBindings()).toBe(false);
    expect(await plansList({ statuses: [], offset: 0, limit: 10 })).toEqual({
      ok: false,
      message: '桌面端未提供任务列表接口',
    });
  });

  it('后端方法未落地时 hasPlanBindings() 为 false（缺一个计划方法就算不可用）', () => {
    globals.runtime = { EventsOn: vi.fn(() => () => {}) };
    globals.go = { ui: { UI: { GetTheme: vi.fn() } } };

    expect(hasPlanBindings()).toBe(false);
  });

  it('方法齐全时 hasPlanBindings() 为 true', () => {
    setBackend({ PlansList: vi.fn(async () => ({ items: [] })) });

    expect(hasPlanBindings()).toBe(true);
  });

  it('异常被转成 Result 的失败分支，不静默吞错', async () => {
    setBackend({
      PlanStop: vi.fn(async () => {
        throw new Error('该任务当前不可停止');
      }),
    });

    expect(await planStop('a')).toEqual({ ok: false, message: '该任务当前不可停止' });
  });

  it('后端抛出非 Error 值时同样给出可读消息', async () => {
    setBackend({
      PlanRemove: vi.fn(async () => {
        throw '任务不存在';
      }),
    });

    expect(await planRemove('a')).toEqual({ ok: false, message: '任务不存在' });
  });

  it('列表载荷没有 items 数组时明确报错，而不是当成空列表', async () => {
    setBackend({ PlansList: vi.fn(async () => ({ rows: [] })) });

    expect(await plansList({ statuses: [], offset: 0, limit: 10 })).toEqual({
      ok: false,
      message: '桌面端返回了无法识别的任务列表',
    });
  });

  it('列表方法把查询参数原样传给后端（B3：必须显式给 offset/limit）', async () => {
    const PlansList = vi.fn(async () => ({ items: [], total: 0, offset: 0, limit: 200 }));
    setBackend({ PlansList });

    const result = await plansList({ statuses: ['failed'], offset: 0, limit: 200 });

    expect(result.ok).toBe(true);
    // 键名与 Go 侧 `PlansListRequest` 的 json tag 一致（statuses / offset / limit）
    expect(PlansList).toHaveBeenCalledWith({ statuses: ['failed'], offset: 0, limit: 200 });
  });

  it('单条记录缺少关键判别字段时明确报错（不把半成品当成功）', async () => {
    setBackend({ PlanGet: vi.fn(async () => ({ outputName: '缺 id 与 status' })) });

    expect(await planGet('a')).toEqual({
      ok: false,
      message: '桌面端返回了无法识别的任务记录',
    });
  });

  it('未知状态值也判为无法识别，不把脏数据当成功', async () => {
    setBackend({ PlanGet: vi.fn(async () => ({ id: 'a', status: 'done' })) });

    expect(await planGet('a')).toEqual({
      ok: false,
      message: '桌面端返回了无法识别的任务记录',
    });
  });

  it('创建计划把请求对象原样传给后端', async () => {
    const PlanCreate = vi.fn(async () => ({ id: 'a', status: 'queued' }));
    setBackend({ PlanCreate });
    // 键名与 Go 侧 `CreatePlanRequest` 的字段名一致（那边没有 json tag，按大小写不敏感匹配）
    const request = {
      url: 'https://example.com/a.mp4',
      mediaKind: 'direct' as const,
      outputName: 'a',
      outputContainer: 'mp4' as const,
      mergeMode: 'single' as const,
    };

    const result = await planCreate(request);

    expect(result.ok).toBe(true);
    expect(PlanCreate).toHaveBeenCalledWith(request);
  });

  it('打开所在文件夹在后端未落地该方法时明确报错（不假装成功）', async () => {
    setBackend({ PlanGet: vi.fn() });

    expect(await planOpenOutput('a')).toEqual({
      ok: false,
      message: '桌面端未提供打开所在文件夹接口',
    });
  });

  it('打开所在文件夹成功时返回 ok（失败必须让调用方看到）', async () => {
    setBackend({ PlanOpenOutput: vi.fn(async () => undefined) });

    expect(await planOpenOutput('a')).toEqual({ ok: true, value: undefined });
  });

  it('主题读取仍然工作（既有能力不被改坏）', async () => {
    setBackend({ GetTheme: vi.fn(async () => 'dark') });

    expect(await getTheme()).toEqual({ ok: true, value: 'dark' });
  });
});

describe('绑定层 · 事件订阅', () => {
  /** 装一个假的事件通道，返回"按事件名发载荷"的入口。 */
  function captureEvents(): (eventName: string, ...args: unknown[]) => void {
    const handlers = new Map<string, (...args: unknown[]) => void>();
    globals.runtime = {
      EventsOn: (name, callback) => {
        handlers.set(name, callback);
        return () => {};
      },
    };
    return (eventName, ...args) => {
      handlers.get(eventName)?.(...args);
    };
  }

  it('三个事件各自订阅，返回取消函数（[16 §3.1]）', () => {
    const off = vi.fn();
    const subscribed: string[] = [];
    const EventsOn = vi.fn((name: string, callback: (...args: unknown[]) => void) => {
      subscribed.push(name);
      expect(typeof callback).toBe('function');
      return off;
    });
    globals.runtime = { EventsOn };

    expect(subscribePlanChanged(() => {})).toBe(off);
    expect(subscribePlansChanged(() => {})).toBe(off);
    expect(subscribePlanProgress(() => {})).toBe(off);
    expect(subscribed).toEqual(['planChanged', 'plansChanged', 'planProgress']);
  });

  it('settingsChanged 单独订阅（[04 §4.1]：载荷为空对象，只要"变了"这个事实）', () => {
    const off = vi.fn();
    const subscribed: string[] = [];
    const EventsOn = vi.fn((name: string, callback: (...args: unknown[]) => void) => {
      subscribed.push(name);
      expect(typeof callback).toBe('function');
      return off;
    });
    globals.runtime = { EventsOn };
    const handler = vi.fn();

    expect(subscribeSettingsChanged(handler)).toBe(off);
    expect(subscribed).toEqual(['settingsChanged']);

    const emit = captureEvents();
    subscribeSettingsChanged(handler);
    emit('settingsChanged', {});

    expect(handler).toHaveBeenCalledTimes(1);
  });

  it('planChanged 只把 id 交给上层（[04 §4.1]）', () => {
    const emit = captureEvents();
    const handler = vi.fn();
    subscribePlanChanged(handler);

    emit('planChanged', { id: 'plan-1' });

    expect(handler).toHaveBeenCalledWith('plan-1');
  });

  it('载荷非法时忽略这一次，不让坏载荷打断订阅', () => {
    const emit = captureEvents();
    const changed = vi.fn();
    const progress = vi.fn();
    subscribePlanChanged(changed);
    subscribePlanProgress(progress);

    emit('planChanged', { nope: true });
    emit('planChanged', null);
    emit('planChanged', { id: '' });
    emit('planProgress', { id: 'a', status: 'unknown' });
    emit('planProgress', 'not-an-object');

    expect(changed).not.toHaveBeenCalled();
    expect(progress).not.toHaveBeenCalled();
  });

  it('planProgress 的完整记录直接交给上层（[04 §4.2]）', () => {
    const emit = captureEvents();
    const handler = vi.fn();
    subscribePlanProgress(handler);
    const view = { id: 'a', status: 'running', progress: 42 };

    emit('planProgress', view);

    expect(handler).toHaveBeenCalledWith(view);
  });

  it('事件通道缺席时返回可调用的空取消函数（卸载时不会炸）', () => {
    delete globals.runtime;

    const off = subscribePlanChanged(() => {});

    expect(() => off()).not.toThrow();
  });
});

describe('绑定层 · 视频号捕获与诊断', () => {
  /** 装一个假的事件通道，返回「按事件名发载荷」的入口。 */
  function emitEvents(): (eventName: string, ...args: unknown[]) => void {
    const handlers = new Map<string, (...args: unknown[]) => void>();
    globals.runtime = {
      EventsOn: (name, callback) => {
        handlers.set(name, callback);
        return () => {};
      },
    };
    return (eventName, ...args) => {
      handlers.get(eventName)?.(...args);
    };
  }

  it('稳定码从后端消息里摘出来（只认 capture_ / diagnostics_ 前缀）', async () => {
    setBackend({
      CaptureStart: vi.fn(async () => {
        throw 'capture_start_failed: 端口被占用';
      }),
      DiagnosticsExport: vi.fn(async () => {
        throw new Error('diagnostics_export_failed: 无法写入目录');
      }),
    });

    expect(await captureStart()).toEqual({
      ok: false,
      message: 'capture_start_failed: 端口被占用',
      code: 'capture_start_failed',
    });
    expect(await diagnosticsExport()).toEqual({
      ok: false,
      message: 'diagnostics_export_failed: 无法写入目录',
      code: 'diagnostics_export_failed',
    });
  });

  it('既有方法的失败不带 code（不改变既有返回形状）', async () => {
    setBackend({
      PlanStop: vi.fn(async () => {
        throw new Error('该任务当前不可停止');
      }),
    });

    expect(await planStop('a')).toEqual({ ok: false, message: '该任务当前不可停止' });
  });

  it('捕获状态：缺两个计数就判为无法识别，不拿 0 冒充', async () => {
    setBackend({ CaptureState: vi.fn(async () => ({ phase: 'capturing' })) });

    expect(await captureState()).toEqual({
      ok: false,
      message: '桌面端返回了无法识别的捕获状态',
    });
  });

  it('捕获状态：proxyLost / proxyNotice / proxyStats 十项按 JSON 名解析', async () => {
    setBackend({
      CaptureState: vi.fn(async () => ({
        phase: 'capturing',
        candidateCount: 0,
        observationCount: 1,
        proxyApplied: true,
        proxyLost: true,
        proxyNotice: '系统代理已被其他软件改写',
        proxyStats: {
          connectionsHandled: 1,
          activeConnections: 2,
          peakConnections: 3,
          rejectedConnections: 4,
          tlsIntercepted: 5,
          tlsFailed: 6,
          bridgeServed: 7,
          htmlInjected: 8,
          scriptsInstrumented: 9,
          upstreamFailures: 10,
        },
      })),
    });

    const result = await captureState();

    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value.proxyApplied).toBe(true);
      // 现场事实与写入事实分开读：两者同时为 true 也都照实保留（[04 §3.3.6]）。
      expect(result.value.proxyLost).toBe(true);
      expect(result.value.proxyNotice).toBe('系统代理已被其他软件改写');
      expect(result.value.proxyStats).toEqual({
        connectionsHandled: 1,
        activeConnections: 2,
        peakConnections: 3,
        rejectedConnections: 4,
        tlsIntercepted: 5,
        tlsFailed: 6,
        bridgeServed: 7,
        htmlInjected: 8,
        scriptsInstrumented: 9,
        upstreamFailures: 10,
      });
    }
  });

  it('捕获状态：老载荷缺三个新字段仍可解析——proxyLost=false、proxyNotice=null、十项全 0', async () => {
    setBackend({
      CaptureState: vi.fn(async () => ({
        phase: 'capturing',
        candidateCount: 2,
        observationCount: 7,
        proxyApplied: true,
      })),
    });

    const result = await captureState();

    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value.proxyLost).toBe(false);
      expect(result.value.proxyNotice).toBeNull();
      expect(result.value.proxyStats).toEqual({
        connectionsHandled: 0,
        activeConnections: 0,
        peakConnections: 0,
        rejectedConnections: 0,
        tlsIntercepted: 0,
        tlsFailed: 0,
        bridgeServed: 0,
        htmlInjected: 0,
        scriptsInstrumented: 0,
        upstreamFailures: 0,
      });
    }
  });

  it('捕获状态：proxyStats 不是对象或含非整数时按 0 处理，不抛异常也不拿字符串冒充', async () => {
    setBackend({
      CaptureState: vi.fn(async () => ({
        phase: 'capturing',
        candidateCount: 0,
        observationCount: 0,
        proxyStats: {
          bridgeServed: '3',
          htmlInjected: 1.5,
          upstreamFailures: -2,
          connectionsHandled: 11,
        },
      })),
    });

    const result = await captureState();

    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value.proxyStats.connectionsHandled).toBe(11);
      expect(result.value.proxyStats.bridgeServed).toBe(0);
      expect(result.value.proxyStats.htmlInjected).toBe(0);
      expect(result.value.proxyStats.upstreamFailures).toBe(0);
    }

    setBackend({
      CaptureState: vi.fn(async () => ({
        phase: 'capturing',
        candidateCount: 0,
        observationCount: 0,
        proxyStats: '不是对象',
      })),
    });

    const broken = await captureState();
    expect(broken.ok).toBe(true);
    if (broken.ok) {
      expect(broken.value.proxyStats.bridgeServed).toBe(0);
    }
  });

  it('重新接管流量：无入参调用 CaptureReacquire，返回的状态原样解析', async () => {
    const CaptureReacquire = vi.fn(async () => ({
      phase: 'capturing',
      candidateCount: 0,
      observationCount: 0,
      proxyApplied: true,
      proxyLost: false,
      proxyNotice: null,
      proxyStats: { bridgeServed: 3 },
    }));
    setBackend({ CaptureReacquire });

    const result = await captureReacquire();

    expect(CaptureReacquire).toHaveBeenCalledTimes(1);
    expect(CaptureReacquire.mock.calls[0]).toHaveLength(0);
    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value.proxyLost).toBe(false);
      expect(result.value.proxyNotice).toBeNull();
      expect(result.value.proxyStats.bridgeServed).toBe(3);
    }
  });

  it('重新接管流量：方法缺席时给出明确结果，且不进入后端就绪判定', async () => {
    setBackend({
      CaptureState: vi.fn(),
      CaptureCandidates: vi.fn(),
      CaptureStart: vi.fn(),
      CaptureStop: vi.fn(),
    });

    // 老后端缺这个方法：整页仍必须可用，就绪判定不受影响。
    expect(hasWechatBindings()).toBe(true);
    expect(await captureReacquire()).toEqual({
      ok: false,
      message: '桌面端未提供重新接管流量接口',
      code: 'backend_missing',
    });
  });

  it('重新接管流量：失败时带稳定码，不静默当成功', async () => {
    setBackend({
      CaptureReacquire: vi.fn(async () => {
        throw new Error('capture_upstream_unresolvable: 上游无法安全解析');
      }),
    });

    expect(await captureReacquire()).toEqual({
      ok: false,
      message: 'capture_upstream_unresolvable: 上游无法安全解析',
      code: 'capture_upstream_unresolvable',
    });
  });

  it('候选：只取视图字段，地址、解密键与封面一律丢弃', async () => {
    setBackend({
      CaptureCandidates: vi.fn(async () => [
        {
          id: 'c1',
          objectId: 'obj-1',
          title: '标题',
          variants: [{ id: 'v1', qualityLabel: '1080P' }],
          url: 'https://example.com/a.mp4',
          decodeKey: 'decode_key=x',
          coverUrl: 'https://example.com/cover.jpg',
        },
        { title: '缺 id 的脏数据' },
      ]),
    });

    const result = await captureCandidates();

    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value).toHaveLength(1);
      expect(result.value[0].id).toBe('c1');
      // B-714：原画只能是后端明确声明的 true，缺字段一律按 false
      expect(result.value[0].variants[0].isOriginal).toBe(false);
      const serialized = JSON.stringify(result.value);
      expect(serialized).not.toContain('http');
      expect(serialized).not.toContain('decode_key');
    }
  });

  it('从候选建计划：入参原样只有两个 ID', async () => {
    const PlanCreateFromCandidate = vi.fn(async () => ({ id: 'p1', status: 'queued' }));
    setBackend({ PlanCreateFromCandidate });

    await planCreateFromCandidate({ candidateId: 'c1', variantId: 'v1' });

    expect(PlanCreateFromCandidate).toHaveBeenCalledWith({ candidateId: 'c1', variantId: 'v1' });
  });

  it('证书状态：installed 必须是布尔', async () => {
    setBackend({ CaptureCertStatus: vi.fn(async () => ({ fingerprint: 'A1' })) });

    expect(await captureCertStatus()).toEqual({
      ok: false,
      message: '桌面端返回了无法识别的证书状态',
    });
  });

  it('导出结果：truncated / truncations 可选；缺 fileName 判为无法识别；路径不进视图', async () => {
    setBackend({
      DiagnosticsExport: vi.fn(async () => ({
        fileName: 'a.json',
        createdAt: '2026-12-13T10:15:00Z',
        bytes: 1024,
        truncated: true,
        truncations: [{ group: 'logs', bytes: 512 }],
        path: '/Users/MSI/export/a.json',
      })),
    });

    const result = await diagnosticsExport();
    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value.truncated).toBe(true);
      expect(result.value.truncations).toEqual([{ group: 'logs', bytes: 512 }]);
      expect(JSON.stringify(result.value)).not.toContain('/Users/MSI');
    }

    setBackend({ DiagnosticsExport: vi.fn(async () => ({ createdAt: '', bytes: 1 })) });
    expect(await diagnosticsExport()).toEqual({
      ok: false,
      message: '桌面端返回了无法识别的导出结果',
    });
  });

  it('媒体工具状态：三项系统代理字段可选解析，缺失即不写入', async () => {
    setBackend({
      MediaHealth: vi.fn(async () => ({
        ready: true,
        tools: [{ name: 'FFmpeg', version: '7.1', ready: true }],
        systemProxyEnabled: false,
        fetchProxyMode: 'system',
        fetchRedirectPolicy: 'same_registrable_domain',
      })),
    });

    const full = await mediaHealth();
    expect(full.ok).toBe(true);
    if (full.ok) {
      expect(full.value.systemProxyEnabled).toBe(false);
      expect(full.value.fetchProxyMode).toBe('system');
      expect(full.value.fetchRedirectPolicy).toBe('same_registrable_domain');
    }

    setBackend({ MediaHealth: vi.fn(async () => ({ ready: true, tools: [] })) });
    const bare = await mediaHealth();
    expect(bare.ok).toBe(true);
    if (bare.ok) {
      expect(bare.value.systemProxyEnabled).toBeUndefined();
      expect(bare.value.fetchProxyMode).toBeUndefined();
      expect(bare.value.fetchRedirectPolicy).toBeUndefined();
    }
  });

  it('站点规则：isGeneric / hostRuleCount / reviewStatus 都读到；未知核对状态不认', async () => {
    setBackend({
      SitesList: vi.fn(async () => [
        {
          id: 'bilibili',
          name: '哔哩哔哩',
          updatedFor: '2026-11',
          isGeneric: true,
          hostRuleCount: 12,
          reviewStatus: 'maybe_stale',
        },
        { id: 'x', reviewStatus: '别的值' },
      ]),
    });

    const result = await sitesList();
    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.value[0].isGeneric).toBe(true);
      expect(result.value[0].hostRuleCount).toBe(12);
      expect(result.value[0].reviewStatus).toBe('maybe_stale');
      expect(result.value[0].name).toBe('哔哩哔哩');
      // 不认识的核对状态不猜：留空，界面才按 updatedFor 兜底
      expect(result.value[1].reviewStatus).toBeUndefined();
    }
  });

  it('方法缺席时区分「未接入」与「读取失败」', async () => {
    setBackend({ CaptureState: vi.fn() });
    expect(isBindingAvailable('CaptureState')).toBe(true);
    expect(isBindingAvailable('MediaHealth')).toBe(false);

    setBackend({});
    expect(await captureState()).toEqual({
      ok: false,
      message: '桌面端未提供视频号捕获状态接口',
      code: 'backend_missing',
    });
  });

  it('捕获与诊断的可用性判断（缺一个方法就算不可用）', () => {
    setBackend({
      CaptureState: vi.fn(),
      CaptureCandidates: vi.fn(),
      CaptureStart: vi.fn(),
      CaptureStop: vi.fn(),
    });
    expect(hasWechatBindings()).toBe(true);

    setBackend({ CaptureState: vi.fn() });
    expect(hasWechatBindings()).toBe(false);

    setBackend({ DiagnosticsExport: vi.fn(), DiagnosticsOpenDir: vi.fn() });
    expect(hasDiagnosticsBindings()).toBe(true);

    setBackend({ DiagnosticsExport: vi.fn() });
    expect(hasDiagnosticsBindings()).toBe(false);
  });

  it('captureState / captureCandidate 各自订阅，载荷非法时忽略这一次', () => {
    const emit = emitEvents();
    const state = vi.fn();
    const candidate = vi.fn();
    subscribeCaptureState(state);
    subscribeCaptureCandidate(candidate);

    emit('captureState', { phase: 'capturing', candidateCount: 1, observationCount: 2 });
    emit('captureCandidate', { id: 'c1', objectId: 'obj-1' });
    emit('captureState', { phase: '不存在的阶段' });
    emit('captureCandidate', { title: '缺 id' });

    expect(state).toHaveBeenCalledTimes(1);
    expect(candidate).toHaveBeenCalledTimes(1);
    expect(candidate.mock.calls[0][0].id).toBe('c1');
  });
});
