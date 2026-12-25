/**
 * MV3 Service Worker 加载入口。
 *
 * 第一版只支持 Chromium 114+（07 §10 `E3`）：不再有 Firefox 的
 * `background.scripts` 加载路径，也不再有 `js/polyfill.js` 垫片。
 * 旧版 `bootstrap.js`（一次性配对凭据）随 07 §7 `AD-1` 删除。
 */
if (typeof G === 'undefined') {
    importScripts("/js/function.js", "/js/init.js");
}
if (typeof EagleBridgeCandidateLogic === 'undefined') {
    importScripts("/js/eagle-bridge-candidate-logic.js");
}
if (typeof EagleBridgeUILogic === 'undefined') {
    importScripts("/js/eagle-bridge-ui-logic.js");
}
if (typeof EagleBridgeAuthLogic === 'undefined') {
    importScripts("/js/eagle-bridge-auth-logic.js");
}
if (typeof eagleBridgeCandidate === 'undefined') {
    importScripts("/js/eagle-bridge.js");
}
if (typeof LiudiDebugCaptureLogic === 'undefined' || typeof LiudiDebugCaptureRuntime === 'undefined') {
    // 开发者调试模式（默认关闭）：只有用户在设置页打开开关后才采集。
    // 它是旁路，不参与正常抓取链路；logic 是纯函数（完整组装/裁剪），runtime
    // 才注册 webRequest / tabs 监听器（见 js/debug-capture.js）。
    importScripts("/js/debug-capture-logic.js", "/js/debug-capture.js");
}

// Service Worker 5分钟后会强制终止扩展
// https://bugs.chromium.org/p/chromium/issues/detail?id=1271154
// https://stackoverflow.com/questions/66618136/persistent-service-worker-in-chrome-extension/70003493#70003493
chrome.webNavigation.onBeforeNavigate.addListener(function (details) {
    if (details?.frameId === 0 && Number.isInteger(details.tabId)) {
        // 顶层文档边界开始：丢弃第一方请求上下文。
        resolverRequestContextByTab.delete(details.tabId);
        clearCapturedTabForNavigation(details.tabId, "loading");
    }
});
chrome.webNavigation.onHistoryStateUpdated.addListener(function (details) {
    if (details?.frameId === 0) handleTabLocationChange(details.tabId, details.url, "history");
});
if (chrome.webNavigation.onReferenceFragmentUpdated) {
    chrome.webNavigation.onReferenceFragmentUpdated.addListener(function (details) {
        if (details?.frameId === 0) handleTabLocationChange(details.tabId, details.url, "fragment");
    });
}
chrome.runtime.onConnect.addListener(function (Port) {
    if (chrome.runtime.lastError || Port.name !== "HeartBeat") return;
    Port.postMessage("HeartBeat");
    Port.onMessage.addListener(function (message, Port) { return; });
    const interval = setInterval(function () {
        clearInterval(interval);
        Port.disconnect();
    }, 250000);
    Port.onDisconnect.addListener(function () {
        interval && clearInterval(interval);
        if (chrome.runtime.lastError) { return; }
    });
});
setInterval(chrome.runtime.getPlatformInfo, 25 * 1000);

// 全局变量
let debounce = undefined;
let debounceCount = 0;
let debounceTime = 0;
const reFilename = /filename="?([^"]+)"?/;
const mediaFramePreviewCache = new Map();
// 第一方请求上下文：仅供桌面端的 `page` 解析器复用当前页面的会话，值只存在于
// Service Worker 内存、按标签导航或关闭清空，**不落盘**（07 §3）。
// 注：按站点区分"哪一类请求才算第一方会话请求"属于站点专用逻辑，已按 07 §2
// 移出扩展包（阶段 3 落到 `adapters/<site>/extension.js`）。
const resolverRequestContextByTab = new Map();
// Invalidates asynchronous discovery work that was already in flight when a
// user clears a tab. Without this generation guard, a late visual/manifest
// callback can append the just-cleared item back into the list.
const captureGenerationByTab = new Map();
// Top-level page identity is independent from the document lifecycle because
// single-page applications can replace their content without reloading.
const lastPageUrlByTab = new Map();
const pendingPageLocationByTab = new Map();
const pageLocationInitializationWaitByTab = new Map();
// A cold Manifest V3 worker can receive navigation events before its option
// and media snapshots have finished loading. Preserve the document boundary
// until the snapshot is authoritative, then clear before accepting new media.
const pendingDocumentCleanupByTab = new Map();
let lastActiveWebTabId = 0;
// pageData 主世界注入的限流状态（每个 tab 一条，只在内存）。
// 内容脚本每 250ms 随 DOM 变动发一次 `collectPageData`，后台每次都进主世界读全量
// 数据，动态页面每秒最多 4 次注入。这里按 tab 做在飞 / 最小间隔 / 熔断三重限制，
// 条目在标签关闭与上下文失效时清掉，不让 Map 无限增长。
const pageDataInjectionByTab = new Map();
const PAGE_DATA_MIN_INTERVAL_MS = 1000;
const PAGE_DATA_FAILURE_LIMIT = 3;
const PAGE_DATA_CIRCUIT_MS = 30 * 1000;
const MAX_MANIFEST_CATALOG_BYTES = 2_000_000;

async function readBoundedManifestText(response) {
    const declaredLength = Number(response.headers.get("content-length") || 0);
    if (declaredLength > MAX_MANIFEST_CATALOG_BYTES) return "";
    if (!response.body?.getReader) {
        const text = await response.text();
        return text.length <= MAX_MANIFEST_CATALOG_BYTES ? text : "";
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let text = "";
    let bytes = 0;
    while (true) {
        const chunk = await reader.read();
        if (chunk.done) break;
        bytes += chunk.value.byteLength;
        if (bytes > MAX_MANIFEST_CATALOG_BYTES) {
            await reader.cancel().catch(function () { return; });
            return "";
        }
        text += decoder.decode(chunk.value, { stream: true });
    }
    return text + decoder.decode();
}

// 清单里的 DRM 标记：只认加密方案本身，不判断是否可下载。
const DRM_KEY_FORMATS = [
    "com.widevine",
    "com.microsoft.playready",
    "urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"
];

/**
 * 清单文本是否声明了 DRM。
 *
 * HLS：`#EXT-X-KEY` 且 `METHOD=SAMPLE-AES`，或 `KEYFORMAT` 指向 Widevine / PlayReady；
 * DASH：出现 `<ContentProtection` 且带 `cenc:pssh` 或 Widevine / PlayReady scheme。
 * 普通 `#EXT-X-KEY:METHOD=AES-128`（整段 AES 加密）**不算** DRM。
 */
function manifestDeclaresDrm(text) {
    const source = String(text || "");
    if (!source) return false;
    if (/<ContentProtection/i.test(source)) {
        const lower = source.toLowerCase();
        return /cenc:pssh/i.test(source)
            || DRM_KEY_FORMATS.some(format => lower.includes(format));
    }
    for (const line of source.split(/\r?\n/)) {
        const tag = line.trim();
        if (!/^#EXT-X-KEY\b/i.test(tag)) continue;
        if (/METHOD\s*=\s*"?SAMPLE-AES/i.test(tag)) return true;
        const keyFormat = tag.match(/KEYFORMAT\s*=\s*"?([^",\s]+)"?/i);
        if (keyFormat && DRM_KEY_FORMATS.some(format => keyFormat[1].toLowerCase().includes(format))) return true;
    }
    return false;
}

async function enrichManifestQualities(info) {
    if (Array.isArray(info?.availableQualities) && info.availableQualities.length) return;
    const extension = String(info?.ext || "").toLowerCase();
    const type = String(info?.type || "").toLowerCase();
    const manifestKind = ["m3u8", "m3u", "mpd"].includes(extension)
        ? extension
        : type.includes("dash+xml") ? "mpd"
            : type.includes("mpegurl") ? "m3u8" : "";
    if (!manifestKind || !/^https?:\/\//i.test(String(info?.url || ""))) return;
    const controller = new AbortController();
    const timeout = setTimeout(function () { controller.abort(); }, 4000);
    try {
        const headers = {};
        for (const [key, value] of Object.entries(info.requestHeaders || {})) {
            if (String(key).toLowerCase() === "authorization" && typeof value === "string") {
                headers.Authorization = value;
            }
        }
        const response = await fetch(info.url, {
            cache: "no-store",
            credentials: "include",
            headers,
            signal: controller.signal
        });
        if (!response.ok) return;
        const text = await readBoundedManifestText(response);
        // 只在已经读到清单文本的地方识别 DRM；`meta.drm` 仍然保留（这里只置真，不覆盖）。
        if (manifestDeclaresDrm(text)) info.drm = true;
        const qualities = EagleBridgeCandidateLogic.parseManifestQualities(text, manifestKind);
        if (!qualities.length) return;
        info.availableQualities = qualities;
        info.qualitySource = "manifest_catalog";
        info.label = `最高 ${qualities[0]}`;
    } catch (_error) {
        return;
    } finally {
        clearTimeout(timeout);
    }
}

function mediaFramePreviewKey(tabId, groupKey) {
    return `${Number(tabId) || 0}:${String(groupKey || "")}`;
}

function rememberMediaFrame(tabId, groupKey, value) {
    const frame = globalThis.EagleBridgeCandidateLogic.safeFrameDataUrl(value);
    if (!frame || !groupKey) return "";
    mediaFramePreviewCache.set(mediaFramePreviewKey(tabId, groupKey), {
        dataUrl: frame,
        updatedAt: Date.now()
    });
    if (mediaFramePreviewCache.size > 48) {
        const oldest = [...mediaFramePreviewCache.entries()]
            .sort((left, right) => left[1].updatedAt - right[1].updatedAt)
            .slice(0, mediaFramePreviewCache.size - 48);
        oldest.forEach(([key]) => mediaFramePreviewCache.delete(key));
    }
    return frame;
}

function mediaFramesForTab(tabId) {
    const prefix = `${Number(tabId) || 0}:`;
    const frames = {};
    for (const [key, value] of mediaFramePreviewCache.entries()) {
        if (!key.startsWith(prefix)) continue;
        frames[key.slice(prefix.length)] = value.dataUrl;
    }
    return frames;
}

function invalidateCapturedTabContext(tabId, resetDedupe = false) {
    const normalizedTabId = Number(tabId) || 0;
    captureGenerationByTab.set(
        normalizedTabId,
        (captureGenerationByTab.get(normalizedTabId) || 0) + 1
    );
    if (resetDedupe) G.urlMap.delete(normalizedTabId);
    resolverRequestContextByTab.delete(normalizedTabId);
    pageDataInjectionByTab.delete(normalizedTabId);
    const prefix = `${normalizedTabId}:`;
    for (const key of mediaFramePreviewCache.keys()) {
        if (key.startsWith(prefix)) mediaFramePreviewCache.delete(key);
    }
}

function clearCapturedTab(tabId, resetDedupe = false) {
    const normalizedTabId = Number(tabId) || 0;
    invalidateCapturedTabContext(normalizedTabId, resetDedupe);
    delete cacheData[normalizedTabId];
}

function applyDocumentNavigationCleanup(tabId, sources) {
    const normalizedTabId = Number(tabId) || 0;
    if (normalizedTabId <= 0) return false;
    const shouldClear = [...sources].some(source => (
        globalThis.EagleBridgeCandidateLogic.shouldClearCapturedCandidates(
            source,
            G.autoClearMode
        )
    ));
    if (!shouldClear) return false;
    clearCapturedTab(normalizedTabId, true);
    saveMediaData(cacheData);
    SetIcon({ tabId: normalizedTabId });
    return true;
}

function clearCapturedTabForNavigation(tabId, source) {
    const normalizedTabId = Number(tabId) || 0;
    if (normalizedTabId <= 0) return false;
    const sources = pendingDocumentCleanupByTab.get(normalizedTabId) || new Set();
    sources.add(String(source || ""));
    if (!G.initSyncComplete || !G.initMediaComplete) {
        pendingDocumentCleanupByTab.set(normalizedTabId, sources);
        return false;
    }
    pendingDocumentCleanupByTab.delete(normalizedTabId);
    return applyDocumentNavigationCleanup(normalizedTabId, sources);
}

function flushPendingDocumentCleanup(tabId) {
    const normalizedTabId = Number(tabId) || 0;
    const sources = pendingDocumentCleanupByTab.get(normalizedTabId);
    if (!sources || !G.initSyncComplete || !G.initMediaComplete) return false;
    pendingDocumentCleanupByTab.delete(normalizedTabId);
    return applyDocumentNavigationCleanup(normalizedTabId, sources);
}

function sendRuntimeNotice(message) {
    try {
        chrome.runtime.sendMessage(message, function () { void chrome.runtime.lastError; });
    } catch (_error) { /* No extension view is currently open. */ }
}

function announceTabLocationChanged(tabId, url, source) {
    sendRuntimeNotice({ Message: "tabLocationChanged", tabId, url, source });
}

function applyTabLocationChange(tabId, url, source = "history") {
    const normalizedTabId = Number(tabId) || 0;
    const normalizedUrl = String(url || "");
    if (normalizedTabId <= 0 || isSpecialPage(normalizedUrl)) return false;
    const previousUrl = lastPageUrlByTab.get(normalizedTabId) || "";
    if (previousUrl === normalizedUrl) return false;
    lastPageUrlByTab.set(normalizedTabId, normalizedUrl);

    // 2026-12-05：SPA 里**换了页面类型**（如抖音 `?modal_id=…` 列表 ↔ `/video/<id>` 详情）
    // 时，上一页的候选已经不属于当前内容，继续留着会显示"当前视频没出现、旁边全是旧卡片"。
    // 只比 pathname：同一列表内切 modal（query 变化）仍然累积。
    const pathOf = value => {
        try { return new URL(value).pathname || "/"; } catch (_error) { return ""; }
    };
    const pageTypeChanged = Boolean(previousUrl) && pathOf(previousUrl) !== pathOf(normalizedUrl);

    if (pageTypeChanged || globalThis.EagleBridgeCandidateLogic.shouldClearCapturedCandidates(
        source,
        G.autoClearMode
    )) {
        clearCapturedTab(normalizedTabId, true);
        saveMediaData(cacheData);
        SetIcon({ tabId: normalizedTabId });
    } else {
        // SPA route changes select another work inside the same document. Keep
        // earlier candidates while allowing the new route to rediscover URLs.
        invalidateCapturedTabContext(normalizedTabId, true);
    }

    try {
        chrome.tabs.sendMessage(
            normalizedTabId,
            { Message: "pageLocationChanged", url: normalizedUrl, source },
            function () { void chrome.runtime.lastError; }
        );
    } catch (_error) { /* The new document may not have a receiver yet. */ }
    announceTabLocationChanged(normalizedTabId, normalizedUrl, source);
    return true;
}

function handleTabLocationChange(tabId, url, source = "history") {
    const normalizedTabId = Number(tabId) || 0;
    const normalizedUrl = String(url || "");
    if (normalizedTabId <= 0 || isSpecialPage(normalizedUrl)) return false;
    if (G.initSyncComplete && G.initMediaComplete) {
        return applyTabLocationChange(normalizedTabId, normalizedUrl, source);
    }

    pendingPageLocationByTab.set(normalizedTabId, {
        tabId: normalizedTabId,
        url: normalizedUrl,
        source
    });
    if (!pageLocationInitializationWaitByTab.has(normalizedTabId)) {
        const wait = globalThis.EagleBridgeCandidateLogic.waitForSnapshot(
            () => Boolean(G.initSyncComplete && G.initMediaComplete),
            () => true,
            5000
        ).then(() => {
            pageLocationInitializationWaitByTab.delete(normalizedTabId);
            const pending = pendingPageLocationByTab.get(normalizedTabId);
            pendingPageLocationByTab.delete(normalizedTabId);
            if (pending) applyTabLocationChange(pending.tabId, pending.url, pending.source);
        });
        pageLocationInitializationWaitByTab.set(normalizedTabId, wait);
    }
    return true;
}

function isSupportedWebTab(tab) {
    return Number.isInteger(Number(tab?.id))
        && Number(tab.id) > 0
        && /^https?:\/\//i.test(String(tab?.url || ""));
}

function rememberActiveWebTab(tab, announce = true) {
    if (!isSupportedWebTab(tab)) return false;
    const changed = Number(tab.id) !== lastActiveWebTabId;
    lastActiveWebTabId = Number(tab.id);
    G.tabId = lastActiveWebTabId;
    if (announce && changed) {
        sendRuntimeNotice({
            Message: "activeWebTabChanged",
            tabId: lastActiveWebTabId,
            url: String(tab.url || "")
        });
    }
    return true;
}

async function getTabIfSupported(tabId) {
    const normalizedTabId = Number(tabId) || 0;
    if (normalizedTabId <= 0) return null;
    try {
        const tab = await chrome.tabs.get(normalizedTabId);
        return isSupportedWebTab(tab) ? tab : null;
    } catch (_error) {
        return null;
    }
}

async function resolveActiveWebTab(preferredTabId = 0) {
    for (const tabId of [lastActiveWebTabId, Number(preferredTabId) || 0]) {
        const tab = await getTabIfSupported(tabId);
        if (tab) return tab;
    }
    const activeTabs = await chrome.tabs.query({ active: true }).catch(() => []);
    const candidates = activeTabs
        .filter(isSupportedWebTab)
        .sort((left, right) => Number(right.lastAccessed || 0) - Number(left.lastAccessed || 0));
    if (candidates[0]) {
        rememberActiveWebTab(candidates[0], false);
        return candidates[0];
    }
    return null;
}

function getMediaVisualContext(tabId, frameId, mediaUrl) {
    return new Promise(resolve => {
        let settled = false;
        const finish = value => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            resolve(value && typeof value === "object" ? value : {});
        };
        const timer = setTimeout(() => finish({}), 450);
        try {
            chrome.tabs.sendMessage(
                tabId,
                { Message: "getMediaVisualContext", url: mediaUrl },
                { frameId: Number.isInteger(frameId) && frameId >= 0 ? frameId : 0 },
                response => {
                    if (chrome.runtime.lastError) { finish({}); return; }
                    finish(response);
                }
            );
        } catch (_error) {
            finish({});
        }
    });
}

function getEmbeddingFrameRect(tabId, frameUrl) {
    return new Promise(resolve => {
        const timer = setTimeout(() => resolve(null), 450);
        try {
            chrome.tabs.sendMessage(tabId, { Message: "getEmbeddingFrameRect", frameUrl }, { frameId: 0 }, response => {
                clearTimeout(timer);
                if (chrome.runtime.lastError) { resolve(null); return; }
                resolve(response && typeof response === "object" ? response : null);
            });
        } catch (_error) {
            clearTimeout(timer);
            resolve(null);
        }
    });
}

function captureVisibleTab(windowId) {
    return new Promise(resolve => {
        try {
            chrome.tabs.captureVisibleTab(windowId, { format: "jpeg", quality: 68 }, dataUrl => {
                if (chrome.runtime.lastError) { resolve(""); return; }
                resolve(typeof dataUrl === "string" ? dataUrl : "");
            });
        } catch (_error) {
            resolve("");
        }
    });
}

async function blobToDataUrl(blob) {
    const bytes = new Uint8Array(await blob.arrayBuffer());
    let binary = "";
    for (let offset = 0; offset < bytes.length; offset += 0x8000) {
        binary += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000));
    }
    return `data:${blob.type || "image/jpeg"};base64,${btoa(binary)}`;
}

async function captureVisibleVideoFrame(webInfo, frameId, visualContext) {
    if (!webInfo?.active || !Number.isInteger(webInfo.windowId)) return "";
    let rect = visualContext?.captureRect;
    if (Number.isInteger(frameId) && frameId > 0 && visualContext?.frameUrl) {
        rect = await getEmbeddingFrameRect(webInfo.id, visualContext.frameUrl) || rect;
    }
    const viewportWidth = Number(rect?.viewportWidth);
    const viewportHeight = Number(rect?.viewportHeight);
    if (![rect?.x, rect?.y, rect?.width, rect?.height, viewportWidth, viewportHeight].every(value => Number.isFinite(Number(value)))) return "";
    if (Number(rect.width) < 48 || Number(rect.height) < 27 || viewportWidth <= 0 || viewportHeight <= 0) return "";
    const screenshot = await captureVisibleTab(webInfo.windowId);
    if (!screenshot || typeof createImageBitmap !== "function" || typeof OffscreenCanvas !== "function") return "";
    try {
        const bitmap = await createImageBitmap(await (await fetch(screenshot)).blob());
        const scaleX = bitmap.width / viewportWidth;
        const scaleY = bitmap.height / viewportHeight;
        const sourceX = Math.max(0, Number(rect.x) * scaleX);
        const sourceY = Math.max(0, Number(rect.y) * scaleY);
        const sourceWidth = Math.min(bitmap.width - sourceX, Number(rect.width) * scaleX);
        const sourceHeight = Math.min(bitmap.height - sourceY, Number(rect.height) * scaleY);
        if (sourceWidth < 48 || sourceHeight < 27) { bitmap.close(); return ""; }
        const outputWidth = Math.min(360, Math.max(160, Math.round(sourceWidth)));
        const outputHeight = Math.max(90, Math.round(outputWidth * sourceHeight / sourceWidth));
        const canvas = new OffscreenCanvas(outputWidth, outputHeight);
        canvas.getContext("2d", { alpha: false }).drawImage(bitmap, sourceX, sourceY, sourceWidth, sourceHeight, 0, 0, outputWidth, outputHeight);
        bitmap.close();
        const result = await blobToDataUrl(await canvas.convertToBlob({ type: "image/jpeg", quality: 0.72 }));
        return globalThis.EagleBridgeCandidateLogic.safeFrameDataUrl(result);
    } catch (_error) {
        return "";
    }
}

function visibleMediaCount(items) {
    try {
        const groups = globalThis.EagleBridgeUILogic.groupCandidates(Array.isArray(items) ? items : []);
        return globalThis.EagleBridgeUILogic.partitionGroups(groups).visible.length;
    } catch (_error) {
        return Array.isArray(items) ? items.length : 0;
    }
}

function updateVisibleMediaCount(tabId) {
    SetIcon({ number: visibleMediaCount(cacheData[tabId]), tabId });
}

const scheduleVisibleMediaCount = globalThis.EagleBridgeCandidateLogic.createKeyedBoundedScheduler(
    updateVisibleMediaCount,
    250
);

G.urlMap = new Map();   // url查重map（tabId → 该标签的 URL 指纹）
// 每个标签的 URL 指纹上限：超出后淘汰最旧的一条（`Map` 的插入序即 LRU 序）。
const DEDUPE_FINGERPRINT_LIMIT = 5000;

/**
 * 查重并登记（`G.urlMap`：tabId → 该标签的 URL 指纹）。
 *
 * 指纹集合是有上限的 LRU：命中即刷新顺序，超出上限删最旧的一条。旧实现按候选条数
 * 关闭查重、且满 500 条就整体清空，长页面上同一地址会被反复入列。
 */
function isDuplicateMediaUrl(tabId, url) {
    const normalizedTabId = Number(tabId) || 0;
    let fingerprints = G.urlMap.get(normalizedTabId);
    if (!fingerprints) {
        fingerprints = new Map();
        G.urlMap.set(normalizedTabId, fingerprints);
    }
    if (fingerprints.has(url)) {
        fingerprints.delete(url);
        fingerprints.set(url, true);
        return true;
    }
    fingerprints.set(url, true);
    while (fingerprints.size > DEDUPE_FINGERPRINT_LIMIT) {
        fingerprints.delete(fingerprints.keys().next().value);
    }
    return false;
}

G.requestHeaders = new Map();   // 临时储存请求头
G.blackList = new Set();    // 正则屏蔽资源列表

/**
 *  定时任务
 *  nowClear clear 清理冗余数据
 *  save 保存数据
 */
chrome.alarms.onAlarm.addListener(function (alarm) {
    if (alarm.name === "nowClear" || alarm.name === "clear") {
        clearRedundant();
        return;
    }
    if (alarm.name === "save") {
        saveMediaData(cacheData);
        return;
    }
});

// onBeforeRequest 浏览器发送请求之前使用正则匹配发送请求的URL
// chrome.webRequest.onBeforeRequest.addListener(
//     function (data) {
//         try { findMedia(data, true); } catch (e) { console.log(e); }
//     }, { urls: ["<all_urls>"] }, ["requestBody"]
// );
// 保存requestHeaders
chrome.webRequest.onSendHeaders.addListener(
    function (data) {
        if (G && G.initSyncComplete && !G.enable) { return; }
        if (data.requestHeaders) {
            G.requestHeaders.set(data.requestId, data.requestHeaders);
            data.allRequestHeaders = data.requestHeaders;
            try {
                const hostname = new URL(data.url).hostname.toLowerCase();
                if (Number.isInteger(data.tabId) && data.tabId > 0) {
                    const context = getRequestHeaders(data);
                    if (context) {
                        const byHost = resolverRequestContextByTab.get(data.tabId) || new Map();
                        byHost.set(hostname, { ...(byHost.get(hostname) || {}), ...context });
                        resolverRequestContextByTab.set(data.tabId, byHost);
                    }
                }
            } catch (_error) {
                // Invalid request URLs are handled by the normal media path.
            }
        }
        try { findMedia(data, true); } catch (e) { console.log(e); }
    }, { urls: ["<all_urls>"] }, ['requestHeaders',
        chrome.webRequest.OnBeforeSendHeadersOptions.EXTRA_HEADERS].filter(Boolean)
);
// onResponseStarted 浏览器接收到第一个字节触发，保证有更多信息判断资源类型
chrome.webRequest.onResponseStarted.addListener(
    function (data) {
        try {
            data.allRequestHeaders = G.requestHeaders.get(data.requestId);
            if (data.allRequestHeaders) {
                G.requestHeaders.delete(data.requestId);
            }
            findMedia(data);
        } catch (e) { console.log(e, data); }
    }, { urls: ["<all_urls>"] }, ["responseHeaders"]
);
// 删除失败的requestHeadersData
chrome.webRequest.onErrorOccurred.addListener(
    function (data) {
        G.requestHeaders.delete(data.requestId);
        G.blackList.delete(data.requestId);
    }, { urls: ["<all_urls>"] }
);

// 轮播帖的视频序号 / 视频总数上限：超过 100 的一律当作脏数据整对丢弃。
const MEDIA_META_POSITION_LIMIT = 100;

/**
 * `mediaMeta` → 候选 `info` 字段的白名单（内容脚本上报的元数据不可信）。
 *
 * 未知字段一律丢弃，枚举/长度/类型逐项收敛。其中 `mediaIndex` / `mediaCount`
 * 描述轮播帖（同一父帖多个视频）里该视频的 1-based 序号与帖内视频总数：
 * 必须是 1..100 的整数，且 `mediaIndex <= mediaCount`。任一不满足就**整对**丢弃
 * （弹窗展示层会退化成 1/1），而不是报错——旧候选没有这两个字段同样走退化路径。
 * 类型必须是 number：字符串 `"2"` 之类不算合法输入。
 */
function mediaMetaInfoFields(meta, frameId) {
    const fields = {
        role: ["video", "audio", "subtitle"].includes(meta.role) ? meta.role : undefined,
        streamId: String(meta.streamId ?? meta.id ?? "").replace(/[^a-z0-9_.:-]/gi, "").slice(0, 100) || undefined,
        title: typeof meta.title === "string" ? meta.title.slice(0, 220) : undefined,
        label: typeof meta.label === "string" ? meta.label.slice(0, 120) : undefined,
        codec: typeof meta.codec === "string" ? meta.codec.slice(0, 100) : undefined,
        videoWidth: Number.isFinite(Number(meta.width)) ? Number(meta.width) : undefined,
        videoHeight: Number.isFinite(Number(meta.height)) ? Number(meta.height) : undefined,
        frameRate: typeof meta.frameRate === "string" ? meta.frameRate.slice(0, 40) : undefined,
        bitrate: Number.isFinite(Number(meta.bitrate)) ? Number(meta.bitrate) : undefined,
        duration: Number.isFinite(Number(meta.duration)) ? Number(meta.duration) : undefined,
        resolverFrameDataUrl: globalThis.EagleBridgeCandidateLogic.safeFrameDataUrl(meta.frameDataUrl),
        availableQualities: Array.isArray(meta.availableQualities)
            ? meta.availableQualities.filter(value => /^\d{2,5}p$/i.test(String(value || ""))).slice(0, 32)
            : undefined,
        qualitySource: typeof meta.qualitySource === "string" ? meta.qualitySource.slice(0, 40) : undefined,
        resolver: ["youtube", "page"].includes(meta.resolver) ? meta.resolver : undefined,
        // 信息流列表（`capture.catalog`）里每张卡都是独立内容：这类"页面已加载"候选
        // 虽然仍走页面解析下载，但界面上**不能**当成可折叠的占位（[14 §5.6]）。
        catalogItem: meta.catalogItem === true ? true : undefined,
        reconstructedRange: Boolean(meta.reconstructedRange),
        separateAv: Boolean(meta.separateAv),
        drm: Boolean(meta.drm)
    };
    if (typeof meta.thumbnailUrl === "string" && meta.thumbnailUrl) {
        fields.thumbnailUrl = meta.thumbnailUrl.slice(0, 4096);
    }
    if (typeof meta.groupKey === "string" && meta.groupKey) {
        const metaGroupKey = meta.groupKey.slice(0, 200);
        fields.groupKey = metaGroupKey.startsWith("frame-")
            ? metaGroupKey
            : `frame-${Number.isInteger(frameId) ? frameId : 0}:${metaGroupKey}`;
    }
    if (Number.isFinite(Number(meta.estimatedSize)) && Number(meta.estimatedSize) > 0) {
        fields.size = Number(meta.estimatedSize);
    }
    const mediaIndex = meta.mediaIndex;
    const mediaCount = meta.mediaCount;
    if (Number.isInteger(mediaIndex) && mediaIndex >= 1 && mediaIndex <= MEDIA_META_POSITION_LIMIT
        && Number.isInteger(mediaCount) && mediaCount >= 1 && mediaCount <= MEDIA_META_POSITION_LIMIT
        && mediaIndex <= mediaCount) {
        fields.mediaIndex = mediaIndex;
        fields.mediaCount = mediaCount;
    }
    return fields;
}

function findMedia(data, isRegex = false, filter = false, timer = false) {
    // Service Worker被强行杀死之后重新自我唤醒，等待全局变量初始化完成。
    if (!G || !G.initSyncComplete || !G.initLocalComplete || G.tabId == undefined || cacheData.init) {
        if (timer) { return; }
        setTimeout(() => {
            findMedia(data, isRegex, filter, true);
        }, 500);
        return;
    }
    // Any cold-start navigation cleanup must run before the first candidate
    // from the new document is inserted. It must never be deferred behind an
    // alarm callback that can delete that freshly inserted candidate later.
    flushPendingDocumentCleanup(data.tabId);

    // 检查 是否启用 是否在当前标签是否在屏蔽列表中
    const blockUrlFlag = data.tabId && data.tabId > 0 && G.blockUrlSet.has(data.tabId);
    if (!G.enable || (G.blockUrlWhite ? !blockUrlFlag : blockUrlFlag)) {
        return;
    }

    data.getTime = Date.now();

    if (!isRegex && G.blackList.has(data.requestId)) {
        G.blackList.delete(data.requestId);
        return;
    }
    // 屏蔽特殊页面发起的资源
    if (data.initiator != "null" &&
        data.initiator != undefined &&
        isSpecialPage(data.initiator)) { return; }
    // 屏蔽特殊页面的资源
    if (isSpecialPage(data.url)) { return; }
    const urlParsing = new URL(data.url);
    let [name, ext] = fileNameParse(urlParsing.pathname);

    //正则匹配
    if (isRegex && !filter) {
        for (let key in G.Regex) {
            if (!G.Regex[key].state) { continue; }
            G.Regex[key].regex.lastIndex = 0;
            let result = G.Regex[key].regex.exec(data.url);
            if (result == null) { continue; }
            if (G.Regex[key].blackList) {
                G.blackList.add(data.requestId);
                return;
            }
            data.extraExt = G.Regex[key].ext ? G.Regex[key].ext : undefined;
            if (result.length == 1) {
                findMedia(data, true, true);
                return;
            }
            result.shift();
            result = result.map(str => decodeURIComponent(str));
            if (!result[0].startsWith('https://') && !result[0].startsWith('http://')) {
                result[0] = urlParsing.protocol + "//" + data.url;
            }
            data.url = result.join("");
            findMedia(data, true, true);
            return;
        }
        return;
    }

    // 非正则匹配
    if (!isRegex) {
        // 获取头部信息
        data.header = getResponseHeadersValue(data);
        //检查后缀
        if (!filter && ext != undefined) {
            filter = CheckExtension(ext, data.header?.size);
            if (filter == "break") { return; }
        }
        //检查类型
        if (!filter && data.header?.type != undefined) {
            filter = CheckType(data.header.type, data.header?.size);
            if (filter == "break") { return; }
        }
        //查找附件
        if (!filter && data.header?.attachment != undefined) {
            const res = data.header.attachment.match(reFilename);
            if (res && res[1]) {
                [name, ext] = fileNameParse(decodeURIComponent(res[1]));
                filter = CheckExtension(ext, 0);
                if (filter == "break") { return; }
            }
        }
        //放过类型为media的资源
        if (data.type == "media") {
            filter = true;
        }
    }

    if (!filter) { return; }

    // 谜之原因 获取得资源 tabId可能为 -1 firefox中则正常
    // 检查是 -1 使用当前激活标签得tabID
    data.tabId = data.tabId == -1 ? G.tabId : data.tabId;

    cacheData[data.tabId] ??= [];
    cacheData[G.tabId] ??= [];
    const captureGeneration = captureGenerationByTab.get(data.tabId) || 0;

    // 缓存达到上限时只淘汰最旧项；清空整个标签会让刚捕获的
    // 媒体和用户仍在查看的旧媒体同时消失。
    if (cacheData[data.tabId].length > G.maxLength) {
        cacheData[data.tabId].splice(0, cacheData[data.tabId].length - G.maxLength);
        saveMediaData(cacheData);
    }

    // 查重：始终生效（指纹集合自带上限，不再按候选条数关闭）
    // if (G.checkDuplicates && cacheData[data.tabId].length <= 500) {
    //     for (let item of cacheData[data.tabId]) {
    //         if (item.url.length == data.url.length &&
    //             item.cacheURL.pathname == urlParsing.pathname &&
    //             item.cacheURL.host == urlParsing.host &&
    //             item.cacheURL.search == urlParsing.search) { return; }
    //     }
    // }

    if (G.checkDuplicates && isDuplicateMediaUrl(data.tabId, data.url)) {
        return; // 找到重复，直接返回
    }

    chrome.tabs.get(data.tabId, async function (webInfo) {
        if (chrome.runtime.lastError) { return; }
        if ((captureGenerationByTab.get(data.tabId) || 0) !== captureGeneration) return;
        const visualContext = await getMediaVisualContext(data.tabId, data.frameId, data.url);
        if ((captureGenerationByTab.get(data.tabId) || 0) !== captureGeneration) return;
        data.requestHeaders = getRequestHeaders(data);
        // 页面上下文兜底（见 pageRequestContext）：Chrome 对 media 请求常常
        // 不给 requestHeaders，而桌面端下载时**必须**带齐浏览器发过的头。
        if (!data.requestHeaders || Object.keys(data.requestHeaders).length === 0) {
            data.requestHeaders = await pageRequestContext(webInfo, data.url);
        }
        // 通用 `page` 解析器：复用同一标签、同一主机的第一方请求上下文。
        // 站点专用的会话请求筛选已按 07 §2 移出扩展包（阶段 3 的适配器）。
        if (data.mediaMeta?.resolver === "page") {
            let pageHostname = "";
            try { pageHostname = new URL(data.url).hostname.toLowerCase(); } catch (_error) { /* invalid URLs fail later */ }
            const byHost = resolverRequestContextByTab.get(data.tabId);
            const pageContext = byHost?.get(pageHostname)
                || byHost?.get(pageHostname.replace(/^www\./, ""))
                || byHost?.get(`www.${pageHostname}`)
                || {};
            data.requestHeaders = { ...pageContext, ...(data.requestHeaders || {}) };
        }
        // requestHeaders 中cookie 单独列出来
        if (data.requestHeaders?.cookie) {
            data.cookie = data.requestHeaders.cookie;
            data.requestHeaders.cookie = undefined;
        }
        const info = {
            name: name,
            url: data.url,
            size: data.header?.size,
            ext: ext,
            type: data.mime ?? data.header?.type,
            tabId: data.tabId,
            isRegex: isRegex,
            requestId: data.requestId ?? Date.now().toString(),
            initiator: data.initiator,
            requestHeaders: data.requestHeaders,
            cookie: data.cookie,
            contentIdentity: data.header?.contentIdentity,
            // cacheURL: { host: urlParsing.host, search: urlParsing.search, pathname: urlParsing.pathname },
            getTime: data.getTime
        };
        const visualGroupKey = typeof visualContext.groupKey === "string" && visualContext.groupKey
            ? `frame-${Number.isInteger(data.frameId) ? data.frameId : 0}:${visualContext.groupKey}`
            : "";
        const trustedVisualContext = visualContext.visualMatch === "exact";
        // 页面级封面/标题：即使这次请求没能与播放器一一对上（`visualMatch` 不是 exact），
        // 页面自己的封面（声明封面 → `og:image`/JSON-LD）与标题（`og:title`）也属于这一页，
        // 可以兜底，避免"抓到了候选却连封面都没有"（14 §5.5）。
        const pageArtwork = typeof visualContext.pageArtwork === "string" ? visualContext.pageArtwork.slice(0, 4096) : "";
        const pageTitle = typeof visualContext.pageTitle === "string" ? visualContext.pageTitle.trim().slice(0, 220) : "";
        if (trustedVisualContext && typeof visualContext.thumbnailUrl === "string") {
            info.thumbnailUrl = visualContext.thumbnailUrl.slice(0, 4096);
        } else if (pageArtwork) {
            info.thumbnailUrl = pageArtwork;
        }
        if (trustedVisualContext && visualGroupKey) info.groupKey = visualGroupKey;
        if (trustedVisualContext && Number.isFinite(Number(visualContext.duration)) && Number(visualContext.duration) > 0) info.duration = Number(visualContext.duration);
        if (trustedVisualContext && Number.isFinite(Number(visualContext.width)) && Number(visualContext.width) > 0) info.playerWidth = Number(visualContext.width);
        if (trustedVisualContext && Number.isFinite(Number(visualContext.height)) && Number(visualContext.height) > 0) info.playerHeight = Number(visualContext.height);
        if (trustedVisualContext && typeof visualContext.title === "string" && visualContext.title.trim()) {
            info.title = visualContext.title.trim().slice(0, 220);
        }
        info.frameId = Number.isInteger(data.frameId) ? data.frameId : 0;
        if (data.mediaMeta && typeof data.mediaMeta === "object") {
            Object.assign(info, mediaMetaInfoFields(data.mediaMeta, data.frameId));
        }
        // 固定字节区间的 CDN 地址（Instagram / Facebook：`bytestart` + `byteend`）抓到的只是
        // **一段**视频，必须还原成完整文件地址再交给下载器；`efg` 里带着资产 ID、编码与轨道
        // 类型，用来把同一资产的音/视频归到一组（旧版同款处理，14 §5.5）。
        const mediaRequest = globalThis.EagleBridgeCandidateLogic?.normalizeMediaRequestUrl?.(data.url);
        if (mediaRequest && mediaRequest.ranged) {
            info.sourceUrl = data.url;
            info.url = mediaRequest.url;
            info.reconstructedRange = true;
            const requestIdentity = mediaRequest.identity;
            if (requestIdentity) {
                if (!info.groupKey) info.groupKey = `asset:${requestIdentity.groupKey}`;
                if (!info.role) info.role = requestIdentity.role;
                if (requestIdentity.quality && !info.label) info.label = requestIdentity.quality;
                info.separateAv = true;
            }
        }
        // 不存在扩展使用类型
        if (info.ext === undefined && info.type !== undefined) {
            info.ext = info.type.split("/")[1];
        }
        // 正则匹配的备注扩展
        if (data.extraExt) {
            info.ext = data.extraExt;
        }
        // 不存在 initiator 和 referer 使用web url代替initiator
        if (info.initiator == undefined || info.initiator == "null") {
            info.initiator = info.requestHeaders?.referer ?? webInfo?.url;
        }
        // 装载页面信息
        info.title = info.title || webInfo?.title || "NULL";
        info.favIconUrl = webInfo?.favIconUrl;
        info.webUrl = webInfo?.url;
        // 无法归属到页面播放器的裸媒体请求：默认只作为技术资源分区处理（B-205）。
        // 旧版此处先按站点域名（`douyin.com`）判断是否打标；站点判定已按 07 §2
        // 移出扩展包，这里只保留"是否绑定到播放器"这一站点无关的条件。
        // 阶段 3 由适配器补充站点条件。
        // 裸流的响应 MIME 不可信（B 站 PCDN 把音频轨也回成 `video/mp4`）：站点声明
        // `capture.unboundStreamRoles` 时先按媒体地址匹配角色，命中即以声明为准，
        // 未命中才回退 MIME 推断（[14 §5.6]）。
        const declaredRole = siteUnboundStreamRole(webInfo?.url, info.url);
        const unboundPageMedia = !data.mediaMeta
            && !trustedVisualContext
            && (Boolean(declaredRole) || /^(?:video|audio)\//i.test(String(info.type || "")));
        // 站点声明 `capture.allowUnboundStream` 时（[14 §5.6]），这些裸请求就是本站
        // **唯一**的媒体来源（B 站实测：`__playinfo__` 不再内联、DOM 只有 blob），
        // 再按 B-205 隐藏等于永远零候选。补上最小可用的轨道身份——`role` 优先用
        // 声明命中，其次按 MIME 推断；`groupKey` 把同标签页同站点的音/视频轨归到一组。
        // 2026-12-05：站点声明 `capture.ignoreUnboundStream: true`（抖音精选实测）时
        // 整类裸流不参与候选——该站走 `<video>` + 页面解析器，裸流只是同一媒体的
        // 无身份分片（多个视频混在 `network:<tab>:<host>` 一组，表现为「14 条」）。
        const unboundDeclared = unboundPageMedia && siteAllowsUnboundStream(webInfo?.url)
            && !siteIgnoresUnboundStream(webInfo?.url);
        if (unboundDeclared) {
            info.role = info.role || declaredRole || (/^audio\//i.test(String(info.type || "")) ? "audio" : "video");
            info.groupKey = info.groupKey
                || `network:${Number.isInteger(data.tabId) ? data.tabId : 0}:${siteHostOf(webInfo?.url)}`;
        }
        info.unboundPageMedia = unboundPageMedia && !unboundDeclared;
        // 站点声明 `capture.ignoreUnboundStream: true` 时，裸流一律不进候选（[14 §5.6]）。
        //
        // 2026-12-09 实测（抖音精选）：这些请求是同一媒体的**无身份分片**——一条 264 MB
        // 的视频在 `douyinvod` 上拆成 `media-video-hvc1` 与 `media-audio-und-mp4a` 几段，
        // 既不知道属于哪个视频，也没有合并所需的角色/组键。旧实现只把 `unboundPageMedia`
        // 当标记带给界面，而界面层从不消费这个字段，等于声明形同虚设：采集里 14 条候选
        // 有 10 条是这类分片或页面占位，用户点哪张都下不对。
        if (info.unboundPageMedia && siteIgnoresUnboundStream(webInfo?.url)) {
            // 与下方"屏蔽资源"分支一致地清掉请求级屏蔽记录，避免黑名单越积越多。
            if (!isRegex && G.blackList.has(data.requestId)) G.blackList.delete(data.requestId);
            return;
        }
        await enrichManifestQualities(info);
        if ((captureGenerationByTab.get(data.tabId) || 0) !== captureGeneration) return;
        if (typeof eagleBridgeCandidate === "function") {
            eagleBridgeCandidate(info).catch(function () { return; });
        }
        // 屏蔽资源
        if (!isRegex && G.blackList.has(data.requestId)) {
            G.blackList.delete(data.requestId);
            return;
        }
        // 发送到 popup；媒体下载只能由新版界面提交给本机软件。
        const previewKey = mediaFramePreviewKey(info.tabId, info.groupKey);
        const cachedFrame = mediaFramePreviewCache.get(previewKey)?.dataUrl || "";
        const visualFrame = trustedVisualContext
            ? globalThis.EagleBridgeCandidateLogic.safeFrameDataUrl(visualContext.frameDataUrl)
            : "";
        const capturedFrame = visualFrame || info.resolverFrameDataUrl || cachedFrame
            || await captureVisibleVideoFrame(webInfo, info.frameId, visualContext);
        if ((captureGenerationByTab.get(data.tabId) || 0) !== captureGeneration) return;
        delete info.resolverFrameDataUrl;
        const frameDataUrl = rememberMediaFrame(info.tabId, info.groupKey, capturedFrame);
        chrome.runtime.sendMessage({
            Message: "popupAddData",
            data: frameDataUrl ? { ...info, frameDataUrl } : info
        }, function () {
            if (chrome.runtime.lastError) { return; }
        });

        // 储存数据
        cacheData[info.tabId] ??= [];
        cacheData[info.tabId].push(info);
        scheduleVisibleMediaCount(info.tabId);

        // 当前标签媒体数量大于100 开启防抖 等待5秒储存 或 积累10个资源储存一次。
        if (cacheData[info.tabId].length >= 100 && debounceCount <= 10) {
            debounceCount++;
            clearTimeout(debounce);
            debounce = setTimeout(function () { save(info.tabId); }, 5000);
            return;
        }
        // 时间间隔小于500毫秒 等待2秒储存
        if (Date.now() - debounceTime <= 500) {
            clearTimeout(debounce);
            debounceTime = Date.now();
            debounce = setTimeout(function () { save(info.tabId); }, 2000);
            return;
        }
        save(info.tabId);
    });
}
// cacheData数据 储存到 chrome.storage.local
function save(tabId) {
    clearTimeout(debounce);
    debounceTime = Date.now();
    debounceCount = 0;
    if (cacheData[tabId]) {
        // Session storage keeps a bounded rolling window. Continue updating it
        // after 99 captures so a restarted MV3 worker cannot resurrect a stale
        // early snapshot and hide the newest media.
        saveMediaData(cacheData, function () {
            chrome.runtime.lastError && console.log(chrome.runtime.lastError);
        });
        scheduleVisibleMediaCount(tabId);
    }
}

/**
 * 站点适配器声明（14 §5 / §5.3）。
 *
 * 内容脚本读不到扩展包内的文件（manifest.json 里没有、也不该为这个数据文件加上
 * `web_accessible_resources`），所以声明由这里读一次并缓存，再经既有消息通道按需下发。
 * 读不到 / 解析失败时退化为"没有适配器"的通用行为，只 console.warn 一次——
 * **不得**让候选发现整体失效。
 */
let siteAdaptersPromise = null;
// 解析完成后的同步快照：`findMedia` 是同步路径，只能读这里，不能 await。
let siteAdaptersCache = [];

function loadSiteAdapters() {
    if (!siteAdaptersPromise) {
        siteAdaptersPromise = fetch(chrome.runtime.getURL("site-adapters.json"), { cache: "no-store" })
            .then(response => {
                if (!response.ok) throw new Error("HTTP " + response.status);
                return response.text();
            })
            .then(text => {
                const parsed = JSON.parse(text);
                const adapters = Array.isArray(parsed && parsed.adapters) ? parsed.adapters : [];
                siteAdaptersCache = adapters;
                return adapters;
            })
            .catch(error => {
                console.warn("[留底] 站点适配器声明不可用，退化为通用发现行为：", (error && error.message) || error);
                return [];
            });
    }
    return siteAdaptersPromise;
}

/** 页面地址的域名（组键用；解析失败退化成 `page`，绝不抛错）。 */
function siteHostOf(pageUrl) {
    try { return new URL(String(pageUrl || "")).hostname.slice(0, 120) || "page"; } catch (_error) { return "page"; }
}

/**
 * 站点是否声明 `capture.allowUnboundStream`（[14 §5.6]）。
 *
 * 读的是 `loadSiteAdapters()` 的同步快照：适配器还没读好时**保守返回 false**
 * （维持 B-205 的原行为），读好之后按声明放行。
 */
function siteAllowsUnboundStream(pageUrl) {
    if (!siteAdaptersCache.length) return false;
    const hostname = siteHostOf(pageUrl);
    if (!hostname || hostname === "page") return false;
    const match = globalThis.EagleBridgeCandidateLogic?.matchAdapter?.(siteAdaptersCache, hostname);
    return match?.capture?.allowUnboundStream === true;
}

/**
 * 站点声明 `capture.ignoreUnboundStream: true` 时，裸流一律不产候选（2026-12-05）。
 *
 * 抖音精选实测：播放器是 `<video>` + 页面解析器，裸 `douyinvod` 分片没有视频身份，
 * 只能按「标签页 + 域名」归组，多个视频的音/视频轨会混成一张卡（14 条）。
 */
function siteIgnoresUnboundStream(pageUrl) {
    if (!siteAdaptersCache.length) return false;
    const hostname = siteHostOf(pageUrl);
    if (!hostname || hostname === "page") return false;
    const match = globalThis.EagleBridgeCandidateLogic?.matchAdapter?.(siteAdaptersCache, hostname);
    return match?.capture?.ignoreUnboundStream === true;
}

/**
 * 裸流分轨：站点声明 `capture.unboundStreamRoles` 时按媒体地址匹配轨道角色
 * （[14 §5.6]）。命中返回 `"video"` / `"audio"`，未命中或适配器还没读好返回空串。
 *
 * 之所以要覆盖 MIME 推断：部分 CDN 把音频轨也回成 `video/mp4`（B 站 PCDN 实测），
 * 只按 MIME 会把音频当视频提交，产物因此 `output_no_video`。
 */
function siteUnboundStreamRole(pageUrl, mediaUrl) {
    if (!siteAdaptersCache.length) return "";
    const hostname = siteHostOf(pageUrl);
    if (!hostname || hostname === "page") return "";
    const logic = globalThis.EagleBridgeCandidateLogic;
    const match = logic?.matchAdapter?.(siteAdaptersCache, hostname);
    if (!match || typeof logic?.unboundStreamRoleOf !== "function") return "";
    return String(logic.unboundStreamRoleOf(match, mediaUrl) || "");
}

// 启动时预热一次：内容脚本在页面一开始就会问，提前读好可以少等一轮。
loadSiteAdapters();

/**
 * 页面内联数据只读采集（14 §5.5 / A-121）。
 *
 * 注入函数在主世界执行，**只做**"读声明指定的全局量 + 内联脚本里按标记做括号配平取
 * JSON"，不 eval、不 new Function、不执行页面字符串、不调用页面函数；结果只做一次
 * 结构化克隆后立刻回传，不在这里缓存（A-121 要求对象不得跨消息长期驻留）。
 * 超过字节上限时**逐项**丢弃超限的那一项，绝不截断半个 JSON；全都超限才整体失败。
 * 取不到就如实回报失败，由内容脚本降级。
 */
const PAGE_DATA_BYTE_LIMIT = 1 << 20;
const PAGE_DATA_GLOBAL_LIMIT = 8;
const PAGE_DATA_MARKER_LIMIT = 8;
// 带 id 的 JSON `<script>`（如 Next.js 的 `__NEXT_DATA__`）：与服务端渲染数据块同一上限。
const PAGE_DATA_JSON_SCRIPT_LIMIT = 8;
// 页面 API 二次请求（`pageData.request`）的边界：响应上限、超时、头大小、地址长度。
const PAGE_API_BYTE_LIMIT = 1 << 20;
// HTML 模式（`request.html`）整页文本通常比 JSON 接口大得多：Instagram 帖子页
// 首屏 HTML 约 1.9 MB（内联 SSR JSON 就在里面），1 MiB 会直接判成 too_large。
// 只给 HTML 模式放宽到 3 MiB，JSON 接口仍用 1 MiB（接口响应大说明声明写错了）。
const PAGE_API_HTML_BYTE_LIMIT = 3 << 20;
const PAGE_API_TIMEOUT_MS = 8000;
const PAGE_API_URL_LIMIT = 2048;
const PAGE_API_HEADER_NAME = /^[a-z0-9-]{1,64}$/;
const PAGE_API_FORBIDDEN_HEADERS = ["host", "content-length", "connection", "transfer-encoding", "upgrade"];

function readPageDataInMainWorld(globals, scriptMarkers, jsonScripts, byteLimit) {
    const clone = value => {
        try { return JSON.parse(JSON.stringify(value)); } catch (_error) { return undefined; }
    };
    const readGlobal = name => {
        try { return globalThis[name]; } catch (_error) { return undefined; }
    };
    // `window.__playinfo__ = {...}` 这类内联赋值：从标记之后找第一个 `{`，做括号配平。
    const extractByMarker = marker => {
        for (const script of document.querySelectorAll("script:not([src])")) {
            const text = script.textContent || "";
            const at = text.indexOf(marker);
            if (at < 0) continue;
            const start = text.indexOf("{", at + marker.length);
            if (start < 0) continue;
            let depth = 0;
            let quote = "";
            let escaped = false;
            for (let index = start; index < text.length; index += 1) {
                const char = text[index];
                if (quote) {
                    if (escaped) escaped = false;
                    else if (char === "\\") escaped = true;
                    else if (char === quote) quote = "";
                    continue;
                }
                if (char === '"' || char === "'") { quote = char; continue; }
                if (char === "{") depth += 1;
                else if (char === "}") {
                    depth -= 1;
                    if (depth === 0) {
                        try { return JSON.parse(text.slice(start, index + 1)); } catch (_error) { return undefined; }
                    }
                }
            }
        }
        return undefined;
    };
    // 服务端渲染的 JSON 数据块：Next.js 把整棵 props 塞进一个带专属 id、
    // type="application/json" 的 script 元素里（也见 Nuxt 的 __NUXT_DATA__ 之类）。
    // 只按 id 取**脚本元素自身**的文本，不读全局量、不读页面之外的存储。
    const readJsonScript = id => {
        try {
            const element = document.getElementById(id);
            if (!element || String(element.tagName || "").toUpperCase() !== "SCRIPT") return undefined;
            const text = element.textContent || "";
            if (!text || text.length > byteLimit) return undefined;
            return JSON.parse(text);
        } catch (_error) {
            return undefined;
        }
    };
    const data = {};
    let found = false;
    for (const name of globals) {
        const key = String(name || "").trim();
        if (!key || Object.prototype.hasOwnProperty.call(data, key)) continue;
        const value = clone(readGlobal(key));
        if (value === undefined) continue;
        data[key] = value;
        found = true;
    }
    for (const marker of scriptMarkers) {
        const key = String(marker || "").trim();
        if (!key) continue;
        const value = clone(extractByMarker(key));
        if (value === undefined) continue;
        data[key] = value;
        found = true;
    }
    for (const id of jsonScripts) {
        const key = String(id || "").trim();
        if (!key || Object.prototype.hasOwnProperty.call(data, key)) continue;
        const value = clone(readJsonScript(key));
        if (value === undefined) continue;
        data[key] = value;
        found = true;
    }
    if (!found) return { ok: false, reason: "not_found" };
    let serialized = "";
    try { serialized = JSON.stringify(data); } catch (_error) { return { ok: false, reason: "not_serializable" }; }
    if (serialized.length > byteLimit) {
        // 逐项判限额：超限的那一项丢掉，其余照常回传。整批判定会让一个巨大的
        // global（B 站的 `__INITIAL_STATE__` 可达数 MB）把同批里可用的
        // `__playinfo__` 一起拖没 —— 实测该站候选为零就是这条整批判定造成的。
        // "绝不截断半个 JSON" 仍然成立：被丢的是整整一项，不是半截对象。
        const kept = {};
        for (const key of Object.keys(data)) {
            let text = "";
            try { text = JSON.stringify(data[key]); } catch (_error) { continue; }
            if (text.length > byteLimit) continue;
            kept[key] = data[key];
        }
        if (Object.keys(kept).length === 0) return { ok: false, reason: "too_large" };
        return { ok: true, data: kept };
    }
    return { ok: true, data };
}

/**
 * 采集结果的键归一化（[14 §5.5]）。
 *
 * `globals` 的名字原样保留；内联标记命中的结果按标记里**最后一个标识符**改名
 * （`window.__playinfo__=` → `__playinfo__`），这样声明里的同一条点路径对两个
 * 来源都成立。同名时 `globals` 的值优先，标记只补空缺。`jsonScripts` 用脚本 id
 * 当键（`__NEXT_DATA__` → `__NEXT_DATA__`），声明里的路径照这个键写。
 */
function normalizeDeclaredPageData(data, globals, scriptMarkers, jsonScripts) {
    const source = data && typeof data === "object" ? data : {};
    const result = {};
    for (const name of Array.isArray(globals) ? globals : []) {
        const key = String(name || "").trim();
        if (!key || Object.prototype.hasOwnProperty.call(result, key)) continue;
        if (Object.prototype.hasOwnProperty.call(source, key)) result[key] = source[key];
    }
    const markerKey = globalThis.EagleBridgeCandidateLogic?.pageDataMarkerKey;
    for (const marker of Array.isArray(scriptMarkers) ? scriptMarkers : []) {
        const raw = String(marker === undefined || marker === null ? "" : marker);
        if (!raw || !Object.prototype.hasOwnProperty.call(source, raw)) continue;
        const key = typeof markerKey === "function" ? markerKey(raw) : "";
        if (!key || Object.prototype.hasOwnProperty.call(result, key)) continue;
        result[key] = source[raw];
    }
    for (const id of Array.isArray(jsonScripts) ? jsonScripts : []) {
        const key = String(id || "").trim();
        if (!key || Object.prototype.hasOwnProperty.call(result, key)) continue;
        if (Object.prototype.hasOwnProperty.call(source, key)) result[key] = source[key];
    }
    return result;
}

async function collectDeclaredPageData(tabId, frameId, message) {
    const globals = Array.isArray(message.globals) ? message.globals.slice(0, PAGE_DATA_GLOBAL_LIMIT) : [];
    const scriptMarkers = Array.isArray(message.scriptMarkers) ? message.scriptMarkers.slice(0, PAGE_DATA_MARKER_LIMIT) : [];
    const jsonScripts = Array.isArray(message.jsonScripts) ? message.jsonScripts.slice(0, PAGE_DATA_JSON_SCRIPT_LIMIT) : [];
    if (!globals.length && !scriptMarkers.length && !jsonScripts.length) {
        return { ok: false, reason: "empty_declaration" };
    }
    const target = { tabId };
    if (Number.isInteger(frameId)) target.frameIds = [frameId];
    try {
        const results = await chrome.scripting.executeScript({
            target,
            world: "MAIN",
            args: [globals, scriptMarkers, jsonScripts, PAGE_DATA_BYTE_LIMIT],
            func: readPageDataInMainWorld
        });
        const payload = results && results[0] ? results[0].result : null;
        if (!payload || payload.ok !== true) {
            return { ok: false, reason: (payload && payload.reason) || "no_result" };
        }
        return { ok: true, data: normalizeDeclaredPageData(payload.data, globals, scriptMarkers, jsonScripts) };
    } catch (error) {
        return { ok: false, reason: String((error && error.message) || "injection_failed") };
    }
}

/**
 * 主世界注入前的闸门：返回 `null` 表示放行（并已标记在飞、记下本次注入时间），
 * 否则返回要直接回给内容脚本的 `{ ok: false, reason }`（内容脚本据此退避）。
 */
function pageDataInjectionGate(tabId) {
    const normalizedTabId = Number(tabId) || 0;
    let state = pageDataInjectionByTab.get(normalizedTabId);
    if (!state) {
        state = { inFlight: false, lastInjectedAt: 0, failures: 0, circuitOpenUntil: 0 };
        pageDataInjectionByTab.set(normalizedTabId, state);
    }
    const now = Date.now();
    if (state.inFlight) return { ok: false, reason: "in_flight" };
    if (now < state.circuitOpenUntil) return { ok: false, reason: "circuit_open" };
    if (state.lastInjectedAt && now - state.lastInjectedAt < PAGE_DATA_MIN_INTERVAL_MS) {
        return { ok: false, reason: "throttled" };
    }
    state.inFlight = true;
    state.lastInjectedAt = now;
    return null;
}

/**
 * 注入结束：清在飞标记；连续失败 3 次熔断 30 秒，成功一次即清零。
 * 条目已被清掉（标签关闭 / 上下文失效）时直接返回，不让迟到的回调把状态写回来。
 */
function pageDataInjectionSettled(tabId, result) {
    const state = pageDataInjectionByTab.get(Number(tabId) || 0);
    if (!state) return;
    state.inFlight = false;
    if (result && result.ok === true) {
        state.failures = 0;
        state.circuitOpenUntil = 0;
        return;
    }
    // `empty_declaration` 根本没有进主世界，不算注入失败。
    if (result && result.reason === "empty_declaration") return;
    state.failures += 1;
    if (state.failures >= PAGE_DATA_FAILURE_LIMIT) {
        state.circuitOpenUntil = Date.now() + PAGE_DATA_CIRCUIT_MS;
    }
}

/**
 * 页面 API 二次请求（[14 §5.5] 扩展）：内容脚本把声明渲染成**一次只读 GET**，
 * 这里在扩展上下文里发出去 —— 扩展有 `host_permissions`，不受页面 CORS 限制，
 * 也不需要在页面里执行任何脚本。
 *
 * 只接受内容脚本转交的 `{ url, headers }`；地址必须是 http(s)，头只放行
 * 安全的自定义头（host/content-length 之类由浏览器决定）。失败、超时、非 JSON、
 * 超大响应一律返回 `{ok:false}`，调用方静默降级（A-122）。
 */
function collectDeclaredPageApi(request) {
    if (!request || typeof request !== "object") return Promise.resolve({ ok: false, reason: "empty_request" });
    let target = null;
    try { target = new URL(String(request.url || "")); } catch (_error) { return Promise.resolve({ ok: false, reason: "bad_url" }); }
    if (!["http:", "https:"].includes(target.protocol) || target.href.length > PAGE_API_URL_LIMIT) {
        return Promise.resolve({ ok: false, reason: "bad_url" });
    }
    // 请求头白名单：只发声明里写明的头，名字必须是安全字符、值不能带换行。
    const headers = {};
    const declared = request.headers && typeof request.headers === "object" ? request.headers : {};
    for (const [name, value] of Object.entries(declared)) {
        const key = String(name || "").trim().toLowerCase();
        if (!PAGE_API_HEADER_NAME.test(key) || PAGE_API_FORBIDDEN_HEADERS.includes(key)) continue;
        const text = String(value === undefined || value === null ? "" : value);
        if (!text || text.length > 1000 || /[\r\n]/.test(text)) continue;
        headers[key] = text;
    }
    // 凭据口径来自声明：默认 credentials: "omit"（匿名只读，旧行为）；只有明确声明
    // credentials: "include" 的站点才带会话 Cookie（有的播放器页登录态才返回完整配置）。
    const credentials = request.credentials === "include" ? "include" : "omit";
    const controller = typeof AbortController === "function" ? new AbortController() : null;
    const timer = controller ? setTimeout(() => {
        try { controller.abort(); } catch (_error) { /* 已结束 */ }
    }, PAGE_API_TIMEOUT_MS) : null;
    return fetch(target.href, {
        method: "GET",
        headers,
        credentials,
        cache: "no-store",
        signal: controller ? controller.signal : undefined
    }).then(response => {
        if (!response || response.ok !== true) {
            return { ok: false, reason: `http_${response ? response.status : 0}` };
        }
        return response.text().then(text => {
            const body = typeof text === "string" ? text : "";
            if (!body) return { ok: false, reason: "empty_payload" };
            const byteLimit = request.html === true ? PAGE_API_HTML_BYTE_LIMIT : PAGE_API_BYTE_LIMIT;
            if (body.length > byteLimit) return { ok: false, reason: "too_large" };
            // HTML 模式（`request.html`）：响应是整页 HTML，不是 JSON 文档。这里只把文本
            // 原样带回，内联 JSON 由内容脚本按声明里的 scriptMarkers 抽取（后台不解析 HTML）。
            if (request.html === true) return { ok: true, html: body };
            let data = null;
            try { data = JSON.parse(body); } catch (_error) { return { ok: false, reason: "invalid_json" }; }
            if (!data || typeof data !== "object") return { ok: false, reason: "invalid_payload" };
            return { ok: true, data };
        });
    }).catch(error => ({
        ok: false,
        reason: (error && error.name === "AbortError") ? "timeout" : String((error && error.message) || "request_failed")
    })).finally(() => {
        if (timer) clearTimeout(timer);
    });
}

/**
 * 捕获选项的本地副本（`chrome.storage.local.captureOptions`）合并写入。
 *
 * 只改 `patch` 里的键，其余（Ext/Type/Regex/blockUrl/sidePanel…）原样保留——init.js
 * 只从 local 读这一份，整份覆盖会把用户已有的选项写没。
 */
function mergeCaptureOptions(patch, callback = undefined) {
    chrome.storage.local.get(G.CAPTURE_OPTIONS_KEY, function (stored) {
        const current = !chrome.runtime.lastError
            && stored?.[G.CAPTURE_OPTIONS_KEY]
            && typeof stored[G.CAPTURE_OPTIONS_KEY] === "object"
            ? stored[G.CAPTURE_OPTIONS_KEY]
            : {};
        const next = { ...current, ...patch };
        chrome.storage.local.set({ [G.CAPTURE_OPTIONS_KEY]: next }, function () {
            void chrome.runtime.lastError;
            callback?.(next);
        });
    });
}

/**
 * 监听 扩展 message 事件
 */
chrome.runtime.onMessage.addListener(function (Message, sender, sendResponse) {
    if (chrome.runtime.lastError) { return; }
    // Eagle bridge messages have their own async listener.  The legacy
    // listener must never answer them while its caches are still starting,
    // otherwise Chrome accepts the first "error" response and drops the
    // real health/plan response from eagle-bridge.js.
    if (Message?.eagleBridge) { return false; }
    // Restoring session media is asynchronous. Keep the response channel
    // open until the authoritative snapshot exists so the popup does not
    // paint an empty list on its first open. 应答的是**原始快照** `cacheData`
    // （没有 `{ok,data}` 外壳），弹窗那侧必须用 `send` 读取；通道名与弹窗
    // 共用 `EagleBridgeUILogic.CANDIDATE_SNAPSHOT_MESSAGE` 一处定义。
    if (Message.Message == globalThis.EagleBridgeUILogic.CANDIDATE_SNAPSHOT_MESSAGE) {
        globalThis.EagleBridgeCandidateLogic.waitForSnapshot(
            () => Boolean(G.initMediaComplete),
            () => cacheData
        ).then(snapshot => {
            const tabId = Message.tabId ?? G.tabId;
            flushPendingDocumentCleanup(tabId);
            scheduleVisibleMediaCount(tabId);
            sendResponse(cacheData && typeof cacheData === "object" ? cacheData : {});
        });
        return true;
    }
    if (Message.Message == "getMediaPreviews") {
        sendResponse(mediaFramesForTab(Message.tabId ?? G.tabId));
        return true;
    }
    if (Message.Message == "getActiveWebTab") {
        resolveActiveWebTab(Message.preferredTabId).then(sendResponse);
        return true;
    }
    if (Message.Message == "notifyPageLocationChanged" && sender?.tab?.id) {
        sendResponse(handleTabLocationChange(sender.tab.id, Message.url, "content"));
        return true;
    }
    // 站点适配器声明下发（14 §5.3）。放在下面那道初始化缓存门**之前**：声明与那些
    // 缓存无关，内容脚本在页面一开始就会问，不该被初始化时序挡住。
    if (Message.Message == "getSiteAdapters") {
        loadSiteAdapters().then(adapters => {
            sendResponse(adapters.length
                ? { ok: true, adapters }
                : { ok: false, reason: "unavailable", adapters: [] });
        });
        return true;
    }
    // 页面内联数据只读采集（14 §5.5）：内容脚本只知道"读哪些全局 / 哪种脚本标记"，
    // 真正的取值在页面主世界做一次。与初始化缓存无关，同样放在那道门之前。
    if (Message.Message == "collectPageData" && Number.isInteger(sender?.tab?.id)) {
        // 主世界注入限流：同一 tab 在飞 / 距上次不足 1s / 熔断期内都不再注入。
        const rejection = pageDataInjectionGate(sender.tab.id);
        if (rejection) {
            sendResponse(rejection);
            return true;
        }
        collectDeclaredPageData(sender.tab.id, sender.frameId, Message)
            .catch(error => ({ ok: false, reason: String((error && error.message) || "injection_failed") }))
            .then(result => {
                pageDataInjectionSettled(sender.tab.id, result);
                sendResponse(result);
            });
        return true;
    }
    // 页面 API 二次请求（14 §5.5）：真正发 GET 的是扩展上下文（host_permissions），
    // 内容脚本只转交声明渲染出的 `{url, headers}`。同样放在那道门之前。
    if (Message.Message == "collectPageApiData") {
        collectDeclaredPageApi(Message.request).then(sendResponse);
        return true;
    }
    if (!G.initLocalComplete || !G.initSyncComplete) {
        sendResponse("error");
        return true;
    }
    // 以下检查是否有 tabId 不存在使用当前标签
    Message.tabId = Message.tabId ?? G.tabId;

    // 从缓存中保存数据到本地
    if (Message.Message == "pushData") {
        saveMediaData(cacheData);
        sendResponse("ok");
        return true;
    }
    /**
     * 设置扩展图标数字
     * 提供 type 删除标签为 tabId 的数字
     * 不提供type 删除所有标签的数字
     */
    if (Message.Message == "ClearIcon") {
        Message.type ? SetIcon({ tabId: Message.tabId }) : SetIcon();
        sendResponse("ok");
        return true;
    }
    // 启用/禁用扩展（切换）。开关只落 `storage.local.captureOptions`：init.js 只从
    // local 读这一份，写 sync 的话 Worker 重启就失效。
    if (Message.Message == "enable") {
        G.enable = !G.enable;
        mergeCaptureOptions({ enable: G.enable });
        chrome.action.setIcon({ path: "/icons/icon-128.png" });
        sendResponse(G.enable);
        return true;
    }
    // 显式设值（弹窗开关）：`Message.enabled` 必须是布尔。
    if (Message.Message == "setCaptureEnabled") {
        if (typeof Message.enabled !== "boolean") {
            sendResponse({ ok: false, reason: "bad_request" });
            return true;
        }
        G.enable = Message.enabled;
        mergeCaptureOptions({ enable: G.enable });
        chrome.action.setIcon({ path: "/icons/icon-128.png" });
        sendResponse({ ok: true, enable: G.enable });
        return true;
    }
    // 侧边栏开关：同样合并写 `captureOptions.sidePanel`，init.js 的 onChanged 负责
    // `setPanelBehavior`；默认关闭（`G.OptionLists.sidePanel` 不变）。
    if (Message.Message == "setSidePanel") {
        if (typeof Message.enabled !== "boolean") {
            sendResponse({ ok: false, reason: "bad_request" });
            return true;
        }
        mergeCaptureOptions({ sidePanel: Message.enabled }, function (next) {
            G.sidePanel = Boolean(next.sidePanel);
            sendResponse({ ok: true, sidePanel: G.sidePanel });
        });
        return true;
    }
    /**
     * 提供requestId数组 获取指定的数据
     */
    if (Message.Message == "getData" && Message.requestId) {
        // 判断Message.requestId是否数组
        if (!Array.isArray(Message.requestId)) {
            Message.requestId = [Message.requestId];
        }
        const response = [];
        if (Message.requestId.length) {
            for (let item in cacheData) {
                for (let data of cacheData[item]) {
                    if (Message.requestId.includes(data.requestId)) {
                        response.push(data);
                    }
                }
            }
        }
        sendResponse(response.length ? response : "error");
        return true;
    }
    /**
     * 提供 tabId 获取该标签数据
     */
    if (Message.Message == "getData") {
        sendResponse(cacheData[Message.tabId]);
        return true;
    }
    /**
     * 获取捕获总开关。
     *
     * 旧版这里还会返回各"增强发现脚本"的按标签启用状态；`catch-script/` 已按
     * 07 §2 取消（站点专用脚本的归处是 `adapters/<site>/extension.js`，
     * 阶段 3 落地），因此第一版只返回捕获总开关。
     */
    if (Message.Message == "getButtonState") {
        sendResponse({ enable: G.enable, sidePanel: Boolean(G.sidePanel) });
        return true;
    }
    /**
     * 增强发现脚本注入。
     *
     * 07 §2：`catch-script/` **已取消**。站点专用脚本不随扩展包分发，因此本
     * 阶段该通道恒返回 `error no exists`——弹窗据此把入口显示为不可用，
     * 阶段 3 接入 `adapters/<site>/extension.js` 后恢复。
     */
    if (Message.Message == "script") {
        sendResponse("error no exists");
        return true;
    }
    // Heart Beat
    if (Message.Message == "HeartBeat") {
        chrome.tabs.query({ active: true, currentWindow: true }, function (tabs) {
            if (tabs[0] && tabs[0].id) {
                G.tabId = tabs[0].id;
            }
        });
        sendResponse("HeartBeat OK");
        return true;
    }
    // 清理数据
    if (Message.Message == "clearData") {
        // 当前标签
        if (Message.type) {
            // 用户显式清空当前页：同时重置去重，否则同一地址再也抓不回来。
            clearCapturedTab(Message.tabId, true);
            saveMediaData(cacheData);
            clearRedundant();
            sendResponse("OK");
            return true;
        }
        // 其他标签
        for (let item in cacheData) {
            if (item == Message.tabId) { continue; }
            clearCapturedTab(item);
        }
        saveMediaData(cacheData);
        clearRedundant();
        sendResponse("OK");
        return true;
    }
    // 清理冗余数据
    if (Message.Message == "clearRedundant") {
        clearRedundant();
        sendResponse("OK");
        return true;
    }
    // 从 content-script 或 catch-script 传来的媒体url
    if (Message.Message == "addMedia") {
        if (Number.isInteger(sender?.tab?.id)) {
            // 补发更新（K26）：页面卡片比播放器晚就绪，首次入列时可能没封面。内容脚本在
            // 补到封面后用 `update: true` 再发一次，这里把它合并进已有候选并推给弹窗，
            // 不走 `findMedia`（否则会被按 URL 去重直接丢掉）。
            const updateThumbnail = Message.update === true
                && Message.mediaMeta && typeof Message.mediaMeta.thumbnailUrl === "string"
                ? Message.mediaMeta.thumbnailUrl.slice(0, 4096) : "";
            if (updateThumbnail) {
                const target = (cacheData[sender.tab.id] || []).find(item => item.url === Message.url);
                if (target && !target.thumbnailUrl) {
                    target.thumbnailUrl = updateThumbnail;
                    saveMediaData(cacheData);
                    chrome.runtime.sendMessage({ Message: "popupAddData", data: { ...target } }, function () {
                        void chrome.runtime.lastError;
                    });
                    sendResponse("ok");
                    return true;
                }
            }
            findMedia({
                url: Message.url,
                tabId: sender.tab.id,
                frameId: Number.isInteger(sender.frameId) ? sender.frameId : 0,
                extraExt: Message.extraExt,
                mime: Message.mime,
                requestId: Message.requestId,
                initiator: Message.href,
                requestHeaders: Message.requestHeaders,
                mediaMeta: Message.mediaMeta
            }, true, true);
            sendResponse("ok");
            return true;
        }
        chrome.tabs.query({}, function (tabs) {
            for (let item of tabs) {
                if (item.url == Message.href) {
                    findMedia({ url: Message.url, tabId: item.id, frameId: 0, extraExt: Message.extraExt, mime: Message.mime, requestId: Message.requestId, requestHeaders: Message.requestHeaders, mediaMeta: Message.mediaMeta }, true, true);
                    return true;
                }
            }
            findMedia({ url: Message.url, tabId: -1, extraExt: Message.extraExt, mime: Message.mime, requestId: Message.requestId, initiator: Message.href, requestHeaders: Message.requestHeaders, mediaMeta: Message.mediaMeta }, true, true);
        });
        sendResponse("ok");
        return true;
    }
});

// 选定标签 更新G.tabId
// chrome.tabs.onHighlighted.addListener(function (activeInfo) {
//     if (activeInfo.windowId == -1 || !activeInfo.tabIds || !activeInfo.tabIds.length) { return; }
//     G.tabId = activeInfo.tabIds[0];
// });

/**
 * 监听 切换标签
 * 更新全局变量 G.tabId 为当前标签
 */
chrome.tabs.onActivated.addListener(function (activeInfo) {
    chrome.tabs.get(activeInfo.tabId, function (tab) {
        if (chrome.runtime.lastError || !rememberActiveWebTab(tab)) return;
        if (cacheData[G.tabId] !== undefined) {
            SetIcon({ number: cacheData[G.tabId].length, tabId: G.tabId });
            return;
        }
        SetIcon({ tabId: G.tabId });
    });
});

// 切换窗口，更新全局变量G.tabId
chrome.windows.onFocusChanged.addListener(function (activeInfo) {
    if (activeInfo == -1) { return; }
    chrome.tabs.query({ active: true, windowId: activeInfo }, function (tabs) {
        if (chrome.runtime.lastError) return;
        rememberActiveWebTab(tabs[0]);
    });
});

/**
 * 监听 标签页面更新
 * 检查 清理数据
 * 检查 是否在屏蔽列表中
 */
chrome.tabs.onUpdated.addListener(function (tabId, changeInfo, tab) {
    if (isSpecialPage(tab.url) || tabId <= 0 || !G.initSyncComplete) { return; }
    // console.log('onUpdated', tabId, changeInfo, tab);
    // 检查当前标签是否在屏蔽列表中
    if (changeInfo.url && tabId > 0) {
        if (G.blockUrl.length) {
            G.blockUrlSet.delete(tabId);
            if (isLockUrl(changeInfo.url)) {
                G.blockUrlSet.add(tabId);
            }
        }

    }
    chrome.sidePanel.setOptions({
        tabId,
        path: "popup.html?tabId=" + tabId
    });
});

/**
 * 监听 frame 正在载入
 * 检查 是否在屏蔽列表中 (frameId == 0 为主框架)
 * 检查 自动清理 (frameId == 0 为主框架)
 * 检查 注入脚本
 */
chrome.webNavigation.onCommitted.addListener(function (details) {
    if (isSpecialPage(details.url) || details.tabId <= 0) { return; }
    // console.log('onCommitted', details);

    if (details.frameId == 0
        && (!['auto_subframe', 'manual_subframe', 'form_submit'].includes(details.transitionType))) {
        clearCapturedTabForNavigation(details.tabId, "committed");
    }
    if (!G.initSyncComplete) { return; }

    // 刷新页面 检查是否在屏蔽列表中
    if (details.frameId == 0) {
        lastPageUrlByTab.set(details.tabId, String(details.url || ""));
        G.blockUrlSet.delete(details.tabId);
        if (isLockUrl(details.url)) {
            G.blockUrlSet.add(details.tabId);
        }
        announceTabLocationChanged(details.tabId, details.url, "committed");
    }

    // 说明：旧版在此按 `G.scriptList` 注入 `catch-script/<name>.js`（含站点
    // 专用脚本）。07 §2 已取消 `catch-script/`，站点专用注入脚本改由
    // `adapters/<site>/extension.js` 在阶段 3 提供；扩展包内不再有任何
    // 按站点注入的分支。本阶段**没有**替代注入路径，属阶段性功能回退。
});

/**
 * 监听 标签关闭 清理数据
 */
chrome.tabs.onRemoved.addListener(function (tabId) {
    clearCapturedTab(tabId, true);
    lastPageUrlByTab.delete(tabId);
    pendingPageLocationByTab.delete(tabId);
    pageLocationInitializationWaitByTab.delete(tabId);
    pendingDocumentCleanupByTab.delete(tabId);
    pageDataInjectionByTab.delete(Number(tabId) || 0);
    // 关标签必须立刻落盘：clearRedundant() 只在"有陈旧 key"时才写 session，
    // 已关闭标签的候选否则会留在 chrome.storage.session 里被 Worker 重启复活（07 §3）。
    saveMediaData(cacheData);
    if (lastActiveWebTabId === Number(tabId)) lastActiveWebTabId = 0;
    // 清理缓存数据
    chrome.alarms.get("nowClear", function (alarm) {
        !alarm && chrome.alarms.create("nowClear", { when: Date.now() + 1000 });
    });
    if (G.initSyncComplete) {
        G.blockUrlSet.has(tabId) && G.blockUrlSet.delete(tabId);
    }
});

// 操作符检查
function operatorCheck(size, Obj) {
    const unitNumber = {
        "B": 1,
        "BYTE": 1,
        "KB": 1024,
        "MB": 1048576,
        "GB": 1073741824
    };
    const unit = (Obj.unit || "B");
    const targetSize = Obj.size * (unitNumber[unit] || 1);
    switch (Obj.operator) {
        case "=":
            return size == targetSize;
        case "<":
            return size < targetSize;
        case ">":
            return size > targetSize;
        case "<=":
            return size <= targetSize;
        case ">=":
            return size >= targetSize;
        case "!=":
            return size != targetSize;
        case "~":
            return (Obj.min ? size >= Obj.min * (unitNumber[unit] || 1) : true) && (Obj.max ? size <= Obj.max * (unitNumber[unit] || 1) : true);
        default:
            return size <= targetSize;
    }
}

/**
 * 检查扩展名和大小
 * @param {String} ext 
 * @param {Number} size 
 * @returns {Boolean|String}
 */
function CheckExtension(ext, size) {
    const Ext = G.Ext.get(ext);
    if (!Ext) { return false; }
    if (!Ext.state) { return "break"; }
    if (Ext.size != 0 && size != undefined && !operatorCheck(size, Ext)) {
        return "break";
    }
    return true;
}

/**
 * 检查类型和大小
 * @param {String} dataType 
 * @param {Number} dataSize 
 * @returns {Boolean|String}
 */
function CheckType(dataType, dataSize) {
    const typeInfo = G.Type.get(dataType.split("/")[0] + "/*") || G.Type.get(dataType);
    if (!typeInfo) { return false; }
    if (!typeInfo.state) { return "break"; }
    if (typeInfo.size != 0 && dataSize != undefined && !operatorCheck(dataSize, typeInfo)) {
        return "break";
    }
    return true;
}

/**
 * 获取文件名及扩展名
 * @param {String} pathname 
 * @returns {Array}
 */
function fileNameParse(pathname) {
    let fileName = decodeURI(pathname.split("/").pop());
    let ext = fileName.split(".");
    ext = ext.length == 1 ? undefined : ext.pop().toLowerCase();
    return [fileName, ext ? ext : undefined];
}

/**
 * 获取响应头信息
 * @param {Object} data 
 * @returns {Object}
 */
function getResponseHeadersValue(data) {
    const header = {};
    let digest = "";
    let contentMd5 = "";
    let etag = "";
    if (data.responseHeaders == undefined || data.responseHeaders.length == 0) { return header; }
    for (let item of data.responseHeaders) {
        item.name = item.name.toLowerCase();
        if (item.name == "content-length") {
            header.size ??= parseInt(item.value);
        } else if (item.name == "content-type") {
            header.type = item.value.split(";")[0].toLowerCase();
        } else if (item.name == "content-disposition") {
            header.attachment = item.value;
        } else if (item.name == "content-range") {
            let size = item.value.split('/')[1];
            if (size !== '*') {
                header.size = parseInt(size);
            }
        } else if (item.name == "digest") {
            digest = String(item.value || "");
        } else if (item.name == "content-md5") {
            contentMd5 = String(item.value || "");
        } else if (item.name == "etag" && !/^\s*W\//i.test(String(item.value || ""))) {
            etag = String(item.value || "");
        }
    }
    const identity = [["digest", digest], ["md5", contentMd5], ["etag", etag]]
        .find(([, value]) => value.length >= 8 && value.length <= 256 && !/[\r\n]/.test(value));
    if (identity) header.contentIdentity = `${identity[0]}:${identity[1]}`;
    return header;
}

/**
 * 获取请求头
 * @param {Object} data 
 * @returns {Object|Boolean}
 */
// pageRequestContext 按**浏览器的实际行为**补齐一次页面内媒体请求的请求头。
//
// Chrome 对 `<video>` 发起的 media 请求常常不在 `onSendHeaders` 里给
// `requestHeaders`（实测新片场直链为空），扩展因此上报空的运行时头，
// 桌面端下载时拿不到页面凭据，CDN 直接 403。这里只补浏览器**本来就会带**的头：
//   - Referer：同站给完整页面地址，跨域只给 origin（strict-origin-when-cross-origin，
//     浏览器的默认策略）；
//   - Origin：跨域媒体请求会带；
//   - User-Agent：浏览器自己的 UA；
//   - Cookie：**只取媒体地址所在域**的 Cookie——浏览器不会把页面 Cookie 发给
//     第三方 CDN，这里也不这么做。
async function pageRequestContext(webInfo, mediaURL) {
    const context = {};
    try {
        const media = new URL(mediaURL);
        const page = webInfo?.url ? new URL(webInfo.url) : null;
        if (page) {
            if (media.origin === page.origin) {
                context.referer = `${page.origin}${page.pathname}${page.search}`;
            } else {
                context.referer = `${page.origin}/`;
                context.origin = page.origin;
            }
        }
        if (typeof navigator !== "undefined" && navigator.userAgent) {
            context["user-agent"] = navigator.userAgent;
        }
    } catch (_error) {
        return context;
    }
    try {
        if (chrome.cookies?.getAll) {
            const cookies = await chrome.cookies.getAll({ url: mediaURL });
            if (cookies.length) {
                context.cookie = cookies.map(cookie => `${cookie.name}=${cookie.value}`).join("; ");
            }
        }
    } catch (_error) {
        // 没有 cookies 权限或 URL 不允许时静默跳过：补齐是尽力而为，不阻塞抓取。
    }
    return context;
}

function getRequestHeaders(data) {
    const allowedNames = new Set(["referer", "origin", "authorization", "cookie", "user-agent"]);
    const result = {};
    for (const [name, value] of Object.entries(data.requestHeaders || {})) {
        const lower = String(name).toLowerCase();
        if (allowedNames.has(lower) && typeof value === "string" && !/[\r\n]/.test(value)) {
            result[lower] = value;
        }
    }
    for (const item of Array.isArray(data.allRequestHeaders) ? data.allRequestHeaders : []) {
        const lower = String(item?.name || "").toLowerCase();
        const value = item?.value;
        if (allowedNames.has(lower) && typeof value === "string" && !/[\r\n]/.test(value)) {
            result[lower] = value;
        }
    }
    return Object.keys(result).length ? result : false;
}
//设置扩展图标
function SetIcon(obj) {
    if (obj?.number == 0 || obj?.number == undefined) {
        chrome.action.setBadgeText({ text: "", tabId: obj?.tabId ?? G.tabId }, function () { if (chrome.runtime.lastError) { return; } });
        // chrome.action.setTitle({ title: "还没闻到味儿~", tabId: obj.tabId }, function () { if (chrome.runtime.lastError) { return; } });
    } else if (G.badgeNumber) {
        obj.number = obj.number > 999 ? "999+" : obj.number.toString();
        chrome.action.setBadgeText({ text: obj.number, tabId: obj.tabId }, function () { if (chrome.runtime.lastError) { return; } });
        // chrome.action.setTitle({ title: "抓到 " + obj.number + " 条鱼", tabId: obj.tabId }, function () { if (chrome.runtime.lastError) { return; } });
    }
}

// 判断特殊页面
function isSpecialPage(url) {
    if (!url || url == "null") { return true; }
    return !(url.startsWith("http://") || url.startsWith("https://") || url.startsWith("blob:"));
}

/**
 * 清理冗余数据
 */
function clearRedundant() {
    chrome.tabs.query({}, function (tabs) {
        const allTabId = new Set(tabs.map(tab => tab.id));

        if (!cacheData.init) {
            // 清理 缓存数据
            let cacheDataFlag = false;
            for (let key in cacheData) {
                if (!allTabId.has(Number(key))) {
                    cacheDataFlag = true;
                    delete cacheData[key];
                }
            }
            cacheDataFlag && saveMediaData(cacheData);
        }

        // 清理
        G.urlMap.forEach((_, key) => {
            !allTabId.has(key) && G.urlMap.delete(key);
        });
        captureGenerationByTab.forEach((_, key) => {
            !allTabId.has(key) && captureGenerationByTab.delete(key);
        });
        lastPageUrlByTab.forEach((_, key) => {
            !allTabId.has(key) && lastPageUrlByTab.delete(key);
        });
        pendingPageLocationByTab.forEach((_, key) => {
            !allTabId.has(key) && pendingPageLocationByTab.delete(key);
        });
        pageLocationInitializationWaitByTab.forEach((_, key) => {
            !allTabId.has(key) && pageLocationInitializationWaitByTab.delete(key);
        });
        pendingDocumentCleanupByTab.forEach((_, key) => {
            !allTabId.has(key) && pendingDocumentCleanupByTab.delete(key);
        });
        if (!allTabId.has(lastActiveWebTabId)) lastActiveWebTabId = 0;

        G.blockUrlSet = new Set([...G.blockUrlSet].filter(x => allTabId.has(x)));

        if (G.requestHeaders.size >= 10240) {
            G.requestHeaders.clear();
        }
    });
}

// 扩展升级：只重置过时的捕获缓存（`MediaData` 在 session 区）。
// 捕获选项 `captureOptions`（含站点开关的本地副本，放 local）保留。
chrome.runtime.onInstalled.addListener(function (details) {
    if (details.reason == "update") {
        if (chrome.storage.session) {
            chrome.storage.session.clear(InitOptions);
        } else {
            InitOptions();
        }
        chrome.alarms.create("nowClear", { when: Date.now() + 3000 });
    }
});

// 测试
// chrome.storage.local.get(function (data) { console.log("storageLocal", data.MediaData) });
// chrome.storage.session.get(function (data) { console.log("storageSession", data.MediaData) });
// chrome.tabs.query({}, function (tabs) { for (let item of tabs) { console.log("tabId", item.id); } });
