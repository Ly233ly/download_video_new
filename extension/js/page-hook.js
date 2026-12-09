// 页面 hook（MAIN world，document_start，所有帧）：把页面自己发出的 JSON API 响应
// 转交给内容脚本，再由声明数据（adapter.json 的 pageData.hooks）解析出媒体直链。
//
// 为什么需要它：有些站点的直链只出现在页面自己的签名接口响应里（请求带页面 JS 生成
// 的签名，扩展无法复现，纯 HTTP 请求会被拒绝）。这里不做任何站点判断、不看响应内容
// 字段名，只做两件事：按配置里的 URL 匹配串拦截、把命中的 JSON 原样 postMessage 出去。
//
// 配置由内容脚本在适配器加载后通过 window.postMessage 下发；未下发前 patterns 为空，
// 此时不碰任何响应（普通页面零开销）。任何异常都静默丢弃：页面 hook 失败不能影响
// 页面自身的请求与业务逻辑。
(() => {
    "use strict";

    const CONFIG_MESSAGE = "liudi-page-hook-config";
    const DATA_MESSAGE = "liudi-page-hook-data";
    const READY_MESSAGE = "liudi-page-hook-ready";
    const MAX_PATTERNS = 16;
    const MAX_PATTERN_LENGTH = 300;
    // 1 MiB 原来会把抖音 `module/feed` 这类列表接口整段丢掉（一屏多条 aweme 的
    // play_addr 加起来远超 1 MiB），于是声明通道永远收不到 feed 响应。放宽到 8 MiB：
    // 仍然有上限，不会让超大响应拖垮页面，但足以覆盖信息流列表。
    const MAX_RESPONSE_CHARS = 8 << 20;
    const MAX_URL_LENGTH = 4096;
    // 页面上下文里的私有标记：防止被注入两次时重复 hook。
    const MARK = "__liudiPageHook";
    const URL_MARK = "__liudiPageHookUrl";

    try {
        if (window[MARK]) return;
        window[MARK] = true;
    } catch (_error) {
        return;
    }

    let patterns = [];

    /** 配置整形：只接受非空、限长的字符串，去重并封顶。 */
    function normalizePatterns(value) {
        const list = Array.isArray(value) ? value : [];
        const result = [];
        for (const item of list) {
            if (result.length >= MAX_PATTERNS) break;
            const text = String(item === undefined || item === null ? "" : item).trim();
            if (!text || text.length > MAX_PATTERN_LENGTH) continue;
            if (!result.includes(text)) result.push(text);
        }
        return result;
    }

    /** 响应地址是否命中配置的匹配串（子串匹配，与两端的声明语义一致）。 */
    function matched(url) {
        if (!patterns.length) return false;
        const text = String(url || "");
        if (!text) return false;
        for (const pattern of patterns) {
            if (text.indexOf(pattern) >= 0) return true;
        }
        return false;
    }

    /** 把命中的响应发布给内容脚本；只发对象（JSON 根为对象/数组），其余丢弃。 */
    function publish(url, payload) {
        try {
            if (!payload || typeof payload !== "object") return;
            const address = String(url || "");
            if (!address || address.length > MAX_URL_LENGTH) return;
            window.postMessage({ type: DATA_MESSAGE, url: address, payload }, "*");
        } catch (_error) {
            // 静默：发布失败不影响页面。
        }
    }

    /** 解析响应文本；超限或非 JSON 返回 null。 */
    function parseJson(text) {
        if (typeof text !== "string" || !text || text.length > MAX_RESPONSE_CHARS) return null;
        try {
            const parsed = JSON.parse(text);
            return parsed && typeof parsed === "object" ? parsed : null;
        } catch (_error) {
            return null;
        }
    }

    /** 从请求参数里取响应地址（字符串 / URL / Request 对象）。 */
    function requestUrlOf(input) {
        try {
            if (typeof input === "string") return input;
            if (input && typeof input === "object" && typeof input.url === "string") return input.url;
            if (typeof URL === "function" && input instanceof URL) return input.href;
        } catch (_error) {
            // 静默：取不到地址就当不匹配。
        }
        return "";
    }

    // ——— XMLHttpRequest ———
    const XHR = window.XMLHttpRequest;
    if (XHR && XHR.prototype && typeof XHR.prototype.open === "function" && typeof XHR.prototype.send === "function") {
        const originalOpen = XHR.prototype.open;
        const originalSend = XHR.prototype.send;

        XHR.prototype.open = function open(method, url) {
            try {
                this[URL_MARK] = String(url === undefined || url === null ? "" : url);
            } catch (_error) {
                // 静默：记不下地址就不拦截这条请求。
            }
            return originalOpen.apply(this, arguments);
        };

        XHR.prototype.send = function send() {
            try {
                const url = this[URL_MARK];
                if (matched(url)) {
                    this.addEventListener("load", () => {
                        try {
                            const text = responseTextOf(this);
                            const payload = parseJson(text);
                            if (payload) publish(this.responseURL || url, payload);
                        } catch (_error) {
                            // 静默：读不到/不是 JSON 就不发布。
                        }
                    });
                }
            } catch (_error) {
                // 静默：hook 失败不能影响页面请求。
            }
            return originalSend.apply(this, arguments);
        };
    }

    /** 从 XHR 读响应文本；responseType 非文本（blob/arraybuffer）时放弃。 */
    function responseTextOf(xhr) {
        try {
            if (xhr.responseType === "" || xhr.responseType === "text") {
                return String(xhr.responseText === undefined || xhr.responseText === null ? "" : xhr.responseText);
            }
            if (xhr.responseType === "json" && xhr.response && typeof xhr.response === "object") {
                return JSON.stringify(xhr.response);
            }
        } catch (_error) {
            // 静默
        }
        return "";
    }

    // ——— fetch ———
    const originalFetch = window.fetch;
    if (typeof originalFetch === "function") {
        window.fetch = function fetch(input, init) {
            const url = requestUrlOf(input);
            if (!matched(url)) return originalFetch.apply(this, arguments);
            const result = originalFetch.apply(this, arguments);
            try {
                result.then((response) => {
                    try {
                        if (!response || response.ok === false) return;
                        const contentType = response.headers && typeof response.headers.get === "function"
                            ? String(response.headers.get("content-type") || "")
                            : "";
                        // 只处理 JSON 响应：HTML / 二进制响应不是声明通道的目标。
                        if (contentType && !/json/i.test(contentType)) return;
                        const finalUrl = typeof response.url === "string" && response.url ? response.url : url;
                        response.clone().text().then((text) => {
                            const payload = parseJson(text);
                            if (payload) publish(finalUrl, payload);
                        }).catch(() => {
                            // 静默
                        });
                    } catch (_error) {
                        // 静默
                    }
                }).catch(() => {
                    // 静默：请求失败与 hook 无关。
                });
            } catch (_error) {
                // 静默
            }
            return result;
        };
    }

    // ——— 配置下发 ———
    window.addEventListener("message", (event) => {
        try {
            if (event.source !== window) return;
            const data = event.data;
            if (!data || data.type !== CONFIG_MESSAGE) return;
            patterns = normalizePatterns(data.patterns);
        } catch (_error) {
            // 静默
        }
    }, false);

    // 通知内容脚本 hook 已就绪：内容脚本可能比本脚本晚注入（注册监听前错过 ready），
    // 因此收到 ready 后必须重发一次配置（内容脚本侧同样在初始化时主动下发兜底）。
    try {
        window.postMessage({ type: READY_MESSAGE }, "*");
    } catch (_error) {
        // 静默
    }
})();
