import { useState } from 'react';
import { DEFAULT_PAGE, type PageKey } from '../navigation';
import { MediaPage } from '../pages/MediaPage';
import { PlaceholderPage } from '../pages/PlaceholderPage';
import { SettingsPage } from '../pages/SettingsPage';
import { Sidebar } from './Sidebar';
import { TopBar } from './TopBar';

/**
 * 仍是占位页的页面所属阶段（[13 §2]），用于占位文案。
 *
 * 只列**真正还在用占位页**的页面：`media`（下载任务）与 `settings`（设置）都已接线，
 * 若留在这里就会与「功能尚未实现。」的真实实现互相矛盾。
 */
const PAGE_STAGE: Record<Exclude<PageKey, 'media' | 'settings'>, string> = {
  wechat: '阶段 5',
  idm: '阶段 4',
  diagnostics: '阶段 6',
};

/** 页面切换只替换内容区（[09 §2.3]、[16 §4.7]）：外壳组件实例不变。 */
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
          ) : (
            <PlaceholderPage page={page} stage={PAGE_STAGE[page]} />
          )}
        </main>
      </div>
    </div>
  );
}
