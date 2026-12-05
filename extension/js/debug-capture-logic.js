/**
 * 开发者调试模式的纯逻辑：完整采集、字段归一化、分级裁剪。
 *
 * 为什么单独一个文件：
 * - Service Worker（`js/debug-capture.js`）、popup（设置页读开关）与 node 单测
 *   都要用同一套规则；把规则集中在这里，三处行为不会漂移。
 * - 全部是纯函数，不碰 `chrome.*`、不碰 DOM，单测可以直接 require
 *   （`tests/js/test_debug_capture.js`，与既有测试同风格）。
 *
 * 隐私边界（用户显式要求"完整采集"）：
 * - 调试开关默认关闭、只能由用户在扩展设置页显式打开；快照绝不写
 *   chrome.storage——只在内存里组装后 POST 给本机桌面端。
 * - 开关开启后，请求头/响应头的**值**、完整 URL（含签名 query）、
 *   document.cookie、localStorage/sessionStorage、页面 HTML 都按原值记录。
 *   因此桌面端落盘的 `capture-*.jsonl` 是**敏感文件**：仅限本地排障，
 *   不要分享、不要提交版本库（见 [04 §2.7]、[07 §8]、[12 §4.3]）。
 * - 内存环在 Service Worker 休眠后自然丢失，这是可接受的边界。
 *
 * 本文件同时是"调试记录长什么样"的唯一定义处：字段名改动必须同步
 * `tests/js/test_debug_capture.js` 与桌面端 `internal/api/debug_test.go` 的样例。
 */
(function (root, factory) {
    "use strict";

    const api = factory();

    if (typeof module === "object" && module.exports) {
        module.exports = api;
    }
    if (root) {
        root.LiudiDebugCaptureLogic = api;
    }
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
    "use strict";

    // 快照结构版本：桌面端只做落盘，不校验版本；版本只为让"旧记录"可辨识。
    // 2 = 完整采集（请求/响应头、响应头、Cookie、HTML、storage、performance）。
    const SCHEMA_VERSION = 2;

    // chrome.storage.local 的键：{ enabled: boolean, updatedAt: number }。
    // 默认关闭——调试模式是显式 opt-in，不允许沉默采集。
    const STORAGE_KEY = "liudiDebugCapture";

    // 桌面端端点（见 internal/api/debug.go）。
    const API_PATH = "/api/debug/capture";

    // 单条快照裁剪预算：桌面端单条上限 1 MB，这里留出余量（960 KB）。
    const MAX_SNAPSHOT_BYTES = 960 * 1024;

    const MAX_NETWORK_ENTRIES = 60;
    const MAX_CANDIDATES = 60;
    const MAX_VIDEOS = 20;
    const MAX_META_TAGS = 60;
    const MAX_URL_LENGTH = 8 * 1024;
    const MAX_TITLE_LENGTH = 400;
    const MAX_COOKIE_LENGTH = 16 * 1024;
    const MAX_HEADER_VALUE_LENGTH = 16 * 1024;
    const MAX_HEADERS_PER_REQUEST = 120;
    const MAX_REQUEST_BODY_BYTES = 8 * 1024;
    const MAX_REDIRECTS = 10;
    const MAX_HTML_CHARS = 256 * 1024;
// 2026-12-05：body 单独留档（整页截断在 <head> 的站点靠它取播放器附近的 DOM）。
const MAX_BODY_CHARS = 512 * 1024;
    const MAX_STORAGE_ITEMS = 200;
    const MAX_STORAGE_VALUE_CHARS = 8 * 1024;
    const MAX_STORAGE_TOTAL_CHARS = 256 * 1024;
    const MAX_SCRIPT_URLS = 100;
    const MAX_IFRAME_URLS = 50;
    const MAX_GLOBALS = 40;
    const MAX_RESOURCE_ENTRIES = 100;
    const MAX_META_CONTENT_LENGTH = 4 * 1024;
    const MAX_BUFFERED_RANGES = 20;

    // 兼容旧导出：脱敏语义已移除（完整采集），常量保留以免外部引用报错。
    const REDACTED = "***";

    // 常见的页面内联数据 <meta> 键：只用来在条目上打 `known` 标记，便于快速
    // 扫读；不再作为白名单（所有 meta 的 property/name/content 都完整记录）。
    const META_KEYS = [
        "og:title",
        "og:type",
        "og:site_name",
        "og:video",
        "og:video:url",
        "og:image",
        "og:description",
        "twitter:card",
        "twitter:player",
        "video:duration"
    ];

    // 查询串敏感键：仍然用于回答"这个 URL 有没有携带签名/凭据"（仅注释，
    // 不再改值）。依据 [03 §6] 的 sign/token/encfilekey/hy/idx/basedata 等。
    const SENSITIVE_QUERY_TOKENS = [
        "sign",
        "signature",
        "sig",
        "token",
        "auth",
        "authorization",
        "session",
        "sessdata",
        "cookie",
        "credential",
        "secret",
        "key",
        "iv",
        "salt",
        "nonce",
        "hmac",
        "hash",
        "ticket",
        "expire",
        "expires",
        "deadline",
        "wts",
        "rid",
        "webid",
        "bogus",
        "wssecret",
        "wsid",
        "spd",
        "idx",
        "hy",
        "basedata",
        "encfilekey",
        "mchid",
        "payinfo"
    ];

    const SENSITIVE_TOKEN_SET = new Set(SENSITIVE_QUERY_TOKENS);

    const BASE64_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

    function toInt(value, fallback) {
        const number = Number(value);
        return Number.isFinite(number) ? Math.trunc(number) : fallback;
    }

    function toNumber(value, fallback) {
        const number = Number(value);
        return Number.isFinite(number) ? number : fallback;
    }

    function clipText(value, maxLength) {
        const text = String(value === null || value === undefined ? "" : value);
        if (text.length <= maxLength) return text;
        return text.slice(0, maxLength);
    }

    function arrayOfStrings(value, maxLength) {
        if (!Array.isArray(value)) return [];
        return value.slice(0, maxLength || 8)
            .map(item => String(item === null || item === undefined ? "" : item))
            .filter(Boolean);
    }

    function urlList(value, limit) {
        if (!Array.isArray(value)) return [];
        return value.slice(0, limit)
            .map(item => fullUrl(item))
            .filter(Boolean);
    }

    function byteLength(text) {
        if (typeof TextEncoder === "function") {
            try {
                return new TextEncoder().encode(text).length;
            } catch (_error) {
                return text.length;
            }
        }
        return text.length;
    }

    /** 查询串的键是否属于"签名/凭据"一类（只用于标注，不改变记录值）。 */
    function isSensitiveQueryKey(key) {
        const normalized = String(key === null || key === undefined ? "" : key).trim().toLowerCase();
        if (!normalized) return false;
        if (SENSITIVE_TOKEN_SET.has(normalized)) return true;
        return normalized.split(/[^a-z0-9]+/).some(token => token && SENSITIVE_TOKEN_SET.has(token));
    }

    /** 页面 URL 是否含敏感查询参数（用于在快照里标注，便于一眼看出风险）。 */
    function hasSensitiveQuery(raw) {
        if (raw === null || raw === undefined) return false;
        const text = String(raw).trim();
        if (!text) return false;
        let parsed;
        try {
            parsed = new URL(text);
        } catch (_error) {
            return false;
        }
        try {
            for (const key of parsed.searchParams.keys()) {
                if (isSensitiveQueryKey(key)) return true;
            }
        } catch (_error) {
            return false;
        }
        return false;
    }

    /**
     * 完整 URL：原样保留（含签名 query、userinfo、fragment），只做首尾空白
     * 清理与长度上限。`blob:`/`data:` 也一样保留——视频的真实地址就是
     * blob URL，只有完整值才能和页面里的对象对上。
     */
    function fullUrl(raw, options) {
        const settings = options || {};
        const maxLength = Number.isFinite(settings.maxLength) && settings.maxLength > 0
            ? Math.trunc(settings.maxLength)
            : MAX_URL_LENGTH;
        if (raw === null || raw === undefined) return "";
        const text = String(raw).trim();
        if (!text) return "";
        if (text.length <= maxLength) return text;
        return text.slice(0, Math.max(1, maxLength - 1)) + "…";
    }

    /** 兼容旧名字：现在不做任何脱敏，等价于 `fullUrl`。 */
    function sanitizeUrl(raw, options) {
        return fullUrl(raw, options);
    }

    /** 媒体地址的性质：区分协议种类（http/blob/data/other）。 */
    function mediaUrlKind(raw) {
        if (raw === null || raw === undefined) return "none";
        const text = String(raw).trim();
        if (!text) return "none";
        const match = /^([a-z][a-z0-9+.-]*):/i.exec(text);
        if (!match) return "other";
        const protocol = match[1].toLowerCase();
        if (protocol === "blob") return "blob";
        if (protocol === "data") return "data";
        if (protocol === "http" || protocol === "https") return "http";
        return "other";
    }

    /** 媒体地址：返回完整值（截断到 URL 上限），并标注协议种类。 */
    function describeMediaUrl(raw) {
        const kind = mediaUrlKind(raw);
        if (kind === "none") return { kind: kind, url: "" };
        return { kind: kind, url: fullUrl(raw) };
    }

    /** 请求/响应头：name + value 全量记录（单值截断到 16 KB，条数上限 120）。 */
    function headerRecords(headers, options) {
        const settings = options || {};
        const maxEntries = Number.isFinite(settings.maxEntries) && settings.maxEntries > 0
            ? Math.trunc(settings.maxEntries)
            : MAX_HEADERS_PER_REQUEST;
        const maxValue = Number.isFinite(settings.maxValueLength) && settings.maxValueLength > 0
            ? Math.trunc(settings.maxValueLength)
            : MAX_HEADER_VALUE_LENGTH;
        const result = [];
        const push = (name, value) => {
            if (result.length >= maxEntries) return;
            const key = String(name === null || name === undefined ? "" : name).trim();
            if (!key) return;
            result.push({ name: key, value: clipText(value, maxValue) });
        };
        if (Array.isArray(headers)) {
            headers.forEach(header => {
                if (header) push(header.name, header.value);
            });
        } else if (headers && typeof headers === "object") {
            Object.keys(headers).forEach(name => {
                const value = headers[name];
                if (Array.isArray(value)) value.forEach(item => push(name, item));
                else push(name, value);
            });
        }
        return result;
    }

    /** 请求头只回答"有没有"（供快照顶部的快速索引使用，值仍按条记录在网络项里）。 */
    function headerPresence(headers) {
        const result = { cookie: false, authorization: false, referer: false, origin: false };
        if (!headers) return result;
        const visit = name => {
            const key = String(name === null || name === undefined ? "" : name).trim().toLowerCase();
            if (key === "cookie") result.cookie = true;
            else if (key === "authorization") result.authorization = true;
            else if (key === "referer") result.referer = true;
            else if (key === "origin") result.origin = true;
        };
        if (Array.isArray(headers)) headers.forEach(header => visit(header && header.name));
        else if (typeof headers === "object") Object.keys(headers).forEach(visit);
        return result;
    }

    function aggregateHeaderPresence(entries) {
        const headers = [];
        (Array.isArray(entries) ? entries : []).forEach(entry => {
            if (!entry || !Array.isArray(entry.requestHeaders)) return;
            entry.requestHeaders.forEach(header => headers.push(header));
        });
        return headerPresence(headers);
    }

    function toBytes(value) {
        if (!value) return null;
        if (typeof ArrayBuffer !== "undefined" && value instanceof ArrayBuffer) {
            return new Uint8Array(value);
        }
        if (typeof ArrayBuffer !== "undefined" && ArrayBuffer.isView && ArrayBuffer.isView(value)) {
            return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
        }
        if (Array.isArray(value)) {
            try {
                return Uint8Array.from(value);
            } catch (_error) {
                return null;
            }
        }
        return null;
    }

    function concatBytes(chunks) {
        let total = 0;
        chunks.forEach(chunk => {
            total += chunk.length;
        });
        const result = new Uint8Array(total);
        let offset = 0;
        chunks.forEach(chunk => {
            result.set(chunk, offset);
            offset += chunk.length;
        });
        return result;
    }

    function decodeUtf8(bytes) {
        if (typeof TextDecoder === "function") {
            try {
                return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
            } catch (_error) { /* 回退到逐字节解码 */ }
        }
        let text = "";
        for (let index = 0; index < bytes.length; index += 1) {
            text += String.fromCharCode(bytes[index]);
        }
        return text;
    }

    function toBase64(bytes) {
        let output = "";
        const length = bytes.length;
        for (let index = 0; index < length; index += 3) {
            const first = bytes[index];
            const hasSecond = index + 1 < length;
            const hasThird = index + 2 < length;
            const second = hasSecond ? bytes[index + 1] : 0;
            const third = hasThird ? bytes[index + 2] : 0;
            output += BASE64_ALPHABET[first >> 2];
            output += BASE64_ALPHABET[((first & 3) << 4) | (second >> 4)];
            output += hasSecond ? BASE64_ALPHABET[((second & 15) << 2) | (third >> 6)] : "=";
            output += hasThird ? BASE64_ALPHABET[third & 63] : "=";
        }
        return output;
    }

    /**
     * 请求体摘要：formData 展开为键值（值截断），raw 取前 8 KB 解码为文本；
     * 解码出现替换字符（二进制体）时额外给 base64 前缀。始终记录原始字节数。
     */
    function summarizeRequestBody(value, options) {
        if (!value || typeof value !== "object") return null;
        const settings = options || {};
        const limit = Number.isFinite(settings.maxBytes) && settings.maxBytes > 0
            ? Math.trunc(settings.maxBytes)
            : MAX_REQUEST_BODY_BYTES;
        const result = {};
        if (value.error) result.error = clipText(value.error, 200);
        // 运行时先在 onBeforeRequest 里摘要一次并存入内存环，networkEntry 组装时
        // 会再走一遍本函数；此时 raw 已变成 rawText/rawBytes，不能当原始请求体重解。
        const preSummarized = typeof value.rawText === "string" || typeof value.rawBase64 === "string";
        if (value.formData && typeof value.formData === "object") {
            const form = {};
            Object.keys(value.formData).slice(0, 50).forEach(key => {
                const raw = value.formData[key];
                const list = Array.isArray(raw) ? raw : [raw];
                form[key] = list.slice(0, 20).map(item => clipText(item, 2048));
            });
            result.formData = form;
        }
        if (preSummarized) {
            const text = typeof value.rawText === "string" ? value.rawText : "";
            result.rawBytes = toInt(value.rawBytes, byteLength(text));
            result.rawText = text;
            result.rawTruncated = value.rawTruncated === true;
            if (typeof value.rawBase64 === "string" && value.rawBase64) {
                result.rawBase64 = value.rawBase64;
            }
        } else if (Array.isArray(value.raw) && value.raw.length > 0) {
            let total = 0;
            let taken = 0;
            const chunks = [];
            value.raw.forEach(part => {
                const bytes = toBytes(part && part.bytes);
                if (!bytes) return;
                total += bytes.length;
                if (taken < limit) {
                    const take = Math.min(limit - taken, bytes.length);
                    chunks.push(bytes.subarray(0, take));
                    taken += take;
                }
            });
            if (total > 0) {
                const bytes = concatBytes(chunks);
                const text = decodeUtf8(bytes);
                result.rawBytes = total;
                result.rawText = text;
                result.rawTruncated = total > bytes.length;
                if (text.indexOf("\uFFFD") !== -1) result.rawBase64 = toBase64(bytes);
            }
        }
        if (typeof value.file === "string" && value.file) result.file = clipText(value.file, 512);
        return Object.keys(result).length > 0 ? result : null;
    }

    function summarizeRedirects(redirects) {
        if (!Array.isArray(redirects)) return [];
        return redirects.slice(0, MAX_REDIRECTS).map(item => ({
            url: fullUrl(item && item.url),
            statusCode: toInt(item && item.statusCode, 0),
            method: clipText(item && item.method, 40)
        }));
    }

    function summarizeBuffered(buffered) {
        if (!Array.isArray(buffered)) return [];
        return buffered.slice(0, MAX_BUFFERED_RANGES).map(range => ({
            start: toNumber(range && range.start, 0),
            end: toNumber(range && range.end, 0)
        }));
    }

    function summarizeVideo(video) {
        const item = video || {};
        return {
            currentSrc: describeMediaUrl(item.currentSrc),            src: describeMediaUrl(item.src),
            poster: fullUrl(item.poster),
            readyState: toInt(item.readyState, 0),
            duration: toNumber(item.duration, 0),
            width: toInt(item.width, 0),
            height: toInt(item.height, 0),
            paused: item.paused === true,
            muted: item.muted === true,
            ended: item.ended === true,
            errorCode: toInt(item.errorCode, 0),
            errorMessage: clipText(item.errorMessage, 500),
            hasSrcObject: item.hasSrcObject === true,
            srcObjectType: clipText(item.srcObjectType, 120),
            currentTime: toNumber(item.currentTime, 0),
            networkState: toInt(item.networkState, 0),
            playbackRate: toNumber(item.playbackRate, 1),
            crossOrigin: clipText(item.crossOrigin, 40),
            autoplay: item.autoplay === true,
            loop: item.loop === true,
            controls: item.controls === true,
            buffered: summarizeBuffered(item.buffered),
            // 2026-12-05：播放器附近的 DOM 摘要（选择器只能从真实结构推出来）。
            dom: summarizeVideoDom(item.dom)
        };
    }

    /** 播放器附近 DOM 的摘要（`debug-capture.js` 的 `collectVideoDom` 产物）。 */
    function summarizeVideoDom(dom) {
        const item = dom && typeof dom === "object" ? dom : {};
        const ancestors = Array.isArray(item.ancestors) ? item.ancestors : [];
        const images = Array.isArray(item.images) ? item.images : [];
        return {
            ancestors: ancestors.slice(0, 8).map(node => ({
                tag: clipText(node && node.tag, 40),
                e2e: clipText(node && node.e2e, 80),
                id: clipText(node && node.id, 80),
                cls: clipText(node && node.cls, 200),
                text: clipText(node && node.text, 240)
            })),
            containerText: clipText(item.containerText, 600),
            images: images.slice(0, 4).map(image => ({
                src: fullUrl(image && image.src),
                alt: clipText(image && image.alt, 160),
                // 封面排查（K26）：懒加载图在未进入视口时 `nw/nh` 与 `bw/bh` 都是 0，
                // 真实地址只在 `srcset`/`data-src` 里；这几项决定过滤器的判定结果。
                nw: Math.max(0, Number(image && image.nw) || 0),
                nh: Math.max(0, Number(image && image.nh) || 0),
                bw: Math.max(0, Number(image && image.bw) || 0),
                bh: Math.max(0, Number(image && image.bh) || 0),
                srcset: clipText(image && image.srcset, 400),
                dataSrc: clipText(image && image.dataSrc, 400)
            })),
            artwork: {
                poster: fullUrl(item.artwork && item.artwork.poster),
                background: fullUrl(item.artwork && item.artwork.background),
                container: Array.isArray(item.artwork && item.artwork.container)
                    ? item.artwork.container.slice(0, 3).map(value => fullUrl(value)).filter(Boolean)
                    : []
            }
        };
    }

    /** 页面 `data-e2e` 标记的摘要（最多 80 条）。 */
    function summarizeDomIndex(items) {
        const source = Array.isArray(items) ? items : [];
        return source.slice(0, 80).map(entry => ({
            e2e: clipText(entry && entry.e2e, 80),
            tag: clipText(entry && entry.tag, 40),
            text: clipText(entry && entry.text, 160)
        }));
    }

    function summarizeVideos(videos, limit) {
        const max = toInt(limit, MAX_VIDEOS);
        return (Array.isArray(videos) ? videos : []).slice(0, max).map(summarizeVideo);
    }

    /** 所有 <meta>：property/name + content 原值（content 截断到 4 KB）。 */
    function summarizeMetaTags(metas, limit) {
        const max = toInt(limit, MAX_META_TAGS);
        const source = Array.isArray(metas) ? metas : [];
        const items = source.slice(0, max).map(meta => {
            const item = meta || {};
            const property = clipText(item.property, 200);
            const name = clipText(item.name, 200);
            const content = clipText(item.content, MAX_META_CONTENT_LENGTH);
            return {
                key: clipText(property || name, 200),
                property: property,
                name: name,
                content: content,
                contentLength: toInt(item.contentLength, content.length),
                known: META_KEYS.indexOf((property || name).toLowerCase()) !== -1
            };
        });
        return { total: source.length, items: items };
    }

    function summarizeStorageSection(entries, options) {
        const settings = options || {};
        const maxItems = Number.isFinite(settings.maxItems) && settings.maxItems > 0
            ? Math.trunc(settings.maxItems)
            : MAX_STORAGE_ITEMS;
        const maxValue = Number.isFinite(settings.maxValueChars) && settings.maxValueChars > 0
            ? Math.trunc(settings.maxValueChars)
            : MAX_STORAGE_VALUE_CHARS;
        const maxTotal = Number.isFinite(settings.maxTotalChars) && settings.maxTotalChars > 0
            ? Math.trunc(settings.maxTotalChars)
            : MAX_STORAGE_TOTAL_CHARS;
        const source = Array.isArray(entries) ? entries : [];
        const items = [];
        let used = 0;
        let truncated = source.length > maxItems;
        for (let index = 0; index < source.length && items.length < maxItems; index += 1) {
            const entry = source[index] || {};
            const key = clipText(entry.key, 512);
            const fullValue = entry.value === null || entry.value === undefined ? "" : String(entry.value);
            const fullLength = Number.isFinite(Number(entry.valueLength)) && Number(entry.valueLength) > fullValue.length
                ? Math.trunc(Number(entry.valueLength))
                : fullValue.length;
            let value = fullValue;
            if (value.length > maxValue) {
                value = value.slice(0, maxValue);
                truncated = true;
            }
            const remaining = maxTotal - used;
            if (remaining <= 0) {
                truncated = true;
                break;
            }
            if (value.length > remaining) {
                value = value.slice(0, remaining);
                truncated = true;
            }
            used += value.length;
            items.push({
                key: key,
                value: value,
                valueLength: fullLength,
                truncated: value.length < fullLength
            });
        }
        if (items.length < source.length) truncated = true;
        return { total: source.length, truncated: truncated, items: items };
    }

    /** localStorage / sessionStorage 全量记录（每值 8 KB、总 256 KB 字符）。 */
    function summarizeStorage(storage, options) {
        const source = storage && typeof storage === "object" ? storage : {};
        return {
            local: summarizeStorageSection(source.local, options),
            session: summarizeStorageSection(source.session, options)
        };
    }

    /** performance.getEntriesByType("resource") 摘要（最多 100 条）。 */
    function summarizePerformance(performance, limit) {
        const max = toInt(limit, MAX_RESOURCE_ENTRIES);
        const source = performance && typeof performance === "object" ? performance : {};
        const entries = Array.isArray(source) ? source : (Array.isArray(source.resources) ? source.resources : []);
        const items = entries.slice(0, max).map(entry => {
            const item = entry || {};
            return {
                name: fullUrl(item.name),
                initiatorType: clipText(item.initiatorType, 60),
                transferSize: toInt(item.transferSize, 0),
                encodedBodySize: toInt(item.encodedBodySize, 0),
                decodedBodySize: toInt(item.decodedBodySize, 0),
                duration: toNumber(item.duration, 0),
                startTime: toNumber(item.startTime, 0)
            };
        });
        return { count: entries.length, items: items };
    }

    function summarizeGlobals(globals, limit) {
        const max = toInt(limit, MAX_GLOBALS);
        return (Array.isArray(globals) ? globals : []).slice(0, max).map(item => {
            const entry = item || {};
            return {
                name: clipText(entry.name, 200),
                type: clipText(entry.type, 40)
            };
        }).filter(item => item.name);
    }

    /**
     * 结构摘要：只保留类型、键名、长度与（有限深度的）子结构。
     *
     * 用它表示适配器声明的 pageData（如 B 站 `__playinfo__`）：开发者能看到
     * "有哪些键、值是什么类型"，但看不到任何具体值——避免整棵数据把 1 MB
     * 预算吃光；页面上的完整值另有 HTML/storage 快照可查。
     */
    function shapeOf(value, options) {
        const limits = Object.assign({ maxDepth: 4, maxKeys: 12, maxNodes: 80 }, options || {});
        const budget = { nodes: toInt(limits.maxNodes, 80) };

        function visit(input, depth) {
            if (budget.nodes <= 0) return "truncated";
            budget.nodes -= 1;

            if (input === null) return "null";
            const type = typeof input;
            if (type === "number") return "number";
            if (type === "boolean") return "boolean";
            if (type === "string") return { type: "string", length: input.length };
            if (type !== "object") return type;

            if (Array.isArray(input)) {
                const arrayShape = { type: "array", length: input.length };
                if (depth < limits.maxDepth && input.length > 0) arrayShape.item = visit(input[0], depth + 1);
                return arrayShape;
            }

            const keys = Object.keys(input);
            const objectShape = { type: "object", keys: keys.slice(0, limits.maxKeys) };
            if (keys.length > limits.maxKeys) objectShape.keyCount = keys.length;
            if (depth < limits.maxDepth) {
                const children = {};
                keys.slice(0, limits.maxKeys).forEach(key => {
                    children[key] = visit(input[key], depth + 1);
                });
                if (Object.keys(children).length > 0) objectShape.children = children;
            }
            return objectShape;
        }

        return visit(value === undefined ? null : value, 0);
    }

    /** 适配器声明的 pageData：声明了什么 + 读到了什么形状。 */
    function summarizePageData(result, declaration) {
        const declarationInfo = declaration || {};
        const globals = arrayOfStrings(declarationInfo.globals, 8);
        const scriptMarkers = arrayOfStrings(declarationInfo.scriptMarkers, 8);
        const hooks = arrayOfStrings(declarationInfo.hooks, 16);
        const summary = {
            declared: Boolean(declarationInfo.usable === true || globals.length > 0 || scriptMarkers.length > 0 || hooks.length > 0),
            globals: globals,
            scriptMarkers: scriptMarkers,
            hooks: hooks,
            streamCount: Array.isArray(declarationInfo.streams) ? declarationInfo.streams.length : 0,
            ok: Boolean(result && result.ok === true),
            reason: result && typeof result.reason === "string" ? result.reason : ""
        };
        if (summary.ok) summary.shape = shapeOf(result.data);
        return summary;
    }

    /** 适配器匹配结果：只留定位信息，不留选择器全文（避免快照过长）。 */
    function summarizeAdapter(adapter) {
        if (!adapter) return null;
        const match = adapter.match || {};
        const capture = adapter.capture || {};
        const roles = Array.isArray(capture.unboundStreamRoles) ? capture.unboundStreamRoles : [];
        return {
            id: String(adapter.id || ""),
            name: String(adapter.name || ""),
            priority: toInt(match.priority, 0),
            hosts: arrayOfStrings(match.hosts, 8),
            containers: arrayOfStrings(capture.containers, 8),
            allowUnboundStream: capture.allowUnboundStream === true,
            requireBlobSource: capture.requireBlobSource === true,
            unboundStreamRoles: roles.slice(0, 8).map(role => String((role && role.role) || ""))
        };
    }

    /** 已捕获候选的摘要（正常模式的 cacheData 项）；URL 完整保留。 */
    function summarizeCandidate(candidate) {
        const item = candidate || {};
        const meta = item.mediaMeta || {};
        return {
            url: fullUrl(item.url),
            urlKind: mediaUrlKind(item.url),
            type: String(item.type || ""),
            role: String(item.role || meta.role || ""),
            label: clipText(item.label || item.fileName || "", 120),
            width: toInt(item.width !== undefined ? item.width : meta.width, 0),
            height: toInt(item.height !== undefined ? item.height : meta.height, 0),
            duration: toNumber(item.duration, 0),
            estimatedSize: toNumber(item.estimatedSize !== undefined ? item.estimatedSize : item.size, 0),
            streamId: String(item.streamId || meta.streamId || ""),
            // 候选类别与"信息流卡片"标记：排查时区分"没抓到"和"被界面折叠"
            // （2026-12-05 抖音精选：8 条卡片被当成 resolver 占位折成 1 条）。
            kind: String(item.kind || meta.kind || ""),
            catalogItem: item.catalogItem === true,
            resolver: String(meta.resolver || item.resolver || ""),
            groupKey: String(item.groupKey || meta.groupKey || ""),
            // 封面/标题诊断（K26）：直接记录候选**发送时**的产物，用来区分
            // "没取到图" 与 "取到了但界面没显示"，不必再靠推断。
            thumbnailUrl: fullUrl(item.thumbnailUrl || meta.thumbnailUrl),
            title: clipText(item.title || meta.title || "", 120)
        };
    }

    /**
     * 候选采样：数量超过 `limit` 时按来源分层，保证每种来源（声明通道 / 页面 hook /
     * 网络裸流 / 分片…）至少留下样本，再按原顺序补齐。
     *
     * 为什么不能直接 `slice`：候选是按捕获顺序追加的，页面 hook 与声明通道的候选
     * 往往排在数百个网络分片之后，按顺序截断会把"最想排查的那类"整段截掉。
     */
    function sampleCandidates(source, limit) {
        const list = Array.isArray(source) ? source : [];
        if (list.length <= limit) return list;
        const bucketKey = candidate => {
            const item = candidate || {};
            const meta = item.mediaMeta || {};
            return [
                String(meta.qualitySource || item.qualitySource || ""),
                String(meta.resolver || item.resolver || ""),
                String(item.type || ""),
                String(item.role || meta.role || "")
            ].join("|");
        };
        const buckets = new Map();
        for (const candidate of list) {
            const key = bucketKey(candidate);
            if (!buckets.has(key)) buckets.set(key, []);
            const bucket = buckets.get(key);
            if (bucket.length < 2) bucket.push(candidate);
        }
        const picked = [];
        const seen = new Set();
        for (const bucket of buckets.values()) {
            for (const candidate of bucket) {
                if (picked.length >= limit) break;
                if (seen.has(candidate)) continue;
                seen.add(candidate);
                picked.push(candidate);
            }
        }
        for (const candidate of list) {
            if (picked.length >= limit) break;
            if (seen.has(candidate)) continue;
            seen.add(candidate);
            picked.push(candidate);
        }
        return picked;
    }

    /**
     * 网络记录。`captured=true` 表示这条请求的同 URL 已经出现在正常模式的
     * 候选快照里；`false` 就是"被过滤/未采纳"的媒体候选——正是开发者
     * "蒙着头改"时最想看到的那部分。请求头/响应头/请求体都按全值记录。
     */
    function networkEntry(record, capturedUrls) {
        const item = record || {};
        const entry = {
            url: fullUrl(item.url),
            urlKind: mediaUrlKind(item.url),
            method: String(item.method || ""),
            type: String(item.type || ""),
            status: toInt(item.status, 0),
            statusLine: clipText(item.statusLine, 200),
            fromCache: item.fromCache === true,
            captured: false,
            requestId: clipText(item.requestId, 200),
            timeStamp: toNumber(item.timeStamp, 0),
            initiator: fullUrl(item.initiator),
            frameId: toInt(item.frameId, -1),
            error: item.error ? clipText(item.error, 200) : "",
            requestBody: summarizeRequestBody(item.requestBody),
            requestHeaders: headerRecords(item.requestHeaders),
            responseHeaders: headerRecords(item.responseHeaders),
            redirects: summarizeRedirects(item.redirects)
        };
        if (capturedUrls && typeof capturedUrls.has === "function" && typeof item.url === "string") {
            entry.captured = capturedUrls.has(item.url);
        }
        return entry;
    }

    function summarizeHtml(html, declaredLength) {
        const full = typeof html === "string" ? html : "";
        const declared = Number.isFinite(Number(declaredLength)) && Number(declaredLength) > full.length
            ? Math.trunc(Number(declaredLength))
            : full.length;
        const value = clipText(full, MAX_HTML_CHARS);
        return {
            html: value,
            htmlLength: declared,
            htmlTruncated: value.length < declared
        };
    }

    /** 组装快照（纯函数；capturedAt 可注入，便于单测固定时间）。 */
    function buildSnapshot(parts) {
        const input = parts || {};
        const candidates = Array.isArray(input.candidates) ? input.candidates : [];
        const capturedUrls = new Set();
        candidates.forEach(candidate => {
            if (candidate && typeof candidate.url === "string" && candidate.url) capturedUrls.add(candidate.url);
        });

        const network = Array.isArray(input.network) ? input.network.slice(-MAX_NETWORK_ENTRIES) : [];
        const normalizedNetwork = network.map(entry => networkEntry(entry, capturedUrls));
        const videos = summarizeVideos(input.videos, MAX_VIDEOS);
        const adapter = summarizeAdapter(input.adapter);
        const html = summarizeHtml(input.html, input.htmlLength);
        return {
            schema: SCHEMA_VERSION,
            client: "extension",
            captureMode: "full",
            capturedAt: input.capturedAt || new Date().toISOString(),
            page: {
                url: fullUrl(input.pageUrl),
                urlHasSensitiveQuery: hasSensitiveQuery(input.pageUrl),
                title: clipText(input.title, MAX_TITLE_LENGTH),
                referrer: fullUrl(input.referrer),
                cookie: clipText(input.cookie, MAX_COOKIE_LENGTH),
                readyState: String(input.readyState || ""),
                visibilityState: String(input.visibilityState || ""),
                audioCount: toInt(input.audioCount, 0),
                frameCount: toInt(input.frameCount, 0),
                html: html.html,
                htmlLength: html.htmlLength,
                htmlTruncated: html.htmlTruncated,
                bodyHtml: clipText(input.bodyHtml, MAX_BODY_CHARS),
                bodyHtmlLength: toInt(input.bodyHtmlLength, 0),
                scripts: urlList(input.scripts, MAX_SCRIPT_URLS),
                iframes: urlList(input.iframes, MAX_IFRAME_URLS),
                globals: summarizeGlobals(input.globals, MAX_GLOBALS),
                domIndex: summarizeDomIndex(input.domIndex),
                storage: summarizeStorage(input.storage),
                performance: summarizePerformance(input.performance, MAX_RESOURCE_ENTRIES),
                userAgent: clipText(input.userAgent, 512)
            },
            adapter: adapter,
            pageData: summarizePageData(input.pageData, input.declaration),
            videos: videos,
            meta: summarizeMetaTags(input.metas, MAX_META_TAGS),
            headers: aggregateHeaderPresence(normalizedNetwork),
            network: normalizedNetwork,
            candidates: {
                total: candidates.length,
                items: sampleCandidates(candidates, MAX_CANDIDATES).map(summarizeCandidate)
            },
            environment: {
                extensionVersion: String(input.extensionVersion || ""),
                // 采集代码版本戳：用来判断"这次采集是不是新扩展产出的"（改了扩展但没在
                // chrome://extensions 重新加载时，采集里仍是旧戳）。每次改采集相关代码就+1。
                captureBuild: "2026-12-05.artwork3",
                tabId: toInt(input.tabId, -1)
            }
        };
    }

    function markTruncated(candidate, source) {
        const truncated = {};
        if (source.pageData && source.pageData.shape && (!candidate.pageData || !candidate.pageData.shape)) {
            truncated.pageDataShape = true;
        }
        if (source.page && candidate.page) {
            if (source.page.html !== candidate.page.html) truncated.pageHtml = candidate.page.html.length;
            const sourceStorage = source.page.storage || {};
            const candidateStorage = candidate.page.storage || {};
            if (sourceStorage.local && candidateStorage.local
                && JSON.stringify(sourceStorage.local) !== JSON.stringify(candidateStorage.local)) {
                truncated.storageLocal = true;
            }
            if (sourceStorage.session && candidateStorage.session
                && JSON.stringify(sourceStorage.session) !== JSON.stringify(candidateStorage.session)) {
                truncated.storageSession = true;
            }
            if (source.page.performance && candidate.page.performance
                && Array.isArray(source.page.performance.items) && Array.isArray(candidate.page.performance.items)
                && candidate.page.performance.items.length !== source.page.performance.items.length) {
                truncated.performance = candidate.page.performance.items.length;
            }
            if (Array.isArray(source.page.scripts) && Array.isArray(candidate.page.scripts)
                && candidate.page.scripts.length !== source.page.scripts.length) {
                truncated.scripts = candidate.page.scripts.length;
            }
            if (Array.isArray(source.page.iframes) && Array.isArray(candidate.page.iframes)
                && candidate.page.iframes.length !== source.page.iframes.length) {
                truncated.iframes = candidate.page.iframes.length;
            }
        }
        if (Array.isArray(source.network) && Array.isArray(candidate.network) && candidate.network.length !== source.network.length) {
            truncated.network = candidate.network.length;
        }
        if (Array.isArray(source.videos) && Array.isArray(candidate.videos) && candidate.videos.length !== source.videos.length) {
            truncated.videos = candidate.videos.length;
        }
        if (source.meta && candidate.meta && Array.isArray(source.meta.items) && Array.isArray(candidate.meta.items)
            && candidate.meta.items.length !== source.meta.items.length) {
            truncated.meta = candidate.meta.items.length;
        }
        if (source.candidates && candidate.candidates && Array.isArray(source.candidates.items)
            && Array.isArray(candidate.candidates.items) && candidate.candidates.items.length !== source.candidates.items.length) {
            truncated.candidates = candidate.candidates.items.length;
        }
        if (Object.keys(truncated).length > 0) candidate.truncated = truncated;
    }

    function shrinkHtml(page, maxChars) {
        if (!page || typeof page.html !== "string") return;
        if (page.html.length > maxChars) {
            page.html = maxChars > 0 ? page.html.slice(0, maxChars) : "";
            page.htmlTruncated = true;
        }
    }

    /** body 单独截断（2026-12-05）：整页 <head> 太肥，body 才是播放器所在，优先保它。 */
    function shrinkBody(page, maxChars) {
        if (!page || typeof page.bodyHtml !== "string") return;
        if (page.bodyHtml.length > maxChars) {
            page.bodyHtml = maxChars > 0 ? page.bodyHtml.slice(0, maxChars) : "";
            page.bodyHtmlTruncated = true;
        }
    }

    function shrinkStorage(section, maxValueChars) {
        if (!section || !Array.isArray(section.items)) return;
        section.items.forEach(item => {
            if (typeof item.value === "string" && item.value.length > maxValueChars) {
                item.value = item.value.slice(0, maxValueChars);
                item.truncated = true;
                section.truncated = true;
            }
        });
    }

    /**
     * 按字节预算裁剪快照。逐级降级而不是直接丢字段：先丢 pageData 形状，
     * 再把 HTML / storage / 请求体这些大字段降级，最后减网络/视频条数；
     * 极端情况下只留最小信息——保证桌面端永远收到合法 JSON。
     */
    function trimSnapshot(snapshot, maxBytes) {
        const limit = Number.isFinite(Number(maxBytes)) && Number(maxBytes) > 0
            ? Math.trunc(Number(maxBytes))
            : MAX_SNAPSHOT_BYTES;
        const source = snapshot && typeof snapshot === "object" ? snapshot : {};

        const strategies = [
            copy => copy,
            copy => {
                if (copy.pageData) delete copy.pageData.shape;
                return copy;
            },
            copy => {
                if (copy.pageData) delete copy.pageData.shape;
                shrinkHtml(copy.page, 64 * 1024);
                shrinkBody(copy.page, 256 * 1024);
                if (copy.page) {
                    shrinkStorage(copy.page.storage && copy.page.storage.local, 1024);
                    shrinkStorage(copy.page.storage && copy.page.storage.session, 1024);
                }
                if (copy.page && copy.page.performance) {
                    copy.page.performance.items = copy.page.performance.items.slice(0, 30);
                }
                copy.network = copy.network.slice(-40);
                return copy;
            },
            copy => {
                if (copy.pageData) delete copy.pageData.shape;
                shrinkHtml(copy.page, 0);
                shrinkBody(copy.page, 128 * 1024);
                if (copy.page) {
                    shrinkStorage(copy.page.storage && copy.page.storage.local, 256);
                    shrinkStorage(copy.page.storage && copy.page.storage.session, 256);
                    if (copy.page.performance) copy.page.performance.items = [];
                }
                copy.network = copy.network.slice(-20).map(entry => {
                    entry.requestBody = null;
                    return entry;
                });
                copy.videos = copy.videos.slice(0, 10);
                copy.meta = { total: copy.meta.total, items: copy.meta.items.slice(0, 10) };
                copy.candidates = { total: copy.candidates.total, items: copy.candidates.items.slice(0, 20) };
                return copy;
            },
            copy => {
                copy.pageData = {
                    declared: Boolean(copy.pageData && copy.pageData.declared),
                    ok: false,
                    reason: "trimmed"
                };
                copy.page = copy.page || {};
                copy.page.html = "";
                copy.page.htmlTruncated = true;
                if (copy.page.storage) {
                    ['local', 'session'].forEach(name => {
                        const section = copy.page.storage[name];
                        if (!section || !Array.isArray(section.items)) return;
                        section.items = section.items.map(item => ({
                            key: item.key,
                            value: "",
                            valueLength: item.valueLength,
                            truncated: true
                        }));
                        section.truncated = true;
                    });
                }
                if (copy.page.performance) copy.page.performance.items = [];
                copy.network = [];
                copy.videos = [];
                copy.meta = { total: 0, items: [] };
                copy.candidates = { total: copy.candidates.total, items: [] };
                return copy;
            }
        ];

        for (let level = 0; level < strategies.length; level += 1) {
            const copy = JSON.parse(JSON.stringify(source));
            const candidate = strategies[level](copy);
            markTruncated(candidate, source);
            const json = JSON.stringify(candidate);
            const bytes = byteLength(json);
            if (bytes <= limit) {
                return { json: json, bytes: bytes, truncated: Boolean(candidate.truncated), level: level };
            }
        }

        const minimal = {
            schema: SCHEMA_VERSION,
            client: "extension",
            capturedAt: source.capturedAt || new Date().toISOString(),
            truncated: { level: "minimal" }
        };
        const json = JSON.stringify(minimal);
        return { json: json, bytes: byteLength(json), truncated: true, level: strategies.length };
    }

    /** chrome.storage.local 里的值 → 开关状态（兼容布尔与对象两种历史形状）。 */
    function isEnabledValue(value) {
        if (value === true) return true;
        return Boolean(value && typeof value === "object" && value.enabled === true);
    }

    /** 开关状态 → 落 chrome.storage.local 的值。 */
    function toggleValue(enabled, now) {
        return {
            enabled: enabled === true,
            updatedAt: typeof now === "number" ? now : Date.now()
        };
    }

    return {
        SCHEMA_VERSION: SCHEMA_VERSION,
        STORAGE_KEY: STORAGE_KEY,
        API_PATH: API_PATH,
        MAX_SNAPSHOT_BYTES: MAX_SNAPSHOT_BYTES,
        MAX_NETWORK_ENTRIES: MAX_NETWORK_ENTRIES,
        MAX_CANDIDATES: MAX_CANDIDATES,
        MAX_VIDEOS: MAX_VIDEOS,
        MAX_META_TAGS: MAX_META_TAGS,
        MAX_URL_LENGTH: MAX_URL_LENGTH,
        MAX_TITLE_LENGTH: MAX_TITLE_LENGTH,
        MAX_COOKIE_LENGTH: MAX_COOKIE_LENGTH,
        MAX_HEADER_VALUE_LENGTH: MAX_HEADER_VALUE_LENGTH,
        MAX_HEADERS_PER_REQUEST: MAX_HEADERS_PER_REQUEST,
        MAX_REQUEST_BODY_BYTES: MAX_REQUEST_BODY_BYTES,
        MAX_REDIRECTS: MAX_REDIRECTS,
        MAX_HTML_CHARS: MAX_HTML_CHARS,
        MAX_STORAGE_ITEMS: MAX_STORAGE_ITEMS,
        MAX_STORAGE_VALUE_CHARS: MAX_STORAGE_VALUE_CHARS,
        MAX_STORAGE_TOTAL_CHARS: MAX_STORAGE_TOTAL_CHARS,
        MAX_SCRIPT_URLS: MAX_SCRIPT_URLS,
        MAX_IFRAME_URLS: MAX_IFRAME_URLS,
        MAX_GLOBALS: MAX_GLOBALS,
        MAX_RESOURCE_ENTRIES: MAX_RESOURCE_ENTRIES,
        MAX_META_CONTENT_LENGTH: MAX_META_CONTENT_LENGTH,
        MAX_BUFFERED_RANGES: MAX_BUFFERED_RANGES,
        REDACTED: REDACTED,
        META_KEYS: META_KEYS,
        SENSITIVE_QUERY_TOKENS: SENSITIVE_QUERY_TOKENS,
        isSensitiveQueryKey: isSensitiveQueryKey,
        hasSensitiveQuery: hasSensitiveQuery,
        fullUrl: fullUrl,
        sanitizeUrl: sanitizeUrl,
        mediaUrlKind: mediaUrlKind,
        describeMediaUrl: describeMediaUrl,
        headerRecords: headerRecords,
        headerPresence: headerPresence,
        aggregateHeaderPresence: aggregateHeaderPresence,
        summarizeRequestBody: summarizeRequestBody,
        summarizeRedirects: summarizeRedirects,
        summarizeVideo: summarizeVideo,
        summarizeVideos: summarizeVideos,
        summarizeMetaTags: summarizeMetaTags,
        summarizeStorage: summarizeStorage,
        summarizePerformance: summarizePerformance,
        summarizeGlobals: summarizeGlobals,
        shapeOf: shapeOf,
        summarizePageData: summarizePageData,
        summarizeAdapter: summarizeAdapter,
        summarizeCandidate: summarizeCandidate,
        networkEntry: networkEntry,
        buildSnapshot: buildSnapshot,
        trimSnapshot: trimSnapshot,
        isEnabledValue: isEnabledValue,
        toggleValue: toggleValue
    };
});
