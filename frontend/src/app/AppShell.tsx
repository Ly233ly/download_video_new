import { useState } from 'react';
import { DEFAULT_PAGE, type PageKey } from '../navigation';
import { DiagnosticsPage } from '../pages/DiagnosticsPage';
import { MediaPage } from '../pages/MediaPage';
import { SettingsPage } from '../pages/SettingsPage';
import { WechatPage } from '../pages/WechatPage';
import { Sidebar } from './Sidebar';
import { TopBar } from './TopBar';

/**
 * 页面切换只替换内容区（[09 §2.3]、[16 §4.7]）：外壳组件实例不变。
 *
 * 四个页面键（[09 §2.1]）都已接线真实实现，占位页与 `PAGE_STAGE` 一并移除：
 * 留着它们就等于在代码里留着一份「这页还没做」的假事实。
 */
export function AppShell() {
  const [page, setPage] = useState<PageKey>(DEFAULT_PAGE);

  return (
    <div className="flex h-full flex-col">
      <TopBar />
      <div className="flex min-h-0 flex-1">
        <Sidebar current={page} onSelect={setPage} />
        <main className="main-scroll min-w-0 flex-1 overflow-y-auto px-[26px] pt-[22px] pb-[30px]">
          {page === 'media' ? (
            <MediaPage />
          ) : page === 'settings' ? (
            <SettingsPage />
          ) : page === 'wechat' ? (
            <WechatPage />
          ) : page === 'diagnostics' ? (
            <DiagnosticsPage />
          ) : null}
        </main>
      </div>
    </div>
  );
}
