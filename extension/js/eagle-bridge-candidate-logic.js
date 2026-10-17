(function (root, factory) {
    const api = factory();
    if (typeof module === "object" && module.exports) module.exports = api;
    root.EagleBridgeCandidateLogic = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
    "use strict";

    const SITE_ICON = /(?:^|[\/_\-.])(favicon|apple-touch-icon|site-icon|site-logo)(?:[\/_\-.]|$)/i;
    const FRAME_DATA_URL = /^data:image\/(?:jpeg|png|webp);base64,[a-z0-9+/=]+$/i;
    const MAX_FRAME_DATA_URL_LENGTH = 300000;

    function safeThumbnailUrl(value) {
        try {
            const url = new URL(String(value || ""));
            return ["http:", "https:"].includes(url.protocol) && url.href.length <= 4096 ? url.href : "";
        } catch (_error) {
            return "";
        }
    }

    function safeFrameDataUrl(value) {
        const frame = String(value || "");
        return frame.length >= 32
            && frame.length <= MAX_FRAME_DATA_URL_LENGTH
            && FRAME_DATA_URL.test(frame)
            ? frame : "";
    }

    function canonicalMediaSource(value) {
        try {
            const url = new URL(String(value || ""), "https://invalid.local/");
            if (!["http:", "https:", "blob:"].includes(url.protocol)) return "";
            return url.protocol === "blob:"
                ? `blob:${url.pathname.split("/").slice(0, 2).join("/")}`
                : `${url.origin}${url.pathname}`;
        } catch (_error) {
            return "";
        }
    }

    function fnv1a(value) {
        let hash = 0x811c9dc5;
        for (const char of String(value || "")) {
            hash ^= char.charCodeAt(0);
            hash = Math.imul(hash, 0x01000193) >>> 0;
        }
        return hash.toString(36);
    }

    function stableVisualKey(source, ordinal = 0, duration = 0) {
        const canonical = canonicalMediaSource(source);
        const durationSecond = Number.isFinite(Number(duration)) ? Math.round(Number(duration)) : 0;
        return `player-${fnv1a(`${canonical}|${Number(ordinal) || 0}|${durationSecond}`)}`;
    }

    function resolveVisualMatch(players, mediaUrl) {
        const target = canonicalMediaSource(mediaUrl);
        if (!target) return { kind: "none", selected: null, matches: [] };
        const matches = (Array.isArray(players) ? players : []).filter(player =>
            (Array.isArray(player?.sources) ? player.sources : [])
                .some(source => canonicalMediaSource(source) === target)
        );
        return {
            kind: matches.length ? "exact" : "none",
            selected: matches[0] || null,
            matches
        };
    }

    function qualityHeight(value) {
        const match = String(value || "").match(/(?:^|\D)(\d{2,5})\s*p(?:\D|$)/i);
        return match ? Number(match[1]) || 0 : 0;
    }

    function sortedQualities(values) {
        const unique = new Map();
        for (const value of Array.isArray(values) ? values : []) {
            const height = qualityHeight(value);
            if (height >= 100 && height <= 10000) unique.set(height, `${height}p`);
        }
        return [...unique.entries()].sort((left, right) => right[0] - left[0]).map(([, label]) => label);
    }

    function reconstructByteRangeUrl(value) {
        let url;
        try { url = new URL(String(value || "")); } catch (_error) { return null; }
        const parameters = new Map([...url.searchParams].map(([name, parameter]) => [name.toLowerCase(), { name, parameter }]));
        const startEntry = parameters.get("bytestart");
        const endEntry = parameters.get("byteend");
        if (!startEntry || !endEntry || !/^\d+$/.test(startEntry.parameter) || !/^\d+$/.test(endEntry.parameter)) return null;
        const start = Number(startEntry.parameter);
        const end = Number(endEntry.parameter);
        if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 0 || end < start) return null;
        url.searchParams.delete(startEntry.name);
        url.searchParams.delete(endEntry.name);
        return { url: url.href, start, end, span: end - start + 1 };
    }

    function decodeBase64Text(value) {
        const source = String(value || "").replace(/-/g, "+").replace(/_/g, "/");
        if (!source || source.length > 8192) return "";
        try { return atob(source + "=".repeat((4 - source.length % 4) % 4)); } catch (_error) { return ""; }
    }

    /**
     * 站点专用的 CDN 元数据解析（按站点 CDN 域名分流并拼装站点专有分组键）
     * 与站点播放器选择**已移除**（07 §2：扩展源码里禁止出现站点名判断）。
     * 它们归 `adapters/<site>/extension.js`，阶段 3 落地。
     *
     * 保留下来的 `decodeBase64Text` 与 `reconstructByteRangeUrl` 是站点无关的
     * 通用工具：后者识别 `bytestart` / `byteend` 这对传输偏移参数，供固定字节
     * 分片判定使用。
     */

    /**
     * 内容页 URL 推导（站点无关）。
     *
     * 旧版先判断抖音域名并把 `modal_id` 规范成 `/video/<id>`；域名分支已移除。
     * 留下的通用规则：同源、http(s)、路径命中媒体/讨论/故事形态，或路径配一个
     * 已知的内容 ID 查询参数。
     */
    function chooseContentPageUrl(currentValue, linkValues) {
        let current;
        try { current = new URL(String(currentValue || "")); } catch (_error) { return ""; }
        if (!["http:", "https:"].includes(current.protocol)) return "";
        const safeContentQuery = url => {
            const rules = [
                ["v", /^\/watch\/?$/i],
                ["video_id", /^\/(?:watch|video|videos)\/?$/i],
                ["story_fbid", /^\/(?:watch|video|videos|[^/]+)\/?$/i]
            ];
            for (const [name, pathRule] of rules) {
                const value = url.searchParams.get(name) || "";
                if (pathRule.test(url.pathname) && /^[a-z0-9_-]{5,80}$/i.test(value)) return [name, value];
            }
            return null;
        };
        const canonical = value => {
            try {
                const url = new URL(String(value || ""), current.href);
                if (url.origin !== current.origin || !["http:", "https:"].includes(url.protocol)) return null;
                const contentQuery = safeContentQuery(url);
                url.search = "";
                url.hash = "";
                url.pathname = url.pathname.replace(/\/+$/, "") || "/";
                if (contentQuery) url.searchParams.set(contentQuery[0], contentQuery[1]);
                return url;
            } catch (_error) { return null; }
        };
        const mediaPath = /\/(?:p|reel|reels|video|videos|clip|clips|status|post|posts|pin)\/[a-z0-9_-]+$/i;
        const discussionPath = /\/comments\/[a-z0-9_-]+(?:\/[a-z0-9_-]+)?$/i;
        const storyPath = /\/stories\/[a-z0-9_.-]+\/[a-z0-9_-]+$/i;
        const compoundVideoPath = /\/(?:video|clip)[-_][a-z0-9_-]+$/i;
        const isContentUrl = url => mediaPath.test(url.pathname)
            || discussionPath.test(url.pathname)
            || storyPath.test(url.pathname)
            || compoundVideoPath.test(url.pathname)
            || Boolean(safeContentQuery(url));
        const currentCanonical = canonical(current.href);
        if (currentCanonical && isContentUrl(currentCanonical)) return currentCanonical.href;
        const candidates = [...new Set((Array.isArray(linkValues) ? linkValues : [])
            .map(canonical)
            .filter(url => url && isContentUrl(url))
            .map(url => url.href))];
        candidates.sort((left, right) => new URL(left).pathname.length - new URL(right).pathname.length || left.localeCompare(right));
        return candidates[0] || "";
    }

    function chooseNearbyContentPageUrl(currentValue, linkGroups) {
        const currentPage = chooseContentPageUrl(currentValue, []);
        for (const links of Array.isArray(linkGroups) ? linkGroups : []) {
            for (const value of Array.isArray(links) ? links : []) {
                const linkedPage = chooseContentPageUrl(value, []);
                if (linkedPage && linkedPage !== currentPage) return linkedPage;
            }
        }
        return currentPage;
    }

    function chooseStructuredVideoPageUrl(currentValue, signals = {}) {
        let current;
        try { current = new URL(String(currentValue || "")); } catch (_error) { return ""; }
        if (!["http:", "https:"].includes(current.protocol)) return "";
        const ogType = String(signals.ogType || "").trim().toLowerCase();
        const twitterCard = String(signals.twitterCard || "").trim().toLowerCase();
        const validMediaUrl = value => {
            try { return ["http:", "https:"].includes(new URL(String(value || ""), current.href).protocol); }
            catch (_error) { return false; }
        };
        const declaresVideo = /^video(?:[.:]|$)/i.test(ogType)
            || twitterCard === "player"
            || validMediaUrl(signals.playerUrl)
            || validMediaUrl(signals.videoUrl);
        if (!declaresVideo) return "";

        let page;
        try { page = new URL(String(signals.canonicalUrl || current.href), current.href); }
        catch (_error) { page = new URL(current.href); }
        if (page.origin !== current.origin || !["http:", "https:"].includes(page.protocol)) {
            page = new URL(current.href);
        }
        page.hash = "";
        page.search = "";
        page.pathname = page.pathname.replace(/\/+$/, "") || "/";
        if (page.pathname === "/") return "";
        return page.href;
    }

    function selectContentTitle(signals = {}) {
        const fallback = String(signals.fallback || "").replace(/\s+/g, " ").trim().slice(0, 220);
        const noisyExact = /^(?:显示更多|展开|收起|播放|暂停|重播|静音|取消静音|全屏|退出全屏|more|show more|play|pause|replay|mute|unmute|fullscreen)$/i;
        const metric = /^(?:\d{1,2}:\d{2}(?:\s*\/\s*\d{1,2}:\d{2})?|\d+(?:[.,]\d+)?(?:万|亿|[kmb])?|[·•…]+)$/i;
        const relativeTime = /^\d+\s*(?:秒|分钟|小时|天|周|个月|月|年|seconds?|minutes?|hours?|days?|weeks?|months?|years?)(?:前)?$/i;
        const normalize = value => String(value || "")
            .replace(/\s+/g, " ")
            .replace(/\s*(?:显示更多|展开|show more)\s*$/i, "")
            .trim()
            .slice(0, 220);
        // 播放器自己的控件说明（「点击按住可拖动视频」这类）不是标题：它们出现在
        // `img[alt]` / `aria-label` 上，且会盖过真正的标题（真机首测，phase3-report §8.6）。
        // 只拦"以控件用语开头且很短"的文本，不做任何站点判断。
        const placeholderLabel = /^(?:点击按住|按住.{0,3}拖动|拖动.{0,3}(?:视频|播放)|点击.{0,3}(?:播放|查看|拖动|按住)|双击.{0,3}(?:播放|全屏)|播放(?:视频)?$|视频(?:加载中|封面)|click to play|play video|video player|loading)/i;
        const meaningful = (value, base) => {
            if (!value || value.length < 2 || noisyExact.test(value) || metric.test(value) || relativeTime.test(value)) return false;
            if (/^@[a-z0-9_.-]{2,80}$/i.test(value)) return false;
            if (base < 6_000 && value.length <= 24 && placeholderLabel.test(value)) return false;
            return /[\p{L}\p{N}]/u.test(value);
        };
        // `metadataTitle`（og:title / 结构化数据里的标题）优先于页面上的可见文本：
        // 它由页面作者直接声明，最不容易落到播放器占位文本上。
        const collections = [
            [signals.metadataTitle, 6_000],
            [signals.captions, 4_000],
            [signals.headings, 3_000],
            [signals.lines, 2_000],
            [signals.imageAlts, 1_000]
        ];
        let selected = "";
        let selectedScore = -1;
        for (const [values, base] of collections) {
            for (const raw of Array.isArray(values) ? values : []) {
                const value = normalize(raw);
                if (!meaningful(value, base)) continue;
                const words = (value.match(/[\p{L}\p{N}]+/gu) || []).length;
                const score = base + Math.min(value.length, 160) * 8 + Math.min(words, 24) * 15;
                if (score > selectedScore) {
                    selected = value;
                    selectedScore = score;
                }
            }
        }
        return selected || fallback || "网页视频";
    }

    function createBoundedScheduler(callback, delayMs = 250, timers = globalThis) {
        let timerId = null;
        const delay = Math.max(0, Number(delayMs) || 0);
        return function schedule() {
            if (timerId !== null) return false;
            timerId = timers.setTimeout(() => {
                timerId = null;
                callback();
            }, delay);
            return true;
        };
    }

    function createKeyedBoundedScheduler(callback, delayMs = 250, timers = globalThis) {
        const timerIds = new Map();
        const delay = Math.max(0, Number(delayMs) || 0);
        return function schedule(key) {
            if (timerIds.has(key)) return false;
            const timerId = timers.setTimeout(() => {
                timerIds.delete(key);
                callback(key);
            }, delay);
            timerIds.set(key, timerId);
            return true;
        };
    }

    function createLocationChangeTracker(initialUrl, callback) {
        let currentUrl = String(initialUrl || "");
        return function updateLocation(nextUrl, context) {
            const normalizedUrl = String(nextUrl || "");
            if (!normalizedUrl || normalizedUrl === currentUrl) return false;
            const previousUrl = currentUrl;
            currentUrl = normalizedUrl;
            callback?.(normalizedUrl, previousUrl, context);
            return true;
        };
    }

    function shouldClearCapturedCandidates(source, autoClearMode) {
        const normalizedSource = String(source || "").toLowerCase();
        const mode = Number(autoClearMode) || 0;
        return (normalizedSource === "committed" && mode === 1)
            || (normalizedSource === "loading" && mode === 2);
    }

    async function ensureContentDiscovery(chromeApi, tab) {
        const tabId = Number(tab?.id);
        const tabUrl = String(tab?.url || "");
        if (!Number.isInteger(tabId) || tabId < 0 || !/^https?:\/\//i.test(tabUrl)) {
            return { ready: false, injected: false, reason: "unsupported_tab" };
        }
        const scan = async () => {
            try {
                const response = await chromeApi.tabs.sendMessage(tabId, { Message: "discoverPageResolvers" });
                return Boolean(response?.ok);
            } catch (_error) {
                return false;
            }
        };
        if (await scan()) return { ready: true, injected: false };
        if (!chromeApi?.scripting?.executeScript) {
            return { ready: false, injected: false, reason: "scripting_unavailable" };
        }
        try {
            await chromeApi.scripting.executeScript({
                target: { tabId, allFrames: false },
                files: ["js/eagle-bridge-candidate-logic.js", "js/content-script.js"]
            });
        } catch (_error) {
            return { ready: false, injected: false, reason: "injection_failed" };
        }
        return { ready: await scan(), injected: true };
    }

    function parseManifestQualities(source, kind = "") {
        const text = String(source || "");
        if (!text || text.length > 2_000_000) return [];
        const manifestKind = String(kind || "").toLowerCase();
        const heights = [];
        if (manifestKind.includes("mpd") || /<MPD(?:\s|>)/i.test(text)) {
            for (const match of text.matchAll(/\bheight\s*=\s*["'](\d{2,5})["']/gi)) {
                heights.push(`${match[1]}p`);
            }
        } else {
            for (const match of text.matchAll(/\bRESOLUTION\s*=\s*(\d{2,5})\s*[x×]\s*(\d{2,5})/gi)) {
                heights.push(`${match[2]}p`);
            }
        }
        return sortedQualities(heights);
    }

    /**
     * 站点播放器配置解析（Vimeo `window.playerConfig`）**已移除**（07 §2）。
     * 该逻辑按站点脚本标记与站点 CDN 结构解析播放器清单，归
     * `adapters/vimeo/extension.js`，阶段 3 落地。
     */

    function selectThumbnail(sources = {}) {
        // `declared`（adapter.json 里 `metadata.cover` 声明的封面，[14 §5.5]）优先级最高：
        // 它是站点自己写的封面，比从 DOM 里猜出来的图可靠。
        for (const kind of ["declared", "exact", "playing", "visible", "nearby", "metadata"]) {
            const values = Array.isArray(sources[kind]) ? sources[kind] : [];
            for (const value of values) {
                const url = safeThumbnailUrl(value);
                if (!url) continue;
                if (kind === "metadata" && SITE_ICON.test(new URL(url).pathname)) continue;
                return url;
            }
        }
        return "";
    }

    function waitForSnapshot(isReady, readSnapshot, timeoutMs = 2000, pollMs = 20) {
        return new Promise(resolve => {
            const started = Date.now();
            const check = () => {
                if (isReady() || Date.now() - started >= timeoutMs) {
                    resolve(readSnapshot());
                    return;
                }
                setTimeout(check, pollMs);
            };
            check();
        });
    }

    function boundedMediaSnapshot(data, perTabLimit = 400, totalLimit = 1000) {
        const perTab = Math.max(1, Math.floor(Number(perTabLimit)) || 400);
        const total = Math.max(1, Math.floor(Number(totalLimit)) || 1000);
        const rows = [];
        let sequence = 0;
        for (const [tabId, items] of Object.entries(data && typeof data === "object" ? data : {})) {
            if (!Array.isArray(items)) continue;
            for (const item of items.slice(-perTab)) {
                if (!item || typeof item !== "object") continue;
                rows.push({
                    tabId,
                    item,
                    capturedAt: Number(item.getTime || item.capturedAt || item.timestamp || 0),
                    sequence: sequence++
                });
            }
        }
        const selected = new Set([...rows]
            .sort((left, right) => left.capturedAt - right.capturedAt || left.sequence - right.sequence)
            .slice(-total));
        const snapshot = {};
        for (const row of rows) {
            if (!selected.has(row)) continue;
            (snapshot[row.tabId] ??= []).push(row.item);
        }
        return snapshot;
    }

    // ——— 站点适配器（[14] 的 L1 声明式引擎）———
    // 本段是**通用代码**：不含任何站点名。它把 adapters/<id>/adapter.json 里声明的
    // 匹配范围、ID 来源、页面地址规范化、标题模板、主播放器选择与源约束，
    // 变成扩展侧可以执行的行为（契约 A-101、A-102、T-ADP-01）。

    const ADAPTER_TITLE_LIMIT = 220;
    const ADAPTER_ID_FALLBACK_SELECTION = "all";
    const ADAPTER_PRIMARY_CURRENT = "current-player";
    const ADAPTER_PRIMARY_FIRST = "first";
    const ADAPTER_PRIMARY_ALL = "all";

    function normalizeAdapterHost(value) {
        let host = String(value || "").trim().toLowerCase();
        if (host.startsWith("[")) {
            const bracket = host.indexOf("]");
            return bracket > 0 ? host.slice(1, bracket) : "";
        }
        const colon = host.lastIndexOf(":");
        if (colon > 0 && /^\d+$/.test(host.slice(colon + 1))) host = host.slice(0, colon);
        return host.replace(/\.+$/, "");
    }

    function matchAdapterHostPattern(pattern, host) {
        const rule = String(pattern || "").trim().toLowerCase();
        if (!rule || !host) return { exact: false, ok: false };
        if (rule.startsWith("*.")) {
            const suffix = rule.slice(2);
            // `*.example.com` 只覆盖子域，不含裸域（[14 §5.3] 的匹配语义）
            return { exact: false, ok: Boolean(suffix) && host.endsWith(`.${suffix}`) };
        }
        return { exact: true, ok: rule === host };
    }

    function matchAdapter(adapters, host) {
        const target = normalizeAdapterHost(host);
        if (!target) return null;
        let chosen = null;
        let chosenExact = false;
        let chosenPriority = -Infinity;
        let fallback = null;
        for (const adapter of Array.isArray(adapters) ? adapters : []) {
            if (!adapter || typeof adapter !== "object") continue;
            if (adapter.id === "generic") {
                fallback = fallback || adapter;
                continue;
            }
            const match = adapter.match && typeof adapter.match === "object" ? adapter.match : {};
            const priority = Number(match.priority) || 0;
            let matched = false;
            let exact = false;
            for (const pattern of Array.isArray(match.hosts) ? match.hosts : []) {
                const result = matchAdapterHostPattern(pattern, target);
                if (!result.ok) continue;
                matched = true;
                exact = exact || result.exact;
            }
            if (!matched) continue;
            // 优先级降序；同优先级下精确域名优先于通配；同级同等精确度保留先遇到的
            if (priority > chosenPriority || (priority === chosenPriority && exact && !chosenExact)) {
                chosen = adapter;
                chosenExact = exact;
                chosenPriority = priority;
            }
        }
        return chosen || fallback;
    }

    function expandAdapterId(expression, groups) {
        const source = Array.isArray(groups) ? groups : [];
        let failed = false;
        const rendered = String(expression === undefined || expression === null ? "" : expression)
            .replace(/\$([0-9])/g, (_all, digit) => {
                const value = source[Number(digit)];
                if (value === undefined || value === null) {
                    failed = true;
                    return "";
                }
                return String(value);
            });
        if (failed) return "";
        return rendered;
    }

    function adapterRulesOf(adapter) {
        const identity = adapter && adapter.identity;
        return identity && Array.isArray(identity.urlRules) ? identity.urlRules : [];
    }

    /**
     * 裸流分轨：按适配器声明的 `capture.unboundStreamRoles` 匹配媒体地址的
     * pathname，首个命中生效；未命中返回空串（[14 §5.6]）。
     *
     * 为什么需要它：裸流请求没有页面元数据可依，原实现只按响应 MIME 推断
     * video/audio；但部分 CDN 会把音频轨也回成 `video/mp4`（B 站 PCDN 实测），
     * 结果把音频当视频提交、产物 `output_no_video`。规则正则来自适配器声明，
     * 桌面端加载时已用同一方言编译过；这里仍 try/catch，坏规则只是不命中。
     */
    function unboundStreamRoleOf(adapter, mediaUrl) {
        const capture = adapter && adapter.capture;
        const rules = capture && Array.isArray(capture.unboundStreamRoles) ? capture.unboundStreamRoles : [];
        if (!rules.length) return "";
        let parsed = null;
        try {
            parsed = new URL(String(mediaUrl || ""));
        } catch (_error) {
            return "";
        }
        for (const rule of rules) {
            if (!rule || typeof rule !== "object") continue;
            const match = String(rule.match || "").trim();
            const role = String(rule.role || "").trim();
            if (!match || (role !== "video" && role !== "audio")) continue;
            let hit = false;
            try {
                hit = new RegExp(match).test(parsed.pathname);
            } catch (_error) {
                hit = false;
            }
            if (hit) return role;
        }
        return "";
    }

    function adapterIdFromUrl(rules, value) {
        let parsed = null;
        try {
            parsed = new URL(String(value || ""));
        } catch (_error) {
            return "";
        }
        for (const rule of rules) {
            if (!rule || typeof rule !== "object") continue;
            if (rule.path) {
                let matched = null;
                try {
                    matched = parsed.pathname.match(new RegExp(rule.path));
                } catch (_error) {
                    matched = null;
                }
                if (matched) return expandAdapterId(rule.id, matched);
                continue;
            }
            if (!rule.query) continue;
            const raw = parsed.searchParams.get(String(rule.query));
            if (raw === null) continue;
            if (rule.pattern) {
                let allowed = false;
                try {
                    allowed = new RegExp(rule.pattern).test(raw);
                } catch (_error) {
                    allowed = false;
                }
                if (!allowed) continue;
            }
            return expandAdapterId(rule.id, [raw]);
        }
        return "";
    }

    function adapterIdFromText(rules, value) {
        const text = String(value === undefined || value === null ? "" : value);
        if (!text) return "";
        for (const rule of rules) {
            if (!rule || typeof rule !== "object" || !rule.pattern) continue;
            let matched = null;
            try {
                matched = text.match(new RegExp(rule.pattern));
            } catch (_error) {
                matched = null;
            }
            if (matched) return expandAdapterId(rule.id, matched);
        }
        return "";
    }

    function videoIdFromAdapterSignals(adapter, input = {}) {
        const rules = adapterRulesOf(adapter);
        if (!rules.length) return "";
        const pageUrl = String(input.pageUrl || "");
        // 信号优先于地址栏：抖音这类信息流的地址会随滚动变化，正在播的那个才是目标
        // （[14 §10] 的「既不能靠当前地址、也不能靠第一个 video」）。
        for (const signal of Array.isArray(input.signals) ? input.signals : []) {
            const text = String(signal === undefined || signal === null ? "" : signal).trim();
            if (!text) continue;
            const fromUrl = /^https?:/i.test(text) ? adapterIdFromUrl(rules, text) : "";
            if (fromUrl) return fromUrl;
            // `pattern` 形态的规则（含"整串就是 ID"与"从类名等文本里抽 ID"两种用法）
            const fromText = adapterIdFromText(rules, text);
            if (fromText) return fromText;
        }
        if (!pageUrl) return "";
        const fromPage = adapterIdFromUrl(rules, pageUrl);
        if (fromPage) return fromPage;
        return adapterIdFromText(rules, pageUrl);
    }

    function adapterRequiresId(adapter) {
        return Boolean(adapter && adapter.identity && adapter.identity.requireId === true);
    }

    function canonicalPageUrlFromAdapter(adapter, videoId, fallbackUrl) {
        const canonical = String((adapter && adapter.identity && adapter.identity.canonical) || "");
        const id = String(videoId || "").trim();
        if (canonical && id) return canonical.replace(/\{id\}/g, id);
        return String(fallbackUrl || "");
    }

    function cleanAdapterText(value) {
        return String(value === undefined || value === null ? "" : value)
            .replace(/\s+/g, " ")
            .replace(/展开\s*$/u, "")
            .trim();
    }

    function cleanAdapterTitle(value) {
        return String(value === undefined || value === null ? "" : value)
            .replace(/\s+/g, " ")
            .replace(/^[\s\-·|]+/u, "")
            .replace(/[\s\-·|]+$/u, "");
    }

    function adapterCandidateTitle(adapter, input = {}) {
        const title = (adapter && adapter.title) || {};
        const values = {
            nickname: cleanAdapterText(input.nickname),
            description: cleanAdapterText(input.description),
            id: String(input.videoId || "").trim()
        };
        const template = String(title.template || "");
        if (template) {
            const rendered = cleanAdapterTitle(template.replace(/\{(nickname|description|id)\}/g,
                (_all, key) => values[key] || ""));
            if (rendered) return rendered.slice(0, ADAPTER_TITLE_LIMIT);
        }
        const fallback = cleanAdapterTitle(String(title.fallback || "").replace(/\{id\}/g, values.id));
        return fallback.slice(0, ADAPTER_TITLE_LIMIT);
    }

    function adapterPrimarySelection(adapter) {
        const capture = (adapter && adapter.capture) || {};
        const value = String(capture.primarySelection || "");
        return [ADAPTER_PRIMARY_CURRENT, ADAPTER_PRIMARY_FIRST, ADAPTER_PRIMARY_ALL].includes(value)
            ? value : ADAPTER_ID_FALLBACK_SELECTION;
    }

    function adapterVisibleArea(video) {
        const rect = (video && video.rect) || {};
        const width = Number(rect.width) || 0;
        const height = Number(rect.height) || 0;
        if (!(width > 0) || !(height > 0)) return 0;
        const viewport = (video && video.viewport) || {};
        const viewportWidth = Number(viewport.width) || 0;
        const viewportHeight = Number(viewport.height) || 0;
        if (!(viewportWidth > 0) || !(viewportHeight > 0)) return width * height;
        const left = Math.max(0, Number(rect.left) || 0);
        const top = Math.max(0, Number(rect.top) || 0);
        const right = Math.min(viewportWidth, left + width);
        const bottom = Math.min(viewportHeight, top + height);
        return Math.max(0, right - left) * Math.max(0, bottom - top);
    }

    function primaryVideoScore(video) {
        if (!video || typeof video !== "object") return -1;
        const readyState = Number(video.readyState) || 0;
        const duration = Number(video.duration) || 0;
        const area = adapterVisibleArea(video);
        if (readyState < 2 || !(duration > 0) || !(area > 0)) return -1;
        const width = Number((video.rect || {}).width) || 0;
        const height = Number((video.rect || {}).height) || 0;
        const playing = video.paused === false && video.ended !== true;
        const progressed = Number(video.currentTime) > 0.05;
        return (playing ? 4e12 : 0)
            + (progressed ? 2e12 : 0)
            + area * 1000
            + Math.min(width * height, 1e9)
            + Math.min(duration, 86400);
    }

    function adapterVideoIndex(video, position) {
        const declared = Number(video && video.index);
        return Number.isInteger(declared) && declared >= 0 ? declared : position;
    }

    function selectPrimaryVideoIndex(adapter, videos) {
        const items = Array.isArray(videos) ? videos : [];
        const selection = adapterPrimarySelection(adapter);
        if (selection === ADAPTER_PRIMARY_ALL) return -1;
        let bestPosition = -1;
        let bestScore = -1;
        for (let position = 0; position < items.length; position += 1) {
            const score = primaryVideoScore(items[position]);
            if (score < 0) continue;
            if (selection === ADAPTER_PRIMARY_FIRST) return adapterVideoIndex(items[position], position);
            if (score > bestScore) {
                bestScore = score;
                bestPosition = position;
            }
        }
        return bestPosition < 0 ? -1 : adapterVideoIndex(items[bestPosition], bestPosition);
    }

    function adapterAllowsCapture(adapter, input = {}) {
        const capture = (adapter && adapter.capture) || {};
        const hasBlob = input.hasBlobSource === true;
        const hasDirect = input.hasDirectSource === true;
        if (capture.requireBlobSource === true) return hasBlob;
        if (hasBlob) return true;
        return capture.allowDirectStream === true && hasDirect;
    }

    // ——— 声明式元数据与页面数据（[14 §5.5]，契约 A-120 ~ A-122）———
    // 这一段只做**取值与整形**，不含站点名：选择器求值在 content-script 里（要 DOM），
    // 页面全局与内联脚本求值由 background 注入 MAIN world 完成（A-121 只读取值）；
    // 站点差异全部来自 adapters/<id>/adapter.json。

    const METADATA_VALUE_LIMIT = 300;
    const DECLARED_URL_LIMIT = 4096;
    const PAGE_PATH_DEPTH_LIMIT = 12;
    const PAGE_PATH_VALUE_LIMIT = 64;
    const PAGE_DATA_STREAM_LIMIT = 40;
    const DECLARED_ATTRIBUTES = ["text", "content", "src", "href", "data-src"];
    const DECODED_ASSET_KEYS = ["xpv_asset_id", "video_id", "asset_id", "media_id"];

    /** `metadata.<key>` 声明（`nickname` / `description` / `cover`）。取不到或写法不合法即返回 null（A-122）。 */
    function adapterMetadataField(adapter, key) {
        const metadata = adapter && adapter.metadata;
        const field = metadata && typeof metadata === "object" ? metadata[key] : null;
        if (!field || typeof field !== "object") return null;
        const selectors = (Array.isArray(field.selectors) ? field.selectors : [])
            .map(value => String(value === undefined || value === null ? "" : value).trim())
            .filter(value => value && value.length <= 200);
        if (!selectors.length) return null;
        const attribute = String(field.attribute || "text").trim().toLowerCase();
        return {
            selectors,
            attribute: DECLARED_ATTRIBUTES.includes(attribute) ? attribute : "text"
        };
    }

    /** 按声明顺序取**第一个非空**值（由调用方按 `selectors` 顺序收集原始值）。 */
    function pickDeclaredValue(values, limit = METADATA_VALUE_LIMIT) {
        for (const raw of Array.isArray(values) ? values : []) {
            const value = cleanAdapterText(raw);
            if (value) return value.slice(0, limit);
        }
        return "";
    }

    /**
     * 路径方言（两端共用，[14 §5.5]）：`a.b` 取属性、`a[]` 遍历数组/对象的值、
     * `a[0]` 取下标、`*` 遍历当前值的对象属性。不合法即返回 null。
     */
    function parsePagePath(expression) {
        const source = String(expression === undefined || expression === null ? "" : expression).trim();
        if (!source || source.length > 200) return null;
        const segments = [];
        for (const part of source.split(".")) {
            if (part === "*") {
                segments.push({ key: "", mode: "wildcard", index: -1 });
            } else {
                const match = part.match(/^([A-Za-z_$][A-Za-z0-9_$]*)(?:\[(\d*)\])?$/);
                if (!match) return null;
                const bracket = match[2];
                segments.push({
                    key: match[1],
                    mode: bracket === undefined ? "value" : (bracket === "" ? "each" : "index"),
                    index: bracket === undefined || bracket === "" ? -1 : Number(bracket)
                });
            }
            if (segments.length > PAGE_PATH_DEPTH_LIMIT) return null;
        }
        return segments;
    }

    /**
     * 按**一条**路径取值，返回所有命中值（顺序稳定，上限 `PAGE_PATH_VALUE_LIMIT`）。
     * `expression` 允许是路径字符串，或 `parsePagePath` 的编译结果。
     */
    function resolvePagePath(root, expression) {
        const segments = Array.isArray(expression) ? expression : parsePagePath(expression);
        if (!segments || !segments.length) return [];
        let current = [root];
        for (const segment of segments) {
            const next = [];
            for (const value of current) {
                if (value === undefined || value === null) continue;
                if (segment.mode === "wildcard") {
                    if (Array.isArray(value)) next.push(...value);
                    else if (typeof value === "object") next.push(...Object.values(value));
                    continue;
                }
                if (typeof value !== "object") continue;
                const child = value[segment.key];
                if (child === undefined || child === null) continue;
                if (segment.mode === "each") {
                    if (Array.isArray(child)) next.push(...child);
                    else if (typeof child === "object") next.push(...Object.values(child));
                    else next.push(child);
                    continue;
                }
                if (segment.mode === "index") {
                    if (Array.isArray(child) && child[segment.index] !== undefined) next.push(child[segment.index]);
                    continue;
                }
                next.push(child);
            }
            current = next.slice(0, PAGE_PATH_VALUE_LIMIT);
            if (!current.length) return [];
        }
        return current.slice(0, PAGE_PATH_VALUE_LIMIT);
    }

    /** 多条路径按声明顺序取值并拼接（`pageData` 的 `*Paths` 都是字符串数组）。 */
    function pagePathValues(root, expressions) {
        const list = Array.isArray(expressions) ? expressions : [expressions];
        const values = [];
        for (const expression of list) {
            if (!expression || typeof expression !== "string") continue;
            values.push(...resolvePagePath(root, expression));
            if (values.length >= PAGE_PATH_VALUE_LIMIT) break;
        }
        return values.slice(0, PAGE_PATH_VALUE_LIMIT);
    }

    /** 路径的第一个字符串/数值结果（标题、封面、分组键用）。 */
    function pagePathFirst(root, expression, limit = METADATA_VALUE_LIMIT) {
        for (const value of pagePathValues(root, expression)) {
            if (typeof value !== "string" && typeof value !== "number") continue;
            const text = cleanAdapterText(value);
            if (text) return text.slice(0, limit);
        }
        return "";
    }

    /** 任一路径取到"非空/非零/真"的值即视为命中（DRM 标记用）。 */
    function pagePathFlag(root, expressions) {
        for (const value of pagePathValues(root, expressions)) {
            if (value === true) return true;
            if (typeof value === "string" && value.trim()) return true;
            if (typeof value === "number" && value !== 0) return true;
            if (Array.isArray(value) && value.length) return true;
        }
        return false;
    }

    /** `pageData` 声明整形 + 合法性过滤；`usable` 为假表示这段声明写了也没用（A-122 降级）。 */
    function pageDataDeclaration(adapter) {
        const pageData = adapter && adapter.pageData;
        if (!pageData || typeof pageData !== "object") return null;
        const strings = value => (Array.isArray(value) ? value : [])
            .map(item => String(item === undefined || item === null ? "" : item).trim())
            .filter(item => item && item.length <= 200);
        const paths = value => (Array.isArray(value) ? value : [])
            .map(item => String(item === undefined || item === null ? "" : item).trim())
            .filter(item => item && parsePagePath(item));
        const streams = (Array.isArray(pageData.streams) ? pageData.streams : [])
            .map(item => {
                if (!item || typeof item !== "object") return null;
                const role = String(item.role || "").trim().toLowerCase();
                if (role !== "video" && role !== "audio") return null;
                const path = String(item.path || "").trim();
                if (!path || !parsePagePath(path)) return null;
                const urlPaths = (Array.isArray(item.urlPaths) ? item.urlPaths : [])
                    .map(value => String(value === undefined || value === null ? "" : value).trim())
                    .filter(value => value && parsePagePath(value));
                if (!urlPaths.length) return null;
                const idPath = String(item.idPath || "").trim();
                const qualityMap = {};
                const declaredQuality = item.qualityMap && typeof item.qualityMap === "object" ? item.qualityMap : {};
                for (const [key, value] of Object.entries(declaredQuality)) {
                    const label = cleanAdapterText(value);
                    if (key && label) qualityMap[String(key)] = label.slice(0, 60);
                }
                const ext = String(item.ext || "").trim().toLowerCase();
                return {
                    role,
                    path,
                    urlPaths,
                    // `idPath` 取的是**标量**：带 `[]` / `[N]` 只会取到整个数组或某个
                    // 元素，与 `qualityMap` 的键对不上。桌面端加载器对同样的写法直接
                    // 报错（internal/adapter 的 validatePathExpression(..., false)），
                    // 扩展侧取不到画质就静默降级（A-122）——两端口径必须一致。
                    idPath: idPath && !idPath.includes("[") && parsePagePath(idPath) ? idPath : "",
                    qualityMap,
                    ext: /^[a-z0-9]{1,8}$/.test(ext) ? ext : ""
                };
            })
            .filter(Boolean);
        const globals = strings(pageData.globals);
        const scriptMarkers = strings(pageData.scriptMarkers);
        return {
            globals,
            scriptMarkers,
            titlePaths: paths(pageData.titlePaths),
            coverPaths: paths(pageData.coverPaths),
            groupKeyPaths: paths(pageData.groupKeyPaths),
            drmPaths: paths(pageData.drmPaths),
            streams,
            usable: (globals.length > 0 || scriptMarkers.length > 0) && streams.length > 0
        };
    }

    /** 页面 JSON 里的地址：只接受 http(s)，按页面地址绝对化（A-120 说明：仍走桌面端校验）。 */
    function declaredMediaUrl(value, pageUrl) {
        const raw = String(value === undefined || value === null ? "" : value).trim();
        if (!raw || raw.length > DECLARED_URL_LIMIT) return "";
        let url = null;
        try {
            url = new URL(raw, /^https?:/i.test(String(pageUrl || "")) ? String(pageUrl) : "https://invalid.local/");
        } catch (_error) {
            return "";
        }
        return ["http:", "https:"].includes(url.protocol) ? url.href : "";
    }

    function mediaExtensionFromUrl(value) {
        try {
            const match = new URL(String(value || "")).pathname.match(/\.([A-Za-z0-9]{1,8})$/);
            return match ? match[1].toLowerCase() : "";
        } catch (_error) {
            return "";
        }
    }

    /**
     * 把 `pageData` 声明 + 页面 JSON 变成候选（与 `addMedia` 同形状的入参）。
     * `role` 必填，因此这些候选**不是**传输分片（[14 §5.5]：`m4s` 不再被当技术资源隐藏）。
     */
    function pageDataStreamCandidates(declaration, pageData, context = {}) {
        const resolved = declaration && Array.isArray(declaration.streams) && !declaration.pageData
            ? declaration
            : pageDataDeclaration(declaration);
        if (!resolved || !resolved.usable) return [];
        const source = pageData && typeof pageData === "object" ? pageData : null;
        if (!source) return [];
        const pageUrl = String(context.pageUrl || "");
        const groupKey = pagePathFirst(source, resolved.groupKeyPaths, 120)
            || String(context.groupKey || "")
            || String(context.videoId || "");
        const title = pagePathFirst(source, resolved.titlePaths);
        const cover = declaredMediaUrl(pagePathFirst(source, resolved.coverPaths, DECLARED_URL_LIMIT), pageUrl);
        const drm = pagePathFlag(source, resolved.drmPaths) || context.drm === true;
        const candidates = [];
        const seen = new Set();
        for (const stream of resolved.streams) {
            for (const [position, element] of resolvePagePath(source, stream.path).entries()) {
                if (!element || typeof element !== "object") continue;
                // `idPath` 是**相对每个流元素**的路径（`id` / `quality` 之类），
                // 取不到时再退回页面根（少数站点把画质放在外层）。
                const id = stream.idPath
                    ? (pagePathFirst(element, stream.idPath, 60) || pagePathFirst(source, stream.idPath, 60))
                    : "";
                const label = (id && stream.qualityMap[id]) || "";
                let url = "";
                for (const urlPath of stream.urlPaths) {
                    url = declaredMediaUrl(pagePathFirst(element, urlPath, DECLARED_URL_LIMIT), pageUrl);
                    if (url) break;
                }
                if (!url) continue;
                const canonical = canonicalMediaSource(url);
                if (!canonical || seen.has(canonical)) continue;
                seen.add(canonical);
                candidates.push({
                    role: stream.role,
                    url,
                    extraExt: stream.ext || mediaExtensionFromUrl(url),
                    label: label || (stream.role === "audio" ? "音频" : ""),
                    streamId: [groupKey, stream.role, id || String(position + 1)].filter(Boolean).join(":"),
                    groupKey,
                    title,
                    thumbnailUrl: cover,
                    drm
                });
                if (candidates.length >= PAGE_DATA_STREAM_LIMIT) return candidates;
            }
        }
        return candidates;
    }

    /** 解码 CDN 地址里携带的 base64 元数据（站点无关：只认 `efg` 这个通用参数名）。 */
    function decodeAssetMetadata(value) {
        const text = decodeBase64Text(value);
        if (!text || text.length > 8192) return null;
        let parsed = null;
        try {
            parsed = JSON.parse(text);
        } catch (_error) {
            return null;
        }
        return parsed && typeof parsed === "object" ? parsed : null;
    }

    /** 从媒体地址的查询参数里取"资产身份"（分组键 / 音视频角色 / 画质标签）与字节区间。 */
    function assetIdentityFromQuery(value) {
        let url = null;
        try {
            url = new URL(String(value || ""));
        } catch (_error) {
            return null;
        }
        const ranged = reconstructByteRangeUrl(url.href);
        const asset = decodeAssetMetadata(url.searchParams.get("efg"));
        if (!asset && !ranged) return null;
        let groupKey = "";
        for (const key of DECODED_ASSET_KEYS) {
            const candidate = cleanAdapterText(asset && asset[key]);
            if (candidate) {
                groupKey = candidate.slice(0, 120);
                break;
            }
        }
        const tag = cleanAdapterText(asset && asset.vencode_tag).toLowerCase();
        return {
            groupKey,
            role: asset && asset.is_audio === true || /audio/.test(tag) ? "audio" : "video",
            quality: tag.slice(0, 40),
            ranged: Boolean(ranged),
            start: ranged ? ranged.start : 0,
            end: ranged ? ranged.end : 0
        };
    }

    /**
     * `pageData.scriptMarkers` 命中的内联脚本，采集结果要放进哪个键。
     *
     * 标记写的是"页面上那句赋值"，例如 `window.__playinfo__=` / `__playinfo__ =`；
     * 采集回来的对象得能被声明里的点路径寻址，所以统一归一成**最后一个标识符**
     * （`window.` / `globalThis.` 之类前缀与 `=` 及其后内容都丢掉）。这样同一个
     * 声明路径既能寻址 `globals` 取到的值，也能寻址标记取到的值——两者同名时
     * `globals` 优先（取到就用，标记只补空缺）。
     */
    function pageDataMarkerKey(marker) {
        const text = String(marker === undefined || marker === null ? "" : marker);
        const head = text.split("=")[0];
        const match = head.match(/([A-Za-z_$][A-Za-z0-9_$]*)[\s.]*$/);
        if (match) return match[1];
        const loose = head.match(/[A-Za-z_$][A-Za-z0-9_$]*/g);
        return loose && loose.length ? loose[loose.length - 1] : "";
    }

    /** 媒体请求地址归一化：去掉 `bytestart` / `byteend` 这类传输区间参数，并带回资产身份。 */
    function normalizeMediaRequestUrl(value) {
        const ranged = reconstructByteRangeUrl(value);
        const identity = assetIdentityFromQuery(value);
        return {
            url: ranged ? ranged.url : String(value || ""),
            ranged: Boolean(ranged),
            identity
        };
    }

    return {
        safeThumbnailUrl,
        safeFrameDataUrl,
        stableVisualKey,
        resolveVisualMatch,
        reconstructByteRangeUrl,
        chooseContentPageUrl,
        chooseNearbyContentPageUrl,
        chooseStructuredVideoPageUrl,
        selectContentTitle,
        createBoundedScheduler,
        createKeyedBoundedScheduler,
        createLocationChangeTracker,
        shouldClearCapturedCandidates,
        ensureContentDiscovery,
        parseManifestQualities,
        selectThumbnail,
        waitForSnapshot,
        boundedMediaSnapshot,
        normalizeAdapterHost,
        matchAdapter,
        unboundStreamRoleOf,
        videoIdFromAdapterSignals,
        adapterRequiresId,
        canonicalPageUrlFromAdapter,
        adapterCandidateTitle,
        adapterPrimarySelection,
        primaryVideoScore,
        selectPrimaryVideoIndex,
        adapterAllowsCapture,
        adapterMetadataField,
        pickDeclaredValue,
        parsePagePath,
        resolvePagePath,
        pagePathValues,
        pagePathFirst,
        pagePathFlag,
        pageDataDeclaration,
        declaredMediaUrl,
        mediaExtensionFromUrl,
        pageDataStreamCandidates,
        decodeAssetMetadata,
        assetIdentityFromQuery,
        normalizeMediaRequestUrl,
        pageDataMarkerKey
    };
});
