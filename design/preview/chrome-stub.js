/*
 * `chrome.*` 桩（chrome-stub.js）
 *
 * 必须在 `extension/js/eagle-bridge-ui.js` 之前执行：ui.js 只用 callback /
 * promise 两种风格的 `chrome` API，这里全部按"异步回调"应答，模拟真实扩展
 * 消息通道的时序（同步回调会让候选/连接的刷新顺序与真实弹窗不同）。
 *
 * 应答来源：`globalThis.__PREVIEW_FIXTURES`（fixtures.js，按 URL 的
 * `?state=video|single|batch|empty|task|settings` 选择夹具）。
 *
 * 已覆盖 ui.js 实际使用到的接口（grep 自 extension/js/eagle-bridge-ui.js）：
 *   chrome.runtime.getURL / sendMessage / lastError / getManifest / onMessage
 *   chrome.tabs.query / create
 *   chrome.storage.local.get / set + chrome.storage.onChanged
 * 另外 `__PREVIEW_SENT` 记录 ui.js 发出的全部 payload，供验收脚本排查
 * "消息名对不上" 这类问题（不参与断言）。
 */
(function () {
    "use strict";

    const fixtureName = (() => {
        try {
            return new URLSearchParams(globalThis.location.search).get("state") || "video";
        } catch (_error) {
            return "video";
        }
    })();

    const fixtures = globalThis.__PREVIEW_FIXTURES;
    const fixture = fixtures && typeof fixtures.get === "function"
        ? fixtures.get(fixtureName)
        : {
            tab: { id: 1, title: "预览", url: "https://example.com/" },
            snapshot: {},
            plans: [],
            health: { connection: "connected", desktopAvailable: true, eagleAvailable: false, version: "2.0.0", apiProtocol: 1 },
            previews: {}
        };

    const sent = [];
    globalThis.__PREVIEW_SENT = sent;
    globalThis.__PREVIEW_FIXTURE_NAME = fixtureName;

    const storageValues = {
        // ui.js 启动时读一次开发者调试开关；默认关闭（与真实默认一致）。
        liudiDebugCapture: { enabled: false, updatedAt: 0 }
    };
    const storageListeners = [];
    const messageListeners = [];

    const clone = value => {
        try {
            return JSON.parse(JSON.stringify(value));
        } catch (_error) {
            return value;
        }
    };

    function dispatchStorage(changes) {
        for (const listener of storageListeners.slice()) {
            try { listener(changes, "local"); } catch (_error) { /* 夹具不应打断页面 */ }
        }
    }

    function respond(payload) {
        // 传统通道（background.js 的原始应答，没有 {ok,data} 外壳）。
        if (payload && payload.Message === "getAllData") {
            return { [String(fixture.tab.id)]: fixture.snapshot[String(fixture.tab.id)] || [] };
        }
        if (payload && payload.Message === "getMediaPreviews") {
            return { ...fixture.previews };
        }
        if (payload && (payload.Message === "clearData" || payload.Message === "ClearIcon")) {
            return { ok: true, data: {} };
        }
        if (payload && payload.Message === "getHealth") {
            return { ok: true, data: fixture.health, ...fixture.health };
        }
        // eagleBridge 通道（eagle-bridge.js / background.js 的 {ok,data} 外壳）。
        const action = payload && payload.eagleBridge;
        if (action === "connect") {
            return { ok: true, data: fixture.health, ...fixture.health };
        }
        if (action === "plans") {
            return { ok: true, data: { items: clone(fixture.plans), total: fixture.plans.length } };
        }
        if (action === "ensureDiscovery") {
            return { ok: true, data: { enabled: false, reason: "preview-fixture" } };
        }
        if (action === "clearData" || action === "clearMedia") {
            return { ok: true, data: {} };
        }
        // 其余动作（createPlan/stopPlan/retryPlan/removePlan/openPlanOutput/
        // importPlan/writeMode/debugCapture/openFolder 等）：一律成功空数据，
        // 验收脚本不触发这些动作；即使触发也不应打断渲染。
        return { ok: true, data: {} };
    }

    function sendMessage(payload, callback) {
        sent.push(clone(payload));
        let response;
        try {
            response = respond(payload);
        } catch (error) {
            response = { ok: false, error: String(error && error.message ? error.message : error) };
        }
        if (typeof callback === "function") {
            // 真实扩展通道是异步的；`lastError` 在应答里读。
            setTimeout(() => {
                chrome.runtime.lastError = undefined;
                callback(clone(response));
            }, 0);
            return undefined;
        }
        return Promise.resolve(clone(response));
    }

    function getURL(path) {
        const relative = String(path || "").replace(/^\/+/, "");
        try {
            // preview 页里 document.baseURI 指向 extension/（见 popup-preview.html 的 <base>）。
            return new URL(relative, document.baseURI).href;
        } catch (_error) {
            return relative;
        }
    }

    function tabsQuery(_queryInfo, callback) {
        const list = [clone(fixture.tab)];
        if (typeof callback === "function") {
            setTimeout(() => callback(list), 0);
            return undefined;
        }
        return Promise.resolve(list);
    }

    function storageGet(keys, callback) {
        const result = {};
        if (keys === null || keys === undefined) {
            Object.assign(result, clone(storageValues));
        } else if (typeof keys === "string") {
            if (keys in storageValues) result[keys] = clone(storageValues[keys]);
        } else if (Array.isArray(keys)) {
            for (const key of keys) if (key in storageValues) result[key] = clone(storageValues[key]);
        } else if (typeof keys === "object") {
            for (const [key, fallback] of Object.entries(keys)) {
                result[key] = key in storageValues ? clone(storageValues[key]) : fallback;
            }
        }
        if (typeof callback === "function") {
            setTimeout(() => callback(result), 0);
            return undefined;
        }
        return Promise.resolve(result);
    }

    function storageSet(items, callback) {
        const changes = {};
        for (const [key, value] of Object.entries(items || {})) {
            changes[key] = { oldValue: clone(storageValues[key]), newValue: clone(value) };
            storageValues[key] = clone(value);
        }
        if (Object.keys(changes).length) setTimeout(() => dispatchStorage(changes), 0);
        if (typeof callback === "function") {
            setTimeout(callback, 0);
            return undefined;
        }
        return Promise.resolve();
    }

    const chrome = {
        runtime: {
            lastError: undefined,
            id: "preview-fixture-extension",
            getURL,
            getManifest() {
                return {
                    manifest_version: 3,
                    name: "留底浏览器扩展（预览夹具）",
                    version: fixture.health.version || "2.0.0"
                };
            },
            sendMessage,
            onMessage: {
                addListener(listener) { if (typeof listener === "function") messageListeners.push(listener); },
                removeListener(listener) {
                    const index = messageListeners.indexOf(listener);
                    if (index >= 0) messageListeners.splice(index, 1);
                },
                hasListener(listener) { return messageListeners.includes(listener); }
            },
            onConnect: { addListener() {} },
            connect() {
                throw new Error("preview stub: chrome.runtime.connect is not available");
            }
        },
        tabs: {
            query: tabsQuery,
            create(_info, callback) {
                const created = { id: 2, title: "预览", url: (_info && _info.url) || "https://example.com/" };
                if (typeof callback === "function") { setTimeout(() => callback(created), 0); return undefined; }
                return Promise.resolve(created);
            },
            update(_tabId, _info, callback) {
                if (typeof callback === "function") { setTimeout(() => callback(clone(fixture.tab)), 0); return undefined; }
                return Promise.resolve(clone(fixture.tab));
            },
            sendMessage(_tabId, _payload, callback) {
                if (typeof callback === "function") { setTimeout(() => callback({ ok: true }), 0); return undefined; }
                return Promise.resolve({ ok: true });
            }
        },
        storage: {
            local: {
                get: storageGet,
                set: storageSet,
                remove(keys, callback) {
                    for (const key of Array.isArray(keys) ? keys : [keys]) delete storageValues[key];
                    if (typeof callback === "function") { setTimeout(callback, 0); return undefined; }
                    return Promise.resolve();
                },
                clear(callback) {
                    for (const key of Object.keys(storageValues)) delete storageValues[key];
                    if (typeof callback === "function") { setTimeout(callback, 0); return undefined; }
                    return Promise.resolve();
                }
            },
            onChanged: {
                addListener(listener) { if (typeof listener === "function") storageListeners.push(listener); },
                removeListener(listener) {
                    const index = storageListeners.indexOf(listener);
                    if (index >= 0) storageListeners.splice(index, 1);
                }
            }
        },
        i18n: {
            getMessage(key) { return String(key || ""); },
            getUILanguage() { return "zh-CN"; }
        }
    };

    globalThis.chrome = chrome;

    /** 验收脚本可用：向 ui.js 的 chrome.runtime.onMessage 监听器推一条消息。 */
    globalThis.__PREVIEW_EMIT = message => {
        for (const listener of messageListeners.slice()) {
            try { listener(clone(message), {}, () => undefined); } catch (_error) { /* ignore */ }
        }
    };
})();
