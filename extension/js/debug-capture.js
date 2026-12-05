/**
 * 开发者调试模式的 Service Worker 侧运行时。
 *
 * 职责（只在用户显式打开扩展设置页的开关后才工作）：
 * 1. 用 chrome.webRequest 在内存里为每个标签页维护一份"网络请求环"（最近
 *    60 条非静态资源请求）——包括被正常抓取链路过滤掉的媒体请求，用来回答
 *    "为什么没抓到"。每条记录都保留**完整请求头/响应头/请求体摘要**：
 *    Cookie、Authorization、Referer、Origin、Range、Set-Cookie、ETag、
 *    Content-Range、Access-Control-* 等一律按原值记录（含签名 URL）。
 * 2. 页面加载完成（tabs.onUpdated status=complete）后自动采集一次；popup 的
 *    "采集当前页"按钮也可手动触发。
 * 3. 采集走 chrome.scripting.executeScript 在**主世界**读页面：video 全字段、
 *    所有 meta、document.cookie、localStorage/sessionStorage、页面 HTML、
 *    script/iframe 地址、常见数据全局量、performance resource 摘要。主世界是
 *    必须的——隔离世界看不到页面脚本挂到 window 上的 __NUXT__ 等变量。
 *    另外复用后台既有的适配器发现与 pageData 通道（loadSiteAdapters /
 *    matchAdapter / pageDataDeclaration / collectDeclaredPageData）。
 * 4. 用 `js/debug-capture-logic.js` 的纯函数归一化 + 裁剪，然后 POST
 *    `/api/debug/capture`（桌面端落盘 JSONL）。
 *
 * 约束：
 * - 快照绝不落 chrome.storage / 磁盘（只在本机桌面端落盘）；内存环在 Service
 *   Worker 休眠后自然丢失——这是可接受的，调试记录以桌面端落盘为准。
 * - 落盘文件含完整 Cookie/Authorization/签名 URL，属**敏感文件**：仅限本地
 *   排障，不要分享、不要提交（见 [04 §2.7]、[07 §8]、[12 §4.3]）。
 * - 不修改、不依赖正常抓取链路的候选对象；只读取 `cacheData[tabId]` 的副本摘要。
 * - 正常模式（开关关）下本文件不记录任何数据：所有监听器第一行都先看 enabled。
 */
(function () {
    "use strict";

    const logic = globalThis.LiudiDebugCaptureLogic;
    if (!logic || typeof chrome === "undefined") return;

    const MAX_NETWORK_PER_TAB = logic.MAX_NETWORK_ENTRIES || 60;
    // 未完成请求的待合并表：同一 requestId 会依次收到 onBeforeRequest →
    // onBeforeSendHeaders → onHeadersReceived → onCompleted。比环大一些，
    // 防止慢请求（长轮询/分片）在完成前被挤掉。
    const MAX_PENDING_PER_TAB = 240;
    const AUTO_CAPTURE_DELAY_MS = 2500;
    const AUTO_CAPTURE_RETRY_MS = 6000;
    const AUTO_CAPTURE_MAX_ATTEMPTS = 2;
    // 静态资源不占"网络请求环"的 60 个位置：媒体/接口请求才是排错需要看的。
    const NOISE_REQUEST_TYPES = new Set(["stylesheet", "script", "image", "font", "ping", "csp_report"]);

    let enabled = false;
    let enabledReady = false;

    /** tabId -> { entries: Array<网络记录> } —— 只存内存。 */
    const networkByTab = new Map();
    /** tabId -> Map<requestId, 尚未完成的请求记录>（收到完成/失败后移入环）。 */
    const pendingByTab = new Map();
    /** tabId -> { url, attempts, timer } */
    const autoCaptureByTab = new Map();
    /** tabId -> 最近一次采集结果（弹窗可读；不落盘） */
    const lastResultByTab = new Map();

    function storageKey() {
        return logic.STORAGE_KEY;
    }

    function isHttpUrl(value) {
        return typeof value === "string"
            && (value.indexOf("http://") === 0 || value.indexOf("https://") === 0);
    }

    function applyStorageValue(value) {
        enabled = logic.isEnabledValue(value);
        enabledReady = true;
        if (!enabled) {
            networkByTab.clear();
            pendingByTab.clear();
        }
    }

    /** 从 chrome.storage.local 读开关；Service Worker 每次唤醒都要重新读。 */
    function refreshEnabled() {
        try {
            chrome.storage.local.get([storageKey()], items => {
                const lastError = chrome.runtime.lastError;
                if (lastError) {
                    enabledReady = true;
                    return;
                }
                applyStorageValue(items ? items[storageKey()] : undefined);
            });
        } catch (_error) {
            enabledReady = true;
        }
    }

    /** Service Worker 可能在消息到达后才读完开关（storage 读取是异步的）。 */
    function ensureEnabled() {
        if (enabledReady) return Promise.resolve(enabled);
        return new Promise(resolve => {
            try {
                chrome.storage.local.get([storageKey()], items => {
                    if (chrome.runtime.lastError) {
                        enabledReady = true;
                        resolve(enabled);
                        return;
                    }
                    applyStorageValue(items ? items[storageKey()] : undefined);
                    resolve(enabled);
                });
            } catch (_error) {
                enabledReady = true;
                resolve(enabled);
            }
        });
    }

    function tabNetworkState(tabId) {
        let state = networkByTab.get(tabId);
        if (!state) {
            state = { entries: [] };
            networkByTab.set(tabId, state);
        }
        return state;
    }

    function tabPendingMap(tabId) {
        let map = pendingByTab.get(tabId);
        if (!map) {
            map = new Map();
            pendingByTab.set(tabId, map);
        }
        return map;
    }

    function prunePending(map) {
        while (map.size > MAX_PENDING_PER_TAB) {
            const oldest = map.keys().next();
            if (oldest.done) return;
            map.delete(oldest.value);
        }
    }

    function pendingFor(tabId, requestId) {
        const map = tabPendingMap(tabId);
        let entry = map.get(requestId);
        if (!entry) {
            entry = { requestId: String(requestId || "") };
            map.set(requestId, entry);
            prunePending(map);
        }
        return entry;
    }

    function takePending(tabId, requestId) {
        const map = pendingByTab.get(tabId);
        if (!map) return null;
        const entry = map.get(requestId) || null;
        if (entry) map.delete(requestId);
        return entry;
    }

    /** 只跟踪可记录的真实网络请求（http(s)、非静态资源、有 tabId）。 */
    function trackable(details) {
        if (!enabled || !details) return false;
        if (!Number.isInteger(details.tabId) || details.tabId < 0) return false;
        if (!isHttpUrl(details.url)) return false;
        if (details.type && NOISE_REQUEST_TYPES.has(details.type)) return false;
        return true;
    }

    function recordRequestBody(entry, details) {
        if (!details || !details.requestBody) return;
        try {
            entry.requestBody = logic.summarizeRequestBody(details.requestBody);
        } catch (_error) { /* 请求体不可序列化时略过，不影响其它字段 */ }
    }

    function onBeforeRequest(details) {
        if (!trackable(details)) return;
        const entry = pendingFor(details.tabId, details.requestId);
        entry.url = details.url;
        entry.method = String(details.method || "");
        entry.type = String(details.type || "");
        entry.requestId = String(details.requestId || "");
        entry.timeStamp = typeof details.timeStamp === "number" ? details.timeStamp : Date.now();
        entry.initiator = details.initiator || "";
        entry.frameId = Number.isInteger(details.frameId) ? details.frameId : -1;
        recordRequestBody(entry, details);
    }

    function onBeforeSendHeaders(details) {
        if (!trackable(details)) return;
        const entry = pendingFor(details.tabId, details.requestId);
        if (!entry.url) entry.url = details.url;
        entry.requestHeaders = logic.headerRecords(details.requestHeaders);
    }

    function onHeadersReceived(details) {
        if (!trackable(details)) return;
        const entry = pendingFor(details.tabId, details.requestId);
        if (!entry.url) entry.url = details.url;
        entry.status = Number.isInteger(details.statusCode) ? details.statusCode : 0;
        entry.statusLine = String(details.statusLine || "");
        entry.responseHeaders = logic.headerRecords(details.responseHeaders);
    }

    function onBeforeRedirect(details) {
        if (!trackable(details)) return;
        const entry = pendingFor(details.tabId, details.requestId);
        if (!Array.isArray(entry.redirects)) entry.redirects = [];
        if (entry.redirects.length < logic.MAX_REDIRECTS) {
            entry.redirects.push({
                url: String(details.redirectUrl || ""),
                statusCode: Number.isInteger(details.statusCode) ? details.statusCode : 0,
                method: String(details.method || "")
            });
        }
    }

    function finishRequest(details, error) {
        if (!enabled || !details || !Number.isInteger(details.tabId) || details.tabId < 0) return;
        if (!isHttpUrl(details.url)) return;
        if (details.type && NOISE_REQUEST_TYPES.has(details.type)) return;
        let entry = takePending(details.tabId, details.requestId);
        if (!entry) {
            // Service Worker 在请求进行到一半时被唤醒：至少留下基本字段。
            entry = {
                url: details.url,
                method: String(details.method || ""),
                type: String(details.type || ""),
                requestId: String(details.requestId || ""),
                timeStamp: typeof details.timeStamp === "number" ? details.timeStamp : Date.now(),
                initiator: details.initiator || "",
                frameId: Number.isInteger(details.frameId) ? details.frameId : -1
            };
        }
        if (Number.isInteger(details.statusCode) && details.statusCode > 0) entry.status = details.statusCode;
        if (typeof details.statusLine === "string" && details.statusLine) entry.statusLine = details.statusLine;
        entry.fromCache = details.fromCache === true;
        if (error) entry.error = String(error);
        const state = tabNetworkState(details.tabId);
        state.entries.push(entry);
        if (state.entries.length > MAX_NETWORK_PER_TAB) {
            state.entries.splice(0, state.entries.length - MAX_NETWORK_PER_TAB);
        }
    }

    /**
     * 注入到页面主世界执行的探针。必须是**自包含**函数：Chrome 会把它序列化
     * 后单独执行，闭包里的任何外部变量都取不到。只读取，不修改页面。
     *
     * 之所以用主世界：隔离世界有独立的 JS 堆，看不到页面脚本挂到 window 上的
     * __NUXT__/__NEXT_DATA__ 等变量；代价是页面可以篡改这些值，调试场景可接受。
     */
    function liudiDebugPageProbe(limits) {
        var options = limits || {};
        var maxVideos = typeof options.maxVideos === "number" ? options.maxVideos : 20;
        var maxMetaTags = typeof options.maxMetaTags === "number" ? options.maxMetaTags : 60;
        var maxStorageItems = typeof options.maxStorageItems === "number" ? options.maxStorageItems : 200;
        var maxStorageValue = typeof options.maxStorageValue === "number" ? options.maxStorageValue : 8192;
        var maxHtmlChars = typeof options.maxHtmlChars === "number" ? options.maxHtmlChars : 262144;
        var maxScripts = typeof options.maxScripts === "number" ? options.maxScripts : 100;
        var maxIframes = typeof options.maxIframes === "number" ? options.maxIframes : 50;
        var maxResources = typeof options.maxResources === "number" ? options.maxResources : 100;
        var maxGlobals = typeof options.maxGlobals === "number" ? options.maxGlobals : 40;
        var maxMetaContent = 8192;

        var clip = function (value, size) {
            var text = String(value === null || value === undefined ? "" : value);
            return text.length > size ? text.slice(0, size) : text;
        };
        var safe = function (callback, fallback) {
            try {
                return callback();
            } catch (_error) {
                return fallback;
            }
        };

        // 播放器附近的 DOM（2026-12-05 增）：标题/封面选择器只能从真实结构里推出来。
        // 只记录"能定位元素"的最小信息，不抓整段 HTML（page.html 仍按原上限截断）。
        function collectVideoDom(video) {
            var info = { ancestors: [], containerText: "", images: [], artwork: {} };
            try {
                var node = video;
                for (var depth = 0; node && node.nodeType === 1 && depth < 8; depth += 1) {
                    info.ancestors.push({
                        tag: String(node.tagName || "").toLowerCase(),
                        e2e: clip(node.getAttribute ? node.getAttribute("data-e2e") || "" : "", 80),
                        id: clip(node.id || "", 80),
                        cls: clip(String(node.className || ""), 200),
                        text: clip(String(node.innerText || "").replace(/\s+/g, " ").trim(), 240)
                    });
                    node = node.parentElement;
                }
                var container = video.closest('[data-e2e], article, [role="dialog"], figure, div');
                if (container) {
                    info.containerText = clip(String(container.innerText || "").replace(/\s+/g, " ").trim(), 600);
                    var images = container.querySelectorAll("img");
                    for (var index = 0; index < images.length && info.images.length < 4; index += 1) {
                        var image = images[index];
                        var box = safe(function () {
                            var rect = image.getBoundingClientRect();
                            return { w: Math.round(rect.width), h: Math.round(rect.height) };
                        }, { w: 0, h: 0 });
                        info.images.push({
                            src: clip(image.currentSrc || image.src || "", 2048),
                            alt: clip(image.getAttribute("alt") || "", 160),
                            // 封面排查（K26）：判定"是不是懒加载、有没有布局尺寸"要靠这几项。
                            nw: Number(image.naturalWidth) || 0,
                            nh: Number(image.naturalHeight) || 0,
                            bw: box.w,
                            bh: box.h,
                            srcset: clip(image.getAttribute("srcset") || image.getAttribute("data-srcset") || "", 400),
                            dataSrc: clip(image.getAttribute("data-src") || "", 400)
                        });
                    }
                    // 封面探针（K26）：与生产代码一致——从 `<video>` 逐层向上找**最近一层**
                    // 带可用封面的祖先；头像（接近正方形且长边 <200）排除。
                    var artworkNode = video.parentElement;
                    for (var level = 0; artworkNode && artworkNode !== document.documentElement && level < 8; level += 1) {
                        var artworkSources = [];
                        Array.prototype.forEach.call(artworkNode.querySelectorAll("img"), function (image) {
                            if (artworkSources.length >= 3) return;
                            var source = String(image.currentSrc || image.src
                                || image.getAttribute("data-src") || "").trim();
                            if (!/^https?:/i.test(source)) return;
                            var naturalWidth = Number(image.naturalWidth) || 0;
                            var naturalHeight = Number(image.naturalHeight) || 0;
                            var rect = safe(function () { return image.getBoundingClientRect(); }, { width: 0, height: 0 });
                            var width = Math.max(naturalWidth, Math.round(rect.width) || 0);
                            var height = Math.max(naturalHeight, Math.round(rect.height) || 0);
                            if (width && height) {
                                var shortSide = Math.min(width, height);
                                var longSide = Math.max(width, height);
                                if (longSide < 200 && shortSide / longSide > 0.9) return;
                                if (width < 96 || height < 54) return;
                            }
                            artworkSources.push(source);
                        });
                        if (artworkSources.length) {
                            info.artwork.container = artworkSources;
                            break;
                        }
                        artworkNode = artworkNode.parentElement;
                    }
                }
                // 参考项目同款：从 `<video>` 往上找 `background-image`（抖音封面常挂在这条链上）。
                var node = video;
                for (var depth = 0; node && node !== document.documentElement && depth < 8; depth += 1) {
                    var style = safe(function () { return getComputedStyle(node); }, null);
                    var match = String(style && style.backgroundImage || "").match(/url\((?:["']?)(https?:[^"')]+)/i);
                    if (match) {
                        info.artwork.background = clip(match[1], 2048);
                        break;
                    }
                    node = node.parentElement;
                }
                info.artwork.poster = clip(video.poster || video.getAttribute("poster") || "", 2048);
            } catch (_error) { /* 采集不能因为某个节点异常整体失败 */ }
            return info;
        }

        // 页面里所有 `data-e2e` 标记（最多 80 个）：抖音这类站点用它们标播放器/标题。
        function collectDomIndex(limit) {
            var items = [];
            try {
                var nodes = document.querySelectorAll("[data-e2e]");
                for (var index = 0; index < nodes.length && items.length < limit; index += 1) {
                    var element = nodes[index];
                    items.push({
                        e2e: clip(element.getAttribute("data-e2e") || "", 80),
                        tag: String(element.tagName || "").toLowerCase(),
                        text: clip(String(element.innerText || "").replace(/\s+/g, " ").trim(), 160)
                    });
                }
            } catch (_error) { /* 同上 */ }
            return items;
        }

        var videos = [];
        safe(function () {
            var videoNodes = document.querySelectorAll("video");
            for (var index = 0; index < videoNodes.length && videos.length < maxVideos; index += 1) {
                var video = videoNodes[index];
                var buffered = [];
                try {
                    var ranges = video.buffered;
                    for (var rangeIndex = 0; rangeIndex < ranges.length && rangeIndex < 20; rangeIndex += 1) {
                        buffered.push({ start: ranges.start(rangeIndex), end: ranges.end(rangeIndex) });
                    }
                } catch (_rangeError) { buffered = []; }
                videos.push({
                    currentSrc: clip(video.currentSrc || "", 8192),
                    src: clip(video.src || "", 8192),
                    poster: clip(video.poster || "", 8192),
                    readyState: typeof video.readyState === "number" ? video.readyState : 0,
                    duration: typeof video.duration === "number" && isFinite(video.duration) ? video.duration : 0,
                    width: typeof video.videoWidth === "number" ? video.videoWidth : 0,
                    height: typeof video.videoHeight === "number" ? video.videoHeight : 0,
                    paused: video.paused === true,
                    muted: video.muted === true,
                    ended: video.ended === true,
                    errorCode: video.error && typeof video.error.code === "number" ? video.error.code : 0,
                    errorMessage: clip(video.error && video.error.message ? video.error.message : "", 500),
                    hasSrcObject: Boolean(video.srcObject),
                    srcObjectType: video.srcObject && video.srcObject.constructor
                        ? clip(video.srcObject.constructor.name || "", 120)
                        : "",
                    currentTime: typeof video.currentTime === "number" ? video.currentTime : 0,
                    networkState: typeof video.networkState === "number" ? video.networkState : 0,
                    playbackRate: typeof video.playbackRate === "number" ? video.playbackRate : 1,
                    crossOrigin: clip(video.crossOrigin || "", 40),
                    autoplay: video.autoplay === true,
                    loop: video.loop === true,
                    controls: video.controls === true,
                    buffered: buffered,
                    // 2026-12-05：抖音精选这类"播放器埋在弹层里"的页面，标题/封面只能从
                    // 播放器附近的 DOM 取。采集时把它们一并记下来，才能据此写选择器
                    // （此前只记 src/poster，`poster` 为空时无从定位标题节点）。
                    dom: collectVideoDom(video)
                });
            }
        }, null);

        var metas = [];
        safe(function () {
            var metaNodes = document.querySelectorAll("meta[property],meta[name]");
            for (var index = 0; index < metaNodes.length && metas.length < maxMetaTags; index += 1) {
                var meta = metaNodes[index];
                var content = meta.getAttribute("content") || "";
                metas.push({
                    property: clip(meta.getAttribute("property") || "", 200),
                    name: clip(meta.getAttribute("name") || "", 200),
                    content: clip(content, maxMetaContent),
                    contentLength: content.length
                });
            }
        }, null);

        var storage = { local: [], session: [] };
        var readStorage = function (target, bucket) {
            var store = null;
            try {
                store = target;
                if (!store) return;
                var count = store.length;
                for (var index = 0; index < count && bucket.length < maxStorageItems; index += 1) {
                    var key = store.key(index);
                    if (key === null || key === undefined) continue;
                    var value = store.getItem(key);
                    var text = value === null || value === undefined ? "" : String(value);
                    bucket.push({
                        key: clip(key, 512),
                        value: clip(text, maxStorageValue),
                        valueLength: text.length
                    });
                }
            } catch (_error) { /* 禁用 cookie/沙箱 iframe 时 storage 不可用 */ }
        };
        readStorage(safe(function () { return window.localStorage; }, null), storage.local);
        readStorage(safe(function () { return window.sessionStorage; }, null), storage.session);

        var html = "";
        var htmlLength = 0;
        safe(function () {
            if (!document.documentElement) return;
            var text = String(document.documentElement.outerHTML || "");
            htmlLength = text.length;
            html = text.length > maxHtmlChars ? text.slice(0, maxHtmlChars) : text;
        }, null);

        // body 单独再截一份（上限小于整页）：脚本多的页面整页截断在 <head>，
        // body 才是渲染后的播放器/标题/封面所在。
        var maxBodyChars = typeof options.maxBodyChars === "number" ? options.maxBodyChars : 524288;
        var bodyHtml = "";
        var bodyHtmlLength = 0;
        safe(function () {
            if (!document.body) return;
            var text = String(document.body.innerHTML || "");
            bodyHtmlLength = text.length;
            bodyHtml = text.length > maxBodyChars ? text.slice(0, maxBodyChars) : text;
        }, null);

        var scripts = [];
        safe(function () {
            var nodes = document.querySelectorAll("script[src]");
            for (var index = 0; index < nodes.length && scripts.length < maxScripts; index += 1) {
                var src = nodes[index].src || nodes[index].getAttribute("src") || "";
                if (src) scripts.push(clip(src, 8192));
            }
        }, null);

        var iframes = [];
        safe(function () {
            var nodes = document.querySelectorAll("iframe[src]");
            for (var index = 0; index < nodes.length && iframes.length < maxIframes; index += 1) {
                var src = nodes[index].src || nodes[index].getAttribute("src") || "";
                if (src) iframes.push(clip(src, 8192));
            }
        }, null);

        var globals = [];
        var addGlobal = function (name) {
            if (globals.length >= maxGlobals) return;
            if (typeof name !== "string" || !name) return;
            for (var index = 0; index < globals.length; index += 1) {
                if (globals[index].name === name) return;
            }
            var type = "undefined";
            try {
                if (name in window) type = typeof window[name];
            } catch (_error) {
                type = "unknown";
            }
            if (type !== "undefined") globals.push({ name: clip(name, 200), type: type });
        };
        safe(function () {
            var common = [
                "__NUXT__", "__NEXT_DATA__", "__INITIAL_STATE__", "__PRELOADED_STATE__",
                "__APOLLO_STATE__", "__INITIAL_DATA__", "__PLAYER_CONFIG__", "__PLAYER__",
                "__CONFIG__", "__APP_DATA__", "__DATA__", "__STATE__", "_sharedData",
                "player", "videojs", "dashjs", "Hls", "shaka", "jwplayer", "YT"
            ];
            for (var index = 0; index < common.length; index += 1) addGlobal(common[index]);
            var hint = /(NUXT|NEXT_DATA|INITIAL_STATE|PRELOADED|PLAYER|PLAYINFO|__DATA__|__CONFIG__|APP_DATA)/i;
            var visited = 0;
            for (var key in window) {
                if (visited >= 4000 || globals.length >= maxGlobals) break;
                visited += 1;
                if (!hint.test(key)) continue;
                if (/^(webkit|moz|ms|on)/i.test(key)) continue;
                addGlobal(key);
            }
        }, null);

        var resources = [];
        safe(function () {
            if (!window.performance || typeof window.performance.getEntriesByType !== "function") return;
            var entries = window.performance.getEntriesByType("resource") || [];
            for (var index = 0; index < entries.length && resources.length < maxResources; index += 1) {
                var entry = entries[index];
                resources.push({
                    name: clip(entry.name || "", 8192),
                    initiatorType: clip(entry.initiatorType || "", 60),
                    transferSize: typeof entry.transferSize === "number" ? entry.transferSize : 0,
                    encodedBodySize: typeof entry.encodedBodySize === "number" ? entry.encodedBodySize : 0,
                    decodedBodySize: typeof entry.decodedBodySize === "number" ? entry.decodedBodySize : 0,
                    duration: typeof entry.duration === "number" ? entry.duration : 0,
                    startTime: typeof entry.startTime === "number" ? entry.startTime : 0
                });
            }
        }, null);

        var audioCount = 0;
        safe(function () { audioCount = document.querySelectorAll("audio").length; }, null);

        return {
            url: location.href,
            title: document.title,
            referrer: document.referrer || "",
            cookie: safe(function () { return document.cookie || ""; }, ""),
            readyState: document.readyState || "",
            visibilityState: document.visibilityState || "",
            userAgent: navigator.userAgent || "",
            videos: videos,
            metas: metas,
            domIndex: collectDomIndex(80),
            audioCount: audioCount,
            frameCount: window.frames ? window.frames.length : 0,
            html: html,
            htmlLength: htmlLength,
            // 2026-12-05：`html` 从 `<html>` 开头截 256K，脚本多的页面（抖音）根本到不了
            // `<body>`；单独再记一份 body 标记，才能看到渲染后的播放器/标题结构。
            bodyHtml: bodyHtml,
            bodyHtmlLength: bodyHtmlLength,
            scripts: scripts,
            iframes: iframes,
            globals: globals,
            storage: storage,
            performance: { resources: resources }
        };
    }

    function probeLimits() {
        return {
            maxVideos: logic.MAX_VIDEOS,
            maxMetaTags: logic.MAX_META_TAGS,
            maxStorageItems: logic.MAX_STORAGE_ITEMS,
            maxStorageValue: logic.MAX_STORAGE_VALUE_CHARS,
            maxHtmlChars: logic.MAX_HTML_CHARS,
            maxScripts: logic.MAX_SCRIPT_URLS,
            maxIframes: logic.MAX_IFRAME_URLS,
            maxResources: logic.MAX_RESOURCE_ENTRIES,
            maxGlobals: logic.MAX_GLOBALS
        };
    }

    /** 优先主世界注入；极老内核不支持 world 时退回隔离世界（只是少了 globals）。 */
    async function injectProbe(tabId) {
        const target = { tabId: tabId, frameIds: [0] };
        const args = [probeLimits()];
        try {
            return await chrome.scripting.executeScript({
                target: target,
                args: args,
                func: liudiDebugPageProbe,
                world: "MAIN"
            });
        } catch (_error) {
            return await chrome.scripting.executeScript({
                target: target,
                args: args,
                func: liudiDebugPageProbe
            });
        }
    }

    function clearAutoCapture(tabId) {
        const state = autoCaptureByTab.get(tabId);
        if (state && state.timer) clearTimeout(state.timer);
        autoCaptureByTab.delete(tabId);
    }

    function clearTabState(tabId) {
        networkByTab.delete(tabId);
        pendingByTab.delete(tabId);
        autoCaptureByTab.delete(tabId);
        lastResultByTab.delete(tabId);
    }

    /**
     * 采集某个标签页，返回给 popup 的摘要（计数、落盘文件名与完整 pageUrl——
     * 后者本来就是用户正在看的地址；摘要不含 Cookie/请求头值）。
     * `options.trigger` 用于区分手动/自动，只影响返回值与日志，不改变内容。
     */
    async function capture(tabId, options) {
        const settings = options || {};
        const trigger = String(settings.trigger || "manual");
        const normalized = Number(tabId);
        if (!Number.isInteger(normalized) || normalized < 0) {
            return { ok: false, trigger: trigger, reason: "invalid_tab" };
        }
        if (!(await ensureEnabled())) {
            return { ok: false, trigger: trigger, reason: "disabled" };
        }

        const startedAt = Date.now();
        let tab = null;
        try {
            tab = await chrome.tabs.get(normalized);
        } catch (_error) {
            return { ok: false, trigger: trigger, reason: "tab_unavailable" };
        }
        const tabUrl = tab && typeof tab.url === "string" ? tab.url : "";
        if (!isHttpUrl(tabUrl)) {
            return { ok: false, trigger: trigger, reason: "unsupported_page" };
        }

        let probe = null;
        try {
            const injection = await injectProbe(normalized);
            probe = injection && injection[0] ? injection[0].result : null;
        } catch (error) {
            return {
                ok: false,
                trigger: trigger,
                reason: "probe_failed",
                message: String((error && error.message) || error || "")
            };
        }
        if (!probe || typeof probe !== "object") {
            return { ok: false, trigger: trigger, reason: "probe_empty" };
        }

        // 适配器匹配 + pageData 结构：复用后台既有通道，不自己 eval 页面脚本。
        let adapter = null;
        let declaration = null;
        let pageData = { ok: false, reason: "not_declared" };
        try {
            const adapters = await loadSiteAdapters();
            const host = siteHostOf(probe.url || tabUrl || "");
            adapter = EagleBridgeCandidateLogic.matchAdapter(adapters, host);
            if (adapter) {
                declaration = EagleBridgeCandidateLogic.pageDataDeclaration(adapter);
                // hooks 不在 `pageDataDeclaration` 的整形结果里（它只描述页面内联通道）；
                // 采集时补上 URL 匹配串，才能判断"声明是否装上/是否该有候选"。
                const hooks = EagleBridgeCandidateLogic.pageDataHooks?.(adapter.pageData) || [];
                if (hooks.length) {
                    const patterns = hooks.map(hook => hook && hook.urlPattern).filter(Boolean);
                    declaration = declaration || {};
                    declaration.hooks = patterns;
                    declaration.hookCount = hooks.length;
                }
                if (declaration && declaration.usable) {
                    pageData = await collectDeclaredPageData(normalized, 0, {
                        globals: declaration.globals,
                        scriptMarkers: declaration.scriptMarkers
                    });
                }
            }
        } catch (_error) {
            pageData = { ok: false, reason: "adapter_unavailable" };
        }

        const ring = networkByTab.get(normalized);
        const candidates = cacheData && Array.isArray(cacheData[normalized]) ? cacheData[normalized] : [];
        const snapshot = logic.buildSnapshot({
            pageUrl: probe.url || tabUrl,
            title: probe.title || (tab && tab.title) || "",
            referrer: probe.referrer || "",
            cookie: probe.cookie || "",
            readyState: probe.readyState,
            visibilityState: probe.visibilityState,
            userAgent: probe.userAgent || "",
            audioCount: probe.audioCount,
            frameCount: probe.frameCount,
            html: probe.html || "",
            htmlLength: probe.htmlLength || 0,
            bodyHtml: probe.bodyHtml || "",
            bodyHtmlLength: probe.bodyHtmlLength || 0,
            scripts: probe.scripts || [],
            iframes: probe.iframes || [],
            globals: probe.globals || [],
            domIndex: probe.domIndex || [],
            storage: probe.storage || {},
            performance: probe.performance || {},
            videos: probe.videos || [],
            metas: probe.metas || [],
            adapter: adapter,
            declaration: declaration,
            pageData: pageData,
            network: ring ? ring.entries : [],
            candidates: candidates,
            extensionVersion: chrome.runtime.getManifest().version,
            tabId: normalized
        });
        const trimmed = logic.trimSnapshot(snapshot, logic.MAX_SNAPSHOT_BYTES);

        try {
            const response = await eagleBridgeApi(logic.API_PATH, {
                method: "POST",
                body: trimmed.json
            });
            const summary = {
                ok: true,
                trigger: trigger,
                bytes: trimmed.bytes,
                truncated: trimmed.truncated === true,
                videos: snapshot.videos.length,
                candidates: snapshot.candidates.total,
                network: snapshot.network.length,
                adapter: snapshot.adapter ? snapshot.adapter.id : "",
                file: response && typeof response.file === "string" ? response.file : "",
                pageUrl: snapshot.page.url,
                capturedAt: snapshot.capturedAt,
                durationMs: Date.now() - startedAt
            };
            lastResultByTab.set(normalized, summary);
            return summary;
        } catch (error) {
            const failure = {
                ok: false,
                trigger: trigger,
                reason: String((error && error.code) || "desktop_unavailable"),
                message: String((error && error.message) || error || ""),
                durationMs: Date.now() - startedAt
            };
            lastResultByTab.set(normalized, failure);
            return failure;
        }
    }

    function scheduleAutoCapture(tabId, url) {
        const existing = autoCaptureByTab.get(tabId);
        if (existing && existing.url === url) {
            if (existing.attempts >= AUTO_CAPTURE_MAX_ATTEMPTS) return;
        } else {
            clearAutoCapture(tabId);
        }
        const state = existing && existing.url === url ? existing : { url: url, attempts: 0, timer: null };
        autoCaptureByTab.set(tabId, state);
        if (state.timer) clearTimeout(state.timer);
        const delay = state.attempts === 0 ? AUTO_CAPTURE_DELAY_MS : AUTO_CAPTURE_RETRY_MS;
        state.timer = setTimeout(() => {
            state.timer = null;
            if (!enabled) {
                autoCaptureByTab.delete(tabId);
                return;
            }
            state.attempts += 1;
            capture(tabId, { trigger: "auto" }).then(result => {
                const hasPlayableVideo = Boolean(result && result.ok === true && result.videos > 0);
                if (!hasPlayableVideo && enabled && state.attempts < AUTO_CAPTURE_MAX_ATTEMPTS) {
                    scheduleAutoCapture(tabId, url);
                }
            }).catch(() => undefined);
        }, delay);
    }

    // ------------------------------------------------------------------ 监听器

    try {
        chrome.storage.onChanged.addListener((changes, areaName) => {
            if (areaName !== "local" || !changes || !changes[storageKey()]) return;
            applyStorageValue(changes[storageKey()].newValue);
        });
    } catch (_error) { /* 极老内核无 storage.onChanged 时静默降级 */ }

    try {
        chrome.webRequest.onBeforeRequest.addListener(
            onBeforeRequest,
            { urls: ["<all_urls>"] },
            ["requestBody"]
        );
        chrome.webRequest.onBeforeSendHeaders.addListener(
            onBeforeSendHeaders,
            { urls: ["<all_urls>"] },
            ["requestHeaders", "extraHeaders"]
        );
        chrome.webRequest.onHeadersReceived.addListener(
            onHeadersReceived,
            { urls: ["<all_urls>"] },
            ["responseHeaders", "extraHeaders"]
        );
        chrome.webRequest.onBeforeRedirect.addListener(
            onBeforeRedirect,
            { urls: ["<all_urls>"] },
            ["responseHeaders", "extraHeaders"]
        );
        chrome.webRequest.onCompleted.addListener(
            details => finishRequest(details, ""),
            { urls: ["<all_urls>"] }
        );
        chrome.webRequest.onErrorOccurred.addListener(
            details => finishRequest(details, String((details && details.error) || "network_error")),
            { urls: ["<all_urls>"] }
        );
    } catch (_error) {
        // 没有 webRequest 权限时调试模式退化为"只有页面快照"，不阻断其它功能。
    }

    chrome.webNavigation.onBeforeNavigate.addListener(details => {
        if (!details || details.frameId !== 0) return;
        networkByTab.delete(details.tabId);
        pendingByTab.delete(details.tabId);
        clearAutoCapture(details.tabId);
        lastResultByTab.delete(details.tabId);
    });

    chrome.tabs.onUpdated.addListener((tabId, changeInfo, tab) => {
        if (!enabledReady) refreshEnabled();
        if (!enabled) return;
        if (!changeInfo || changeInfo.status !== "complete") return;
        const url = tab && typeof tab.url === "string" ? tab.url : "";
        if (!isHttpUrl(url)) return;
        scheduleAutoCapture(tabId, url);
    });

    chrome.tabs.onRemoved.addListener(tabId => {
        clearTabState(tabId);
    });

    refreshEnabled();

    globalThis.LiudiDebugCaptureRuntime = {
        capture: capture,
        refreshEnabled: refreshEnabled,
        isEnabled: () => enabled,
        isReady: () => enabledReady,
        storageKey: storageKey,
        apiPath: logic.API_PATH,
        lastResult: tabId => lastResultByTab.get(Number(tabId)) || null
    };
})();
