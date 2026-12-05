"""临时探针：打印真实渲染下关键元素的几何与计算样式。"""

from __future__ import annotations

import json
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import shoot  # noqa: E402

from playwright.sync_api import sync_playwright  # noqa: E402

PROBE_JS = r"""
() => {
  const pick = (selector) => {
    const el = document.querySelector(selector);
    if (!el) return null;
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    return {
      rect: {x: +r.x.toFixed(1), y: +r.y.toFixed(1), w: +r.width.toFixed(1), h: +r.height.toFixed(1)},
      style: {
        height: cs.height, minHeight: cs.minHeight, padding: cs.padding,
        display: cs.display, float: cs.float, overflow: cs.overflow,
        flexDirection: cs.flexDirection, flexWrap: cs.flexWrap, flexBasis: cs.flexBasis,
        justifyContent: cs.justifyContent, alignItems: cs.alignItems,
        position: cs.position, right: cs.right, left: cs.left, width: cs.width,
        backgroundSize: cs.backgroundSize, backgroundPosition: cs.backgroundPosition,
        fontSize: cs.fontSize, lineHeight: cs.lineHeight,
      },
    };
  };
  const viewport = document.querySelector(".bridge-list-viewport");
  return {
    items: {
      chip: pick("#bridgeBatchButton"),
      footer: pick(".bridge-detail-col footer"),
      primary: pick(".bridge-detail-col footer .bridge-primary-button"),
      inspector: pick("#bridgeInspector"),
      preview: pick(".bridge-inspector-preview"),
      row1: pick("#bridgeGroupList .bridge-row"),
      rowText: pick("#bridgeGroupList .bridge-row .bridge-row-text"),
      listHead: pick(".bridge-list-head"),
      listFoot: pick("#bridgeListFoot"),
      mediaRow: pick(".bridge-media-row"),
      mediaActions: pick(".bridge-media-actions"),
      legalNote: pick(".bridge-footer .bridge-legal-note"),
      footerInner: pick(".bridge-footer"),
    },
    scroll: viewport ? {top: viewport.scrollTop, height: viewport.clientHeight} : null,
  };
}
"""


def main() -> int:
    state = sys.argv[1] if len(sys.argv) > 1 else "video"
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
        print(json.dumps(page.evaluate(PROBE_JS), ensure_ascii=False, indent=2))
        browser.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
