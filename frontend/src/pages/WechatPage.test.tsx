import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { CapturePhase, CaptureState, CertStatus } from '../bindings';
import {
  BRIDGE_IDLE_NOTICE,
  BRIDGE_MISSING_NOTICE,
  CERT_CONFIRM_TEXT,
  CONFLICT_TEXT,
  PROXY_STAT_FIELDS,
  SCRIPT_UPGRADE_NOTICE,
  UNCONFIRMED_STEPS,
  UNCONFIRMED_TITLE,
} from '../lib/wechat';
import { useWechatStore } from '../stores/wechat';
import {
  makeCandidate,
  makeCaptureState,
  makeCertStatus,
  makeProxyStats,
} from '../test/wechatFixture';
import { WechatPage } from './WechatPage';

/**
 * 打桩方式与 `SettingsPage.test.tsx` 一致：只摆出 `globalThis.go.ui.UI` 与
 * `globalThis.runtime.EventsOn`，不替换 `../bindings` 模块——页面 → store → 绑定层
 * 整条链路都是真的（[16 §3.1] S1）。
 */
interface FakeGlobals {
  go?: { ui?: { UI?: Record<string, unknown> } };
  runtime?: { EventsOn: (name: string, cb: (...args: unknown[]) => void) => () => void };
}

const globals = globalThis as unknown as FakeGlobals;

const captureState = vi.fn();
const captureStart = vi.fn();
const captureStop = vi.fn();
const captureCandidates = vi.fn();
const captureCertStatus = vi.fn();
const captureCertInstall = vi.fn();
const captureReacquire = vi.fn();
const planCreateFromCandidate = vi.fn();

let handlers = new Map<string, (...args: unknown[]) => void>();

function setBackend(): void {
  handlers = new Map();
  globals.go = {
    ui: {
      UI: {
        CaptureState: captureState,
        CaptureStart: captureStart,
        CaptureStop: captureStop,
        CaptureCandidates: captureCandidates,
        CaptureCertStatus: captureCertStatus,
        CaptureCertInstall: captureCertInstall,
        CaptureReacquire: captureReacquire,
        PlanCreateFromCandidate: planCreateFromCandidate,
      },
    },
  };
  globals.runtime = {
    EventsOn: (name, callback) => {
      handlers.set(name, callback);
      return () => {
        handlers.delete(name);
      };
    },
  };
}

function emit(eventName: string, payload: unknown): void {
  handlers.get(eventName)?.(payload);
}

function prime(
  stateOver: Partial<CaptureState> = {},
  candidates: unknown[] = [],
  certOver: Partial<CertStatus> = {},
): void {
  captureState.mockResolvedValue(makeCaptureState(stateOver));
  captureCertStatus.mockResolvedValue(makeCertStatus(certOver));
  captureCandidates.mockResolvedValue(candidates);
}

function resetStore(): void {
  useWechatStore.getState().detach();
  useWechatStore.setState({
    status: 'idle',
    missingBindings: false,
    state: null,
    stateError: null,
    cert: null,
    certError: null,
    candidatesError: null,
    order: [],
    byId: {},
    pending: {},
    rowErrors: {},
    rowNotices: {},
    busy: false,
    actionError: null,
    actionErrorCode: null,
  });
}

beforeEach(() => {
  vi.resetAllMocks();
  // 虚拟滚动在 jsdom 里需要可用的视口尺寸（getRect 读 offsetWidth/offsetHeight）
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get: () => 600,
  });
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
    configurable: true,
    get: () => 900,
  });
  setBackend();
  resetStore();
});

afterEach(() => {
  useWechatStore.getState().detach();
  delete globals.go;
  delete globals.runtime;
});

async function renderPage(): Promise<void> {
  render(<WechatPage />);
  await waitFor(() => {
    expect(useWechatStore.getState().state).not.toBeNull();
  });
}

describe('主操作四态（[09 §3.2]、[11 T-UI-11]）', () => {
  it('stopped：主按钮「开始捕获」可用，候选区不渲染任何候选行', async () => {
    prime({ phase: 'stopped' }, [makeCandidate({ id: 'c1' })]);

    await renderPage();

    const starts = screen.getAllByRole('button', { name: '开始捕获' });
    expect(starts.length).toBeGreaterThan(0);
    for (const button of starts) {
      expect(button).toBeEnabled();
    }
    expect(screen.queryAllByRole('listitem')).toHaveLength(0);
    expect(screen.getByText('捕获未启动')).toBeInTheDocument();
  });

  it('failed：回到「开始捕获」且可用', async () => {
    prime({ phase: 'failed', lastErrorCode: 'capture_cert_missing' });

    await renderPage();

    for (const button of screen.getAllByRole('button', { name: '开始捕获' })) {
      expect(button).toBeEnabled();
    }
  });

  const ACTIVE_PHASES: string[] = ['starting', 'waiting_wechat', 'capturing'];

  it.each(ACTIVE_PHASES)(
    '阶段 %s：主操作是次按钮「停止捕获」，点击调用 CaptureStop',
    async (phase) => {
      prime({ phase: phase as CapturePhase });
      captureStop.mockResolvedValue(makeCaptureState({ phase: 'stopping' }));

      await renderPage();

      const stop = screen.getByRole('button', { name: '停止捕获' });
      expect(stop).toBeEnabled();
      // 次按钮：不是强调色填充（危险色只留给真正的破坏性动作）
      expect(stop.className).toContain('bg-surface');
      expect(stop.className).not.toContain('bg-accent');
      expect(screen.queryByRole('button', { name: '开始捕获' })).toBeNull();

      fireEvent.click(stop);

      await waitFor(() => {
        expect(captureStop).toHaveBeenCalledTimes(1);
      });
    },
  );

  it('stopping：按钮禁用且文案含「正在停止」', async () => {
    prime({ phase: 'stopping' });

    await renderPage();

    const button = screen.getByRole('button', { name: /正在停止/ });
    expect(button).toBeDisabled();
  });

  it('点击「开始捕获」调用 CaptureStart', async () => {
    prime({ phase: 'stopped' });
    captureStart.mockResolvedValue(makeCaptureState({ phase: 'starting' }));

    await renderPage();

    fireEvent.click(screen.getAllByRole('button', { name: '开始捕获' })[0]);

    await waitFor(() => {
      expect(captureStart).toHaveBeenCalledTimes(1);
    });
  });
});

describe('状态区：CaptureState 全部字段（[04 §3.3.6]、[09 §3.2]）', () => {
  it('阶段、候选数、观察数、当前绑定、证书、指纹、系统代理都在', async () => {
    prime({
      phase: 'capturing',
      candidateCount: 3,
      observationCount: 12,
      activeObjectId: 'obj-abcdef123456',
      activeTitle: '当前绑定的视频标题',
      certInstalled: true,
      certFingerprint: 'A1B2C3D4E5F60718',
      proxyApplied: true,
    });

    await renderPage();

    expect(screen.getByText('捕获中')).toBeInTheDocument();
    // 「候选」在状态区 chip 与候选卡标题各出现一次，计数在 chip 与卡头各出现一次
    expect(screen.getAllByText('候选').length).toBeGreaterThan(0);
    expect(screen.getAllByText('3').length).toBeGreaterThan(0);
    expect(screen.getByText('观察')).toBeInTheDocument();
    expect(screen.getByText('12')).toBeInTheDocument();
    expect(screen.getByText('当前绑定')).toBeInTheDocument();
    expect(screen.getByText('当前绑定的视频标题')).toBeInTheDocument();
    // 对象 ID 只露尾 6 位
    expect(screen.getByText('…123456')).toBeInTheDocument();
    expect(screen.getAllByText('已安装').length).toBeGreaterThan(0);
    expect(screen.getAllByText('…E5F6 0718').length).toBeGreaterThan(0);
    expect(screen.getByText('已应用')).toBeInTheDocument();
    // 「观察 N」的解释放在 ⓘ 里
    expect(screen.getByRole('button', { name: /观察：/ })).toBeInTheDocument();
  });

  it('未绑定时不显示占位「—」，而是如实写「未绑定」', async () => {
    prime({ activeObjectId: null, activeTitle: null });

    await renderPage();

    expect(screen.getByText('未绑定')).toBeInTheDocument();
    expect(screen.queryByText('—')).toBeNull();
  });
});

describe('证书卡（[09 §3.2]、[11 T-UI-11]）', () => {
  it('未安装：给出「安装证书」入口与逐字确认提示', async () => {
    prime({ phase: 'stopped', certInstalled: false }, [], {
      installed: false,
      needsUserConfirm: true,
    });
    captureCertInstall.mockResolvedValue(makeCertStatus({ installed: true }));

    await renderPage();

    expect(screen.getByText(CERT_CONFIRM_TEXT)).toBeInTheDocument();
    const install = screen.getByRole('button', { name: '安装证书' });
    expect(install).toBeEnabled();

    fireEvent.click(install);

    await waitFor(() => {
      expect(captureCertInstall).toHaveBeenCalledTimes(1);
    });
  });

  it('已安装：不再给安装入口', async () => {
    prime({ phase: 'stopped', certInstalled: true }, [], { installed: true });

    await renderPage();

    expect(screen.queryByRole('button', { name: '安装证书' })).toBeNull();
    expect(screen.getByText('已安装且指纹匹配，捕获时直接复用。')).toBeInTheDocument();
  });

  it('证书状态读取失败：显示原因，不假装已安装', async () => {
    prime({ phase: 'stopped' });
    captureCertStatus.mockRejectedValue('证书接口超时');

    await renderPage();

    expect(screen.getByText(/证书状态读取失败：证书接口超时/)).toBeInTheDocument();
  });
});

describe('红线：不显示地址、密钥与封面（[11 T-UI-12]、B-721/B-722）', () => {
  it('后端载荷里混进来的地址、解密键与封面一律不出现在页面里', async () => {
    const raw = {
      ...makeCandidate({ id: 'c1', objectId: 'obj-c1' }),
      url: 'https://example.com/a.mp4?sign=abc&encfilekey=zzz',
      decodeKey: 'decode_key=secret',
      coverUrl: 'https://example.com/cover.jpg',
    };
    prime({ activeObjectId: 'obj-c1' }, [raw]);

    await renderPage();

    const text = document.body.textContent ?? '';
    expect(text).not.toMatch(/https?:\/\//);
    expect(text).not.toContain('decode_key');
    expect(text).not.toContain('encfilekey');
    expect(text).not.toContain('sign=');
    expect(document.querySelectorAll('img')).toHaveLength(0);
  });

  it('画质标签如实：isOriginal=false 的档位不出现「原画」（B-714、B-723）', async () => {
    prime({ activeObjectId: 'obj-c1' }, [makeCandidate({ id: 'c1', objectId: 'obj-c1' })]);

    await renderPage();

    const row = screen.getByRole('listitem', { name: '候选标题 c1' });
    expect(within(row).queryByText('原画')).toBeNull();
    expect(within(row).getByText('1080P')).toBeInTheDocument();
    expect(within(row).getByText('720P')).toBeInTheDocument();
  });

  it('后端明确声明 isOriginal 时才出现「原画」', async () => {
    const candidate = makeCandidate({
      id: 'c1',
      objectId: 'obj-c1',
      variants: [
        {
          id: 'v1',
          qualityLabel: '原始',
          width: 1920,
          height: 1080,
          fileSize: 104_857_600,
          format: 'mp4',
          deliverySpec: '',
          isOriginal: true,
          bitrate: 2_400_000,
          encrypted: false,
        },
      ],
    });
    prime({ activeObjectId: 'obj-c1' }, [candidate]);

    await renderPage();

    const row = screen.getByRole('listitem', { name: '候选标题 c1' });
    expect(within(row).getByText('原画')).toBeInTheDocument();
  });
});

describe('只有当前视频可提交（[06 §5]、[11 T-UI-13]）', () => {
  const active = makeCandidate({ id: 'c-active', objectId: 'obj-active', title: 'A 视频' });
  const other = makeCandidate({
    id: 'c-other',
    objectId: 'obj-other',
    title: 'B 视频',
    author: '小米手机',
    durationMs: 65_000,
  });

  it('只有当前视频带「当前视频」标识且可提交', async () => {
    prime({ activeObjectId: 'obj-active', activeTitle: 'A 视频' }, [active, other]);

    await renderPage();

    const activeRow = screen.getByRole('listitem', { name: 'A 视频' });
    const otherRow = screen.getByRole('listitem', { name: 'B 视频' });

    expect(within(activeRow).getByText('当前视频')).toBeInTheDocument();
    expect(within(otherRow).queryByText('当前视频')).toBeNull();
    expect(within(activeRow).getByRole('button', { name: '下载' })).toBeEnabled();
    expect(within(otherRow).getByRole('button', { name: '下载' })).toBeDisabled();
  });

  it('提交时只传 candidateId 与 variantId', async () => {
    prime({ activeObjectId: 'obj-active' }, [active, other]);
    planCreateFromCandidate.mockResolvedValue({ id: 'p1', status: 'queued' });

    await renderPage();

    fireEvent.click(
      within(screen.getByRole('listitem', { name: 'A 视频' })).getByRole('button', {
        name: '下载',
      }),
    );

    await waitFor(() => {
      expect(planCreateFromCandidate).toHaveBeenCalledTimes(1);
    });
    const request = planCreateFromCandidate.mock.calls[0][0] as Record<string, unknown>;
    expect(Object.keys(request).sort()).toEqual(['candidateId', 'variantId']);
    expect(request.candidateId).toBe('c-active');
    // 默认档取后端顺序里的第一档（[06 §4.1]）
    expect(request.variantId).toBe('c-active-v1');
    expect(JSON.stringify(request)).not.toContain('http');
    expect(
      await within(screen.getByRole('listitem', { name: 'A 视频' })).findByText('已加入下载任务'),
    ).toBeInTheDocument();
  });

  it('可以改选档位，提交的是选中的那一档', async () => {
    prime({ activeObjectId: 'obj-active' }, [active]);
    planCreateFromCandidate.mockResolvedValue({ id: 'p1', status: 'queued' });

    await renderPage();

    const row = screen.getByRole('listitem', { name: 'A 视频' });
    fireEvent.click(within(row).getByRole('button', { name: /720P/ }));
    fireEvent.click(within(row).getByRole('button', { name: '下载' }));

    await waitFor(() => {
      expect(planCreateFromCandidate).toHaveBeenCalledWith({
        candidateId: 'c-active',
        variantId: 'c-active-v2',
      });
    });
  });

  it('未绑定：给出处置文案，全部候选不可提交', async () => {
    prime({ activeObjectId: null, activeTitle: null }, [active, other]);

    await renderPage();

    expect(screen.getByText(UNCONFIRMED_TITLE)).toBeInTheDocument();
    for (const step of UNCONFIRMED_STEPS) {
      expect(screen.getByText(step)).toBeInTheDocument();
    }
    // 处置文案的 <ol> 里也有 <li>，所以按候选行自己的名字取，而不是取全部 listitem
    for (const title of ['A 视频', 'B 视频']) {
      const row = screen.getByRole('listitem', { name: title });
      expect(within(row).getByRole('button', { name: '下载' })).toBeDisabled();
    }
  });

  it('证据冲突：写明已拒绝绑定，全部候选不可提交', async () => {
    prime(
      {
        activeObjectId: null,
        lastErrorCode: 'current_video_ambiguous',
        lastErrorMessage: '页面信息互相矛盾',
      },
      [active, other],
    );

    await renderPage();

    expect(screen.getByText(CONFLICT_TEXT)).toBeInTheDocument();
    expect(screen.getByText('已拒绝绑定')).toBeInTheDocument();
    // 处置文案的 <ol> 里也有 <li>，所以按候选行自己的名字取，而不是取全部 listitem
    for (const title of ['A 视频', 'B 视频']) {
      const row = screen.getByRole('listitem', { name: title });
      expect(within(row).getByRole('button', { name: '下载' })).toBeDisabled();
    }
  });

  it('提交失败时把原因显示在该行', async () => {
    prime({ activeObjectId: 'obj-active' }, [active]);
    planCreateFromCandidate.mockRejectedValue('候选已过期');

    await renderPage();

    const row = screen.getByRole('listitem', { name: 'A 视频' });
    fireEvent.click(within(row).getByRole('button', { name: '下载' }));

    expect(await within(row).findByText('候选已过期')).toBeInTheDocument();
  });
});

describe('提示与错误区（[06 §4.2]、[09 §3.2]）', () => {
  it('脚本升级提示常驻，且本页没有任何开关型设置项（[11 T-UI-14]）', async () => {
    prime({ activeObjectId: 'obj-active' }, [makeCandidate({ id: 'c1', objectId: 'obj-active' })]);

    await renderPage();

    expect(screen.getByText(SCRIPT_UPGRADE_NOTICE)).toBeInTheDocument();
    expect(document.querySelectorAll('[role="switch"]')).toHaveLength(0);
    expect(document.querySelectorAll('input[type="checkbox"]')).toHaveLength(0);
    // 不编造启动步骤条
    expect(screen.queryAllByRole('progressbar')).toHaveLength(0);
  });

  it('browserModeNotice 非空时逐字渲染', async () => {
    prime({ browserModeNotice: '浏览器下载模式已开启：捕获不会启动' });

    await renderPage();

    expect(screen.getByText('浏览器下载模式已开启：捕获不会启动')).toBeInTheDocument();
  });

  it('browserModeNotice 为空时不渲染那条提示', async () => {
    prime({ browserModeNotice: null });

    await renderPage();

    expect(screen.queryByText(/浏览器下载模式/)).toBeNull();
  });

  it('错误区：等宽错误码 + 文案', async () => {
    prime({
      phase: 'failed',
      lastErrorCode: 'capture_cert_missing',
      lastErrorMessage: '根证书未安装',
    });

    await renderPage();

    expect(screen.getByText('capture_cert_missing')).toBeInTheDocument();
    expect(screen.getByText('根证书未安装')).toBeInTheDocument();
  });

  it('启停失败时把原因写进错误区（不静默吞错）', async () => {
    prime({ phase: 'stopped' });
    captureStart.mockRejectedValue('capture_start_failed: 端口被占用');

    await renderPage();

    fireEvent.click(screen.getAllByRole('button', { name: '开始捕获' })[0]);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('capture_start_failed');
    expect(alert).toHaveTextContent('端口被占用');
  });

  it('候选列表读取失败：说明原因，不假装没有候选', async () => {
    prime({ activeObjectId: null });
    captureCandidates.mockRejectedValue('候选接口超时');

    await renderPage();

    expect(screen.getByText(/候选列表未能读取：候选接口超时/)).toBeInTheDocument();
  });

  it('捕获状态读取失败：显示明确错误，页面不空白也不假装已停止', async () => {
    captureState.mockRejectedValue('捕获服务未就绪');
    captureCertStatus.mockResolvedValue(makeCertStatus());
    captureCandidates.mockResolvedValue([]);

    render(<WechatPage />);

    expect(await screen.findByRole('alert')).toHaveTextContent('捕获状态未能读取：捕获服务未就绪');
    expect(screen.getByRole('heading', { name: '视频号' })).toBeInTheDocument();
  });
});

describe('绑定缺失', () => {
  it('桌面端未连接：明确报错，按钮不可点，页面不空白', async () => {
    delete globals.go;

    render(<WechatPage />);

    expect(await screen.findByRole('alert')).toHaveTextContent('桌面端未连接');
    expect(screen.getByRole('heading', { name: '视频号' })).toBeInTheDocument();
    const buttons = screen.getAllByRole('button', { name: '开始捕获' });
    expect(buttons.length).toBeGreaterThan(0);
    for (const button of buttons) {
      expect(button).toBeDisabled();
    }
  });
});

describe('键盘与行级更新（B-807、[16 §4.2] R4）', () => {
  it('焦点落在行上时 Enter / Space 切换技术信息展开', async () => {
    prime({ activeObjectId: 'obj-active' }, [
      makeCandidate({ id: 'c1', objectId: 'obj-active', title: 'A 视频' }),
    ]);

    await renderPage();

    const row = screen.getByRole('listitem', { name: 'A 视频' });
    expect(row).toHaveAttribute('tabindex', '0');
    expect(within(row).getByRole('button', { name: '展开' })).toBeInTheDocument();

    fireEvent.keyDown(row, { key: 'Enter' });
    expect(within(row).getByRole('button', { name: '收起' })).toBeInTheDocument();

    fireEvent.keyDown(row, { key: ' ' });
    expect(within(row).getByRole('button', { name: '展开' })).toBeInTheDocument();
  });

  it('单条候选更新只更新对应行：列表容器与兄弟行都不重建', async () => {
    prime({ activeObjectId: 'obj-active' }, [
      makeCandidate({ id: 'c-active', objectId: 'obj-active', title: 'A 视频' }),
      makeCandidate({ id: 'c-other', objectId: 'obj-other', title: 'B 视频' }),
    ]);

    await renderPage();

    const listBefore = screen.getByRole('list');
    const otherBefore = screen.getByRole('listitem', { name: 'B 视频' });

    await act(async () => {
      emit('captureCandidate', {
        ...makeCandidate({ id: 'c-active', objectId: 'obj-active', title: 'A 视频（已更新）' }),
      });
    });

    expect(screen.getByRole('list')).toBe(listBefore);
    expect(screen.getByRole('listitem', { name: 'B 视频' })).toBe(otherBefore);
    expect(screen.getByRole('listitem', { name: 'A 视频（已更新）' })).toBeInTheDocument();
  });
});

describe('虚拟滚动（[16 §4.5]、[09 PF-2]）', () => {
  it('候选数超过阈值时只挂可见区间，DOM 行数有上界', async () => {
    const many = Array.from({ length: 120 }, (_, index) =>
      makeCandidate({
        id: 'c' + index,
        objectId: 'obj-' + index,
        title: '候选 ' + index,
      }),
    );
    prime({ activeObjectId: 'obj-0', candidateCount: 120 }, many);

    await renderPage();

    const rows = screen.getAllByRole('listitem');
    expect(rows.length).toBeGreaterThan(0);
    expect(rows.length).toBeLessThan(40);
    // 容器高度按数据算出的行高给出，而不是测量出来的
    expect(screen.getByRole('list').style.height).not.toBe('');
  });
});

describe('不轮询（[09 PF-1]）', () => {
  it('挂载只对齐一次，窗口重新聚焦才再读一次', async () => {
    prime({ activeObjectId: null });

    await renderPage();

    expect(captureState).toHaveBeenCalledTimes(1);

    fireEvent.focus(window);

    await waitFor(() => {
      expect(captureState).toHaveBeenCalledTimes(2);
    });
  });
});

describe('系统代理现场三态（[04 §3.3.6]、[09 §3.2]、[11 T-UI-15]）', () => {
  it('proxyLost=true：显示「已被其他软件改写」并逐字显示后端文案，次按钮与「停止捕获」同组', async () => {
    prime({
      phase: 'capturing',
      proxyApplied: true,
      proxyLost: true,
      proxyNotice: '系统代理已被其他软件改写，捕获流量不再经过本程序',
    });

    await renderPage();

    expect(screen.getByText('已被其他软件改写')).toBeInTheDocument();
    expect(
      screen.getByText('系统代理已被其他软件改写，捕获流量不再经过本程序'),
    ).toBeInTheDocument();
    // 现场三态只认一个：启动快照的「已应用」不得盖过现场事实。
    expect(screen.queryByText('已应用')).toBeNull();

    const group = screen.getByRole('group', { name: '捕获操作' });
    expect(within(group).getByRole('button', { name: '停止捕获' })).toBeInTheDocument();
    const reacquire = within(group).getByRole('button', { name: '重新接管流量' });
    // 次按钮：与「停止捕获」同级，不用强调色填充。
    expect(reacquire.className).toContain('bg-surface');
    expect(reacquire.className).not.toContain('bg-accent');
  });

  it('点击「重新接管流量」：CaptureReacquire 恰被调用 1 次且无入参，以返回的状态覆盖后转「已应用」且按钮消失', async () => {
    prime({
      phase: 'capturing',
      proxyApplied: true,
      proxyLost: true,
      proxyNotice: '后端给出的改写文案',
    });
    captureReacquire.mockResolvedValue(
      makeCaptureState({
        phase: 'capturing',
        proxyApplied: true,
        proxyLost: false,
        proxyNotice: null,
      }),
    );

    await renderPage();

    fireEvent.click(screen.getByRole('button', { name: '重新接管流量' }));

    await waitFor(() => {
      expect(captureReacquire).toHaveBeenCalledTimes(1);
    });
    expect(captureReacquire.mock.calls[0]).toHaveLength(0);

    await waitFor(() => {
      expect(screen.getByText('已应用')).toBeInTheDocument();
    });
    expect(screen.queryByRole('button', { name: '重新接管流量' })).toBeNull();
    expect(screen.queryByText('后端给出的改写文案')).toBeNull();
  });

  it('proxyLost=false 且 proxyApplied=true：显示「已应用」，该按钮节点数为 0', async () => {
    prime({ proxyLost: false, proxyApplied: true });

    await renderPage();

    expect(screen.getByText('已应用')).toBeInTheDocument();
    expect(screen.queryAllByRole('button', { name: '重新接管流量' })).toHaveLength(0);
  });

  it('proxyLost=false 且 proxyApplied=false：显示「未应用」，该按钮节点数为 0', async () => {
    prime({ proxyLost: false, proxyApplied: false });

    await renderPage();

    expect(screen.getByText('未应用')).toBeInTheDocument();
    expect(screen.queryAllByRole('button', { name: '重新接管流量' })).toHaveLength(0);
  });

  it('老后端缺 CaptureReacquire：整页仍可用，点击次按钮给出明确错误且卡片保持原样', async () => {
    prime({ phase: 'capturing', proxyLost: true, proxyNotice: '后端给出的改写文案' });
    const ui = globals.go?.ui?.UI;
    if (ui !== undefined) {
      delete ui.CaptureReacquire;
    }

    await renderPage();

    expect(screen.getByRole('heading', { name: '视频号' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '重新接管流量' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('桌面端未提供重新接管流量接口');
    // 不乐观更新：失败时系统代理卡保持原样。
    expect(screen.getByText('已被其他软件改写')).toBeInTheDocument();
  });
});

describe('状态卡数据驱动提示（[09 §3.2]、[11 T-UI-15]）', () => {
  it('bridgeServed=0 且 candidateCount=0：提示「页面尚未加载识别脚本」', async () => {
    prime({ candidateCount: 0, proxyStats: makeProxyStats({ bridgeServed: 0 }) });

    await renderPage();

    expect(screen.getByText(BRIDGE_MISSING_NOTICE)).toBeInTheDocument();
    expect(screen.queryByText(BRIDGE_IDLE_NOTICE)).toBeNull();
  });

  it('bridgeServed=3 且 candidateCount=0：提示「识别脚本已加载」', async () => {
    prime({ candidateCount: 0, proxyStats: makeProxyStats({ bridgeServed: 3 }) });

    await renderPage();

    expect(screen.getByText(BRIDGE_IDLE_NOTICE)).toBeInTheDocument();
    expect(screen.queryByText(BRIDGE_MISSING_NOTICE)).toBeNull();
  });

  it('candidateCount>0：两条提示都不出现', async () => {
    prime({ candidateCount: 2, proxyStats: makeProxyStats({ bridgeServed: 3 }) });

    await renderPage();

    expect(screen.queryByText(BRIDGE_MISSING_NOTICE)).toBeNull();
    expect(screen.queryByText(BRIDGE_IDLE_NOTICE)).toBeNull();
  });

  it('phase=waiting_wechat（等待微信）：仍按数据给提示', async () => {
    prime({
      phase: 'waiting_wechat',
      candidateCount: 0,
      proxyStats: makeProxyStats({ bridgeServed: 0 }),
    });

    await renderPage();

    expect(screen.getByText(BRIDGE_MISSING_NOTICE)).toBeInTheDocument();
  });

  it('phase=stopped（未运行，十项全 0）：两条提示都不出现', async () => {
    prime({ phase: 'stopped', candidateCount: 0, proxyStats: makeProxyStats({ bridgeServed: 0 }) });

    await renderPage();

    expect(screen.queryByText(BRIDGE_MISSING_NOTICE)).toBeNull();
    expect(screen.queryByText(BRIDGE_IDLE_NOTICE)).toBeNull();
  });
});

describe('代理诊断区（[09 §3.2]、[11 T-UI-15]：只读）', () => {
  it('十项计数全部渲染；区内无按钮 / 开关 / 复选框；页面文本零命中 http(s)://', async () => {
    prime({
      candidateCount: 2,
      proxyStats: makeProxyStats({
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
      }),
    });

    await renderPage();

    const region = screen.getByRole('region', { name: '代理诊断' });
    expect(Array.from(region.querySelectorAll('dt')).map((item) => item.textContent)).toEqual(
      PROXY_STAT_FIELDS.map((field) => field.label),
    );
    expect(Array.from(region.querySelectorAll('dd')).map((item) => item.textContent)).toEqual([
      '1',
      '2',
      '3',
      '4',
      '5',
      '6',
      '7',
      '8',
      '9',
      '10',
    ]);
    expect(within(region).queryAllByRole('button')).toHaveLength(0);
    expect(region.querySelectorAll('[role="switch"]')).toHaveLength(0);
    expect(region.querySelectorAll('input[type="checkbox"]')).toHaveLength(0);
    expect(document.body.textContent ?? '').not.toMatch(/https?:\/\//);
  });
});
