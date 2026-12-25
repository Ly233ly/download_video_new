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

    /**
     * 从容器文本里取作者 handle（2026-12-05）。
     *
     * 抖音精选这类弹层播放器把「@作者 · 日期 + 文案」直接渲染成文本，没有
     * `data-e2e`/`itemprop` 可挂；`metadata` 声明的选择器全落空，标题只能退回页面标题。
     * 这里只认"行首 @handle"这一通用社交格式，取不到就返回空，绝不猜站点。
     */
    function selectAuthorHandle(text) {
        const source = String(text || "");
        const match = source.match(/(?:^|\n)\s*@([^\s·@|/]{1,40})(?=\s|$|·)/);
        if (!match) return "";
        const handle = String(match[1] || "").trim();
        if (handle.length < 2) return "";
        // 排除明显不是作者的 @：纯数字（点赞数）、`@抖音小助手` 这类官方提示不拦，
        // 交给模板与长度兜底。
        if (/^\d+$/.test(handle)) return "";
        return handle.slice(0, 60);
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
        // `img[alt]` / `aria-label` 上，且会盖过真正的标题（真机首测，记录见 git 历史中的 phase3-report.md §8.6）。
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
            const role = String(rule.role || "").trim().toLowerCase();
            // 与 `normalizePageDataStream` 同一套判据：声明的 role 允许 video / audio / subtitle。
            if (!match || (role !== "video" && role !== "audio" && role !== "subtitle")) continue;
            let hit = false;
            try {
                hit = new RegExp(match).test(parsed.pathname);
            } catch (_error) {
                hit = false;
            }
            if (!hit) continue;
            // 字幕只按声明的 role + 地址扩展名判定（裸流没有 MIME 可依）：地址后缀不是字幕
            // 扩展名时不得判成字幕，否则一条宽泛的规则会把普通视频/音频流误标成字幕。
            const extension = role === "subtitle" ? mediaExtensionFromUrl(mediaUrl) : "";
            if (role === "subtitle" && !SUBTITLE_EXTENSIONS.includes(extension) && extension !== "ttml") continue;
            return role;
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

    /**
     * 适配器声明 `capture.catalog: true` 时，本页是**信息流列表**：
     * 每张卡（`capture.catalogContainer`）里的播放器都是独立内容，要全部上报，
     * 不能只取 current-player（抖音精选滚动/切换视频"只抓到一个"就是这条）。
     */
    function adapterCatalog(adapter) {
        const capture = (adapter && adapter.capture) || {};
        return capture.catalog === true;
    }

    /** 信息流卡片容器（配合 `capture.catalog`）；没声明就是不限容器。 */
    function adapterCatalogContainer(adapter) {
        const capture = (adapter && adapter.capture) || {};
        const raw = capture.catalogContainer;
        if (typeof raw !== "string") return "";
        const selector = raw.trim();
        // 选择器被截断会变成另一个（错的）选择器；超长直接当作没声明。
        return selector.length > 200 ? "" : selector;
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
    // 单条 hook 一次调用最多产出的候选数。**不是**整次调用的上限：一个适配器可能声明
    // 多条 hook（feed 顶层、轮播、clips…），旧的"单条上限即整体上限"会让第一条 hook
    // 吃满 40 条后整个调用返回，后面的轮播 hook 永远执行不到（真机采集已印证）。
    const PAGE_DATA_STREAM_LIMIT = 40;
    // 整次 `pageDataHookCandidates` 调用的候选总上限：5 条 hook × 40 条足够覆盖
    // feed + 轮播 + clips，同时挡住异常声明把候选数组撑爆。**只有**到这条上限才
    // 结束整次调用；单条 hook 到 `PAGE_DATA_STREAM_LIMIT` 时只跳过该 hook。
    const PAGE_DATA_HOOK_TOTAL_LIMIT = 200;
    const DECLARED_ATTRIBUTES = ["text", "content", "src", "href", "data-src"];
    const DECODED_ASSET_KEYS = ["xpv_asset_id", "video_id", "asset_id", "media_id"];

    // ——— 页面 API 二次请求通道（`pageData.request`，[14 §5.5] 的扩展）———
    // 有些站点的媒体地址不在页面数据里，要**再调一次页面自己的只读接口**才拿得到
    // （例：Next.js 页面数据里只有 vid/appKey，签名直链要调站点 API 换）。通道仍然
    // 完全声明驱动：接口地址、参数来源、响应路径全部来自 adapter.json；扩展源码
    // 不含任何站点名判断（07 §2 / A-105）。
    const PAGE_API_URL_LIMIT = 2048;
    const PAGE_API_PARAM_LIMIT = 16;
    const PAGE_API_HEADER_LIMIT = 16;
    const PAGE_API_HEADER_VALUE_LIMIT = 1000;
    const PAGE_API_TEMPLATE_VALUE_LIMIT = 300;
    const PAGE_API_SIZE_LIMIT = 1e12;
    // 模板里可直接用的内建变量（页面地址本身 / 适配器身份规则解析出的视频 id，
    // 都不需要从页面数据取）。`videoId` 让"接口地址就是播放器页"的站点不必先有内联数据。
    const PAGE_API_BUILTIN_VALUES = ["pageUrl", "pageOrigin", "pageHost", "videoId"];
    // 媒体下载请求头只允许这几个（与 background `getRequestHeaders` 的白名单一致）。
    const PAGE_API_MEDIA_HEADER_NAMES = ["referer", "origin", "user-agent", "authorization", "cookie"];
    // 浏览器受限 / 传输层自带头，声明了也不转发。
    const PAGE_API_FORBIDDEN_HEADERS = ["host", "content-length", "connection", "transfer-encoding", "upgrade"];
    const PAGE_API_PLACEHOLDER = /\{([A-Za-z_$][A-Za-z0-9_$]*)\}/g;
    // HTML 模式（`pageData.request.html`）：响应是整页 HTML，内联 JSON 靠
    // `request.scriptMarkers` 抽取。条数/单条长度上限与桌面端声明校验（A-119）一致，
    // 单次抽样长度给足 2M 字符（播放器页 HTML 通常几百 KB）。
    const PAGE_API_MARKER_COUNT_LIMIT = 8;
    const PAGE_API_MARKER_LIMIT = 120;
    const PAGE_API_HTML_SAMPLE_LIMIT = 2000000;

    // ——— 页面 hook 通道（`pageData.hooks`，[14 §5.5] 的扩展）———
    // 有些站点的媒体直链只出现在页面自己发出的签名接口响应里（扩展无法复现签名，
    // 纯 HTTP 请求被 403）。`js/page-hook.js` 在 MAIN world 拦截页面 XHR/fetch 的
    // JSON 响应并 postMessage 给内容脚本；拦截哪些地址、怎么从响应里取值全部来自
    // adapter.json 的 hooks 声明（07 §2 / A-105）。
    const PAGE_DATA_HOOK_LIMIT = 8;
    const PAGE_DATA_HOOK_PATTERN_LIMIT = 300;
    const PAGE_DATA_HOOK_URL_LIMIT = 4096;
    // 页面 hook 的标题模板（`hooks[].titleTemplate`，[14 §5.5] 2026-12-05 增补）：
    // 模板总长 ≤200 字符（与桌面端 validatePageDataHooks 同口径），单个占位值截断
    // 60 字符（文案可能很长），渲染后标题截断 120 字符；按 `·` 分段、空段丢弃。
    const PAGE_DATA_HOOK_TITLE_TEMPLATE_LIMIT = 200;
    const PAGE_DATA_HOOK_TITLE_VALUE_LIMIT = 60;
    const PAGE_DATA_HOOK_TITLE_LIMIT = 120;

    // ——— `streams[].dashPath`（MPD 字符串里的视频/音频双轨）———
    // 部分站点不在页面数据里给直链，只给一段 DASH MPD **字符串**（每个 Representation
    // 一个完整 fMP4 的 BaseURL）。这里只做字符串扫描，不引入 XML 依赖；标签/属性
    // 写法容错（属性乱序、单双引号、自闭合、`&amp;` 实体）。
    const DASH_MANIFEST_LIMIT = 262144;
    const DASH_TAG_SOURCE = "<\\s*(\\/?)\\s*([A-Za-z][A-Za-z0-9._:-]*)((?:\"[^\"]*\"|'[^']*'|[^>\"'])*?)(\\/?)\\s*>";

    function declaredPath(value) {
        const text = String(value === undefined || value === null ? "" : value).trim();
        return text && parsePagePath(text) ? text : "";
    }

    /** XML 文本/属性值反转义（`&amp;` → `&`）；只做一遍，避免二次解码。 */
    function decodeXmlText(value) {
        const text = String(value === undefined || value === null ? "" : value);
        if (!text || text.indexOf("&") < 0) return text;
        return text.replace(/&(#x?[0-9A-Fa-f]+|lt|gt|amp|quot|apos);/g, (all, entity) => {
            const named = { lt: "<", gt: ">", amp: "&", quot: "\"", apos: "'" };
            if (Object.prototype.hasOwnProperty.call(named, entity)) return named[entity];
            const code = entity.charAt(1) === "x" || entity.charAt(1) === "X"
                ? parseInt(entity.slice(2), 16)
                : parseInt(entity.slice(1), 10);
            return Number.isFinite(code) && code > 0 && code <= 0x10ffff ? String.fromCodePoint(code) : all;
        });
    }

    /** 扫描一个标签里的属性（属性名统一小写）；不合法/重复属性按第一个为准。 */
    function parseXmlAttributes(source) {
        const result = {};
        const pattern = /([A-Za-z_:][A-Za-z0-9_.:-]*)\s*=\s*("([^"]*)"|'([^']*)')/g;
        const text = String(source || "");
        let match = pattern.exec(text);
        while (match) {
            const name = match[1].toLowerCase();
            if (!Object.prototype.hasOwnProperty.call(result, name)) {
                result[name] = decodeXmlText(match[3] !== undefined ? match[3] : match[4]);
            }
            match = pattern.exec(text);
        }
        return result;
    }

    /**
     * 从一段 DASH MPD 字符串里取全部 Representation（只保留带 BaseURL 的）：
     * `{ role, url, label, height, bandwidth }`。`role` 由 mimeType 或所属
     * AdaptationSet 的 contentType 判定；BaseURL 按 `pageUrl` 绝对化（实测都是绝对
     * 地址，但相对地址按页面地址解析）。同一 Representation 里多个 BaseURL 只取第一个。
     */
    function pageDataDashRepresentations(manifest, pageUrl) {
        const xml = typeof manifest === "string" ? manifest : "";
        if (!xml || xml.length > DASH_MANIFEST_LIMIT || xml.indexOf("<Representation") < 0) return [];
        const pattern = new RegExp(DASH_TAG_SOURCE, "g");
        const representations = [];
        let adaptation = null;
        let current = null;
        let capturing = false;
        let cursor = 0;
        let match = pattern.exec(xml);
        while (match) {
            const between = xml.slice(cursor, match.index);
            if (capturing && current && !current.baseUrl) {
                const text = between.trim();
                if (text) current.baseUrl = decodeXmlText(text);
                capturing = false;
            }
            cursor = match.index + match[0].length;
            const closing = match[1] === "/";
            const name = match[2].toLowerCase();
            let attributeText = match[3] || "";
            let selfClosing = match[4] === "/";
            if (!selfClosing && /\/\s*$/.test(attributeText)) {
                selfClosing = true;
                attributeText = attributeText.replace(/\/\s*$/, "");
            }
            const attributes = closing ? {} : parseXmlAttributes(attributeText);
            if (name === "adaptationset") {
                adaptation = closing ? null : attributes;
                if (closing) current = null;
            } else if (name === "representation") {
                if (closing) {
                    appendDashRepresentation(representations, adaptation, current, pageUrl);
                    current = null;
                    capturing = false;
                } else if (selfClosing) {
                    appendDashRepresentation(representations, adaptation, { attributes, baseUrl: "" }, pageUrl);
                } else {
                    current = { attributes, baseUrl: "" };
                    capturing = false;
                }
            } else if (name === "baseurl") {
                if (closing) capturing = false;
                else if (current) capturing = true;
            }
            match = pattern.exec(xml);
        }
        return representations;
    }

    function appendDashRepresentation(list, adaptation, representation, pageUrl) {
        if (!representation) return;
        const attributes = representation.attributes || {};
        const inherited = adaptation || {};
        const mimeType = String(attributes.mimetype || inherited.mimetype || "").trim().toLowerCase();
        const contentType = String(inherited.contenttype || "").trim().toLowerCase();
        let role = "";
        if (mimeType.indexOf("video/") === 0) role = "video";
        else if (mimeType.indexOf("audio/") === 0) role = "audio";
        else if (contentType === "video") role = "video";
        else if (contentType === "audio") role = "audio";
        if (!role) return;
        const url = declaredMediaUrl(representation.baseUrl || "", pageUrl);
        if (!url) return;
        const height = Number(attributes.height);
        const bandwidth = Number(attributes.bandwidth);
        list.push({
            role,
            url,
            label: cleanAdapterText(attributes.fbqualitylabel || "").slice(0, 40),
            height: Number.isFinite(height) && height > 0 ? Math.round(height) : 0,
            bandwidth: Number.isFinite(bandwidth) && bandwidth > 0 ? Math.round(bandwidth) : 0
        });
    }

    // ——— 清单字幕轨（HLS `#EXT-X-MEDIA:TYPE=SUBTITLES` / DASH 字幕 AdaptationSet）———
    //
    // **独立函数**：不碰 `parseManifestQualities` 的返回值形状，也不改既有 `qualities` 语义；
    // 结果挂到清单候选的新字段 `subtitleTracks`。上限 20 条，地址必须是 http(s) 绝对地址
    // （相对地址按清单地址解析，解析不出就丢弃）。
    const SUBTITLE_TRACK_LIMIT = 20;
    /** 字幕扩展名白名单（`.srt` / `.vtt` / `.ass` / `.ssa`）。 */
    const SUBTITLE_EXTENSIONS = ["srt", "vtt", "ass", "ssa"];
    /** 字幕 MIME → 扩展名（地址上没有可识别后缀时兜底）。 */
    const SUBTITLE_MIME_EXTENSIONS = [
        ["text/vtt", "vtt"],
        ["text/srt", "srt"],
        ["application/x-subrip", "srt"],
        ["application/ttml", "ttml"],
        ["ttml", "ttml"]
    ];

    /**
     * 数据自带的 DRM 信号：`drm` / `pssh` / `keySystem` 任一为真值即视为加密（只认这三个字段）。
     *
     * 真值判据与 `pagePathFlag` 同一套：`true` / 非空（trim 后）字符串 / 非零数字 / 非空数组才算
     * 命中；**对象值（含空对象）不算命中**——`request.drm` 是对象、`request.drm.asset` 是恒存在的
     * 字符串这类结构会把非 DRM 内容判死，复杂结构一律交给声明的 `drmPaths` 表达。
     */
    function intrinsicDrmSignal(value) {
        if (!value || typeof value !== "object") return false;
        let keys;
        try {
            keys = Object.keys(value);
        } catch (_error) {
            return false;
        }
        for (const key of keys) {
            const name = String(key).toLowerCase();
            if (name !== "drm" && name !== "pssh" && name !== "keysystem") continue;
            const flag = value[key];
            if (flag === true) return true;
            if (typeof flag === "string" && flag.trim()) return true;
            if (typeof flag === "number" && flag !== 0) return true;
            if (Array.isArray(flag) && flag.length) return true;
        }
        return false;
    }

    /** 没有画质标签时的兜底标签（音频 / 字幕）；视频留空由展示层处理。 */
    function streamRoleFallbackLabel(role) {
        return role === "audio" ? "音频" : role === "subtitle" ? "字幕" : "";
    }

    /** 清单候选才带 `subtitleTracks`（新字段）：非清单候选的形状保持逐字不变。 */
    function attachSubtitleTracks(candidate, seed) {
        if (candidate && seed && Array.isArray(seed.subtitleTracks) && seed.subtitleTracks.length) {
            candidate.subtitleTracks = seed.subtitleTracks;
        }
    }

    /** 字幕地址：相对地址按清单地址解析；结果不是 http(s) 绝对地址就丢弃。 */
    function subtitleTrackUrl(value, baseUrl) {
        const raw = String(value === undefined || value === null ? "" : value).trim();
        if (!raw || raw.length > DECLARED_URL_LIMIT) return "";
        const base = /^https?:/i.test(String(baseUrl || "")) ? String(baseUrl) : "";
        if (!/^https?:/i.test(raw) && !base) return "";
        try {
            const url = new URL(raw, base || undefined);
            return ["http:", "https:"].includes(url.protocol) ? url.href : "";
        } catch (_error) {
            return "";
        }
    }

    /** 字幕轨扩展名：优先地址后缀（字幕扩展名白名单），其次按 MIME 兜底。 */
    function subtitleTrackExtension(url, mimeType) {
        const fromUrl = mediaExtensionFromUrl(url);
        if (SUBTITLE_EXTENSIONS.includes(fromUrl) || fromUrl === "ttml") return fromUrl;
        const mime = String(mimeType === undefined || mimeType === null ? "" : mimeType).trim().toLowerCase();
        for (const [token, extension] of SUBTITLE_MIME_EXTENSIONS) {
            if (mime.includes(token)) return extension;
        }
        return "";
    }

    /** 收一条字幕轨：地址合法且没重复才入列。 */
    function appendSubtitleTrack(list, seen, track) {
        if (!track || !track.url || seen.has(track.url)) return;
        seen.add(track.url);
        list.push(track);
    }

    /** HLS 属性列表（`KEY="value"` / `KEY=value`），键统一大写、只取第一个。 */
    function parseHlsAttributes(text) {
        const attributes = {};
        const pattern = /([A-Za-z0-9-]+)\s*=\s*("([^"]*)"|([^,]*))/g;
        const source = String(text || "");
        let match = pattern.exec(source);
        while (match) {
            const name = match[1].toUpperCase();
            if (!Object.prototype.hasOwnProperty.call(attributes, name)) {
                attributes[name] = match[3] !== undefined ? match[3] : String(match[4] || "").trim();
            }
            match = pattern.exec(source);
        }
        return attributes;
    }

    /** HLS 字幕 rendition：`#EXT-X-MEDIA:TYPE=SUBTITLES` 的 `URI` / `LANGUAGE` / `NAME`。 */
    function parseHlsSubtitleTracks(text, baseUrl) {
        const tracks = [];
        const seen = new Set();
        for (const line of String(text || "").split(/\r?\n/)) {
            const trimmed = line.trim();
            if (!/^#EXT-X-MEDIA:/i.test(trimmed)) continue;
            const attributes = parseHlsAttributes(trimmed.slice(trimmed.indexOf(":") + 1));
            if (String(attributes.TYPE || "").toUpperCase() !== "SUBTITLES") continue;
            const url = subtitleTrackUrl(attributes.URI, baseUrl);
            if (!url) continue;
            appendSubtitleTrack(tracks, seen, {
                url,
                label: cleanAdapterText(attributes.NAME || attributes.LANGUAGE || "").slice(0, 60),
                language: cleanAdapterText(attributes.LANGUAGE || "").slice(0, 20),
                ext: subtitleTrackExtension(url, "")
            });
            if (tracks.length >= SUBTITLE_TRACK_LIMIT) break;
        }
        return tracks;
    }

    /** DASH 字幕 AdaptationSet：contentType / mimeType 命中字幕类型，取 BaseURL / Representation 地址。 */
    function isSubtitleAdaptation(adaptation, representation) {
        const values = [
            adaptation && adaptation.mimetype,
            adaptation && adaptation.contenttype,
            representation && representation.mimetype,
            representation && representation.contenttype
        ];
        for (const raw of values) {
            const value = String(raw === undefined || raw === null ? "" : raw).trim().toLowerCase();
            if (!value) continue;
            if (value === "text" || value === "subtitle") return true;
            for (const [token] of SUBTITLE_MIME_EXTENSIONS) {
                if (value.includes(token)) return true;
            }
        }
        return false;
    }

    function appendDashSubtitleTrack(tracks, seen, adaptation, representation, rawUrl, baseUrl) {
        if (!isSubtitleAdaptation(adaptation, representation)) return false;
        const url = subtitleTrackUrl(rawUrl, baseUrl);
        if (!url) return false;
        const mime = (representation && representation.mimetype) || (adaptation && adaptation.mimetype) || "";
        appendSubtitleTrack(tracks, seen, {
            url,
            label: cleanAdapterText((representation && representation.label) || (adaptation && adaptation.label) || "").slice(0, 60),
            language: cleanAdapterText((representation && representation.lang) || (adaptation && adaptation.lang) || "").slice(0, 20),
            ext: subtitleTrackExtension(url, mime)
        });
        return true;
    }

    function parseDashSubtitleTracks(xml, baseUrl) {
        const tracks = [];
        const seen = new Set();
        const text = String(xml || "");
        if (!text || text.length > DASH_MANIFEST_LIMIT) return tracks;
        const pattern = new RegExp(DASH_TAG_SOURCE, "g");
        let adaptation = null;
        let adaptationBaseUrl = "";
        let adaptationEmitted = false;
        let representation = null;
        let representationBaseUrl = "";
        let capturing = "";
        let cursor = 0;
        let match = pattern.exec(text);
        while (match) {
            const between = text.slice(cursor, match.index);
            if (capturing && between.trim()) {
                const value = decodeXmlText(between.trim());
                if (capturing === "representation") representationBaseUrl = value;
                else adaptationBaseUrl = value;
                capturing = "";
            }
            cursor = match.index + match[0].length;
            const closing = match[1] === "/";
            const name = match[2].toLowerCase();
            let attributeText = match[3] || "";
            let selfClosing = match[4] === "/";
            if (!selfClosing && /\/\s*$/.test(attributeText)) {
                selfClosing = true;
                attributeText = attributeText.replace(/\/\s*$/, "");
            }
            const attributes = closing ? {} : parseXmlAttributes(attributeText);
            if (name === "adaptationset") {
                if (closing) {
                    // 整段 AdaptationSet 只给了 BaseURL（没有 Representation）时也出一条。
                    if (!adaptationEmitted && adaptationBaseUrl) {
                        appendDashSubtitleTrack(tracks, seen, adaptation, null, adaptationBaseUrl, baseUrl);
                    }
                    adaptation = null;
                    adaptationBaseUrl = "";
                    adaptationEmitted = false;
                } else {
                    adaptation = attributes;
                    adaptationBaseUrl = "";
                    adaptationEmitted = false;
                }
            } else if (name === "representation") {
                if (closing || selfClosing) {
                    const current = closing ? representation : attributes;
                    const parentBase = adaptationBaseUrl
                        ? (subtitleTrackUrl(adaptationBaseUrl, baseUrl) || baseUrl)
                        : baseUrl;
                    if (appendDashSubtitleTrack(tracks, seen, adaptation, current,
                        representationBaseUrl || adaptationBaseUrl, parentBase)) {
                        adaptationEmitted = true;
                    }
                    representation = null;
                    representationBaseUrl = "";
                } else {
                    representation = attributes;
                    representationBaseUrl = "";
                }
            } else if (name === "baseurl") {
                if (closing) capturing = "";
                else capturing = representation ? "representation" : (adaptation ? "adaptation" : "");
            }
            if (tracks.length >= SUBTITLE_TRACK_LIMIT) break;
            match = pattern.exec(text);
        }
        return tracks;
    }

    /**
     * 清单字幕 rendition：`[{ url, label, language, ext }]`，上限 `SUBTITLE_TRACK_LIMIT`。
     * `kind` 传 `mpd`（或文本本身是 MPD）按 DASH 解析，否则按 HLS 解析；地址必须是 http(s)
     * 绝对地址（相对地址按 `baseUrl` 解析）。
     */
    function parseManifestSubtitleTracks(source, kind = "", baseUrl = "") {
        const text = String(source || "");
        if (!text || text.length > 2_000_000) return [];
        const manifestKind = String(kind || "").toLowerCase();
        const tracks = manifestKind.includes("mpd") || /<MPD(?:\s|>)/i.test(text)
            ? parseDashSubtitleTracks(text, baseUrl)
            : parseHlsSubtitleTracks(text, baseUrl);
        return tracks.slice(0, SUBTITLE_TRACK_LIMIT);
    }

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

    /** 声明里的字符串数组：去空白、限长。 */
    function declaredStrings(value) {
        return (Array.isArray(value) ? value : [])
            .map(item => String(item === undefined || item === null ? "" : item).trim())
            .filter(item => item && item.length <= 200);
    }

    /** 声明里的路径数组：只保留能编译的合法路径。 */
    function declaredPaths(value) {
        return (Array.isArray(value) ? value : [])
            .map(item => String(item === undefined || item === null ? "" : item).trim())
            .filter(item => item && parsePagePath(item));
    }

    /**
     * 只取标量的路径（`idPath` / `sizePath`）：带 `[]` / `[N]` 的写法取到的是整个
     * 数组或某个元素，与标量语义对不上，直接判非法（A-119 与桌面端同口径）。
     */
    function declaredScalarPath(value) {
        const text = String(value === undefined || value === null ? "" : value).trim();
        return text && !text.includes("[") && parsePagePath(text) ? text : "";
    }

    /** `pageData.streams[]` / `request.streams[]` 的单条声明整形；非法返回 null。 */
    function normalizePageDataStream(item) {
        if (!item || typeof item !== "object") return null;
        const role = String(item.role || "").trim().toLowerCase();
        // `subtitle`：字幕流（`.srt` / `.vtt` / `.ass` / `.ssa`）与音视频流同形状，
        // 扩展名走声明的 `ext` 或地址后缀（`mediaExtensionFromUrl`）。
        if (role !== "video" && role !== "audio" && role !== "subtitle") return null;
        const path = declaredPath(item.path);
        // `dashPath` 指向 DASH MPD 字符串；`path` 与 `dashPath` 至少声明一个。
        const dashPath = declaredPath(item.dashPath);
        if (!path && !dashPath) return null;
        const urlPaths = path ? declaredPaths(item.urlPaths) : [];
        if (path && !urlPaths.length) return null;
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
            dashPath,
            urlPaths,
            idPath: declaredScalarPath(item.idPath),
            // 文件大小（字节）：仅用于候选展示与"大小未知"兜底，取值失败静默降级。
            sizePath: declaredScalarPath(item.sizePath),
            qualityMap,
            ext: /^[a-z0-9]{1,8}$/.test(ext) ? ext : ""
        };
    }

    /** `request.headers` / `request.mediaHeaders` 的头声明整形（名字小写、值限长、禁换行）。 */
    function normalizePageApiHeaders(value, allowedNames) {
        const result = {};
        if (!value || typeof value !== "object") return result;
        for (const [rawName, rawValue] of Object.entries(value)) {
            if (Object.keys(result).length >= PAGE_API_HEADER_LIMIT) break;
            const name = String(rawName || "").trim().toLowerCase();
            if (!/^[a-z][a-z0-9-]{0,63}$/.test(name)) continue;
            if (PAGE_API_FORBIDDEN_HEADERS.includes(name)) continue;
            if (allowedNames && !allowedNames.includes(name)) continue;
            const text = String(rawValue === undefined || rawValue === null ? "" : rawValue).trim();
            if (!text || text.length > PAGE_API_HEADER_VALUE_LIMIT || /[\r\n]/.test(text)) continue;
            result[name] = text;
        }
        return result;
    }

    /** 模板里的占位符名字（`{vid}` → `vid`）。 */
    function pageApiPlaceholders(template) {
        const names = [];
        const pattern = new RegExp(PAGE_API_PLACEHOLDER.source, "g");
        const text = String(template === undefined || template === null ? "" : template);
        let match = pattern.exec(text);
        while (match) {
            names.push(match[1]);
            match = pattern.exec(text);
        }
        return names;
    }

    /**
     * 渲染声明模板（`{name}` 占位）。
     *
     * 取值只来自内建页面变量（`pageUrl` / `pageOrigin` / `pageHost`）与声明 `params`
     * 从页面数据取到的标量；**任一占位取不到就整体失败**（返回空串，A-122 静默降级）。
     * `encode` 为真时对 `params` 的值做 URL 编码（内建变量本身已是合法 URL 片段）。
     */
    function renderPageApiTemplate(template, values, encode = false) {
        const text = String(template === undefined || template === null ? "" : template);
        if (!text || text.length > PAGE_API_URL_LIMIT) return "";
        let missing = false;
        const rendered = text.replace(new RegExp(PAGE_API_PLACEHOLDER.source, "g"), (_all, name) => {
            const raw = values[name];
            const value = typeof raw === "string" || typeof raw === "number" ? String(raw).trim() : "";
            if (!value || value.length > PAGE_API_TEMPLATE_VALUE_LIMIT || /[\r\n]/.test(value)) {
                missing = true;
                return "";
            }
            return encode && !PAGE_API_BUILTIN_VALUES.includes(name) ? encodeURIComponent(value) : value;
        });
        return missing ? "" : rendered;
    }

    /**
     * `pageData.request` 声明整形：接口地址模板、参数来源、请求头、媒体请求头、
     * 响应侧路径与流目录。整段不合法（缺地址/缺流目录/占位符无来源）返回 null。
     */
    function normalizePageDataRequest(value) {
        if (!value || typeof value !== "object") return null;
        const url = String(value.url || "").trim();
        if (!url || url.length > PAGE_API_URL_LIMIT || !/^https?:\/\//i.test(url)) return null;
        // HTML 模式：响应不是 JSON 文档，而是整页 HTML；声明 `scriptMarkers` 指定从
        // 哪些内联脚本里抽 JSON。字段名/上限与桌面端声明校验（A-119）保持一致。
        const html = value.html === true;
        const scriptMarkers = (Array.isArray(value.scriptMarkers) ? value.scriptMarkers : [])
            .map(marker => String(marker === undefined || marker === null ? "" : marker).trim())
            .filter(marker => marker && marker.length <= PAGE_API_MARKER_LIMIT)
            .slice(0, PAGE_API_MARKER_COUNT_LIMIT);
        // 凭据口径：只有明确声明 "include" 才带站点会话 Cookie（登录态页面），
        // 其它任何写法一律回落匿名（默认口径 == 旧行为）。
        const credentials = value.credentials === "include" ? "include" : "omit";
        const streams = (Array.isArray(value.streams) ? value.streams : [])
            .map(normalizePageDataStream)
            .filter(Boolean);
        if (!streams.length) return null;
        // 标题模板（可选，与 hooks[].titleTemplate 同口径）：响应是单条媒体时也能拼
        // 「作者 · 文案」；空串表示只用 titlePaths（旧声明行为不变）。
        const declaredTitleTemplate = typeof value.titleTemplate === "string"
            ? value.titleTemplate.trim().slice(0, PAGE_DATA_HOOK_TITLE_TEMPLATE_LIMIT)
            : "";
        const params = {};
        const declaredParams = value.params && typeof value.params === "object" ? value.params : {};
        for (const [rawName, rawPath] of Object.entries(declaredParams)) {
            if (Object.keys(params).length >= PAGE_API_PARAM_LIMIT) break;
            const name = String(rawName || "").trim();
            if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(name)) continue;
            const path = declaredScalarPath(rawPath);
            if (!path) continue;
            params[name] = path;
        }
        // URL 模板里的每个占位必须有来源（内建变量或 params）；否则这段声明没意义。
        const resolvable = pageApiPlaceholders(url)
            .every(name => PAGE_API_BUILTIN_VALUES.includes(name) || Object.prototype.hasOwnProperty.call(params, name));
        return {
            url,
            html,
            scriptMarkers,
            credentials,
            params,
            headers: normalizePageApiHeaders(value.headers),
            mediaHeaders: normalizePageApiHeaders(value.mediaHeaders, PAGE_API_MEDIA_HEADER_NAMES),
            titleTemplate: declaredTitleTemplate,
            titlePaths: declaredPaths(value.titlePaths),
            coverPaths: declaredPaths(value.coverPaths),
            groupKeyPaths: declaredPaths(value.groupKeyPaths),
            durationPaths: declaredPaths(value.durationPaths),
            // `drmPaths`（可选）：接口返回体上的 DRM 标记路径，与 pageData 通道同一语义。
            drmPaths: declaredPaths(value.drmPaths),
            streams,
            usable: resolvable && streams.length > 0
        };
    }

    /**
     * `pageData` 声明整形 + 合法性过滤；`usable` 为假表示这段声明写了也没用（A-122 降级）。
     *
     * 取数入口三选一：`globals`（页面全局量）、`scriptMarkers`（`window.X = {...}` 内联
     * 赋值）、`jsonScripts`（带 id 的 JSON `<script>`，如 Next.js 的 `__NEXT_DATA__`）。
     * 流目录二选一：顶层 `streams`（地址就在页面数据里），或 `request`
     * （再调页面自己的只读接口拿地址）。
     */
    function pageDataDeclaration(adapter) {
        const pageData = adapter && adapter.pageData;
        if (!pageData || typeof pageData !== "object") return null;
        const globals = declaredStrings(pageData.globals);
        const scriptMarkers = declaredStrings(pageData.scriptMarkers);
        const jsonScripts = declaredStrings(pageData.jsonScripts);
        const streams = (Array.isArray(pageData.streams) ? pageData.streams : [])
            .map(normalizePageDataStream)
            .filter(Boolean);
        const request = normalizePageDataRequest(pageData.request);
        const loaded = globals.length > 0 || scriptMarkers.length > 0 || jsonScripts.length > 0;
        return {
            globals,
            scriptMarkers,
            jsonScripts,
            // `itemsPath`（可选）：页面数据是一个"容器"而非单条媒体时（流式 feed），
            // 先取出元素数组，其余路径与流都相对每个元素解析。
            itemsPath: declaredPath(pageData.itemsPath),
            titlePaths: declaredPaths(pageData.titlePaths),
            coverPaths: declaredPaths(pageData.coverPaths),
            groupKeyPaths: declaredPaths(pageData.groupKeyPaths),
            durationPaths: declaredPaths(pageData.durationPaths),
            drmPaths: declaredPaths(pageData.drmPaths),
            streams,
            request,
            usable: loaded && (streams.length > 0 || Boolean(request && request.usable))
        };
    }

    /** 声明对象是否已整形（`pageDataDeclaration` 的返回值）；否则按原始适配器重新整形。 */
    function resolvePageDataDeclaration(declaration) {
        return declaration && Array.isArray(declaration.streams) && !declaration.pageData
            ? declaration
            : pageDataDeclaration(declaration);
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

    /** 声明路径取**原始字符串**（MPD 字符串可能有 5KB+，不走 `cleanAdapterText` 的空白折叠）。 */
    function rawPagePathFirst(root, expression, limit) {
        for (const value of resolvePagePath(root, expression)) {
            if (typeof value === "string" && value.trim()) return value.trim().slice(0, limit);
            if (typeof value === "number" && Number.isFinite(value)) return String(value);
        }
        return "";
    }

    /**
     * `itemsPath`：把页面数据拆成元素数组（流式 feed 里每条 media 一个元素）。
     * 没声明 `itemsPath` 时返回根对象本身——与旧行为逐字一致。
     */
    function pageDataItems(source, itemsPath) {
        if (!itemsPath) return [source];
        const items = [];
        for (const value of resolvePagePath(source, itemsPath)) {
            if (value && typeof value === "object" && !Array.isArray(value)) items.push(value);
            if (items.length >= PAGE_PATH_VALUE_LIMIT) break;
        }
        return items;
    }

    /**
     * `resolvePagePath` 的带父对象版本：每个命中值同时记录它所在的容器。
     * 末尾 `[]` 遍历数组时，父对象是**数组所属的对象**——轮播内层元素的
     * code / caption / 作者字段通常挂在父 media 上，候选取值要回退到它。
     * 仅 `pageDataItemsWithOwner` 使用；`resolvePagePath` 保持原有纯值行为。
     */
    function resolvePagePathEntries(root, expression) {
        const segments = Array.isArray(expression) ? expression : parsePagePath(expression);
        if (!segments || !segments.length) return [];
        let current = [{ value: root, parent: null }];
        for (const segment of segments) {
            const next = [];
            for (const entry of current) {
                const value = entry.value;
                if (value === undefined || value === null) continue;
                if (segment.mode === "wildcard") {
                    if (Array.isArray(value)) {
                        for (const child of value) next.push({ value: child, parent: value });
                    } else if (typeof value === "object") {
                        for (const child of Object.values(value)) next.push({ value: child, parent: value });
                    }
                    continue;
                }
                if (typeof value !== "object") continue;
                const child = value[segment.key];
                if (child === undefined || child === null) continue;
                if (segment.mode === "each") {
                    if (Array.isArray(child)) {
                        for (const element of child) next.push({ value: element, parent: value });
                    } else if (typeof child === "object") {
                        for (const element of Object.values(child)) next.push({ value: element, parent: value });
                    } else {
                        next.push({ value: child, parent: value });
                    }
                    continue;
                }
                if (segment.mode === "index") {
                    if (Array.isArray(child) && child[segment.index] !== undefined) {
                        next.push({ value: child[segment.index], parent: value });
                    }
                    continue;
                }
                next.push({ value: child, parent: value });
            }
            current = next.slice(0, PAGE_PATH_VALUE_LIMIT);
            if (!current.length) return [];
        }
        return current.slice(0, PAGE_PATH_VALUE_LIMIT);
    }

    /**
     * `pageDataItems` 的带父对象版本（页面 hook 专用；其他调用方仍拿到纯 item 数组）：
     * 返回 `{ item, owner }`。`itemsPath` 以 `[]` 结尾时 owner 是数组所属的父对象，
     * 否则为 null（行为与 `pageDataItems` 的元素集合一致，绝不破坏原有调用方）。
     */
    function pageDataItemsWithOwner(source, itemsPath) {
        if (!itemsPath) return [{ item: source, owner: null }];
        const segments = parsePagePath(itemsPath);
        const last = segments && segments[segments.length - 1];
        // 只有末尾是 `[]`（遍历子元素，典型是 carousel_media[]）才继承父对象。
        const owned = Boolean(last && last.mode === "each");
        const entries = [];
        for (const entry of resolvePagePathEntries(source, itemsPath)) {
            const item = entry.value;
            if (!item || typeof item !== "object" || Array.isArray(item)) continue;
            const parent = entry.parent;
            const owner = owned && parent && typeof parent === "object" && !Array.isArray(parent) ? parent : null;
            entries.push({ item, owner });
            if (entries.length >= PAGE_PATH_VALUE_LIMIT) break;
        }
        return entries;
    }

    /** 元素上取不到时回退到父对象（轮播内层元素的组键/标题/封面/时长在父 media 上）。 */
    function pagePathFirstInherited(item, owner, expression, limit) {
        const own = pagePathFirst(item, expression, limit);
        if (own || !owner) return own;
        return pagePathFirst(owner, expression, limit);
    }

    /**
     * `titleTemplate` 的一段：把 `{path}` 占位替换成元素上的值（取不到回退父对象），
     * 再折叠空白、去掉段首尾残留的分隔符。渲染为空返回 ""（调用方丢弃该段）。
     * 占位取不到值时会留下孤立的 `@`（模板写 `@{user.username}`），这种段同样丢弃，
     * 避免渲染出 `@ · 文案` 这种没有作者来源的怪标题。
     */
    function pageDataHookTitlePart(part, item, owner) {
        const rendered = String(part === undefined || part === null ? "" : part)
            .replace(/\{([^{}]+)\}/g, (_all, expression) => {
                return pagePathFirst(item, [expression], PAGE_DATA_HOOK_TITLE_VALUE_LIMIT)
                    || pagePathFirst(owner, [expression], PAGE_DATA_HOOK_TITLE_VALUE_LIMIT)
                    || "";
            });
        const cleaned = cleanAdapterText(rendered)
            .replace(/^[\s·|,:\-]+/u, "")
            .replace(/[\s·|,:\-]+$/u, "")
            .trim();
        return /^@[\s·|,:\-]*$/u.test(cleaned) ? "" : cleaned;
    }

    /**
     * 一条 hook 的候选标题。声明了 `titleTemplate` 时按 `{path}` 逐个渲染：
     * 值先从元素取、取不到再回退父对象（轮播内层没有 code / caption / user，
     * 身份与文案都在父 media 上）。模板按 `·` 分段，渲染为空的段丢弃，再用
     * ` · ` 连接；结果为空才回退 `titlePaths`（没声明模板的适配器行为不变）。
     */
    function pageDataHookTitle(hook, item, owner, context = {}) {
        const fallback = pagePathFirstInherited(item, owner, hook && hook.titlePaths)
            || cleanAdapterText(context && context.title).slice(0, METADATA_VALUE_LIMIT);
        const template = String((hook && hook.titleTemplate) || "");
        if (!template) return fallback;
        const parts = [];
        for (const part of template.split("·")) {
            const rendered = pageDataHookTitlePart(part, item, owner);
            if (rendered) parts.push(rendered);
        }
        const title = parts.join(" · ").slice(0, PAGE_DATA_HOOK_TITLE_LIMIT);
        return title || fallback;
    }

    /** 元素自身是否声明了可解析的媒体（DASH 清单字符串，或 `path` 能解析出对象）。 */
    function pageDataElementHasStreams(element, streams) {
        if (!element || typeof element !== "object") return false;
        for (const stream of streams) {
            if (stream.dashPath) {
                for (const value of resolvePagePath(element, stream.dashPath)) {
                    if (typeof value === "string" && value.trim()) return true;
                }
            }
            if (stream.path) {
                for (const value of resolvePagePath(element, stream.path)) {
                    if (value && typeof value === "object") return true;
                }
            }
        }
        return false;
    }

    /**
     * 轮播序号：`itemsPath` 以 `[]` 结尾时元素挂在父对象（父 media）的同一个数组下，
     * 返回该视频在**视频元素**中的 1-based 序号与视频总数（图片等无媒体元素不计数）。
     * 非轮播（没有父对象 / 末尾不是 `[]` / 数组里没有多个媒体）一律 1 / 1。
     */
    function pageDataHookMediaPosition(hook, item, owner) {
        const plain = { mediaIndex: 1, mediaCount: 1 };
        if (!owner || !hook.itemsPath) return plain;
        const segments = parsePagePath(hook.itemsPath);
        const last = segments && segments[segments.length - 1];
        if (!last || last.mode !== "each" || !last.key) return plain;
        const siblings = owner[last.key];
        if (!Array.isArray(siblings) || !siblings.length) return plain;
        const videos = siblings.filter(sibling => pageDataElementHasStreams(sibling, hook.streams));
        if (videos.length <= 1) return plain;
        const position = videos.indexOf(item);
        return {
            mediaIndex: position >= 0 ? position + 1 : 1,
            mediaCount: videos.length
        };
    }

    /**
     * 单条流在一个元素上的候选种子：`dashPath` 解析出的 Representation 优先，
     * 解析失败/零候选时回退 `path`（旧路径）。种子带稳定 `identity`，供
     * `streamId = groupKey:role:identity` 在签名地址变化时保持幂等。
     */
    function pageDataStreamSeeds(stream, element, pageUrl, manifestBaseUrl) {
        const seeds = [];
        if (stream.dashPath) {
            const manifest = rawPagePathFirst(element, stream.dashPath, DASH_MANIFEST_LIMIT);
            if (manifest) {
                const manifestUrl = manifestBaseUrl || pageUrl;
                // 清单里的字幕 rendition：挂到每条清单候选的新字段 `subtitleTracks` 上。
                const subtitleTracks = parseManifestSubtitleTracks(manifest, "mpd", manifestUrl);
                for (const representation of pageDataDashRepresentations(manifest, manifestUrl)) {
                    if (representation.role !== stream.role) continue;
                    // label 只用 FBQualityLabel / 高度；音频这两个都没有 → 由调用方兜底成"音频"。
                    const rawLabel = representation.label
                        || (representation.height ? `${representation.height}p` : "");
                    seeds.push({
                        url: representation.url,
                        label: (rawLabel && stream.qualityMap[rawLabel]) || rawLabel,
                        // 稳定身份：label 优先，其次带宽，最后序号；与签名地址无关。
                        identity: rawLabel || (representation.bandwidth ? String(representation.bandwidth) : String(seeds.length + 1)),
                        size: 0,
                        // 清单 Representation 自身没有 DRM 字段；数据自带信号由条目 / 流元素判定。
                        drm: false,
                        subtitleTracks
                    });
                }
            }
        }
        if (!seeds.length && stream.path) {
            for (const [position, child] of resolvePagePath(element, stream.path).entries()) {
                if (!child || typeof child !== "object") continue;
                // `idPath` 是**相对每个流元素**的路径（`id` / `quality` 之类），
                // 取不到时再退回元素本身（少数站点把画质放在外层）。
                const id = stream.idPath
                    ? (pagePathFirst(child, stream.idPath, 60) || pagePathFirst(element, stream.idPath, 60))
                    : "";
                let url = "";
                for (const urlPath of stream.urlPaths) {
                    url = declaredMediaUrl(pagePathFirst(child, urlPath, DECLARED_URL_LIMIT), pageUrl);
                    if (url) break;
                }
                if (!url) continue;
                seeds.push({
                    url,
                    label: (id && stream.qualityMap[id]) || "",
                    identity: id || String(position + 1),
                    size: declaredSizeOf(child, stream.sizePath),
                    // 数据自带信号：流元素上的 `drm` / `pssh` / `keySystem`。
                    drm: intrinsicDrmSignal(child)
                });
            }
        }
        return seeds;
    }

    /**
     * 把 `pageData` 声明 + 页面 JSON 变成候选（与 `addMedia` 同形状的入参）。
     * `role` 必填，因此这些候选**不是**传输分片（[14 §5.5]：`m4s` 不再被当技术资源隐藏）。
     * 声明了 `itemsPath` 时逐元素产出自己的 `groupKey`；否则整段响应共用一个（旧行为）。
     */
    function pageDataStreamCandidates(declaration, pageData, context = {}) {
        const resolved = resolvePageDataDeclaration(declaration);
        if (!resolved || !resolved.usable) return [];
        const source = pageData && typeof pageData === "object" ? pageData : null;
        if (!source) return [];
        const pageUrl = String(context.pageUrl || "");
        const candidates = [];
        const seen = new Set();
        for (const item of pageDataItems(source, resolved.itemsPath)) {
            const groupKey = pagePathFirst(item, resolved.groupKeyPaths, 120)
                || String(context.groupKey || "")
                || String(context.videoId || "");
            const title = pagePathFirst(item, resolved.titlePaths);
            const cover = declaredMediaUrl(pagePathFirst(item, resolved.coverPaths, DECLARED_URL_LIMIT), pageUrl);
            const drm = pagePathFlag(item, resolved.drmPaths) || context.drm === true;
            const declaredDuration = Number(pagePathFirst(item, resolved.durationPaths, 60));
            const duration = Number.isFinite(declaredDuration) && declaredDuration > 0
                ? Math.round(declaredDuration)
                : (Number.isFinite(Number(context.duration)) && Number(context.duration) > 0 ? Math.round(Number(context.duration)) : 0);
            for (const stream of resolved.streams) {
                for (const seed of pageDataStreamSeeds(stream, item, pageUrl, pageUrl)) {
                    const streamId = [groupKey, stream.role, seed.identity].filter(Boolean).join(":");
                    // 旧声明按规范化地址去重；声明了 `itemsPath` 时按 streamId 去重，
                    // 同一 media 被重复喂入（签名地址变了）也不会产生重复候选。
                    const dedupeKey = resolved.itemsPath ? streamId : canonicalMediaSource(seed.url);
                    if (!dedupeKey || seen.has(dedupeKey)) continue;
                    seen.add(dedupeKey);
                    candidates.push({
                        role: stream.role,
                        url: seed.url,
                        extraExt: stream.ext || mediaExtensionFromUrl(seed.url),
                        label: seed.label || streamRoleFallbackLabel(stream.role),
                        streamId,
                        groupKey,
                        title,
                        thumbnailUrl: cover,
                        drm,
                        size: seed.size,
                        duration
                    });
                    attachSubtitleTracks(candidates[candidates.length - 1], seed);
                    if (candidates.length >= PAGE_DATA_STREAM_LIMIT) return candidates;
                }
            }
        }
        return candidates;
    }

    /** 声明 `sizePath` 指向的文件字节数；取不到 / 非法一律 0（大小未知）。 */
    function declaredSizeOf(element, sizePath) {
        if (!sizePath || !element || typeof element !== "object") return 0;
        const value = Number(pagePathFirst(element, sizePath, 60));
        return Number.isFinite(value) && value > 0 && value <= PAGE_API_SIZE_LIMIT ? Math.round(value) : 0;
    }

    /**
     * 页面 API 二次请求：把 `pageData.request` 声明 + 页面数据渲染成**一次只读 GET**。
     *
     * 返回 `{ url, headers }`；声明不可用、参数缺失、地址不合法都返回 null（A-122）。
     * 实际发请求的是 background（扩展上下文，有 host_permissions，不受页面 CORS 限制），
     * 内容脚本只负责转交这次请求描述。
     */
    function pageDataApiRequest(declaration, pageData, context = {}) {
        const resolved = resolvePageDataDeclaration(declaration);
        const request = resolved && resolved.request;
        if (!request || !request.usable) return null;
        const pageUrl = String(context.pageUrl || "");
        let page = null;
        try { page = new URL(pageUrl); } catch (_error) { return null; }
        if (!["http:", "https:"].includes(page.protocol)) return null;
        const videoId = String(context.videoId === undefined || context.videoId === null ? "" : context.videoId).trim();
        // URL 模板里引用了内建 `{videoId}`，但页面地址/身份规则没解析出 id：
        // 这条请求无论怎么渲染都不成立，直接静默放弃（A-122），不发给背景侧。
        if (pageApiPlaceholders(request.url).includes("videoId") && !videoId) return null;
        const source = pageData && typeof pageData === "object" ? pageData : null;
        const values = {
            pageUrl: page.href,
            pageOrigin: page.origin,
            pageHost: page.hostname,
            videoId
        };
        for (const [name, expression] of Object.entries(request.params)) {
            // 参数来自页面数据：取不到就无法构造这次请求，整条通道静默放弃。
            const value = source ? pagePathFirst(source, expression, PAGE_API_TEMPLATE_VALUE_LIMIT) : "";
            if (!value) return null;
            values[name] = value;
        }
        const rendered = renderPageApiTemplate(request.url, values, true);
        if (!rendered) return null;
        let target = null;
        try { target = new URL(rendered); } catch (_error) { return null; }
        if (!["http:", "https:"].includes(target.protocol) || target.href.length > PAGE_API_URL_LIMIT) return null;
        const headers = {};
        for (const [name, template] of Object.entries(request.headers)) {
            const value = renderPageApiTemplate(template, values, false);
            if (value) headers[name] = value.slice(0, PAGE_API_HEADER_VALUE_LIMIT);
        }
        const result = { url: target.href, headers };
        // 只有声明写了才带回这两个字段：默认返回形状保持 `{url, headers}` 不变
        // （调用方按缺省值当作"JSON 响应 / 匿名请求"处理）。
        if (request.html === true) result.html = true;
        if (request.credentials === "include") result.credentials = "include";
        return result;
    }

    /** 媒体下载请求头（`request.mediaHeaders`）：只允许内建页面变量，取不到的头丢弃。 */
    function pageDataApiMediaHeaders(request, pageUrl) {
        const result = {};
        const declared = request && typeof request === "object" && request.mediaHeaders && typeof request.mediaHeaders === "object"
            ? request.mediaHeaders
            : {};
        let page = null;
        try { page = new URL(String(pageUrl || "")); } catch (_error) { return result; }
        if (!["http:", "https:"].includes(page.protocol)) return result;
        const values = { pageUrl: page.href, pageOrigin: page.origin, pageHost: page.hostname };
        for (const [name, template] of Object.entries(declared)) {
            const value = renderPageApiTemplate(template, values, false);
            if (value) result[name] = value.slice(0, PAGE_API_HEADER_VALUE_LIMIT);
        }
        return result;
    }

    /**
     * 把页面 API 响应变成候选（与 `pageDataStreamCandidates` 同形状，额外带
     * `size` / `duration` / `mediaHeaders` / `qualitySource` / `dedupeKey`）。
     *
     * **去重按画质标识（`role + 流 id`），不按签名地址**：签名直链每次调用都可能变，
     * 按 URL 去重会把同一档位反复入列。`streamId` 也只用声明里的稳定字段拼装，
     * 保证每次刷新页面都得到同一个 ID（UI 靠它合并轮换流）。
     */
    function pageDataApiCandidates(declaration, apiData, context = {}) {
        const resolved = resolvePageDataDeclaration(declaration);
        const request = resolved && resolved.request;
        if (!request || !request.usable) return [];
        const source = apiData && typeof apiData === "object" ? apiData : null;
        if (!source) return [];
        const pageUrl = String(context.pageUrl || "");
        const groupKey = pagePathFirst(source, request.groupKeyPaths, 120)
            || String(context.groupKey || "")
            || String(context.videoId || "");
        const title = pageDataHookTitle(request, source, null, context)
            || cleanAdapterText(context.title).slice(0, METADATA_VALUE_LIMIT);
        const cover = declaredMediaUrl(pagePathFirst(source, request.coverPaths, DECLARED_URL_LIMIT), pageUrl)
            || safeThumbnailUrl(context.cover);
        const declaredDuration = Number(pagePathFirst(source, request.durationPaths, 60));
        const duration = Number.isFinite(declaredDuration) && declaredDuration > 0
            ? Math.round(declaredDuration)
            : (Number.isFinite(Number(context.duration)) && Number(context.duration) > 0 ? Math.round(Number(context.duration)) : 0);
        // 声明的 `drmPaths`（可选）与数据自带信号（`drm` / `pssh` / `keySystem`）叠加；
        // 声明没写 `drmPaths` 时不改变既有候选（`pagePathFlag` 对空数组恒为 false）。
        const drm = pagePathFlag(source, request.drmPaths) || context.drm === true || intrinsicDrmSignal(source);
        const requestHeaders = pageDataApiMediaHeaders(request, pageUrl);
        const candidates = [];
        const seen = new Set();
        for (const stream of request.streams) {
            for (const seed of pageDataStreamSeeds(stream, source, pageUrl, pageUrl)) {
                const identity = seed.identity;
                // 匿名只能拿到部分档位（其余档位的 url 为空）：没有地址的档位直接跳过。
                const dedupeKey = `${stream.role}:${identity}`;
                if (seen.has(dedupeKey)) continue;
                seen.add(dedupeKey);
                const streamId = [groupKey, stream.role, identity].filter(Boolean).join(":");
                candidates.push({
                    role: stream.role,
                    url: seed.url,
                    extraExt: stream.ext || mediaExtensionFromUrl(seed.url),
                    label: seed.label || streamRoleFallbackLabel(stream.role),
                    streamId,
                    groupKey,
                    title,
                    thumbnailUrl: cover,
                    drm: drm || Boolean(seed.drm),
                    size: seed.size,
                    duration,
                    requestHeaders: { ...requestHeaders },
                    qualitySource: "page_api",
                    dedupeKey: `page_api:${streamId}`
                });
                attachSubtitleTracks(candidates[candidates.length - 1], seed);
                if (candidates.length >= PAGE_DATA_STREAM_LIMIT) return candidates;
            }
        }
        return candidates;
    }

    /**
     * 一条 `pageData.hooks` 声明整形：响应地址匹配串 + 响应 JSON 的取值路径 +
     * 流目录。缺匹配串或流目录时整条丢弃（写了也不起作用，按 A-122 降级）。
     */
    function normalizePageDataHook(value) {
        if (!value || typeof value !== "object") return null;
        const urlPattern = cleanAdapterText(value.urlPattern).slice(0, PAGE_DATA_HOOK_PATTERN_LIMIT);
        if (!urlPattern) return null;
        const streams = (Array.isArray(value.streams) ? value.streams : [])
            .map(normalizePageDataStream)
            .filter(Boolean);
        if (!streams.length) return null;
        const declaredDivisor = Number(value.durationDivisor);
        // `titleTemplate`（可选）：`{path}` 占位模板，只接受非空字符串，≤200 字符。
        const declaredTitleTemplate = typeof value.titleTemplate === "string"
            ? value.titleTemplate.trim().slice(0, PAGE_DATA_HOOK_TITLE_TEMPLATE_LIMIT)
            : "";
        return {
            urlPattern,
            // `itemsPath`（可选）：响应是一个 feed 容器时，逐元素产出候选。
            itemsPath: declaredPath(value.itemsPath),
            titleTemplate: declaredTitleTemplate,
            titlePaths: declaredPaths(value.titlePaths),
            coverPaths: declaredPaths(value.coverPaths),
            groupKeyPaths: declaredPaths(value.groupKeyPaths),
            durationPaths: declaredPaths(value.durationPaths),
            // `drmPaths`（可选）：hook 数据元素上的 DRM 标记路径，与 pageData 通道同一语义。
            drmPaths: declaredPaths(value.drmPaths),
            // 时长单位换算：声明值是毫秒就写 1000（秒 = 声明值 / divisor）；缺省 1。
            durationDivisor: Number.isFinite(declaredDivisor) && declaredDivisor > 0 ? declaredDivisor : 1,
            streams,
            usable: true
        };
    }

    /** `pageData.hooks` 整形（最多 `PAGE_DATA_HOOK_LIMIT` 条，坏声明逐条丢弃）。 */
    function pageDataHooks(pageData) {
        const declared = pageData && typeof pageData === "object" && Array.isArray(pageData.hooks)
            ? pageData.hooks
            : [];
        return declared.slice(0, PAGE_DATA_HOOK_LIMIT).map(normalizePageDataHook).filter(Boolean);
    }

    /**
     * 页面 hook 配置：告诉 MAIN world 的 `js/page-hook.js` 拦截哪些响应地址。
     * 没有声明 hooks 的适配器返回 null——此时不注册任何拦截，普通页面零开销。
     */
    function pageDataHookConfig(adapter) {
        const hooks = pageDataHooks(adapter && adapter.pageData);
        if (!hooks.length) return null;
        const patterns = [];
        for (const hook of hooks) {
            if (!patterns.includes(hook.urlPattern)) patterns.push(hook.urlPattern);
        }
        return { patterns };
    }

    /**
     * 把页面自己请求的 JSON 响应变成候选（与 `pageDataApiCandidates` 同形状，
     * 额外带 `requestHeaders.referer` 与 `qualitySource: "page_hook"`）。
     *
     * 响应地址必须命中 `urlPattern`：页面可能有同站其他接口，误解析会把错资源
     * 入列。去重按 `urlPattern + role + 流 id`——同一接口可能被页面重复请求，
     * 且同一档位每次返回的签名直链都不同，按 URL 去重会把同一档位反复入列。
     *
     * 限流分两层：单条 hook 最多 `PAGE_DATA_STREAM_LIMIT` 条（到量只跳过该 hook），
     * 整次调用最多 `PAGE_DATA_HOOK_TOTAL_LIMIT` 条（到量才整体结束）。这样 feed 顶层
     * 吃满 40 条后，同一响应里的轮播 / clips hook 仍能执行。
     *
     * `itemsPath` 以 `[]` 结尾时元素是父 media 的子元素（轮播）：元素上没有的
     * groupKey / 标题 / 封面 / 时长回退到父对象取，并带 `mediaIndex` / `mediaCount`
     * 标明该视频在父 media 的视频元素中的序号与总数（非轮播一律 1 / 1）。
     */
    function pageDataHookCandidates(adapter, payload, context = {}) {
        const hooks = pageDataHooks(adapter && adapter.pageData);
        if (!hooks.length) return [];
        const source = payload && typeof payload === "object" ? payload : null;
        if (!source) return [];
        const pageUrl = String(context.pageUrl || "");
        const responseUrl = String(context.url || "").slice(0, PAGE_DATA_HOOK_URL_LIMIT);
        if (!responseUrl) return [];
        const candidates = [];
        const seen = new Set();
        for (const hook of hooks) {
            if (responseUrl.indexOf(hook.urlPattern) < 0) continue;
            // 单条 hook 的额度独立计算：到 40 条只结束这条 hook，继续下一条。
            let hookCount = 0;
            hookItems: for (const entry of pageDataItemsWithOwner(source, hook.itemsPath)) {
                const item = entry.item;
                // 轮播内层元素（carousel_media[]）通常没有 code / caption / 封面 / 时长，
                // 这些挂在父 media 上：元素取不到时回退父对象（末尾不是 [] 时 owner 为 null）。
                const owner = entry.owner;
                const groupKey = pagePathFirstInherited(item, owner, hook.groupKeyPaths, 120)
                    || String(context.groupKey || "")
                    || String(context.videoId || "");
                const title = pageDataHookTitle(hook, item, owner, context);
                const cover = declaredMediaUrl(pagePathFirstInherited(item, owner, hook.coverPaths, DECLARED_URL_LIMIT), pageUrl)
                    || safeThumbnailUrl(context.cover);
                const declaredDuration = Number(pagePathFirstInherited(item, owner, hook.durationPaths, 60));
                const duration = Number.isFinite(declaredDuration) && declaredDuration > 0
                    ? Math.round(declaredDuration / hook.durationDivisor)
                    : (Number.isFinite(Number(context.duration)) && Number(context.duration) > 0 ? Math.round(Number(context.duration)) : 0);
                const mediaPosition = pageDataHookMediaPosition(hook, item, owner);
                // 声明的 `drmPaths`（可选）与数据自带信号叠加；声明没写时不改变既有候选。
                const hookDrm = pagePathFlag(item, hook.drmPaths) || context.drm === true || intrinsicDrmSignal(item);
                // 轮播内层多个视频可能共享父 media 的组键（轮播 hook 的 groupKeyPaths 只声明
                // `code`，内层 code 为 null 时回退父 media 的 code）：把 1-based 视频序号并入
                // streamId，否则同一父 media 下两个视频的同档位流会按同一键互相去重。
                const mediaToken = mediaPosition.mediaCount > 1 ? String(mediaPosition.mediaIndex) : "";
                for (const stream of hook.streams) {
                    for (const seed of pageDataStreamSeeds(stream, item, pageUrl, responseUrl)) {
                        // 去重按 `urlPattern + streamId`（streamId 含元素级 groupKey）：
                        // 同一接口被页面重复请求、或签名地址变了，都不会重复入列。
                        const streamId = [groupKey, mediaToken, stream.role, seed.identity].filter(Boolean).join(":");
                        const dedupeKey = `${hook.urlPattern}:${streamId}`;
                        if (seen.has(dedupeKey)) continue;
                        seen.add(dedupeKey);
                        candidates.push({
                            role: stream.role,
                            url: seed.url,
                            extraExt: stream.ext || mediaExtensionFromUrl(seed.url),
                            label: seed.label || streamRoleFallbackLabel(stream.role),
                            streamId,
                            groupKey,
                            title,
                            thumbnailUrl: cover,
                            drm: hookDrm || Boolean(seed.drm),
                            size: seed.size,
                            duration,
                            // 同一父 media 下多个视频的区分：1-based 视频序号 / 视频总数。
                            mediaIndex: mediaPosition.mediaIndex,
                            mediaCount: mediaPosition.mediaCount,
                            // 页面 hook 的直链是页面播放器用的地址：下载要带页面 Referer，
                            // 否则 CDN 会按防盗链拒绝（与 page_api 的媒体头同思路）。
                            requestHeaders: pageUrl ? { referer: pageUrl } : {},
                            qualitySource: "page_hook",
                            dedupeKey: `page_hook:${streamId}`
                        });
                        attachSubtitleTracks(candidates[candidates.length - 1], seed);
                        hookCount += 1;
                        // 只有到整次调用的总上限才结束；单条 hook 到上限只跳过该 hook。
                        if (candidates.length >= PAGE_DATA_HOOK_TOTAL_LIMIT) return candidates;
                        if (hookCount >= PAGE_DATA_STREAM_LIMIT) break hookItems;
                    }
                }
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

    /**
     * 从远程 HTML 里按脚本标记抽内联 JSON（`pageData.request.html` 的响应侧解析）。
     *
     * 播放器页常把配置写成 `<script>window.playerConfig = {...}</script>`；页面本身是
     * SPA、没有可读的页面内联数据，但整页 HTML 里带着那份 JSON。这里只做纯文本解析：
     * 先按 `<script>` 文本块找标记（有 DOMParser 时），再在整段 HTML 里兜底找（有的
     * 页面把 JSON 放在属性/转义文本里）；命中后允许空白与引号/`=`/`:` 过渡，取下一个
     * `{`/`[`，做**字符串与转义感知**的括号配平，最后 `JSON.parse`。不 eval、不执行
     * 页面脚本；抽不到返回 null（A-122 静默降级）。
     *
     * 返回 `{ [markerKey]: parsed }`；键名规则同 `pageDataMarkerKey`（标记里最后一个
     * 标识符，如 `window.playerConfig` → `playerConfig`），保证声明里的点路径能寻址。
     */
    function pageDataHtmlMarkerJson(html, markers) {
        const text = String(html === undefined || html === null ? "" : html);
        if (!text || text.length > PAGE_API_HTML_SAMPLE_LIMIT) return null;
        const wanted = [];
        for (const marker of Array.isArray(markers) ? markers : []) {
            const raw = String(marker === undefined || marker === null ? "" : marker).trim();
            if (!raw || raw.length > PAGE_API_MARKER_LIMIT || wanted.includes(raw)) continue;
            wanted.push(raw);
            if (wanted.length >= PAGE_API_MARKER_COUNT_LIMIT) break;
        }
        if (!wanted.length) return null;
        // 取值文本块：优先按 `<script>` 元素切（有 DOMParser 时更准确），再兜底整段 HTML。
        const sources = [];
        let scripts = null;
        try {
            if (typeof DOMParser === "function") {
                const doc = new DOMParser().parseFromString(text, "text/html");
                scripts = doc ? doc.querySelectorAll("script") : null;
            }
        } catch (_error) {
            scripts = null;
        }
        if (scripts) {
            for (const script of scripts) {
                const body = script && script.textContent ? String(script.textContent) : "";
                if (body) sources.push(body);
            }
        }
        sources.push(text);
        // 标记之后允许空白与可选的引号/等号/冒号/反斜杠过渡（兼照顾 JSON 转义形态），
        // 然后取下一个 `{` 或 `[`；括号配平要跳过字符串内容（URL 里的括号、转义引号
        // 都不能算结构括号）。
        const extractAt = (source, at) => {
            let cursor = at;
            while (cursor < source.length && /[\s"'=:,\\]/.test(source[cursor])) cursor += 1;
            const open = source[cursor];
            if (open !== "{" && open !== "[") return undefined;
            const close = open === "{" ? "}" : "]";
            let depth = 0;
            let quote = "";
            let escaped = false;
            for (let index = cursor; index < source.length; index += 1) {
                const char = source[index];
                if (quote) {
                    if (escaped) escaped = false;
                    else if (char === "\\") escaped = true;
                    else if (char === quote) quote = "";
                    continue;
                }
                if (char === '"' || char === "'") { quote = char; continue; }
                if (char === open) depth += 1;
                else if (char === close) {
                    depth -= 1;
                    if (depth === 0) {
                        try {
                            return JSON.parse(source.slice(cursor, index + 1));
                        } catch (_error) {
                            return undefined;
                        }
                    }
                }
            }
            return undefined;
        };
        const extract = (source, marker) => {
            const span = marker.length;
            let at = source.indexOf(marker);
            while (at >= 0) {
                const parsed = extractAt(source, at + span);
                if (parsed !== undefined) return parsed;
                at = source.indexOf(marker, at + span);
            }
            return undefined;
        };
        const data = {};
        let found = false;
        for (const marker of wanted) {
            const key = pageDataMarkerKey(marker) || marker;
            if (Object.prototype.hasOwnProperty.call(data, key)) continue;
            let parsed;
            for (const source of sources) {
                parsed = extract(source, marker);
                if (parsed !== undefined) break;
            }
            if (parsed === undefined) continue;
            data[key] = parsed;
            found = true;
        }
        return found ? data : null;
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
        selectAuthorHandle,
        createBoundedScheduler,
        createKeyedBoundedScheduler,
        createLocationChangeTracker,
        shouldClearCapturedCandidates,
        ensureContentDiscovery,
        parseManifestQualities,
        parseManifestSubtitleTracks,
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
        adapterCatalog,
        adapterCatalogContainer,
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
        pageDataApiRequest,
        pageDataHtmlMarkerJson,
        pageDataApiCandidates,
        pageDataApiMediaHeaders,
        pageDataHookConfig,
        pageDataHookCandidates,
        pageDataHookTitle,
        PAGE_DATA_STREAM_LIMIT,
        PAGE_DATA_HOOK_TOTAL_LIMIT,
        decodeAssetMetadata,
        assetIdentityFromQuery,
        normalizeMediaRequestUrl,
        pageDataMarkerKey
    };
});
