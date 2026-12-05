"""临时探针：打印指定选择器的几何与计算样式。用法：probe_sel.py task ".bridge-task-list .bridge-row,.bridge-task-actions,.bridge-task-copy" """

from __future__ import annotations

import json
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import shoot  # noqa: E402
from playwright.sync_api import sync_playwright  # noqa: E402

JS = r"""
(selectors) => {
  const out = {};
  for (const selector of selectors) {
    const el = document.querySelector(selector);
    if (!el) { out[selector] = null; continue; }
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    out[selector] = {
      rect: {x: +r.x.toFixed(1), y: +r.y.toFixed(1), w: +r.width.toFixed(1), h: +r.height.toFixed(1)},
      display: cs.display, gridTemplateColumns: cs.gridTemplateColumns, gridTemplateRows: cs.gridTemplateRows,
      flexDirection: cs.flexDirection, width: cs.width, height: cs.height, minHeight: cs.minHeight,
      padding: cs.padding, overflow: cs.overflow, alignItems: cs.alignItems, justifyItems: cs.justifyItems,
      gridColumn: cs.gridColumn, gridRow: cs.gridRow, position: cs.position,
    };
  }
  return out;
}
"""


def main() -> int:
    state = sys.argv[1] if len(sys.argv) > 1 else "task"
    selectors = sys.argv[2].split(",") if len(sys.argv) > 2 else []
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(
            executable_path=str(shoot.CHROMIUM_PATH),
            headless=True,
            args=["--allow-file-access-from-files", "--disable-gpu", "--hide-scrollbars", "--force-color-profile=srgb"],
        )
        context = browser.new_context(viewport=shoot.VIEWPORT, device_scale_factor=2, locale="zh-CN")
        context.route("http://**", lambda route: route.abort())
        context.route("https://**", lambda route: route.abort())
        page = context.new_page()
        page.goto(shoot.PREVIEW_PAGE.as_uri() + f"?state={state}", wait_until="load", timeout=15000)
        shoot.wait_initial_render(page, state)
        shoot.prepare_state(page, state)
        page.wait_for_timeout(400)
        print(json.dumps(page.evaluate(JS, selectors), ensure_ascii=False, indent=2))
        browser.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
