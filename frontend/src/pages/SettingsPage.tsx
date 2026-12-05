import { useEffect } from 'react';
import type { ReactNode } from 'react';

import type { ProxyMode } from '../bindings';
import { Button } from '../components/Button';
import { NoticeBar } from '../components/NoticeBar';
import { PageHeading } from '../components/PageHeading';
import { formatBytes } from '../lib/planView';
import { formatDateTime, parseRetentionDays, proxyProblem, retentionHint } from '../lib/settings';
import { useSettingsStore } from '../stores/settings';
import { useThemeStore } from '../stores/theme';

/**
 * 设置页（[09 §3.4]，分组顺序照文档：网络代理 → 文件管理 → 启动 → 外观 → 更新 → 关于）。
 *
 * 状态全部来自 `stores/settings` 与 `stores/theme`——页面**不直接调绑定层**
 * （[16 §3] 的 S2），也不做业务判断（B-313）：能不能存、取什么值由 Go 侧说了算。
 *
 * 三条硬约束落在哪里：
 *
 *  - **B-806**：代理输入读的是 `draft.proxyMode ?? view.proxyMode`；刷新只换权威 `view`
 *    （`stores/settings.load`），所以重新读取**不会**覆盖用户还没保存的输入。
 *  - **保存失败**：留在本页，`NoticeBar` 给出中文原因并说明"输入已保留"（可恢复）；
 *    store 不因为一次失败就清空草稿。
 *  - **保留期 `0`**：文案由 `lib/settings.retentionHint` 如实表达"关闭自动清理、
 *    不影响手动清理"；两个清理按钮都是显式动作，与保留期无关。
 *
 * 本页**刻意没有**「浏览器下载模式」开关（B-220、[09 §3.4] :131-135）：它的写入方
 * 只有扩展弹窗，桌面端重复提供会造出第二个状态源。曾经用一条提示解释"为什么没有"，
 * 2026-12-05 按要求删掉——不显示不等于提供第二个状态源。
 *
 * 刷新时机：[09 `PF-1`] 禁止轮询，[16 §4.3] 禁止组件内 `setInterval` 做状态同步。
 * 因此只有"挂载 / 窗口重新聚焦时读一次"（`stores/settings.start`，与 `stores/plans`
 * 的既有做法一致）加上用户显式点击「刷新统计」。
 */
export function SettingsPage() {
  const missingBindings = useSettingsStore((state) => state.missingBindings);
  const status = useSettingsStore((state) => state.status);
  const loadError = useSettingsStore((state) => state.loadError);
  const view = useSettingsStore((state) => state.view);
  const draft = useSettingsStore((state) => state.draft);
  const saving = useSettingsStore((state) => state.saving);
  const proxyNotice = useSettingsStore((state) => state.proxyNotice);
  const retentionNotice = useSettingsStore((state) => state.retentionNotice);
  const autostartNotice = useSettingsStore((state) => state.autostartNotice);
  const cache = useSettingsStore((state) => state.cache);
  const cacheError = useSettingsStore((state) => state.cacheError);
  const clearing = useSettingsStore((state) => state.clearing);
  const clearResult = useSettingsStore((state) => state.clearResult);
  const clearError = useSettingsStore((state) => state.clearError);
  const app = useSettingsStore((state) => state.app);
  const appError = useSettingsStore((state) => state.appError);
  const editProxyMode = useSettingsStore((state) => state.editProxyMode);
  const editProxyUrl = useSettingsStore((state) => state.editProxyUrl);
  const editRetentionDays = useSettingsStore((state) => state.editRetentionDays);
  const saveProxy = useSettingsStore((state) => state.saveProxy);
  const saveRetention = useSettingsStore((state) => state.saveRetention);
  const setAutostart = useSettingsStore((state) => state.setAutostart);
  const clearCache = useSettingsStore((state) => state.clearCache);
  const refreshCache = useSettingsStore((state) => state.refreshCache);
  const start = useSettingsStore((state) => state.start);
  const detach = useSettingsStore((state) => state.detach);

  // 主题复用既有 store（[16 §4.7]：token 与状态的单一来源），不另写一套。
  const theme = useThemeStore((state) => state.theme);
  const themePending = useThemeStore((state) => state.pending);
  const themeError = useThemeStore((state) => state.error);
  const setTheme = useThemeStore((state) => state.setTheme);

  // 读取一次 + 窗口重新聚焦时再读；卸载时取消监听（[16 §4.1] `P-109`）。
  // 刻意不在这里放任何定时器：前端不轮询（[09 `PF-1`]）。
  useEffect(() => {
    start();
    return () => {
      detach();
    };
  }, [start, detach]);

  const editable = view !== null;
  const mode: ProxyMode = draft.proxyMode ?? view?.proxyMode ?? 'auto';
  const proxyUrl = draft.proxyUrl ?? view?.proxyUrl ?? '';
  const retentionText =
    draft.retentionText ?? (view === null ? '' : String(view.cacheRetentionDays));

  // 本页先行提示（[09 §3.4] :139）；最终仍以后端拒绝为准。
  const liveProblem = view === null ? null : proxyProblem(mode, proxyUrl);

  const parsedRetention = parseRetentionDays(retentionText);
  const retentionHintText = parsedRetention.ok
    ? retentionHint(parsedRetention.value)
    : retentionText.trim() === ''
      ? '请填写 0–365 的整数；0 = 关闭自动清理'
      : parsedRetention.message;

  const version = app === null ? '' : app.version.trim();
  const versionText = version === '' ? '未知' : version;
  const versionNote =
    appError === null ? '' : `未能从桌面端读取版本（${appError}）；界面构建版本 ${__APP_VERSION__}`;
  const lastCheck = view === null ? '' : formatDateTime(view.lastUpdateCheck);

  // 统计做成 FlClash 式 metric tile：上面小标签、中间大数值、下面计数说明。
  const cacheTiles =
    cache === null
      ? []
      : [
          {
            label: '临时',
            value: formatBytes(cache.tempBytes) || '未知',
            note: `${cache.tempPlans} 个计划目录`,
          },
          {
            label: '预览',
            value: formatBytes(cache.previewBytes) || '未知',
            note: `${cache.previewFiles} 个文件`,
          },
          {
            label: '调试素材',
            value: formatBytes(cache.debugBytes) || '未知',
            note: `${cache.debugFiles} 个文件`,
          },
          {
            label: '日志',
            value: formatBytes(cache.logBytes) || '未知',
            note: `${cache.logFiles} 个文件`,
          },
        ];

  return (
    <div className="flex flex-col">
      <PageHeading title="设置" sub="配置的权威来源是本地数据库，不另设配置文件" />

      {/* 三种状态都要说清楚（照 MediaPage 的做法），不假装"这是一份正常设置" */}
      {missingBindings && (
        <NoticeBar tone="error">
          桌面端未连接：设置与缓存接口尚不可用。下面的内容都是占位，改动不会被保存。
        </NoticeBar>
      )}
      {!missingBindings && status === 'error' && (
        <NoticeBar tone="error">设置未能从桌面端读取：{loadError}</NoticeBar>
      )}
      {!missingBindings && status === 'loading' && <NoticeBar>正在读取设置…</NoticeBar>}

      {/* ===== 网络代理 ===== */}
      <Card>
        <Row label="网络代理">
          <Segmented
            label="代理模式"
            value={mode}
            disabled={!editable || saving}
            onChange={(next) => {
              editProxyMode(next);
            }}
            options={[
              { value: 'auto', label: '自动' },
              { value: 'direct', label: '直连' },
              { value: 'manual', label: '手动' },
            ]}
          />
          <span className="text-[12px] text-content-3">Eagle、本机 API 与回环通信始终直连</span>
        </Row>

        <Row label="手动代理地址">
          <input
            type="text"
            aria-label="手动代理地址"
            className={INPUT_CLASS}
            placeholder="http://127.0.0.1:7890"
            value={proxyUrl}
            disabled={!editable || saving || mode !== 'manual'}
            onChange={(event) => {
              editProxyUrl(event.target.value);
            }}
          />
          <Button
            variant="primary"
            disabled={!editable || saving}
            onClick={() => {
              void saveProxy();
            }}
          >
            保存代理设置
          </Button>
          {liveProblem !== null && <FullLine tone="err">{liveProblem}</FullLine>}
          {proxyNotice !== null && (
            <FullLine>
              <NoticeBar tone={proxyNotice.tone}>{proxyNotice.text}</NoticeBar>
            </FullLine>
          )}
        </Row>
      </Card>

      {/* ===== 文件管理（FlClash 卡片式，2026-12-05 按要求重做） =====
          一块卡片装一件事：图标方块 + 标题 + 指标瓦片（metric tile）+ 右侧动作，
          清理结果与保留期放在卡片内独立分区，不再把统计和三个按钮挤成一行。 */}
      <Card>
        <div className="flex items-start gap-[12px] px-[17px] pb-[10px] pt-[14px]">
          <div className="mt-[1px] grid h-[40px] w-[40px] flex-none place-items-center rounded-[12px] bg-accent-soft text-accent">
            <CacheIcon />
          </div>
          <div className="min-w-0 flex-1">
            <div className="text-[14px] font-semibold text-content">程序缓存</div>
            <div className="mt-[2px] text-[11.5px] leading-[1.6] text-content-3">
              手动清理不碰「已完成」目录，也不会删掉活动任务的缓存（B-405）。
            </div>
          </div>
          <div className="flex flex-none flex-wrap items-center justify-end gap-[6px]">
            <Button
              variant="primary"
              disabled={!editable || clearing !== null}
              onClick={() => {
                void clearCache('manual');
              }}
            >
              清理缓存
            </Button>
            <Button
              disabled={!editable || clearing !== null}
              onClick={() => {
                void clearCache('auto');
              }}
            >
              按保留期清理
            </Button>
            <Button
              disabled={!editable || clearing !== null}
              onClick={() => {
                void refreshCache();
              }}
            >
              刷新
            </Button>
          </div>
        </div>

        {/* 指标瓦片：label 小字 / 数值大字 / 计数说明，照 FlClash 仪表盘的数值卡 */}
        <div className="grid grid-cols-4 gap-[8px] px-[17px] pb-[14px] pl-[69px]">
          {cache === null ? (
            <span className="col-span-4 text-[11.5px] text-content-3">
              {cacheError === null ? '缓存统计读取中…' : '缓存统计未能读取'}
            </span>
          ) : (
            cacheTiles.map((tile) => (
              <div
                key={tile.label}
                className="rounded-[10px] border border-line bg-surface-2 px-[10px] py-[8px]"
              >
                <div className="text-[11px] text-content-3">{tile.label}</div>
                <div className="mt-[1px] text-[17px] font-semibold leading-[1.35] text-content">
                  {tile.value}
                </div>
                <div className="text-[10.5px] text-content-3">{tile.note}</div>
              </div>
            ))
          )}
        </div>

        {(clearing !== null || cacheError !== null || clearError !== null || clearResult !== null) && (
          <div className="flex flex-col gap-2 px-[17px] pb-[12px]">
            {clearing !== null && (
              <FullLine>
                正在{clearing === 'manual' ? '清理缓存' : '按保留期清理'}…请稍候
              </FullLine>
            )}
            {cacheError !== null && (
              <NoticeBar tone="error">缓存统计未能读取：{cacheError}</NoticeBar>
            )}
            {clearError !== null && (
              <NoticeBar tone="error">缓存清理失败：{clearError}</NoticeBar>
            )}
            {clearResult !== null && (
              <NoticeBar tone={clearResult.failed > 0 ? 'error' : 'info'}>
                {clearResult.mode === 'auto' ? '按保留期清理完成：' : '清理完成：'}
                释放 {formatBytes(clearResult.freedBytes) || '未知'}，删除{' '}
                {clearResult.removedFiles} 个文件，跳过 {clearResult.skippedActive} 个活动任务目录，
                失败 {clearResult.failed} 项。
              </NoticeBar>
            )}
          </div>
        )}

        {/* 保留期：同一张卡片的独立分区，分割线分开 */}
        <div className="flex flex-wrap items-center gap-[10px] border-t border-line px-[17px] py-[13px]">
          <span className="w-[84px] flex-none text-[13px] text-content-2">自动保留期</span>
          <input
            type="text"
            inputMode="numeric"
            aria-label="自动保留期（天）"
            className={INPUT_CLASS}
            value={retentionText}
            disabled={!editable || saving}
            onChange={(event) => {
              editRetentionDays(event.target.value);
            }}
          />
          <span className="text-[12px] text-content-3">天</span>
          <Button
            variant="primary"
            disabled={!editable || saving}
            onClick={() => {
              void saveRetention();
            }}
          >
            保存保留期
          </Button>
          <span className="w-full text-[11.5px] leading-[1.6] text-content-3">
            {retentionHintText}
          </span>
          {retentionNotice !== null && (
            <div className="w-full">
              <NoticeBar tone={retentionNotice.tone}>{retentionNotice.text}</NoticeBar>
            </div>
          )}
        </div>
      </Card>

      {/* ===== 启动（2026-12-05 按用户要求新增） =====
          写的是系统启动项（HKCU Run），不是 settings 表：开关状态以后端现场查询为准，
          读不到系统状态时按钮禁用，不假装"已关闭"。 */}
      <Card>
        <Row label="开机自启">
          <Segmented
            label="开机自启"
            value={view?.autostart === true ? 'on' : 'off'}
            disabled={!editable || saving}
            onChange={(next) => {
              void setAutostart(next === 'on');
            }}
            options={[
              { value: 'on', label: '开启' },
              { value: 'off', label: '关闭' },
            ]}
          />
          <span className="text-[12px] text-content-3">
            登录 Windows 后自动在后台启动；已在运行时再启动只会聚焦已有窗口
          </span>
          {autostartNotice !== null && (
            <FullLine>
              <NoticeBar tone={autostartNotice.tone}>{autostartNotice.text}</NoticeBar>
            </FullLine>
          )}
        </Row>
      </Card>

      {/* ===== 外观 ===== */}
      <Card>
        <Row label="外观">
          <Segmented
            label="主题"
            value={theme}
            disabled={themePending}
            onChange={(next) => {
              void setTheme(next);
            }}
            options={[
              { value: 'light', label: '浅色' },
              { value: 'dark', label: '深色' },
            ]}
          />
          <span className="text-[12px] text-content-3">主题在首帧前确定，切换不重建界面</span>
          {themeError !== null && (
            <FullLine>
              <NoticeBar tone="error">主题未能保存：{themeError}</NoticeBar>
            </FullLine>
          )}
        </Row>
      </Card>

      {/* ===== 更新 ===== */}
      <Card>
        <Row label="版本">
          <span className="text-[12px] text-content-2">{versionText}</span>
          {/* 后端 `UpdateCheck` 尚未落地（阶段 8）：按钮保持禁用并说明，不得假装成功 */}
          <Button disabled title="桌面端尚未提供检查更新接口（阶段 8）">
            检查更新
          </Button>
          {versionNote !== '' && <FullLine tone="muted">{versionNote}</FullLine>}
          <FullLine tone="muted">
            桌面端尚未提供「检查更新」接口（阶段 8），按钮暂不可用——这里不会假装检查成功。
          </FullLine>
        </Row>

        <Row label="上次检查">
          <span className="text-[12px] text-content-3">
            {lastCheck === '' ? '尚未检查过' : lastCheck}
          </span>
        </Row>
      </Card>

      {/* ===== 关于 ===== */}
      <Card>
        <Row label="版本">
          <span className="text-[12px] text-content-2">{versionText}</span>
        </Row>

        <Row label="许可证">
          <span className="text-[12px] text-content-2">GPL-3.0</span>
          <FullLine tone="muted">
            组合发行按 GPL-3.0 分发，并提供对应源码；许可证全文随安装包一并提供。
          </FullLine>
        </Row>

        <Row label="源码获取">
          <span className="font-mono text-[12px] text-content-2 select-all">{SOURCE_URL}</span>
          <FullLine tone="muted">克隆或下载 `main` 分支即可获得完整源码。</FullLine>
        </Row>

        <Row label="关于">
          <span className="text-[12px] text-content-3">留底下载器 · 想留的，留个底。</span>
        </Row>
      </Card>
    </div>
  );
}

/** 设置卡片——设计稿 `.card`。 */
function Card({ children }: { children: ReactNode }) {
  return (
    <section className="mb-[14px] rounded-card border border-line bg-surface shadow-card">
      {children}
    </section>
  );
}

/**
 * 设置项行——设计稿 `.field`：左边名称（132px 固定），右边控件与说明。
 *
 * 说明只留一句、11.5px 三级文字色（[09 §4.8] 的同一取向），不放大段文字。
 */
function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-center gap-[12px] border-b border-line px-[17px] py-[14px] last:border-b-0">
      <div className="w-[132px] flex-none text-[13px] text-content-2">{label}</div>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">{children}</div>
    </div>
  );
}

/** 占满一行的附属文字（`.field .v` 是 flex-wrap，`w-full` 让它换到下一行）。 */
function FullLine({ tone = 'muted', children }: { tone?: 'muted' | 'err'; children: ReactNode }) {
  const color = tone === 'err' ? 'text-err' : 'text-content-3';
  return <div className={`w-full text-[11.5px] leading-[1.6] ${color}`}>{children}</div>;
}

/** 程序缓存图标（数据库/归档抽屉）。 */
function CacheIcon() {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <ellipse cx="12" cy="5.5" rx="7.5" ry="3" />
      <path d="M4.5 5.5v6c0 1.66 3.36 3 7.5 3s7.5-1.34 7.5-3v-6" />
      <path d="M4.5 11.5v6c0 1.66 3.36 3 7.5 3s7.5-1.34 7.5-3v-6" />
    </svg>
  );
}

/** 分段控件——[09 §4.7]：描边容器 + 选中段强调色填充白字 600。 */
function Segmented<V extends string>({
  label,
  value,
  options,
  disabled = false,
  onChange,
}: {
  label: string;
  value: V;
  options: ReadonlyArray<{ value: V; label: string }>;
  disabled?: boolean;
  onChange: (value: V) => void;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className="inline-flex overflow-hidden rounded-nav border border-line bg-surface-2"
    >
      {options.map((option) => {
        const on = option.value === value;
        return (
          <button
            key={option.value}
            type="button"
            aria-pressed={on}
            disabled={disabled}
            onClick={() => {
              onChange(option.value);
            }}
            className={[
              'px-[14px] py-[6px] text-[12.5px] transition-colors duration-100',
              'focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-accent',
              'disabled:cursor-not-allowed disabled:opacity-45',
              on ? 'bg-accent font-semibold text-accent-ink' : 'text-content-2 hover:text-content',
            ].join(' ')}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}

/**
 * 输入框——[09 §4.7]：次级表面底 + 1px 描边；focus 描边转强调色 + 3px 强调色浅底光晕。
 * 尺寸与 `.field input` 一致（13px、`min-width: 210px`）。
 */
const INPUT_CLASS = [
  'min-w-[210px] rounded-ctl border border-line bg-surface-2 px-3 py-[7px] text-[13px] text-content',
  'placeholder:text-content-3 focus:border-accent focus:ring-[3px] focus:ring-accent-soft focus:outline-none',
  'disabled:cursor-not-allowed disabled:opacity-45',
].join(' ');

/** 源码仓库（README.md）。桌面端不打开外链，只给可复制的地址。 */
const SOURCE_URL = 'https://github.com/Ly233ly/download_video_new';
