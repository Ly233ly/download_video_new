import { describe, expect, it } from 'vitest';

import { makeCandidate, makeCaptureState, makeVariant } from '../test/wechatFixture';
import {
  bindingKind,
  bindingText,
  bitrateText,
  candidateEmpty,
  candidateMeta,
  candidateRowHeight,
  candidateTechnical,
  canSubmit,
  CAPTURE_PHASE_LABEL,
  CERT_CONFIRM_TEXT,
  CONFLICT_TEXT,
  certText,
  durationText,
  fingerprintText,
  isActiveCandidate,
  isConflict,
  localTime,
  mainAction,
  OBSERVATION_TIP,
  orderCandidates,
  phaseLabel,
  phaseTone,
  proxyText,
  SCRIPT_UPGRADE_NOTICE,
  tailOf,
  titleLineCount,
  UNCONFIRMED_STEPS,
  UNCONFIRMED_TITLE,
  variantMeta,
  variantParts,
  variantTechnical,
} from './wechat';

describe('阶段与徽标', () => {
  it('六个阶段各有中文标签，未接入不冒充「已停止」', () => {
    expect(phaseLabel('stopped')).toBe('已停止');
    expect(phaseLabel('starting')).toBe('正在启动');
    expect(phaseLabel('waiting_wechat')).toBe('等待微信播放');
    expect(phaseLabel('capturing')).toBe('捕获中');
    expect(phaseLabel('stopping')).toBe('正在停止');
    expect(phaseLabel('failed')).toBe('失败');
    expect(phaseLabel(null)).toBe('未接入');
    expect(Object.keys(CAPTURE_PHASE_LABEL)).toHaveLength(6);
  });

  it('徽标语义：捕获中=run、启动/等待/停止=wait、失败=err、其余=mute', () => {
    expect(phaseTone('capturing')).toBe('run');
    expect(phaseTone('starting')).toBe('wait');
    expect(phaseTone('waiting_wechat')).toBe('wait');
    expect(phaseTone('stopping')).toBe('wait');
    expect(phaseTone('failed')).toBe('err');
    expect(phaseTone('stopped')).toBe('mute');
    expect(phaseTone(null)).toBe('mute');
  });
});

describe('主操作四态（[09 §3.2]）', () => {
  it('stopped / failed 回到「开始捕获」', () => {
    expect(mainAction('stopped')).toEqual({ label: '开始捕获', action: 'start' });
    expect(mainAction('failed')).toEqual({ label: '开始捕获', action: 'start' });
  });

  it('starting / waiting_wechat / capturing 是「停止捕获」', () => {
    for (const phase of ['starting', 'waiting_wechat', 'capturing'] as const) {
      expect(mainAction(phase)).toEqual({ label: '停止捕获', action: 'stop' });
    }
  });

  it('stopping 不可点，且文案含「正在停止」', () => {
    const action = mainAction('stopping');
    expect(action.action).toBe('none');
    expect(action.label).toContain('正在停止');
  });

  it('未接入时不可点，不假装可以开始', () => {
    expect(mainAction(null)).toEqual({ label: '开始捕获', action: 'none' });
  });
});

describe('计数与指纹的呈现', () => {
  it('时长向下取整到秒，分钟不折成小时', () => {
    expect(durationText(65_000)).toBe('01:05');
    expect(durationText(4_325_000)).toBe('72:05');
    expect(durationText(0)).toBe('00:00');
    expect(durationText(-1)).toBe('00:00');
    expect(durationText(Number.NaN)).toBe('00:00');
  });

  it('对象 ID 只露尾若干位，不显示原值', () => {
    expect(tailOf('obj-abcdef123456', 6)).toBe('123456');
    expect(tailOf('abc', 6)).toBe('abc');
    expect(tailOf(null, 6)).toBe('');
    expect(tailOf('', 6)).toBe('');
  });

  it('指纹只露尾 8 位并分组；空值显示「无」而不是空串', () => {
    expect(fingerprintText('A1B2C3D4E5F60718')).toBe('…E5F6 0718');
    expect(fingerprintText('a1:b2')).toBe('…A1B2');
    expect(fingerprintText(null)).toBe('无');
    expect(fingerprintText('   ')).toBe('无');
  });

  it('证书与代理：未接入 / 已 / 未三态', () => {
    expect(certText(null)).toBe('未接入');
    expect(certText(true)).toBe('已安装');
    expect(certText(false)).toBe('未安装');
    expect(proxyText(null)).toBe('未接入');
    expect(proxyText(true)).toBe('已应用');
    expect(proxyText(false)).toBe('未应用');
  });
});

describe('当前视频的判定（[06 §5]、B-707~B-709）', () => {
  it('只认 activeObjectId 与候选 objectId 相等', () => {
    const state = makeCaptureState({ activeObjectId: 'obj-a' });
    const same = makeCandidate({ id: 'c1', objectId: 'obj-a' });
    const other = makeCandidate({ id: 'c2', objectId: 'obj-b', author: '同一个作者' });

    expect(isActiveCandidate(state, same)).toBe(true);
    // 作者相同、时长相同、到达顺序在前，都不参与判定
    expect(isActiveCandidate(state, other)).toBe(false);
    expect(isActiveCandidate(makeCaptureState({ activeObjectId: null }), same)).toBe(false);
    expect(isActiveCandidate(null, same)).toBe(false);
  });

  it('未绑定与证据冲突都不可提交；已绑定且是当前视频才可提交', () => {
    const candidate = makeCandidate({ id: 'c1', objectId: 'obj-a' });

    expect(canSubmit(makeCaptureState({ activeObjectId: 'obj-a' }), candidate)).toBe(true);
    expect(canSubmit(makeCaptureState({ activeObjectId: null }), candidate)).toBe(false);
    expect(canSubmit(makeCaptureState({ activeObjectId: 'obj-b' }), candidate)).toBe(false);
    expect(
      canSubmit(
        makeCaptureState({ activeObjectId: 'obj-a', lastErrorCode: 'current_video_ambiguous' }),
        candidate,
      ),
    ).toBe(false);
    expect(canSubmit(null, candidate)).toBe(false);
  });

  it('冲突只认后端信号：歧义码、conflict 码，或消息明说矛盾/拒绝绑定', () => {
    expect(isConflict(makeCaptureState({ lastErrorCode: 'current_video_ambiguous' }))).toBe(true);
    expect(isConflict(makeCaptureState({ lastErrorCode: 'capture_binding_conflict' }))).toBe(true);
    expect(isConflict(makeCaptureState({ lastErrorMessage: '页面信息互相矛盾' }))).toBe(true);
    expect(isConflict(makeCaptureState({ lastErrorMessage: '已拒绝绑定' }))).toBe(true);
    expect(isConflict(makeCaptureState({ lastErrorCode: 'capture_cert_missing' }))).toBe(false);
    expect(isConflict(null)).toBe(false);
  });

  it('绑定摘要：未接入 / 未绑定 / 已拒绝绑定 / 已绑定只露尾 6 位', () => {
    expect(bindingKind(null)).toBe('unbound');
    expect(bindingText(null)).toBe('未接入');
    expect(bindingText(makeCaptureState({ activeObjectId: null }))).toBe('未绑定');
    expect(
      bindingText(
        makeCaptureState({ activeObjectId: null, lastErrorCode: 'current_video_ambiguous' }),
      ),
    ).toBe('已拒绝绑定');
    expect(bindingText(makeCaptureState({ activeObjectId: 'obj-abcdef123456' }))).toBe(
      '已绑定 · …123456',
    );
  });
});

describe('候选排序与档位文案', () => {
  it('默认按 updatedAt 降序，其次 createdAt 降序，无效时间排最后', () => {
    const list = [
      makeCandidate({ id: 'old', updatedAt: '2026-12-01T00:00:00Z' }),
      makeCandidate({ id: 'new', updatedAt: '2026-12-05T00:00:00Z' }),
      makeCandidate({ id: 'bad', updatedAt: '不是时间' }),
      makeCandidate({
        id: 'tie',
        updatedAt: '2026-12-05T00:00:00Z',
        createdAt: '2026-12-04T00:00:00Z',
      }),
    ];

    expect(orderCandidates(list).map((item) => item.id)).toEqual(['tie', 'new', 'old', 'bad']);
  });

  it('码率：0 表示未知，其余按量级给单位', () => {
    expect(bitrateText(0)).toBe('码率未知');
    expect(bitrateText(2_400_000)).toBe('2.4 Mbps');
    expect(bitrateText(800_000)).toBe('800 kbps');
    expect(bitrateText(500)).toBe('500 b/s');
  });

  it('档位标签原样取自后端（B-723），不把任何档位改写成「高清」', () => {
    const parts = variantParts(makeVariant({ id: 'v1', qualityLabel: '流畅 270P' }));

    expect(parts.label).toBe('流畅 270P');
    expect(parts.resolution).toBe('1920×1080');
    expect(parts.size).toBe('100.0 MB');
    expect(parts.format).toBe('mp4');
    expect(variantMeta(makeVariant({ id: 'v1' }))).toBe('1920×1080 · 100.0 MB · mp4');
  });

  it('分辨率与格式缺失时不编值', () => {
    const variant = makeVariant({ id: 'v1', width: 0, height: 0, format: '.mp4' });

    expect(variantParts(variant).resolution).toBe('');
    expect(variantParts(variant).format).toBe('mp4');
    expect(variantMeta(variant)).toBe('100.0 MB · mp4');
  });

  it('候选副标题：作者 · mm:ss · N 个档位（数字与 variantCount 一致）', () => {
    expect(candidateMeta(makeCandidate({ id: 'c1' }))).toBe('小米手机 · 01:05 · 2 个档位');
  });

  it('技术字段只在展开区给：无交付标识时写「未声明」而不是空', () => {
    expect(variantTechnical(makeVariant({ id: 'v1' }))).toBe(
      '交付标识 X-snsvideoflag=2 · 2.4 Mbps · 104857600 字节',
    );
    expect(variantTechnical(makeVariant({ id: 'v1', deliverySpec: '', bitrate: 0 }))).toBe(
      '交付标识 未声明 · 码率未知 · 104857600 字节',
    );
    expect(candidateTechnical(makeCandidate({ id: 'c1' }))).toContain('作者 ID author-1');
    expect(candidateTechnical(makeCandidate({ id: 'c1', authorId: '' }))).toContain(
      '作者 ID 未提供',
    );
  });

  it('时间：无值或无效都写「未提供」，不显示 Invalid Date', () => {
    expect(localTime('')).toBe('未提供');
    expect(localTime('不是时间')).toBe('未提供');
    expect(localTime('2026-12-01T10:00:00Z')).not.toBe('未提供');
  });
});

describe('固定文案', () => {
  it('常驻提示逐字含「脚本升级后必须重新进入本页」（[11 T-UI-14]）', () => {
    expect(SCRIPT_UPGRADE_NOTICE).toContain('脚本升级后必须重新进入本页');
  });

  it('证书确认提示逐字（[11 T-UI-11]）', () => {
    expect(CERT_CONFIRM_TEXT).toBe('Windows 会弹出证书确认框，需你亲自确认');
  });

  it('未确认当前视频的处置：标题 + 三步 + 冲突专句', () => {
    expect(UNCONFIRMED_TITLE).toBe('未能确认当前视频');
    expect(UNCONFIRMED_STEPS).toHaveLength(3);
    expect(CONFLICT_TEXT).toContain('已拒绝绑定');
    expect(OBSERVATION_TIP).toContain('不是候选数');
  });

  it('候选空态：只有主操作确实是「开始」时才给开始按钮', () => {
    expect(candidateEmpty('stopped').start).toBe(true);
    expect(candidateEmpty('failed').start).toBe(true);
    expect(candidateEmpty('capturing').start).toBe(false);
    expect(candidateEmpty('starting').start).toBe(false);
    expect(candidateEmpty(null).title).toBe('未接入');
    expect(candidateEmpty(null).start).toBe(false);
  });
});

describe('候选行的确定性行高', () => {
  it('标题行数：折叠最多 2 行，展开最多 6 行', () => {
    expect(titleLineCount('短标题', false)).toBe(1);
    expect(titleLineCount('标'.repeat(60), false)).toBe(2);
    expect(titleLineCount('标'.repeat(60), true)).toBe(2);
    expect(titleLineCount('标'.repeat(300), true)).toBe(6);
  });

  it('行高完全由数据算出：同输入同输出，展开更高，零档位不塌', () => {
    const collapsed = candidateRowHeight(2, '标题', false);
    const expanded = candidateRowHeight(2, '标题', true);

    expect(candidateRowHeight(2, '标题', false)).toBe(collapsed);
    expect(expanded).toBeGreaterThan(collapsed);
    expect(candidateRowHeight(3, '标题', false)).toBeGreaterThan(collapsed);
    expect(candidateRowHeight(0, '标题', false)).toBe(candidateRowHeight(1, '标题', false));
  });
});
