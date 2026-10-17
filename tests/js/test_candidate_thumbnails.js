"use strict";

/*
 * 候选封面来源决策（07 §6.2 `P-107`）与详情面板封面的回归测试。
 *
 * 真缺陷（用户截图）：抖音精选页上，「候选」列表两行都是蓝色兜底图标，右侧详情面板
 * 是一块**白框 + 候选标题文字**。后者是浏览器的默认行为——旧版详情面板无条件渲染
 * `attrs: { src: candidateThumbUrl(group), alt: group.title }`，候选没有 http 封面时
 * `<img>` 加载失败，浏览器就把 `alt` 文本画在框里。
 *
 * 本测试不引入 jsdom，分两部分：
 *   1. **纯逻辑**：`EagleBridgeUILogic` 的 `inspectorThumbPlan` / `rowThumbUrl` /
 *      `previewFrameUrl` / `mediaPreviewsRequest`（决策必须能从 DOM 之外验证）；
 *   2. **源码扫描**：把弹窗不再画坏图、列表仍 http-only、预览帧只走一次原始通道
 *      （`P-107`/`P-109`）这几条钉在源码里。
 */

const fs = require("fs");
const path = require("path");

const EXTENSION_ROOT = path.resolve(__dirname, "..", "..", "extension");
const logic = require(path.join(EXTENSION_ROOT, "js", "eagle-bridge-ui-logic.js"));

const uiSource = fs.readFileSync(path.join(EXTENSION_ROOT, "js", "eagle-bridge-ui.js"), "utf8");
const logicSource = fs.readFileSync(path.join(EXTENSION_ROOT, "js", "eagle-bridge-ui-logic.js"), "utf8");
const backgroundSource = fs.readFileSync(path.join(EXTENSION_ROOT, "js", "background.js"), "utf8");
const virtualListSource = fs.readFileSync(path.join(EXTENSION_ROOT, "js", "virtual-list.js"), "utf8");
const popupSource = fs.readFileSync(path.join(EXTENSION_ROOT, "popup.html"), "utf8");

let total = 0;
let failed = 0;

function check(name, condition, detail = "") {
    total += 1;
    if (condition) {
        console.log("PASS  " + name);
        return;
    }
    failed += 1;
    console.log("FAIL  " + name + (detail ? " — " + detail : ""));
}

function same(name, actual, expected) {
    const left = JSON.stringify(actual);
    const right = JSON.stringify(expected);
    check(name, left === right, "期望 " + right + "，实际 " + left);
}

// 从源码里截一个同级函数体（缩进 4 空的 `}` 收尾），扫描用；截不到就回空串（断言自然失败）。
function bodyOf(source, signature) {
    const match = source.match(new RegExp(signature.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\([^)]*\\)\\s*\\{[\\s\\S]*?\\n {4}\\}"));
    return match ? match[0] : "";
}

const JPEG_FRAME = "data:image/jpeg;base64," + "A".repeat(64);

// ---------------------------------------------------------------- A. 详情面板来源决策

same(
    "A1 http 封面 → 详情面板直接用图片 URL",
    logic.inspectorThumbPlan({ thumbnailUrl: "https://p3-pc-sign.douyinpic.com/cover.jpeg", groupKey: "douyin:1" }),
    { kind: "url", url: "https://p3-pc-sign.douyinpic.com/cover.jpeg" }
);
same(
    "A2 http（非 https）封面同样是 url",
    logic.inspectorThumbPlan({ thumbnailUrl: "http://cdn.example.com/a.jpg" }),
    { kind: "url", url: "http://cdn.example.com/a.jpg" }
);
same(
    "A3 前后空白的 http 封面按 URL 规范化后仍是 url",
    logic.inspectorThumbPlan({ thumbnailUrl: "  https://cdn.example.com/b.jpg  " }),
    { kind: "url", url: "https://cdn.example.com/b.jpg" }
);
same(
    "A4 data: 封面不得当图片 URL，改走按需预览帧",
    logic.inspectorThumbPlan({ thumbnailUrl: JPEG_FRAME, groupKey: "douyin:1" }),
    { kind: "preview", key: "douyin:1" }
);
same(
    "A5 blob: 封面同样不得进详情面板 img",
    logic.inspectorThumbPlan({ thumbnailUrl: "blob:https://example.com/9f1c", groupKey: "g2" }),
    { kind: "preview", key: "g2" }
);
same(
    "A6 非 http 协议（javascript:）不得进 img",
    logic.inspectorThumbPlan({ thumbnailUrl: "javascript:alert(1)", groupKey: "g3" }),
    { kind: "preview", key: "g3" }
);
same(
    "A7 没有 http 封面但有 groupKey → 按需预览帧",
    logic.inspectorThumbPlan({ title: "只有标题", groupKey: "douyin:9" }),
    { kind: "preview", key: "douyin:9" }
);
same("A8 没有封面也没有 groupKey → 占位块", logic.inspectorThumbPlan({ title: "只有标题" }), { kind: "placeholder" });
same("A9 空白 groupKey 不算 groupKey → 占位块", logic.inspectorThumbPlan({ groupKey: "   " }), { kind: "placeholder" });
same("A10 空 group（null）→ 占位块", logic.inspectorThumbPlan(null), { kind: "placeholder" });
same("A11 空 group（undefined）→ 占位块", logic.inspectorThumbPlan(undefined), { kind: "placeholder" });
check(
    "A12 空/空白 thumbnailUrl 不会被当成封面 URL",
    ["", "   ", "\n\t", null, undefined, 12345].every(value => logic.inspectorThumbPlan({ thumbnailUrl: value }).kind !== "url")
);

// ---------------------------------------------------------------- B. 行缩略图 http-only

check(
    "B1 http(s) 封面原样交给浏览器缓存",
    logic.rowThumbUrl({ thumbnailUrl: "https://cdn.example.com/a.jpg" }) === "https://cdn.example.com/a.jpg" &&
    logic.rowThumbUrl({ thumbnailUrl: "http://cdn.example.com/a.jpg" }) === "http://cdn.example.com/a.jpg"
);
check(
    "B2 data: 封面不得用于列表行（回空串走占位图）",
    logic.rowThumbUrl({ thumbnailUrl: JPEG_FRAME }) === ""
);
check("B3 blob:/chrome-extension: 封面不得用于列表行", logic.rowThumbUrl({ thumbnailUrl: "blob:https://example.com/x" }) === "");
check(
    "B4 空/空白/缺省的封面回空串，不会变成一次真请求",
    ["", "   ", "\n", null, undefined, {}].every(value => logic.rowThumbUrl({ thumbnailUrl: value }) === "") &&
    logic.rowThumbUrl(null) === "" &&
    logic.rowThumbUrl(undefined) === ""
);
check(
    "B5 行封面 URL 前后空白被裁掉",
    logic.rowThumbUrl({ thumbnailUrl: "  https://cdn.example.com/c.jpg  " }) === "https://cdn.example.com/c.jpg"
);
check(
    "B6 空行封面落到 placeholderUrl（virtual-list 的 isImageUrl 兜底）",
    /isImageUrl\(url\)\s*\?\s*String\(url\)\s*:\s*String\(options\.placeholderUrl\s*\|\|\s*""\)/.test(virtualListSource) &&
    /\^data:/.test(bodyOf(virtualListSource, "function isImageUrl")) &&
    /chrome-extension:/.test(bodyOf(virtualListSource, "function isImageUrl"))
);

// ---------------------------------------------------------------- C. 预览帧校验

check("C1 合法图片帧原样可用", logic.previewFrameUrl(JPEG_FRAME) === JPEG_FRAME);
check(
    "C2 png/webp 帧同样可用",
    logic.previewFrameUrl("data:image/png;base64,AAAA") === "data:image/png;base64,AAAA" &&
    logic.previewFrameUrl("data:image/webp;base64,AAAA") === "data:image/webp;base64,AAAA"
);
check(
    "C3 超长帧被拒绝（与写帧侧 300000 上限一致）",
    logic.previewFrameUrl("data:image/jpeg;base64," + "A".repeat(300001)) === ""
);
check(
    "C4 非图片 data URL 一律拒绝",
    ["data:text/html;base64,AAAA", "data:image/svg+xml;base64,AAAA", "data:image/jpeg;base64,AAA-", "https://cdn.example.com/a.jpg"]
        .every(value => logic.previewFrameUrl(value) === "")
);
check("C5 空值帧拒绝", ["", "   ", null, undefined].every(value => logic.previewFrameUrl(value) === ""));

// ---------------------------------------------------------------- D. 预览帧请求构造

same("D1 正整数标签带上 tabId", logic.mediaPreviewsRequest(7), { Message: "getMediaPreviews", tabId: 7 });
same("D2 数字字符串标签同样带上 tabId", logic.mediaPreviewsRequest("9"), { Message: "getMediaPreviews", tabId: 9 });
check(
    "D3 拿不到正整数就不带 tabId（不得把 NaN 传过去）",
    [undefined, null, 0, -1, "abc", NaN, ""].every(value => {
        const request = logic.mediaPreviewsRequest(value);
        return request.Message === "getMediaPreviews" && !("tabId" in request);
    })
);
check(
    "D4 通道名与 background.js 的字面量一致（弹窗只引用共享常量）",
    logic.MEDIA_PREVIEWS_MESSAGE === "getMediaPreviews" &&
    /["']getMediaPreviews["']/.test(backgroundSource) &&
    !/getMediaPreviews/.test(uiSource)
);

// ---------------------------------------------------------------- E. 详情面板源码扫描

const inspectorBody = bodyOf(uiSource, "function renderInspector");
const mediaBody = bodyOf(uiSource, "function inspectorMedia");
const placeholderBody = bodyOf(uiSource, "function inspectorPlaceholder");
const ensureBody = bodyOf(uiSource, "function ensureMediaPreviews");
const refreshTabBody = bodyOf(uiSource, "async function refreshTab");

check("E1 坏图构造器 candidateThumbUrl 已从弹窗删除", !/candidateThumbUrl/.test(uiSource));
check("E2 详情面板不再把候选标题塞进 alt（白框文字来源）", !/\balt:/.test(inspectorBody), inspectorBody ? "renderInspector 里仍有 alt:" : "截不到 renderInspector");
check("E3 详情面板封面走三段决策 inspectorMedia(group)", inspectorBody.includes("inspectorMedia(group)"));
check(
    "E4 占位块沿用同一容器类并占满原尺寸（不跳布局）",
    placeholderBody.includes("bridge-inspector-media bridge-inspector-placeholder") &&
    placeholderBody.includes('block.style.width = "100%"') &&
    placeholderBody.includes('block.style.height = "100%"') &&
    placeholderBody.includes("asset(FALLBACK_ICON)")
);
check(
    "E5 占位块不用 <img alt> 画文字，用 role/aria-label 保留无障碍名称",
    /el\("div"/.test(placeholderBody) && /role: "img"/.test(placeholderBody) && /"aria-label"/.test(placeholderBody)
);
check("E6 详情面板只渲染单张按需帧", mediaBody.includes("cachedPreviewFrame(plan.key)") && /el\("img",\s*\{\s*className: "bridge-inspector-media",\s*attrs: \{\s*src: frame, alt: "" \}\s*\}\)/.test(mediaBody));
check("E7 空 src 不会出现（坏图/空 URL 都不赋 src）", !/src: "",\s*alt/.test(uiSource) && !/src: ""/.test(mediaBody));
check("E8 已加载失败的 http 封面不回退成死循环", mediaBody.includes("brokenCovers.has(plan.url)") && mediaBody.includes("brokenCovers.add(coverUrl)"));
check(
    "E9 预览帧走原始通道 send()，且每标签只请求一次（P-109 无轮询）",
    ensureBody.includes("send(logic.mediaPreviewsRequest(tabId))") &&
    ensureBody.includes("mediaPreviews.loaded") &&
    !/setInterval|setTimeout|ask\(/.test(ensureBody)
);
check(
    "E10 换标签后封面缓存作废",
    refreshTabBody.includes("resetCoverCaches()") && /function resetCoverCaches\(\)/.test(uiSource)
);
check("E11 帧到手后只重绘检查器（不动列表容器）", bodyOf(uiSource, "function requestPreviewFrame").includes("renderInspector()"));

// ---------------------------------------------------------------- F. 列表行源码扫描

const buildListsBody = bodyOf(uiSource, "function buildLists");

check(
    "F1 候选行与任务行都用同一个 http-only 纯函数",
    buildListsBody.includes("getImageUrl: index => logic.rowThumbUrl(state.groups[index])") &&
    buildListsBody.includes("getImageUrl: index => logic.rowThumbUrl(taskViews()[index])")
);
check("F2 列表不注入 base64 缩略图（没有 data: 分支）", !/data:/.test(buildListsBody));
check(
    "F3 两个列表都保留占位图（无 http 封面时是占位视觉）",
    (buildListsBody.match(/placeholderUrl: asset\(FALLBACK_ICON\)/g) || []).length === 2
);
check(
    "F4 行封面决策不在弹窗里重复实现",
    !/\^https\?:\\\/\\\/\//.test(buildListsBody) && !/thumbnailUrl/.test(buildListsBody)
);

// ---------------------------------------------------------------- G. 依赖与契约

check(
    "G1 弹窗逻辑不依赖 candidate-logic（popup.html 不加载它）",
    !/EagleBridgeCandidateLogic/.test(logicSource) && !/EagleBridgeCandidateLogic/.test(uiSource) &&
    !/eagle-bridge-candidate-logic\.js/.test(popupSource)
);
check(
    "G2 popup.html 仍按顺序加载 virtual-list / ui-logic / ui",
    /js\/virtual-list\.js[\s\S]*js\/eagle-bridge-ui-logic\.js[\s\S]*js\/eagle-bridge-ui\.js/.test(popupSource)
);
check(
    "G3 新纯函数都已导出",
    ["inspectorThumbPlan", "rowThumbUrl", "previewFrameUrl", "mediaPreviewsRequest", "MEDIA_PREVIEWS_MESSAGE"]
        .every(name => name in logic)
);

console.log("test_candidate_thumbnails: " + (total - failed) + "/" + total + " PASS");
if (failed) {
    console.log("test_candidate_thumbnails: FAIL (" + failed + " 项未通过)");
    process.exit(1);
}
console.log("test_candidate_thumbnails: OK");
process.exit(0);
