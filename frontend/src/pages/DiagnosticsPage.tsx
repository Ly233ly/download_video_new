import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';

import { Button } from '../components/Button';
import { CopyDialog } from '../components/CopyDialog';
import { NoticeBar } from '../components/NoticeBar';
import { PageHeading } from '../components/PageHeading';
import { InfoTip } from '../components/Tooltip';
import {
  ADAPTER_STALE_TIP,
  adapterCheckOf,
  adapterCheckText,
  adapterSummary,
  cacheRows,
  DIAGNOSTIC_GROUPS,
  EXPORT_BYTE_LIMIT,
  exportLimitText,
  EXTENSION_COPY_NOTE,
  formatTimestamp,
  mediaToolRows,
  proxyEnabledText,
  proxyModeText,
  proxyValueText,
  SENSITIVE_NOTE,
  summaryText,
} from '../lib/diagnostics';
import { formatBytes } from '../lib/planView';
import { certText, fingerprintText, phaseLabel, proxyText } from '../lib/wechat';
import { useDiagnosticsStore, type Reading } from '../stores/diagnostics';
import { useHealthStore } from '../stores/health';

type Tone = 'ok' | 'warn' | 'err' | 'mute' | 'run';

const TONE_CLASS: Record<Tone, string> = {
  ok: 'bg-ok/12 text-ok',
  warn: 'bg-warn/12 text-warn',
  err: 'bg-err/10 text-err',
  run: 'bg-accent-soft text-accent',
  mute: 'bg-track text-content-2',
};

function Pill({ tone, children }: { tone: Tone; children: string }) {
  return (
    <span className={`rounded-pill px-2 py-[2px] text-[11.5px] font-semibold ${TONE_CLASS[tone]}`}>
      {children}
    </span>
  );
}

/** 卡片——设计稿 `.card`：标题行 + 内容。 */
function Card({ title, tip, children }: { title: string; tip?: string; children: ReactNode }) {
  return (
    <section className="mb-[14px] rounded-card border border-line bg-surface shadow-card">
      <div className="flex items-center gap-1.5 border-b border-line px-[17px] py-[12px]">
        <h2 className="text-[14px] font-semibold">{title}</h2>
        {tip !== undefined && <InfoTip text={tip} label={`${title}：${tip}`} />}
      </div>
      {children}
    </section>
  );
}

/** 字段行——设计稿 `.field`：左侧标签 132px，右侧值（[09 §4.6]）。 */
function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-center gap-3 border-b border-line px-[17px] py-[11px] text-[12.5px] last:border-b-0">
      <div className="w-[132px] flex-none text-[12.5px] text-content-2">{label}</div>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2 text-content">
        {children}
      </div>
    </div>
  );
}

/**
 * 一项读数的三种状态（[09 §3.5]）：未接入 / 读取失败 + 原因 / 值。
 *
 * 读不到时**不显示上次的旧值**冒充当前值。
 */
function ReadingText<T>({
  reading,
  children,
}: {
  reading: Reading<T>;
  children: (value: T) => ReactNode;
}) {
  if (reading.missing) {
    return <span className="text-content-3">未接入</span>;
  }
  if (reading.value === null) {
    return (
      <span className="text-err">
        读取失败
        {reading.code !== null && <span className="font-mono text-[12px]"> · {reading.code}</span>}
        ：{reading.error}
      </span>
    );
  }
  return <>{children(reading.value)}</>;
}

function ReadingNote<T>({ reading, name }: { reading: Reading<T>; name: string }) {
  if (reading.missing) {
    return (
      <p className="px-[17px] py-[11px] text-[12px] text-content-3">
        未接入：桌面端尚未提供{name}接口。
      </p>
    );
  }
  if (reading.value === null) {
    return (
      <p role="status" className="px-[17px] py-[11px] text-[12px] text-err">
        {name}读取失败
        {reading.code !== null && <span className="font-mono"> · {reading.code}</span>}：
        {reading.error}
      </p>
    );
  }
  return null;
}

/** 连接三态（[09 §2.2]：已连接 / 未连接·下载可用 / 正在检测），与顶栏同一个 store。 */
function ConnectionPill() {
  const eagle = useHealthStore((state) => state.eagle);
  const tone: Tone = eagle === 'connected' ? 'ok' : eagle === 'disconnected' ? 'warn' : 'mute';
  const text =
    eagle === 'connected' ? '已连接' : eagle === 'disconnected' ? '未连接 · 下载可用' : '正在检测';
  return (
    <span className="inline-flex items-center gap-1.5 rounded-pill border border-line bg-surface px-2 py-[1px] text-[12px] text-content-2">
      <span
        aria-hidden
        className={`h-[7px] w-[7px] rounded-full ${tone === 'ok' ? 'bg-ok' : tone === 'warn' ? 'bg-warn' : 'bg-content-3'}`}
      />
      {text}
    </span>
  );
}

function Spinner() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      className="mr-1.5 inline-block animate-spin"
    >
      <circle cx="8" cy="8" r="6" stroke="currentColor" strokeOpacity="0.35" strokeWidth="2" />
      <path d="M14 8a6 6 0 0 0-6-6" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}

/**
 * 诊断页（[09 §3.5]，页面键 `diagnostics`，导航名与标题均为「导出诊断信息」）。
 *
 * 一页两块：上「导出操作卡」，下「只读卡片区」（六张快照卡 + A~N 导出内容清单）。
 * 日志尾部只在导出文件的 I 组里，页面上不预览（[09 §3.5]：诊断只有两个绑定方法）。
 * 整页**只读**，没有任何设置项或开关——没有绑定接口支撑的开关一律不出现。
 *
 * 红线落在哪里：
 *
 *  - **绝不显示路径**：[04 §3.3.9] 的返回值只有 `fileName` / `createdAt` / `bytes`，
 *    界面也只显示这三样；媒体工具不显示 Path，代理不显示地址与 PAC；
 *  - **未接入不冒充 0**（[09 §3.5]）：读不到就写「未接入」或「读取失败 + 原因」；
 *  - **失败不自动重试**（[12 §3.4]）：固定文案 + 等宽稳定码，等用户修好目录后再点；
 *  - **导出单飞**：重复点击复用进行中的那一次（`stores/diagnostics`）。
 */
export function DiagnosticsPage() {
  const status = useDiagnosticsStore((state) => state.status);
  const app = useDiagnosticsStore((state) => state.app);
  const tools = useDiagnosticsStore((state) => state.tools);
  const settings = useDiagnosticsStore((state) => state.settings);
  const cache = useDiagnosticsStore((state) => state.cache);
  const sites = useDiagnosticsStore((state) => state.sites);
  const capture = useDiagnosticsStore((state) => state.capture);
  const plans = useDiagnosticsStore((state) => state.plans);
  const exportAvailable = useDiagnosticsStore((state) => state.exportAvailable);
  const exportPhase = useDiagnosticsStore((state) => state.exportPhase);
  const lastExport = useDiagnosticsStore((state) => state.lastExport);
  const exportError = useDiagnosticsStore((state) => state.exportError);
  const openDirError = useDiagnosticsStore((state) => state.openDirError);
  const start = useDiagnosticsStore((state) => state.start);
  const detach = useDiagnosticsStore((state) => state.detach);
  const exportDiagnostics = useDiagnosticsStore((state) => state.exportDiagnostics);
  const openDir = useDiagnosticsStore((state) => state.openDir);

  const eagle = useHealthStore((state) => state.eagle);
  const refreshHealth = useHealthStore((state) => state.refresh);

  const [copyOpen, setCopyOpen] = useState(false);

  // 挂载读一次、窗口重新聚焦再读一次；卸载时取消监听。这里没有任何定时器（[09 `PF-1`]）。
  useEffect(() => {
    start();
    void refreshHealth();
    return () => {
      detach();
    };
  }, [start, detach, refreshHealth]);

  const exporting = exportPhase === 'exporting';
  const toolRows = mediaToolRows(tools.value);
  // 过期提示只在**后端判了过期**时出现；阈值天数也来自后端，界面不写死。
  const staleTool = toolRows.find((tool) => tool.stale === true);
  const staleNotice =
    staleTool === undefined
      ? null
      : `解析器版本可能已过期（超过 ${String(staleTool.staleAfterDays ?? 0)} 天）：站点会改校验规则，旧版解析出的地址可能取不到字节。升级随包 yt-dlp 后重试即可；这只是提示，不影响其它下载。`;
  const adapterLine = sites.value === null ? null : adapterSummary(sites.value).text;

  const missing: string[] = [];
  const noteMissing = (reading: Reading<unknown>, name: string) => {
    if (reading.missing) {
      missing.push(name);
    } else if (reading.value === null) {
      missing.push(name + '（读取失败）');
    }
  };
  noteMissing(app, '连接与版本');
  noteMissing(tools, '媒体工具');
  noteMissing(settings, '代理模式');
  noteMissing(cache, '缓存与磁盘');
  noteMissing(sites, '站点适配器');
  noteMissing(capture, '捕获与证书');
  noteMissing(plans, '计划计数');

  // 摘要只是一段拼装文本：每次渲染重算，比维护一份手工依赖表更不容易漏项。
  const summary = summaryText({
    version: app.value?.version ?? '',
    apiProtocol: app.value?.apiProtocol ?? null,
    connection:
      eagle === 'connected' ? '已连接' : eagle === 'disconnected' ? '未连接·下载可用' : '正在检测',
    eagle: app.value === null ? '未接入' : app.value.eagleAvailable ? '可用' : '不可用',
    tools: toolRows,
    adapters: adapterLine,
    capture:
      capture.value === null
        ? '未接入'
        : `${phaseLabel(capture.value.phase)} · 候选 ${capture.value.candidateCount} · 证书${certText(capture.value.certInstalled)}`,
    missing,
    plans: plans.value,
  });

  return (
    <div className="flex flex-col">
      <PageHeading
        title="导出诊断信息"
        sub="单个 JSON 文件，导出前已剔除 Cookie、签名地址、解密密钥与本地路径"
      />

      {!exportAvailable && status === 'ready' && (
        <NoticeBar tone="error">桌面端未连接：诊断导出接口尚不可用。</NoticeBar>
      )}
      {status === 'loading' && <NoticeBar>正在读取诊断快照…</NoticeBar>}

      {/* ===== 上：导出操作卡 ===== */}
      <Card title="导出诊断文件">
        <div className="flex flex-wrap items-center gap-2 px-[17px] py-[14px]">
          <Button
            variant="primary"
            disabled={exporting || !exportAvailable}
            aria-busy={exporting}
            onClick={() => {
              void exportDiagnostics();
            }}
          >
            {exporting && <Spinner />}
            {exporting ? '正在导出…' : '导出诊断信息'}
          </Button>
          <Button
            disabled={!exportAvailable}
            onClick={() => {
              void openDir();
            }}
          >
            打开导出目录
          </Button>
          <Button onClick={() => setCopyOpen(true)}>复制诊断</Button>
        </div>

        <div className="border-t border-line px-[17px] py-[12px] text-[12.5px] leading-[1.6]">
          {exporting && <p className="text-content-2">正在导出…</p>}
          {exportPhase === 'success' && lastExport !== null && (
            <div className="flex flex-col gap-0.5">
              <p className="text-content-2">已导出到程序导出目录：</p>
              <p className="font-mono text-[12px] break-all text-content">{lastExport.fileName}</p>
              <p className="text-content-3">
                {formatTimestamp(lastExport.createdAt) || '时间未提供'} ·{' '}
                {formatBytes(lastExport.bytes) || '大小未知'}
              </p>
            </div>
          )}
          {exportPhase === 'failed' && exportError !== null && (
            <p role="alert" className="text-err">
              {exportError.code !== null && (
                <span className="font-mono text-[12px]">{exportError.code} · </span>
              )}
              {exportError.text}
            </p>
          )}
          {exportPhase === 'idle' && (
            <p className="text-content-2">
              导出到程序导出目录。
              {lastExport !== null && (
                <span className="ml-1 font-mono text-[12px] text-content-3">
                  {lastExport.fileName}
                </span>
              )}
            </p>
          )}
          {openDirError !== null && (
            <p role="status" className="mt-1 text-err">
              打开导出目录失败：{openDirError}
            </p>
          )}
        </div>

        {/* 截断说明：后端给了 truncated 才渲染（不在前端臆造截断结论）。 */}
        {lastExport?.truncated === true && (
          <div className="border-t border-line px-[17px] py-[12px]">
            <NoticeBar>
              导出文件超过 {formatBytes(EXPORT_BYTE_LIMIT)} 上限已截断。
              {lastExport.truncations !== undefined && lastExport.truncations.length > 0 && (
                <ul className="mt-1 flex flex-col gap-0.5">
                  {lastExport.truncations.map((item) => (
                    <li key={item.group} className="font-mono text-[12px]">
                      {item.group} · 保留 {item.bytes} 字节
                    </li>
                  ))}
                </ul>
              )}
            </NoticeBar>
          </div>
        )}

        <p className="border-t border-line px-[17px] py-[11px] text-[12px] leading-[1.6] text-content-3">
          {SENSITIVE_NOTE}
        </p>
      </Card>

      {/* ===== 下：只读卡片区（六张快照卡）===== */}
      <Card title="连接与版本">
        <Field label="产品版本">
          <ReadingText reading={app}>
            {(value) => (value.version.trim() === '' ? '未知' : value.version)}
          </ReadingText>
        </Field>
        <Field label="API 协议">
          <ReadingText reading={app}>{(value) => value.apiProtocol}</ReadingText>
        </Field>
        <Field label="连接状态">
          <ConnectionPill />
        </Field>
        <Field label="Eagle 可用性">
          <ReadingText reading={app}>
            {(value) => (value.eagleAvailable ? '可用' : '不可用')}
          </ReadingText>
        </Field>
      </Card>

      <Card title="媒体工具">
        {toolRows.map((tool) => (
          <Field key={tool.name} label={tool.name}>
            <span className="font-mono text-[12px]">
              {tool.version === '' ? '版本未知' : tool.version}
            </span>
            <Pill tone={tool.ready === null ? 'mute' : tool.ready ? 'ok' : 'err'}>
              {tool.ready === null ? '未接入' : tool.ready ? '就绪' : '未就绪'}
            </Pill>
            {tool.stale === true && (
              <Pill tone="warn">{`可能过期 · 已 ${String(tool.ageDays)} 天`}</Pill>
            )}
          </Field>
        ))}
        {staleNotice !== null && <NoticeBar tone="info">{staleNotice}</NoticeBar>}
        <ReadingNote reading={tools} name="媒体工具状态" />
      </Card>

      <Card title="系统代理">
        <Field label="代理模式">
          <ReadingText reading={settings}>{(value) => proxyModeText(value.proxyMode)}</ReadingText>
        </Field>
        <Field label="是否启用">
          <ReadingText reading={tools}>
            {(value) => proxyEnabledText(value.systemProxyEnabled)}
          </ReadingText>
        </Field>
        <Field label="本次取字节的代理模式">
          <ReadingText reading={tools}>
            {(value) => (
              <span className="font-mono text-[12px]">{proxyValueText(value.fetchProxyMode)}</span>
            )}
          </ReadingText>
        </Field>
        <Field label="本次取字节的重定向策略">
          <ReadingText reading={tools}>
            {(value) => (
              <span className="font-mono text-[12px]">
                {proxyValueText(value.fetchRedirectPolicy)}
              </span>
            )}
          </ReadingText>
        </Field>
        <p className="px-[17px] py-[11px] text-[12px] leading-[1.6] text-content-3">
          只显示状态：代理地址与 PAC 地址不显示，也不进导出文件（[09 §3.5] 的 E 组口径）。
        </p>
      </Card>

      <Card title="缓存与磁盘">
        {cacheRows(cache.value).map((row) => (
          <Field key={row.label} label={row.label}>
            <span>{formatBytes(row.bytes) || '0 B'}</span>
            <span className="text-content-3">
              {row.files} {row.unit}
            </span>
          </Field>
        ))}
        <Field label="保留期">
          <ReadingText reading={cache}>
            {(value) =>
              value.retentionDays === 0 ? '0 天（不自动清理）' : `${value.retentionDays} 天`
            }
          </ReadingText>
        </Field>
        <Field label="磁盘剩余">
          <span className="text-content-3">未接入：只在导出文件的 J 组里</span>
        </Field>
        <ReadingNote reading={cache} name="缓存统计" />
      </Card>

      <Card title="站点适配器" tip={ADAPTER_STALE_TIP}>
        {sites.value === null ? (
          <div className="px-[17px] py-[11px] text-[12.5px]">
            <ReadingText reading={sites}>{() => null}</ReadingText>
          </div>
        ) : (
          <>
            <Field label="概览">{adapterLine}</Field>
            <ul>
              {sites.value.map((site, index) => {
                const check = adapterCheckOf(site);
                // 适配器 ID 是业务键；后端没给 ID 时才退回序号（列表不重排）。
                const key = site.id ?? site.domain ?? site.name ?? `adapter-${index}`;
                return (
                  <li
                    key={key}
                    className="flex flex-wrap items-center gap-2 border-b border-line px-[17px] py-[10px] text-[12.5px] last:border-b-0"
                  >
                    <span className="font-mono text-[12px] text-content">
                      {site.id ?? '（未提供 ID）'}
                    </span>
                    {site.isGeneric === true && <Pill tone="mute">通用</Pill>}
                    {site.hostRuleCount !== undefined && (
                      <span className="text-content-3">{site.hostRuleCount} 条主机规则</span>
                    )}
                    <span className="flex-1" />
                    <span className="text-content-3">{site.updatedFor ?? '从未核对'}</span>
                    <Pill tone={check === 'checked' ? 'ok' : check === 'stale' ? 'warn' : 'mute'}>
                      {adapterCheckText(check)}
                    </Pill>
                  </li>
                );
              })}
            </ul>
          </>
        )}
      </Card>

      <Card title="捕获与证书">
        {capture.value === null ? (
          <div className="px-[17px] py-[11px] text-[12.5px]">
            <ReadingText reading={capture}>{() => null}</ReadingText>
          </div>
        ) : (
          <>
            <Field label="捕获阶段">{phaseLabel(capture.value.phase)}</Field>
            <Field label="候选数">{capture.value.candidateCount}</Field>
            <Field label="证书">{certText(capture.value.certInstalled)}</Field>
            <Field label="证书指纹">
              <span className="font-mono text-[12px]">
                {fingerprintText(capture.value.certFingerprint)}
              </span>
            </Field>
            <Field label="系统代理">{proxyText(capture.value.proxyApplied)}</Field>
          </>
        )}
      </Card>

      {/* ===== 导出内容清单（A~N，键名即导出 JSON 的顶层键）===== */}
      <Card title="导出内容清单（A–N）">
        <p className="px-[17px] pt-[12px] text-[12.5px] leading-[1.6] text-content-2">
          导出物是单个 UTF-8 JSON 文件，顶层 <span className="font-mono text-[12px]">schema</span>{' '}
          固定为 1；
          {exportLimitText()}。{EXTENSION_COPY_NOTE}。
        </p>
        <ol className="grid grid-cols-1 gap-x-6 gap-y-2 px-[17px] py-[12px] lg:grid-cols-2">
          {DIAGNOSTIC_GROUPS.map((group) => (
            <li key={group.key} className="flex items-start gap-2 text-[12px] leading-[1.6]">
              <span
                aria-hidden
                className="mt-[1px] grid h-[18px] w-[18px] flex-none place-items-center rounded-[5px] bg-accent-soft text-[11px] font-semibold text-accent"
              >
                {group.letter}
              </span>
              <span className="min-w-0">
                <span className="font-semibold text-content">{group.title}</span>
                <span className="ml-1.5 font-mono text-[11.5px] text-content-3">{group.key}</span>
                <span className="block text-content-2">{group.content}</span>
              </span>
            </li>
          ))}
        </ol>
      </Card>

      <CopyDialog open={copyOpen} text={summary} onClose={() => setCopyOpen(false)} />
    </div>
  );
}
