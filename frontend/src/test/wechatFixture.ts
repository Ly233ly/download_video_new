/**
 * 视频号页测试夹具——字段逐条对齐 [04 §3.3.6]~[04 §3.3.8] 的线上形状。
 *
 * 只 import 类型，不会把绑定层的运行时模块拉进测试图（与 `planFixture` 同一取向）。
 */
import type {
  CaptureCandidateView,
  CaptureProxyStats,
  CaptureState,
  CertStatus,
  Variant,
} from '../bindings';

/**
 * 代理侧计数工厂（[04 §3.3.6.1]）：默认十项全 **0**（未运行时的有效事实），
 * 断言里出现的数字一定是测试自己写的。
 */
export function makeProxyStats(overrides: Partial<CaptureProxyStats> = {}): CaptureProxyStats {
  return {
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
    ...overrides,
  };
}

/** 捕获状态工厂：默认值刻意选「有内容」的那种，断言里出现的数字一定是测试自己写的。 */
export function makeCaptureState(overrides: Partial<CaptureState> = {}): CaptureState {
  return {
    phase: 'capturing',
    candidateCount: 2,
    observationCount: 7,
    activeObjectId: 'obj-active-123456',
    activeTitle: '当前绑定的视频标题',
    certInstalled: true,
    certFingerprint: 'A1B2C3D4E5F60718',
    proxyApplied: true,
    proxyLost: false,
    proxyNotice: null,
    proxyStats: makeProxyStats(),
    lastErrorCode: null,
    lastErrorMessage: null,
    browserModeNotice: null,
    ...overrides,
  };
}

/** 档位工厂：默认 1080P、非原画、已加密、100.0 MB。 */
export function makeVariant(overrides: Partial<Variant> & { id: string }): Variant {
  return {
    qualityLabel: '1080P',
    width: 1920,
    height: 1080,
    fileSize: 104_857_600,
    format: 'mp4',
    deliverySpec: 'X-snsvideoflag=2',
    isOriginal: false,
    bitrate: 2_400_000,
    encrypted: true,
    ...overrides,
  };
}

/** 候选工厂：默认两个档位（1080P / 720P），时长 01:05。 */
export function makeCandidate(
  overrides: Partial<CaptureCandidateView> & { id: string },
): CaptureCandidateView {
  const variants = overrides.variants ?? [
    makeVariant({ id: overrides.id + '-v1' }),
    makeVariant({
      id: overrides.id + '-v2',
      qualityLabel: '720P',
      width: 1280,
      height: 720,
      fileSize: 52_428_800,
      bitrate: 1_200_000,
    }),
  ];
  return {
    objectId: 'obj-' + overrides.id,
    title: '候选标题 ' + overrides.id,
    author: '小米手机',
    authorId: 'author-1',
    durationMs: 65_000,
    createdAt: '2026-12-01T10:00:00Z',
    updatedAt: '2026-12-02T10:00:00Z',
    ...overrides,
    variants,
    variantCount: overrides.variantCount ?? variants.length,
  };
}

/** 证书状态工厂：默认已安装且指纹匹配。 */
export function makeCertStatus(overrides: Partial<CertStatus> = {}): CertStatus {
  return {
    installed: true,
    fingerprint: 'A1B2C3D4E5F60718',
    subject: '留底下载器 Root CA',
    notAfter: '2027-12-01T00:00:00Z',
    needsUserConfirm: false,
    ...overrides,
  };
}
