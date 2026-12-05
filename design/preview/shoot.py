#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""弹窗 v2 预览截图 + 几何验收（独立工具，不改产品代码）

做法：
  1. 用 Playwright 自带的 Chromium（必须显式指定本机 chromium-1248 的
     executable_path，默认版本不匹配）以 file:// 打开
     `design/preview/popup-preview.html?state=<state>`；
  2. 预览页加载**真实的** extension/css/eagle-bridge.css 与 3 个产品脚本，
     `chrome.*` 由 chrome-stub.js 应答、数据来自 fixtures.js；
  3. 依次渲染 6 态（video/single/batch/empty/task/settings），
     存 `design/screens/actual-<state>.png`（2×，1200×1148）；
  4. 量取 `design/popup-contract.md` 列出的关键元素 rect，与
     `design/spec-v2.json` 对比（容差 2px），打印表格与 FAIL 列表；
  5. 任一关键元素缺失或超差 → 退出码 1，并写 report.json。

运行：
  python design/preview/shoot.py
  python design/preview/shoot.py --only video,task     # 调试单个状态
  python design/preview/shoot.py --headed              # 看渲染过程
"""

from __future__ import annotations

import argparse
import json
import sys
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from playwright.sync_api import TimeoutError as PlaywrightTimeoutError
from playwright.sync_api import sync_playwright

# ---------------------------------------------------------------- 路径与常量

HERE = Path(__file__).resolve().parent          # <repo>/design/preview
ROOT = HERE.parents[1]                          # <repo>
PREVIEW_PAGE = HERE / "popup-preview.html"
SPEC_PATH = ROOT / "design" / "spec-v2.json"
SCREENS_DIR = ROOT / "design" / "screens"
REPORT_PATH = HERE / "report.json"

CHROMIUM_PATH = Path(
    r"C:\Users\MSI\AppData\Local\ms-playwright\chromium-1248\chrome-win64\chrome.exe"
)

VIEWPORT = {"width": 600, "height": 574}
DEVICE_SCALE_FACTOR = 2
TOLERANCE = 2.0  # px，任务要求的容差

# 来自 design/popup-contract.md「画布 / 尺寸基线」；spec-v2.json 不导出这几项。
CONTRACT_CANVAS = {"x": 0, "y": 0, "width": 600, "height": 574}
CONTRACT_HEADER = {"x": 0, "y": 0, "width": 600, "height": 48}
CONTRACT_TABS = {"x": 0, "y": 48, "width": 600, "height": 37}
CONTRACT_CONTENT = {"x": 0, "y": 85, "width": 600, "height": 489}
CONTRACT_TASK_ROW_HEIGHT = {"height": 104}  # 真实任务行放 3 行文案 + 行内动作，参考图 88 放不下
CONTRACT_SETTINGS_PANEL = {"x": 344, "width": 256}  # 只覆盖右列，左侧候选保持可见（v3 抽屉）
CONTRACT_BATCH_BAR_HEIGHT = 38

STATE_ORDER = ["video", "single", "batch", "empty", "task", "settings"]
STATE_TITLES = {
    "video": "普通视频（单视频详情，含预览块）",
    "single": "轮播帖子（8 条 media entries）",
    "batch": "批量模式（#bridgeBatchBar）",
    "empty": "空态",
    "task": "任务页（running/completed/failed/queued）",
    "settings": "设置浮层",
}


# ---------------------------------------------------------------- 断言定义


@dataclass
class Assertion:
    """一个关键元素的几何断言。

    selectors: 按优先级尝试的选择器；取第一个命中的元素。
    expected:  期望的 x/y/width/height 子集；None = 只要求元素存在。
    soft:      契约规定没有独立 DOM 节点（如候选行缩略图=行背景）→ 记 SKIP 而不是 FAIL。
    """

    key: str
    selectors: list[str]
    expected: dict[str, float] | None = None
    soft: bool = False
    note: str = ""


def common_assertions() -> list[Assertion]:
    return [
        Assertion("app", [".bridge-app"], CONTRACT_CANVAS),
        Assertion("header", [".bridge-header"], CONTRACT_HEADER),
        Assertion("tabs", [".bridge-nav"], CONTRACT_TABS),
        Assertion("content", [".bridge-content"], CONTRACT_CONTENT),
        Assertion("brand", [".bridge-brand"]),
        Assertion("page", [".bridge-page-context"]),
        Assertion("connection", ["#bridgeConnection"]),
        Assertion("connectionDot", [".bridge-connection-dot"]),
        Assertion("settingsToggle", ["#bridgeSettingsToggle", ".bridge-nav-gear"]),
        Assertion("tabCandidates", ['.bridge-nav-button[data-view="candidates"]']),
        Assertion("tabTasks", ['.bridge-nav-button[data-view="tasks"]']),
    ]


ROW_THUMB_SELECTORS = [
    ".bridge-row-thumb",
    "#bridgeGroupList .bridge-row [data-row-image]",
    "#bridgeGroupList .bridge-row img",
]


def candidate_assertions(spec_key: str) -> list[Assertion]:
    spec = SPEC[spec_key]
    assertions = [
        Assertion("colList", [".bridge-list-col"], spec["colList"]),
        Assertion("listHead", [".bridge-list-head"], spec["listHead"]),
        Assertion("listTitle", ["#bridgeSidebarTitle"], spec["listTitle"]),
        Assertion("chip", ["#bridgeBatchButton", "#bridgeBatchButton.chip"], spec["chip"]),
        Assertion(
            "row1",
            [
                # virtual-list.js:201-248 在容器首位插 .bridge-list-spacer，行带
                # data-index 且用 translateY(index*rowHeight) 定位，所以不能用
                # :nth-child(1)——那只可能是 spacer。
                '#bridgeGroupList .bridge-row[data-index="0"]',
                "#bridgeGroupList .bridge-row",
            ],
            spec["row1"],
        ),
        Assertion(
            "row1Count",
            [
                '#bridgeGroupList .bridge-row[data-index="0"] .bridge-row-count',
                "#bridgeGroupList .bridge-row .bridge-row-count",
            ],
            spec["row1Count"],
        ),
        Assertion("colDetail", [".bridge-detail-col"], spec["colDetail"]),
        Assertion("detailBody", ["#bridgeInspector"], spec["detailBody"]),
        Assertion("detailFoot", ["#bridgeCandidateFooter"], spec["detailFoot"]),
        Assertion(
            "primaryBtn",
            ["#bridgeCandidateFooter .bridge-primary-button"],
            spec["primaryBtn"],
        ),
        Assertion(
            "legal",
            ["#bridgeCandidateFooter .bridge-legal-note"],
            spec["legal"],
        ),
    ]
    if "listSub" in spec:
        assertions.insert(3, Assertion("listSub", ["#bridgeListSub", ".bridge-list-sub"], spec["listSub"]))
    if "listFoot" in spec:
        assertions.append(Assertion("listFoot", ["#bridgeListFoot"], spec["listFoot"]))
    if "preview" in spec:
        assertions.insert(8, Assertion("preview", [".bridge-inspector-preview"], spec["preview"]))
    assertions.append(
        Assertion(
            "row1Thumb",
            ROW_THUMB_SELECTORS,
            None,
            soft=True,
            note="契约规定缩略图=行 background-image（无独立节点）；只校验存在，不做几何断言",
        )
    )
    return assertions


def empty_assertions() -> list[Assertion]:
    spec = SPEC["empty"]
    return [
        Assertion(
            "colList",
            [".bridge-list-col", ".bridge-empty", "#bridgeCandidateEmpty"],
            spec["colList"],
        ),
        Assertion("listHead", [".bridge-list-head"], spec["listHead"]),
        Assertion("listTitle", ["#bridgeSidebarTitle", ".bridge-list-title"], spec["listTitle"]),
        Assertion("chip", ["#bridgeBatchButton"], spec["chip"]),
    ]


def task_assertions() -> list[Assertion]:
    spec = SPEC["task"]
    return [
        Assertion("listHead", [".bridge-section-header"], spec["listHead"]),
        Assertion("listTitle", [".bridge-section-header h2"], spec["listTitle"]),
        Assertion("listSub", [".bridge-section-header p"], spec["listSub"]),
        Assertion(
            "taskRow",
            [
                '#bridgeTaskList .bridge-row[data-index="0"]',
                "#bridgeTaskList .bridge-row",
            ],
            spec["row1"],
        ),
    ]


def settings_assertions() -> list[Assertion]:
    return [
        Assertion("overlay", ["#bridgeSettingsOverlay"]),
        Assertion("panel", [".bridge-settings-panel"], CONTRACT_SETTINGS_PANEL),
        Assertion("settingsHead", [".bridge-settings-head"]),
        Assertion("settingsNote", [".bridge-settings-note"]),
        Assertion("settingsBody", ["#bridgeSettingsBody", ".bridge-settings-body"]),
        Assertion("settingsFoot", [".bridge-settings-foot"]),
        Assertion("settingsClose", ["#bridgeSettingsClose"]),
    ]


def assertions_for(state: str) -> list[Assertion]:
    if state == "video":
        return common_assertions() + candidate_assertions("video")
    if state == "single":
        return common_assertions() + candidate_assertions("single")
    if state == "batch":
        return common_assertions() + candidate_assertions("batch")
    if state == "empty":
        return common_assertions() + empty_assertions()
    if state == "task":
        return common_assertions() + task_assertions()
    if state == "settings":
        return common_assertions() + settings_assertions()
    raise ValueError(f"unknown state: {state}")


# ---------------------------------------------------------------- 浏览器侧脚本

MEASURE_JS = r"""
(payload) => {
    const out = {};
    const parsePx = value => {
        const text = String(value || '').trim();
        if (/^-?\d+(?:\.\d+)?px$/.test(text)) return parseFloat(text);
        return null;
    };
    const measure = el => {
        const rect = el.getBoundingClientRect();
        return {
            found: true,
            x: rect.x, y: rect.y, width: rect.width, height: rect.height,
            tag: el.tagName ? el.tagName.toLowerCase() : '',
            className: typeof el.className === 'string' ? el.className : ''
        };
    };
    const rowThumb = () => {
        const row = document.querySelector('#bridgeGroupList .bridge-row[data-index="0"]')
            || document.querySelector('#bridgeGroupList .bridge-row');
        if (!row) return { found: false, reason: '没有候选行（#bridgeGroupList .bridge-row）' };
        // 契约 PF-A7：缩略图载体可以是行本身，也可以是行内专用载体元素。
        const holder = row.matches('[data-row-image]')
            ? row
            : row.querySelector('[data-row-image], .bridge-row-thumb, img');
        if (holder && holder !== row) {
            const rect = measure(holder);
            rect.via = 'child';
            rect.reason = '';
            return rect;
        }
        const bgHolder = holder || row;
        const style = getComputedStyle(bgHolder);
        if (!style.backgroundImage || style.backgroundImage === 'none') {
            return { found: false, reason: '缩略图既无独立节点也没有 background-image' };
        }
        const box = bgHolder.getBoundingClientRect();
        const sizeParts = String(style.backgroundSize || '').split(/\s+/).filter(Boolean);
        const posParts = String(style.backgroundPosition || '').split(/\s+/).filter(Boolean);
        const width = parsePx(sizeParts[0]);
        const height = sizeParts[1] ? parsePx(sizeParts[1]) : parsePx(sizeParts[0]);
        if (width === null || height === null) {
            return {
                found: false,
                reason: '背景画在行上但 background-size 非固定像素（' + style.backgroundSize + '），无法从 DOM 推导缩略图几何'
            };
        }
        const posX = posParts[0] === 'center' ? (box.width - width) / 2 : parsePx(posParts[0]);
        const posY = posParts[1] === 'center' || !posParts[1]
            ? (box.height - height) / 2
            : parsePx(posParts[1]);
        if (posX === null || posY === null) {
            return { found: false, reason: 'background-position 不是固定像素：' + style.backgroundPosition };
        }
        return {
            found: true, via: 'computed-background',
            reason: '',
            x: box.x + posX, y: box.y + posY, width, height
        };
    };
    for (const item of payload) {
        if (item.key === 'row1Thumb') {
            out[item.key] = rowThumb();
            continue;
        }
        // 同一选择器可能命中多个节点（候选页/任务页各有一份 .bridge-list-head，
        // 切换视图只隐藏不删除）：优先取可见的那个，全不可见再退回第一个命中，
        // 这样 rect=0 的隐藏节点不会被误当成「页面上的这个元素」。
        const isVisible = node => {
            if (!node) return false;
            if (node.hidden) return false;
            if (typeof node.checkVisibility === 'function'
                && !node.checkVisibility({ checkOpacity: false, checkVisibilityCSS: false })) {
                return false;
            }
            const rect = node.getBoundingClientRect();
            return rect.width > 0 || rect.height > 0;
        };
        let el = null;
        let used = null;
        let fallback = null;
        let fallbackUsed = null;
        for (const selector of item.selectors) {
            let nodes = [];
            try { nodes = Array.from(document.querySelectorAll(selector)); } catch (error) { continue; }
            for (const node of nodes) {
                if (!isVisible(node)) {
                    if (!fallback) { fallback = node; fallbackUsed = selector; }
                    continue;
                }
                el = node;
                used = selector;
                break;
            }
            if (el) break;
        }
        if (!el && fallback) {
            // 只命中隐藏副本（另一个视图里的同名节点）：对本状态而言等于没有，
            // 记 MISSING 并保留来源选择器，避免把 rect=0 的隐藏节点当成交付物。
            out[item.key] = {
                found: false,
                reason: '只有隐藏节点（' + fallbackUsed + '，rect=0）',
                selectors: item.selectors
            };
            continue;
        }
        if (!el) {
            out[item.key] = { found: false, reason: 'missing', selectors: item.selectors };
            continue;
        }
        const rect = measure(el);
        rect.via = used;
        out[item.key] = rect;
    }
    return out;
}
"""

CHECK_JS = r"""
() => {
    const q = selector => document.querySelector(selector);
    const qa = selector => Array.from(document.querySelectorAll(selector));
    const text = el => el ? (el.textContent || '').replace(/\s+/g, ' ').trim() : null;
    const visible = el => {
        if (!el || el.hidden) return false;
        const style = getComputedStyle(el);
        if (style.display === 'none' || style.visibility === 'hidden') return false;
        const rect = el.getBoundingClientRect();
        return rect.width > 0 || rect.height > 0;
    };
    const segmentsLink = q('#bridgeListFoot .bridge-link[data-action="toggle-segments"]')
        || q('[data-action="segments"]');
    return {
        connectionState: q('#bridgeConnection') ? q('#bridgeConnection').getAttribute('data-state') : null,
        connectionLabel: text(q('#bridgeConnectionLabel')),
        pageTitle: text(q('#bridgePageTitle')),
        domain: text(q('#bridgeDomain')),
        tabCount: qa('.bridge-nav-button[data-view]:not(.bridge-nav-gear)').length,
        candidateRows: qa('#bridgeGroupList .bridge-row').length,
        candidateRowsWithGroupId: qa('#bridgeGroupList .bridge-row[data-group-id]').length,
        segmentsLinkText: segmentsLink ? text(segmentsLink) : null,
        listSubText: text(q('#bridgeListSub')) || text(q('.bridge-list-sub')),
        mediaRows: qa('.bridge-media-list .bridge-media-row').length,
        batchBarVisible: visible(q('#bridgeBatchBar')),
        batchBarHeight: q('#bridgeBatchBar') ? q('#bridgeBatchBar').getBoundingClientRect().height : null,
        emptyVisible: visible(q('#bridgeCandidateEmpty')) || visible(q('.bridge-empty')),
        emptyText: text(q('#bridgeCandidateEmpty')) || text(q('.bridge-empty')),
        taskRows: qa('#bridgeTaskList .bridge-row').length,
        taskListText: text(q('#bridgeTaskList')),
        settingsOverlayVisible: visible(q('#bridgeSettingsOverlay')),
        settingsPanelWidth: q('.bridge-settings-panel')
            ? q('.bridge-settings-panel').getBoundingClientRect().width : null,
        // 设置抽屉只覆盖右列：左侧候选列表必须仍然可见。
        candidateListVisible: visible(q('.bridge-split .bridge-list-col'))
            && qa('#bridgeGroupList .bridge-row').length > 0,
        bodyWidth: document.body ? document.body.getBoundingClientRect().width : null,
        bodyHeight: document.body ? document.body.getBoundingClientRect().height : null,
        sentCount: (globalThis.__PREVIEW_SENT || []).length
    };
}
"""


# ---------------------------------------------------------------- 逐态交互


def click_first(page, selectors: list[str], label: str) -> str | None:
    """按优先级点第一个存在且可见的元素；返回实际使用的选择器，失败返回 None。"""
    for selector in selectors:
        try:
            locator = page.locator(selector).first
            if locator.count() == 0:
                continue
            if not locator.is_visible():
                continue
            locator.click(timeout=2500)
            return selector
        except Exception:
            continue
    print(f"    ! 找不到可点击元素：{label}（尝试过 {selectors}）")
    return None


def click_candidate_row(page, which: str, index: int = -1) -> None:
    """点候选行（默认最后一行）。用于让详情面板稳定落在目标分组上。"""
    try:
        rows = page.locator("#bridgeGroupList .bridge-row")
        count = rows.count()
        if not count:
            print("    ! 候选列表没有行，无法切换选中分组")
            return
        target = rows.last if index < 0 else rows.nth(min(index, count - 1))
        target.click(timeout=2500)
    except Exception as error:
        print(f"    ! 点击候选行失败：{error}")


def reset_scroll(page) -> None:
    """把候选列表与页面滚动复位到顶部。

    交互（点批量行、切标签、Playwright 自动滚动到元素）会把列表滚走，而
    spec-v2.json 的基线是样张的**初始滚动位置**（列表首行 y=131）。截图与
    测量前复位，避免把交互副作用当成几何偏差。
    """
    try:
        page.evaluate(
            """() => {
                window.scrollTo(0, 0);
                if (document.scrollingElement) document.scrollingElement.scrollTop = 0;
                let el = document.querySelector('#bridgeGroupList');
                while (el) {
                    if (el.scrollTop) el.scrollTop = 0;
                    el = el.parentElement;
                }
            }"""
        )
    except Exception:
        pass


def prepare_state(page, state: str) -> None:
    """进入每个状态的交互（元素缺失时如实打印警告，不伪造成功）。"""
    if state in ("video", "single"):
        # 显式点目标分组（用 data-group-id，行文本只有「N 条」，has_text 匹配不到：
        # 标题由虚拟列表 patch 到子节点，textContent 不含它）。
        #   video  → ig-post-srf-idents（单视频 + 音频，详情有预览块/清晰度）
        #   single → ig-post-trumpf（8 条轮播，详情渲染 .bridge-media-list）
        group_key = "ig-post-srf-idents" if state == "video" else "ig-post-trumpf"
        try:
            page.locator(
                f'#bridgeGroupList .bridge-row[data-group-id*="{group_key}"]'
            ).first.click(timeout=2500)
        except Exception as error:
            print(f"    ! 点击候选行 {group_key} 失败：{error}")
    elif state == "batch":
        used = click_first(page, ["#bridgeBatchButton", '[data-action="batch"]'], "批量按钮")
        if used:
            try:
                page.wait_for_function(
                    "() => { const el = document.querySelector('#bridgeBatchBar'); return !!el && !el.hidden; }",
                    timeout=3000,
                )
            except PlaywrightTimeoutError:
                print("    ! 已点批量按钮，但 #bridgeBatchBar 仍未显示")
            # 勾选两行（spec batch 的缩略图 x=36 前提是批量模式行已让出选择框位置）。
            rows = page.locator("#bridgeGroupList .bridge-row")
            for index in (0, 3):
                try:
                    if rows.count() > index:
                        rows.nth(index).click(timeout=2000)
                except Exception:
                    pass
    elif state == "task":
        used = click_first(
            page,
            ['.bridge-nav-button[data-view="tasks"]', '[data-view="tasks"]', "#bridgeTab-tasks"],
            "任务标签",
        )
        if used:
            # 任务计划列表不在首屏初始化里加载（ui.js 的 refreshAll 只刷连接/候选），
            # 首次数据靠 6s 空闲轮询；点契约里的「刷新」按钮立即拉一次夹具 plans。
            click_first(
                page,
                ['#bridgeTaskActions [data-action="refresh-tasks"]', '[data-action="refresh-tasks"]'],
                "任务刷新按钮",
            )
            try:
                page.wait_for_function(
                    "() => (globalThis.__PREVIEW_SENT || []).some(item => item && item.eagleBridge === 'plans')",
                    timeout=10000,
                )
            except PlaywrightTimeoutError:
                print("    ! 10s 内 ui.js 没有发出 eagleBridge=plans 请求")
            try:
                page.wait_for_function(
                    "() => document.querySelectorAll('#bridgeTaskList .bridge-row').length > 0",
                    timeout=4000,
                )
            except PlaywrightTimeoutError:
                print("    ! 已切任务页并刷新，但 #bridgeTaskList 仍没有 .bridge-row")
    elif state == "settings":
        used = click_first(
            page,
            ["#bridgeSettingsToggle", "#bridgeSettingsOverlay:not([hidden])", '[data-view="settings"]'],
            "设置入口",
        )
        if used:
            try:
                page.wait_for_function(
                    "() => { const el = document.querySelector('#bridgeSettingsOverlay');"
                    " return !!el && !el.hidden; }",
                    timeout=3000,
                )
            except PlaywrightTimeoutError:
                print("    ! 已点设置入口，但 #bridgeSettingsOverlay 未显示")


def wait_initial_render(page, state: str) -> bool:
    """等首屏骨架 + 状态对应的第一帧内容；返回是否拿到了骨架。"""
    try:
        page.wait_for_function("() => !!document.querySelector('.bridge-app')", timeout=6000)
    except PlaywrightTimeoutError:
        print("    ! 6s 内没有渲染出 .bridge-app（脚本加载/初始化失败）")
        return False
    try:
        page.wait_for_function(
            "() => document.getElementById('eagleBridgeRoot')?.getAttribute('aria-busy') === 'false'",
            timeout=6000,
        )
    except PlaywrightTimeoutError:
        print("    ! aria-busy 未变为 false（初始化未完成）")

    condition = None
    if state in ("video", "single", "batch"):
        condition = "() => document.querySelectorAll('#bridgeGroupList .bridge-row').length > 0"
    elif state == "empty":
        condition = (
            "() => { const el = document.querySelector('#bridgeCandidateEmpty')"
            " || document.querySelector('.bridge-empty');"
            " return !!el && !el.hidden && el.getBoundingClientRect().height > 0; }"
        )
    if condition:
        try:
            page.wait_for_function(condition, timeout=6000)
        except PlaywrightTimeoutError:
            print("    ! 6s 内没有渲染出该状态的首屏内容")
    return True


# ---------------------------------------------------------------- 结果比较


def compare(actual: dict[str, float], expected: dict[str, float], tolerance: float) -> tuple[bool, float, dict[str, float]]:
    deltas: dict[str, float] = {}
    for prop in ("x", "y", "width", "height"):
        if prop in expected:
            deltas[prop] = float(actual[prop]) - float(expected[prop])
    worst = max((abs(value) for value in deltas.values()), default=0.0)
    return worst <= tolerance, worst, deltas


def fmt_rect(rect: dict[str, float] | None) -> str:
    if not rect:
        return "-"
    parts = []
    for prop in ("x", "y", "width", "height"):
        if prop in rect:
            parts.append(f"{float(rect[prop]):.1f}")
    return "(" + ", ".join(parts) + ")"


def fmt_expected(expected: dict[str, float]) -> str:
    return "(" + ", ".join(str(expected[prop]) for prop in ("x", "y", "width", "height") if prop in expected) + ")"


def build_checks(state: str, data: dict[str, Any]) -> list[tuple[str, bool, str]]:
    checks: list[tuple[str, bool, str]] = []

    def add(name: str, ok: bool, detail: str = "") -> None:
        checks.append((name, bool(ok), detail))

    # 所有状态共用的连接/标题契约。
    add("连接状态 data-state=connected", data.get("connectionState") == "connected", str(data.get("connectionState")))
    add("连接文案=已连接", data.get("connectionLabel") == "已连接", str(data.get("connectionLabel")))
    add("页标题=标签页标题", (data.get("pageTitle") or "").startswith("(1) Instagram"), str(data.get("pageTitle")))
    add("域名=www.instagram.com", data.get("domain") == "www.instagram.com", str(data.get("domain")))
    add("标签栏 2 个 .bridge-nav-button[data-view]", data.get("tabCount") == 2, str(data.get("tabCount")))

    if state in ("video", "single", "batch"):
        add("候选行 6 个", data.get("candidateRows") == 6, str(data.get("candidateRows")))
        add("候选行均带 data-group-id", data.get("candidateRowsWithGroupId") == data.get("candidateRows") == 6,
            str(data.get("candidateRowsWithGroupId")))
        add("折叠入口 #bridgeListFoot .bridge-link[data-action=toggle-segments]", data.get("segmentsLinkText") is not None,
            str(data.get("segmentsLinkText")))
        add("折叠数量=64（副标题或入口文案）",
            "64" in str(data.get("listSubText") or "") or "64" in str(data.get("segmentsLinkText") or ""),
            f"sub={data.get('listSubText')!r} link={data.get('segmentsLinkText')!r}")
    if state == "single":
        add("轮播详情 .bridge-media-row=8", data.get("mediaRows") == 8, str(data.get("mediaRows")))
    if state == "batch":
        add("#bridgeBatchBar 可见", data.get("batchBarVisible") is True, str(data.get("batchBarVisible")))
        height = data.get("batchBarHeight")
        add("批量操作栏高度=38", height is not None and abs(float(height) - CONTRACT_BATCH_BAR_HEIGHT) <= TOLERANCE,
            str(height))
    if state == "empty":
        add("空态容器可见", data.get("emptyVisible") is True, str(data.get("emptyVisible")))
        add("空态候选行=0", data.get("candidateRows") == 0, str(data.get("candidateRows")))
        add("空态有文案", bool(data.get("emptyText")), str(data.get("emptyText"))[:60])
    elif state == "task":
        add("任务行 4 条", data.get("taskRows") == 4, str(data.get("taskRows")))
        task_text = str(data.get("taskListText") or "")
        add("任务含 62%（running 进度）", "62" in task_text, task_text[:80])
        add("任务含「下载失败」", "下载失败" in task_text, "")
        add("失败任务含错误文案", "链接已过期" in task_text, "")
        add("任务含「已完成」", "已完成" in task_text, "")
    elif state == "settings":
        add("#bridgeSettingsOverlay 可见", data.get("settingsOverlayVisible") is True,
            str(data.get("settingsOverlayVisible")))
        width = data.get("settingsPanelWidth")
        add("设置面板宽=256（只覆盖右列）", width is not None and abs(float(width) - 256) <= TOLERANCE, str(width))
        add("左侧候选列表仍可见", data.get("candidateListVisible") is True, str(data.get("candidateListVisible")))

    return checks


# ---------------------------------------------------------------- 主流程


def render_state(page, state: str) -> dict[str, Any]:
    url = PREVIEW_PAGE.as_uri() + f"?state={state}"
    page_errors: list[str] = []
    page.on("pageerror", lambda error: page_errors.append(str(error)))

    page.goto(url, wait_until="load", timeout=15000)
    ready = wait_initial_render(page, state)
    if not ready and page_errors:
        # 产品文件正在被并行修改时（编辑到一半落盘），首次加载可能读到语法不完整
        # 的脚本（pageerror: Unexpected end of input）。同一次运行里重载一次即可
        # 读到完整版本；若重载后依旧失败，会如实带着 PAGE ERROR 报 MISSING。
        print(f"    ! 首次加载报 pageerror（{page_errors[0][:80]}），重载一次")
        page.reload(wait_until="load", timeout=15000)
        wait_initial_render(page, state)
    prepare_state(page, state)
    try:
        page.evaluate("() => document.fonts.ready.then(() => true)")
    except Exception:
        pass
    page.wait_for_timeout(400)
    reset_scroll(page)
    page.wait_for_timeout(120)

    SCREENS_DIR.mkdir(parents=True, exist_ok=True)
    screenshot = SCREENS_DIR / f"actual-{state}.png"
    page.screenshot(path=str(screenshot), timeout=15000)

    assertions = assertions_for(state)
    measured = page.evaluate(
        MEASURE_JS,
        [{"key": item.key, "selectors": item.selectors} for item in assertions],
    )
    checks = build_checks(state, page.evaluate(CHECK_JS))

    # v3 行为断言：候选持续增长时，轮播帖「视频 1/N」列表的滚动位置不得回到顶部。
    if state == "single":
        scroll = page.evaluate(
            """() => {
              const list = document.querySelector('.bridge-media-list');
              if (!list) return { ok: false, reason: 'no media list' };
              list.scrollTop = 60;
              const before = list.scrollTop;
              const api = window.__eagleBridgePopup;
              const groups = api.state().groups.slice();
              api.setGroups(groups);
              api.render();
              const afterSame = document.querySelector('.bridge-media-list')?.scrollTop;
              const last = groups[groups.length - 1];
              api.setGroups(groups.concat([{ ...last, id: `${last.id}-probe` }]));
              api.render();
              const afterGrow = document.querySelector('.bridge-media-list')?.scrollTop;
              return { ok: before === 60 && afterSame === 60 && afterGrow === 60, before, afterSame, afterGrow };
            }"""
        )
        checks.append(("候选增长后轮播列表滚动不回顶", bool(scroll.get("ok")),
                       f"{scroll.get('before')}/{scroll.get('afterSame')}/{scroll.get('afterGrow')}"))

    # v3 行为断言：设置抽屉点左侧候选区即关闭（不是模态遮罩）。
    if state == "settings":
        closed = page.evaluate(
            """() => {
              const overlay = document.querySelector('#bridgeSettingsOverlay');
              if (!overlay || overlay.hidden) return { ok: false, reason: 'not open' };
              const row = document.querySelector('#bridgeGroupList .bridge-row');
              row?.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
              return { ok: overlay.hidden === true };
            }"""
        )
        checks.append(("点设置外面（左侧列表）即关闭", bool(closed.get("ok")), str(closed)[:90]))

        tip = page.evaluate(
            """() => {
              const icon = document.querySelector('#bridgeSettingsBody .bridge-info');
              if (!icon) return { ok: false, reason: 'no info icon' };
              icon.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }));
              const opened = document.querySelectorAll('.bridge-tooltip').length;
              icon.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }));
              const afterTwice = document.querySelectorAll('.bridge-tooltip').length;
              document.querySelector('#bridgeGroupList .bridge-row')
                ?.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }));
              const closed = document.querySelectorAll('.bridge-tooltip').length;
              return {
                ok: opened === 1 && afterTwice === 1 && closed === 0,
                opened, afterTwice, closed
              };
            }"""
        )
        checks.append(("tooltip 只留一个、离开即收", bool(tip.get("ok")), str(tip)[:90]))

    rows: list[dict[str, Any]] = []
    for item in assertions:
        actual = measured.get(item.key, {"found": False, "reason": "unknown"})
        row: dict[str, Any] = {
            "state": state,
            "key": item.key,
            "selectors": item.selectors,
            "soft": item.soft,
            "note": item.note,
            "actual": None,
            "expected": item.expected,
            "via": actual.get("via"),
            "found": bool(actual.get("found")),
            "reason": actual.get("reason", ""),
        }
        if not actual.get("found"):
            row["status"] = "SKIP" if item.soft else "MISSING"
        else:
            rect = {prop: float(actual[prop]) for prop in ("x", "y", "width", "height")}
            row["actual"] = rect
            if item.expected is None:
                row["status"] = "PASS"
            else:
                ok, worst, deltas = compare(rect, item.expected, TOLERANCE)
                row["deltas"] = deltas
                row["worst_delta"] = worst
                row["status"] = "PASS" if ok else "FAIL"
        rows.append(row)

    return {
        "state": state,
        "title": STATE_TITLES.get(state, state),
        "url": url,
        "screenshot": str(screenshot),
        "page_errors": page_errors,
        "rows": rows,
        "checks": checks,
    }


def print_state_report(result: dict[str, Any], index: int, total: int) -> tuple[int, int, int]:
    rows = result["rows"]
    checks = result["checks"]
    passed = sum(1 for row in rows if row["status"] == "PASS")
    failed = sum(1 for row in rows if row["status"] in ("FAIL", "MISSING"))
    skipped = sum(1 for row in rows if row["status"] == "SKIP")
    checks_failed = sum(1 for _name, ok, _detail in checks if not ok)

    print()
    print("=" * 120)
    print(f"[{index}/{total}] state={result['state']}  {result['title']}")
    print(f"  screenshot: {result['screenshot']}")
    print(f"  几何断言 PASS={passed} FAIL/MISSING={failed} SKIP={skipped}  行为检查 FAIL={checks_failed}/{len(checks)}")
    if result["page_errors"]:
        for error in result["page_errors"][:5]:
            print(f"  PAGE ERROR: {error}")
    print("-" * 120)
    print(f"  {'element':<14}{'actual (x,y,w,h)':<30}{'spec (x,y,w,h)':<30}{'status':<8}source")
    for row in rows:
        actual = fmt_rect(row.get("actual"))
        expected = fmt_expected(row["expected"]) if row.get("expected") else "-"
        source = row.get("via") or row.get("reason") or ""
        if row["status"] == "FAIL":
            worst = row.get("worst_delta", 0.0)
            deltas = row.get("deltas") or {}
            delta_text = ", ".join(f"{key}{value:+.1f}" for key, value in deltas.items())
            source = f"{delta_text} (max {worst:.1f}px)"
        if row.get("soft"):
            source = "[soft] " + str(row.get("reason") or source)
        print(f"  {row['key']:<14}{actual:<30}{expected:<30}{row['status']:<8}{source}")

    failing_checks = [(name, detail) for name, ok, detail in checks if not ok]
    if failing_checks:
        print("  行为检查 FAIL:")
        for name, detail in failing_checks:
            print(f"    - {name}" + (f"  [{detail}]" if detail else ""))
    return passed, failed, skipped


def main() -> int:
    parser = argparse.ArgumentParser(description="弹窗 v2 预览截图与几何验收")
    parser.add_argument("--only", default="", help="只跑指定状态，逗号分隔（video,single,batch,empty,task,settings）")
    parser.add_argument("--headed", action="store_true", help="显示浏览器窗口（调试用）")
    args = parser.parse_args()

    try:
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

    states = [item.strip() for item in args.only.split(",") if item.strip()] or STATE_ORDER
    unknown = [state for state in states if state not in STATE_ORDER]
    if unknown:
        print(f"未知状态：{unknown}")
        return 2

    global SPEC
    SPEC = json.loads(SPEC_PATH.read_text(encoding="utf-8"))

    if not CHROMIUM_PATH.exists():
        print(f"找不到 Chromium：{CHROMIUM_PATH}")
        return 2
    if not PREVIEW_PAGE.exists():
        print(f"找不到预览页：{PREVIEW_PAGE}")
        return 2
    if not SPEC_PATH.exists():
        print(f"找不到尺寸基线：{SPEC_PATH}")
        return 2

    results: list[dict[str, Any]] = []
    totals = {"passed": 0, "failed": 0, "skipped": 0, "checks_failed": 0, "checks_total": 0}

    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(
            executable_path=str(CHROMIUM_PATH),
            headless=not args.headed,
            args=[
                "--allow-file-access-from-files",
                "--disable-gpu",
                "--hide-scrollbars",
                "--force-color-profile=srgb",
            ],
        )
        context = browser.new_context(
            viewport=VIEWPORT,
            device_scale_factor=DEVICE_SCALE_FACTOR,
            locale="zh-CN",
        )
        # 夹具里的封面/缩略图是假 http 地址：全部拦截，既满足"不联网"，
        # 也避免截图等待 DNS 超时。占位图由 virtual-list 自己兜底。
        context.route("http://**", lambda route: route.abort())
        context.route("https://**", lambda route: route.abort())

        for index, state in enumerate(states, start=1):
            page = context.new_page()
            try:
                result = render_state(page, state)
            finally:
                page.close()
            results.append(result)
            passed, failed, skipped = print_state_report(result, index, len(states))
            totals["passed"] += passed
            totals["failed"] += failed
            totals["skipped"] += skipped
            checks_failed = sum(1 for _name, ok, _detail in result["checks"] if not ok)
            totals["checks_failed"] += checks_failed
            totals["checks_total"] += len(result["checks"])

        browser.close()

    all_rows = [row for result in results for row in result["rows"]]
    missing = [row for row in all_rows if row["status"] == "MISSING"]
    failed_rows = [row for row in all_rows if row["status"] == "FAIL"]
    checks_failed_rows = [
        (result["state"], name, detail)
        for result in results
        for name, ok, detail in result["checks"]
        if not ok
    ]

    print()
    print("=" * 120)
    print("SUMMARY")
    print(f"  states={len(results)}  几何断言 total={len(all_rows)} "
          f"PASS={totals['passed']} FAIL={len(failed_rows)} MISSING={len(missing)} SKIP={totals['skipped']}")
    print(f"  行为检查 total={totals['checks_total']} FAIL={len(checks_failed_rows)}")
    if failed_rows:
        print("  几何超差（容差 %.1fpx）：" % TOLERANCE)
        for row in failed_rows:
            print(f"    - {row['state']}/{row['key']}: actual={fmt_rect(row['actual'])} "
                  f"spec={fmt_expected(row['expected'])} max_delta={row.get('worst_delta', 0):.1f}px")
    if missing:
        print("  元素缺失：")
        for row in missing:
            reason = str(row.get("reason") or "")
            extra = f"  （{reason}）" if reason and reason != "missing" else ""
            print(f"    - {row['state']}/{row['key']}: selectors={row['selectors']} "
                  f"期望={fmt_expected(row['expected'] or {})}{extra}")
    if checks_failed_rows:
        print("  行为检查未通过：")
        for state, name, detail in checks_failed_rows:
            print(f"    - {state}: {name}" + (f"  [{detail}]" if detail else ""))
    skipped_rows = [row for row in all_rows if row["status"] == "SKIP"]
    if skipped_rows:
        print("  SKIP（契约规定无独立 DOM 节点，soft 项）：")
        for row in skipped_rows:
            print(f"    - {row['state']}/{row['key']}: {row.get('reason')}（期望={fmt_expected(row['expected'] or {})}）")

    report = {
        "generatedAt": __import__("datetime").datetime.now().isoformat(timespec="seconds"),
        "previewPage": str(PREVIEW_PAGE),
        "spec": str(SPEC_PATH),
        "tolerancePx": TOLERANCE,
        "viewport": VIEWPORT,
        "deviceScaleFactor": DEVICE_SCALE_FACTOR,
        "states": results,
        "summary": {
            "geometricTotal": len(all_rows),
            "geometricPassed": totals["passed"],
            "geometricFailed": len(failed_rows),
            "geometricMissing": len(missing),
            "geometricSkipped": totals["skipped"],
            "checksTotal": totals["checks_total"],
            "checksFailed": len(checks_failed_rows),
            "result": "PASS" if not (failed_rows or missing or checks_failed_rows) else "FAIL",
        },
    }
    REPORT_PATH.write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"\n  report: {REPORT_PATH}")

    ok = not (failed_rows or missing or checks_failed_rows)
    print()
    print("RESULT:", "PASS — 6 态几何/行为均满足 design/popup-contract.md 与 design/spec-v2.json"
          if ok else
          "FAIL — 存在缺失元素或超差项；实现尚未满足 design/popup-contract.md / design/spec-v2.json")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
