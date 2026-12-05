"use strict";

/*
 * 轮播帖「帖子内视频」序号（`mediaIndex` / `mediaCount`）的整条接线测试。
 *
 * 背景（2026-12-05）：候选引擎已给 pageData hook 候选带上 `mediaIndex`（该视频在
 * 父帖视频里的 1-based 序号）/ `mediaCount`（父帖视频总数）；弹窗侧也已按这两个
 * 字段拆分「视频 N/M」并做 `_2` 文件命名。但真实链路曾断在两处：
 *   - content-script.js 上报时组装的 `mediaMeta` 没带这两个字段；
 *   - background.js 的 `info` 白名单没放行，候选缓存里永远缺这两个字段。
 * 于是弹窗拿到的候选永远 1/1，轮播列表不出现。
 *
 * 本测试用**真实源码**（vm 沙箱 + 假 chrome / 假页面，和 test_frame_pagedata.js、
 * test_candidate_snapshot_channel.js 同一套做法）锁定整条线：
 *   1) background.js 的 `mediaMetaInfoFields` 白名单：合法 1..100 且
 *      `mediaIndex <= mediaCount` 才保留；非法值（0、index > count、字符串等）
 *      整对丢弃、不抛错；
 *   2) content-script.js 收到页面 hook 响应后，`addMedia` 的 `mediaMeta` 带正确
 *      序号；把这些消息喂给白名单 → `boundedMediaSnapshot` → popup 的
 *      `normalizeCandidate` / `groupMediaEntries`，断言最终快照里仍是 1/3..3/3；
 *   3) 缺字段的旧候选退化成 1/1，不报错、不出现 NaN。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const REPO_ROOT = path.join(__dirname, "..", "..");
const EXTENSION_ROOT = path.join(REPO_ROOT, "extension");
const CONTENT_SCRIPT_PATH = path.join(EXTENSION_ROOT, "js", "content-script.js");
const BACKGROUND_PATH = path.join(EXTENSION_ROOT, "js", "background.js");
const CONTENT_SCRIPT_SOURCE = fs.readFileSync(CONTENT_SCRIPT_PATH, "utf8");
const BACKGROUND_SOURCE = fs.readFileSync(BACKGROUND_PATH, "utf8");
const CANDIDATE_LOGIC = require(path.join(EXTENSION_ROOT, "js", "eagle-bridge-candidate-logic.js"));
const UI_LOGIC = require(path.join(EXTENSION_ROOT, "js", "eagle-bridge-ui-logic.js"));
const LOGIC_PATH = path.join(EXTENSION_ROOT, "js", "eagle-bridge-candidate-logic.js");

/* =====================================================================
 * 1. background.js：mediaMeta 白名单（真实 SW 源码 + 假 chrome）
 *
 * 假 chrome 的搭建方式沿用 test_candidate_snapshot_channel.js：足够让真实
 * background.js 在 vm 里完整执行（注册监听器 / 初始化缓存），从而直接调用
 * 顶层函数 `mediaMetaInfoFields`。
 * ===================================================================== */

function event() {
    const listeners = [];
    return {
        listeners,
        addListener(fn) { if (typeof fn === "function") listeners.push(fn); },
        removeListener(fn) {
            const index = listeners.indexOf(fn);
            if (index >= 0) listeners.splice(index, 1);
        },
        hasListener(fn) { return listeners.includes(fn); }
    };
}

// 未知属性一律给出"既能调用又像命名空间"的占位，避免 SW 因缺 API 直接崩掉。
function placeholder(name) {
    const fn = function () { return undefined; };
    return new Proxy(fn, {
        get(target, property) {
            if (property === "then" || property === Symbol.toPrimitive) return undefined;
            if (property in target) return target[property];
            if (typeof property !== "string") return undefined;
            const value = placeholder(`${name}.${property}`);
            target[property] = value;
            return value;
        }
    });
}

function loadServiceWorker() {
    const runtimeOnMessage = event();
    const sessionStore = {};
    const localStore = { captureOptions: { enable: true, Ext: [], Type: [], Regex: [] } };
    const storageChanged = event();

    const storageArea = store => ({
        get(keys, callback) {
            const result = {};
            if (keys === null || keys === undefined) {
                Object.assign(result, store);
            } else if (typeof keys === "string") {
                result[keys] = store[keys];
            } else if (Array.isArray(keys)) {
                keys.forEach(key => { result[key] = store[key]; });
            } else {
                Object.entries(keys).forEach(([key, fallback]) => {
                    result[key] = key in store ? store[key] : fallback;
                });
            }
            if (typeof callback === "function") callback(result);
        },
        set(items, callback) { Object.assign(store, items); if (typeof callback === "function") callback(); },
        remove(keys, callback) {
            (Array.isArray(keys) ? keys : [keys]).forEach(key => { delete store[key]; });
            if (typeof callback === "function") callback();
        },
        clear(callback) {
            Object.keys(store).forEach(key => { delete store[key]; });
            if (typeof callback === "function") callback();
        }
    });

    const sandbox = {
        console,
        setTimeout,
        clearTimeout,
        setInterval,
        clearInterval,
        URL,
        URLSearchParams,
        TextDecoder,
        TextEncoder,
        atob: value => Buffer.from(String(value), "base64").toString("binary"),
        btoa: value => Buffer.from(String(value), "binary").toString("base64"),
        fetch: () => Promise.reject(new Error("离线测试不联网")),
        navigator: { userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36" },
        chrome: {
            runtime: {
                id: "cfefnmhhollflbhgbdmphgnpeaeipfil",
                lastError: undefined,
                getManifest: () => ({ version: "2.0.0" }),
                getURL: value => `chrome-extension://cfefnmhhollflbhgbdmphgnpeaeipfil/${String(value || "").replace(/^\//, "")}`,
                getPlatformInfo: callback => callback && callback({ os: "win", arch: "x86-64" }),
                sendMessage: () => undefined,
                onMessage: runtimeOnMessage,
                onConnect: event(),
                onInstalled: event(),
                onStartup: event(),
                onSuspend: event()
            },
            storage: { local: storageArea(localStore), session: storageArea(sessionStore), onChanged: storageChanged },
            tabs: {
                onActivated: event(),
                onUpdated: event(),
                onRemoved: event(),
                onCreated: event(),
                query: (info, callback) => callback && callback([]),
                get: (tabId, callback) => callback && callback({ id: Number(tabId) || 9, url: "https://example.test/", windowId: 1 }),
                sendMessage: () => undefined
            },
            webRequest: {
                onBeforeRequest: event(),
                onSendHeaders: event(),
                onResponseStarted: event(),
                onErrorOccurred: event(),
                onCompleted: event(),
                OnBeforeSendHeadersOptions: { EXTRA_HEADERS: "extraHeaders" }
            },
            webNavigation: {
                onBeforeNavigate: event(),
                onHistoryStateUpdated: event(),
                onReferenceFragmentUpdated: event(),
                onCommitted: event()
            },
            alarms: { onAlarm: event(), create: () => undefined, clear: () => undefined, clearAll: () => undefined },
            action: {
                setIcon: () => undefined,
                setBadgeText: () => undefined,
                setBadgeBackgroundColor: () => undefined,
                setTitle: () => undefined,
                onClicked: event()
            },
            windows: { onFocusChanged: event(), WINDOW_ID_NONE: -1, getAll: (info, callback) => callback && callback([]) },
            sidePanel: { setPanelBehavior: () => Promise.resolve() },
            scripting: { executeScript: () => Promise.resolve([]) },
            i18n: { getMessage: key => String(key || "") },
            permissions: placeholder("permissions")
        },
        sessionStore
    };
    sandbox.self = sandbox;
    sandbox.globalThis = sandbox;

    const context = vm.createContext(sandbox);
    sandbox.importScripts = (...urls) => {
        urls.forEach(url => {
            const file = path.join(EXTENSION_ROOT, String(url).replace(/^\//, ""));
            vm.runInContext(fs.readFileSync(file, "utf8"), context, { filename: file });
        });
    };

    const entry = path.join(EXTENSION_ROOT, "js", "background.js");
    vm.runInContext(fs.readFileSync(entry, "utf8"), context, { filename: entry });

    return { sandbox };
}

const worker = loadServiceWorker();
const whitelist = (meta, frameId = 0) => worker.sandbox.mediaMetaInfoFields(meta, frameId);
const hasOwn = (target, key) => Object.prototype.hasOwnProperty.call(target, key);

{
    // —— A1 合法序号：同帖 3 个视频的 1/3、2/3、3/3 原样保留 ——
    for (let mediaIndex = 1; mediaIndex <= 3; mediaIndex += 1) {
        const fields = whitelist({ role: "video", mediaIndex, mediaCount: 3 });
        assert.strictEqual(fields.mediaIndex, mediaIndex, `mediaIndex=${mediaIndex} 必须保留`);
        assert.strictEqual(fields.mediaCount, 3, `mediaIndex=${mediaIndex} 的 mediaCount 必须保留`);
    }
    // 非轮播（1/1）与上限边界同样合法。
    assert.deepStrictEqual(
        [whitelist({ mediaIndex: 1, mediaCount: 1 }).mediaIndex, whitelist({ mediaIndex: 1, mediaCount: 1 }).mediaCount],
        [1, 1],
        "非轮播 1/1 合法"
    );
    const boundary = whitelist({ mediaIndex: 100, mediaCount: 100 });
    assert.deepStrictEqual([boundary.mediaIndex, boundary.mediaCount], [100, 100], "1..100 的边界值合法");
    console.log("A1 合法 mediaIndex/mediaCount 通过白名单 OK");
}

{
    // —— A2 白名单的旧字段语义没被这次收口改变 ——
    const fields = whitelist({
        role: "video",
        streamId: "post-1:2:video:1080p",
        title: "轮播标题",
        label: "1080P",
        codec: "avc1.640028",
        width: 1920,
        height: 1080,
        frameRate: "30",
        bitrate: 5000000,
        duration: 12,
        thumbnailUrl: "https://cdn.example.invalid/cover.jpg",
        groupKey: "post-1",
        availableQualities: ["1080P", "720P", "bogus"],
        qualitySource: "page_hook",
        drm: false,
        estimatedSize: 1024,
        mediaIndex: 2,
        mediaCount: 3
    });
    assert.strictEqual(fields.role, "video");
    assert.strictEqual(fields.streamId, "post-1:2:video:1080p");
    assert.strictEqual(fields.title, "轮播标题");
    assert.strictEqual(fields.label, "1080P");
    assert.strictEqual(fields.videoWidth, 1920);
    assert.strictEqual(fields.videoHeight, 1080);
    assert.strictEqual(fields.duration, 12);
    assert.strictEqual(fields.size, 1024, "estimatedSize 仍映射到 info.size");
    assert.strictEqual(fields.groupKey, "frame-0:post-1", "groupKey 仍带帧前缀");
    assert.deepStrictEqual(fields.availableQualities, ["1080P", "720P"], "画质白名单过滤不变");
    assert.strictEqual(fields.qualitySource, "page_hook");
    assert.strictEqual(fields.drm, false);
    assert.strictEqual(fields.mediaIndex, 2);
    assert.strictEqual(fields.mediaCount, 3);
    console.log("A2 既有白名单字段语义不变 OK");
}

{
    // —— A3 非法值整对丢弃：不报错、且两个字段都不写 ——
    const invalidCases = [
        [{ mediaIndex: 0, mediaCount: 3 }, "mediaIndex=0"],
        [{ mediaIndex: 4, mediaCount: 3 }, "mediaIndex > mediaCount"],
        [{ mediaIndex: -1, mediaCount: 3 }, "mediaIndex 负数"],
        [{ mediaIndex: "2", mediaCount: "3" }, "字符串"],
        [{ mediaIndex: "2", mediaCount: 3 }, "单个字符串"],
        [{ mediaIndex: 1.5, mediaCount: 3 }, "mediaIndex 非整数"],
        [{ mediaIndex: 1, mediaCount: 3.5 }, "mediaCount 非整数"],
        [{ mediaIndex: 1, mediaCount: 0 }, "mediaCount=0"],
        [{ mediaIndex: 1, mediaCount: 101 }, "mediaCount 超上限"],
        [{ mediaIndex: 101, mediaCount: 101 }, "mediaIndex 超上限"],
        [{ mediaIndex: 2, mediaCount: undefined }, "mediaCount 缺失"],
        [{ mediaIndex: undefined, mediaCount: 3 }, "mediaIndex 缺失"],
        [{ mediaIndex: null, mediaCount: null }, "null"],
        [{ mediaIndex: NaN, mediaCount: 3 }, "NaN"]
    ];
    for (const [meta, label] of invalidCases) {
        let fields = null;
        assert.doesNotThrow(() => { fields = whitelist(meta); }, `${label} 不得抛错`);
        assert.strictEqual(hasOwn(fields, "mediaIndex"), false, `${label}：mediaIndex 必须丢弃`);
        assert.strictEqual(hasOwn(fields, "mediaCount"), false, `${label}：mediaCount 必须丢弃`);
    }
    console.log("A3 非法 mediaIndex/mediaCount 整对丢弃且不报错 OK");
}

{
    // —— A4 旧候选（完全没这两个字段）：白名单不写、不产生 NaN ——
    const fields = whitelist({ role: "video", title: "旧候选", qualitySource: "page_hook" });
    assert.strictEqual(hasOwn(fields, "mediaIndex"), false, "缺失时不得凭空写 mediaIndex");
    assert.strictEqual(hasOwn(fields, "mediaCount"), false, "缺失时不得凭空写 mediaCount");
    console.log("A4 旧候选缺失字段不报错 OK");
}

/* =====================================================================
 * 2. content-script.js：页面 hook 响应 → addMedia 的 mediaMeta
 *
 * 假页面环境沿用 test_frame_pagedata.js：vm 里跑真实 content-script.js，
 * 假适配器声明一条 pageData hook（父帖 3 个视频元素，与轮播声明同形状）。
 * ===================================================================== */

const FAKE_HOST = "fixture.example";
const PAGE_URL = `https://${FAKE_HOST}/carousel/1`;
const RESPONSE_URL = `https://${FAKE_HOST}/api/detail?id=1`;
const PAGE_HOOK_DATA_MESSAGE = "liudi-page-hook-data";

// 同帖轮播：父帖 detail 下 items[] 有 3 个视频元素（引擎会给 1/3、2/3、3/3）。
const CAROUSEL_PAYLOAD = {
    detail: {
        id: "post-1",
        caption: "轮播标题",
        items: [
            { video: { url: "https://cdn.example.invalid/video-1.mp4" } },
            { video: { url: "https://cdn.example.invalid/video-2.mp4" } },
            { video: { url: "https://cdn.example.invalid/video-3.mp4" } }
        ]
    }
};

const FAKE_HOOK_ADAPTER = {
    id: "fixture",
    match: { hosts: [FAKE_HOST], priority: 0 },
    pageData: {
        hooks: [{
            urlPattern: "api/detail",
            itemsPath: "detail.items[]",
            titlePaths: ["caption"],
            groupKeyPaths: ["id"],
            streams: [{ role: "video", path: "video", urlPaths: ["url"], ext: "mp4" }]
        }]
    }
};

/**
 * 最小页面环境：vm 保证 content-script.js 以完整 IIFE 运行（等价浏览器注入），
 * 适配器逻辑用真实的 eagle-bridge-candidate-logic.js（Node require）。
 */
function createContentScriptHarness(options = {}) {
    const hostname = options.hostname || FAKE_HOST;
    const href = options.href || PAGE_URL;
    const adapters = options.adapters === undefined ? [FAKE_HOOK_ADAPTER] : options.adapters;

    const state = {
        adapters,
        sent: [],
        inbox: [],
        docListeners: {},
        windowListeners: {},
        timers: new Map(),
        timerSequence: 0,
        intervals: new Map(),
        videoQueries: 0
    };

    const location = {
        href,
        hostname,
        origin: new URL(href).origin,
        protocol: new URL(href).protocol
    };

    const document = {
        readyState: "complete",
        title: "fixture-title",
        documentElement: { querySelectorAll: () => [] },
        addEventListener(type, listener, eventOptions) {
            const entry = { listener, once: Boolean(eventOptions && eventOptions.once) };
            (state.docListeners[type] = state.docListeners[type] || []).push(entry);
        },
        querySelector: () => null,
        querySelectorAll(selector) {
            if (String(selector) === "video") state.videoQueries += 1;
            return [];
        },
        getElementById: () => null,
        createElement: () => ({
            getContext: () => null,
            toDataURL: () => ""
        })
    };

    const windowObject = {
        location,
        addEventListener(type, listener) {
            (state.windowListeners[type] = state.windowListeners[type] || []).push(listener);
        },
        postMessage() {},
        top: null
    };
    windowObject.top = windowObject;

    const setTimeoutImpl = (callback, delay) => {
        state.timerSequence += 1;
        state.timers.set(state.timerSequence, { callback, delay: Number(delay) || 0 });
        return state.timerSequence;
    };
    const clearTimeoutImpl = timer => { state.timers.delete(timer); };
    const setIntervalImpl = (callback, delay) => {
        state.timerSequence += 1;
        state.intervals.set(state.timerSequence, { callback, delay });
        return state.timerSequence;
    };

    const chrome = {
        runtime: {
            id: "fixture-extension-id",
            lastError: undefined,
            sendMessage(message, callback) {
                state.sent.push(message);
                if (message && message.Message === "getSiteAdapters") {
                    if (typeof callback === "function") callback({ ok: true, adapters: state.adapters });
                    return;
                }
                state.inbox.push({
                    message,
                    callback: typeof callback === "function" ? callback : null,
                    done: false
                });
            },
            onMessage: { addListener() {} },
            connect() {
                return {
                    postMessage() {},
                    onMessage: { addListener() {} },
                    onDisconnect: { addListener() {} }
                };
            }
        }
    };

    const sandbox = {
        window: windowObject,
        document,
        location,
        navigator: {
            userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
        },
        innerWidth: 1440,
        innerHeight: 900,
        chrome,
        console,
        setTimeout: setTimeoutImpl,
        clearTimeout: clearTimeoutImpl,
        setInterval: setIntervalImpl,
        clearInterval: timer => state.intervals.delete(timer),
        MutationObserver: class {
            observe() {}
            disconnect() {}
        },
        getComputedStyle: () => ({ display: "", visibility: "", opacity: "", backgroundImage: "" }),
        EagleBridgeCandidateLogic: CANDIDATE_LOGIC
    };
    const context = vm.createContext(sandbox);

    return {
        state,
        window: windowObject,
        run() {
            vm.runInContext(CONTENT_SCRIPT_SOURCE, context, { filename: "content-script.js" });
        },
        /** 模拟 MAIN world 的 page-hook.js 把页面响应 postMessage 回来。 */
        deliverPageHookData(data) {
            const eventPayload = { source: windowObject, data };
            for (const listener of (state.windowListeners.message || []).slice()) {
                listener(eventPayload);
            }
        }
    };
}

const contentHarness = createContentScriptHarness();
contentHarness.run();
contentHarness.deliverPageHookData({
    type: PAGE_HOOK_DATA_MESSAGE,
    url: RESPONSE_URL,
    payload: CAROUSEL_PAYLOAD
});

// 只看页面 hook 通道的候选：内容脚本启动时还会报结构化页面占位候选（resolver），
// 那条与本测试无关。
const addMedia = contentHarness.state.sent.filter(message =>
    message && message.Message === "addMedia"
    && message.mediaMeta && message.mediaMeta.qualitySource === "page_hook"
);

{
    // —— B1 content-script 必须把引擎给的序号原样放进 mediaMeta ——
    assert.strictEqual(addMedia.length, 3, "3 个轮播视频元素应各上报一条 addMedia");
    assert.deepStrictEqual(
        addMedia.map(message => message.mediaMeta.mediaIndex),
        [1, 2, 3],
        "mediaMeta.mediaIndex 必须是父帖里的 1-based 视频序号"
    );
    assert.ok(
        addMedia.every(message => message.mediaMeta.mediaCount === 3),
        "mediaMeta.mediaCount 必须是父帖视频总数 3"
    );
    assert.deepStrictEqual(
        addMedia.map(message => message.url),
        [
            "https://cdn.example.invalid/video-1.mp4",
            "https://cdn.example.invalid/video-2.mp4",
            "https://cdn.example.invalid/video-3.mp4"
        ],
        "上报地址应与媒体元素一一对应"
    );
    console.log("B1 content-script 的 addMedia.mediaMeta 带 mediaIndex/mediaCount OK");
}

/* =====================================================================
 * 3. 白名单 → 候选快照 → popup 归一化/拆分（弹窗最终看到的数据）
 * ===================================================================== */

const infos = addMedia.map((message, index) => Object.assign({
    url: message.url,
    requestId: message.requestId,
    tabId: 9,
    getTime: index + 1
}, whitelist(message.mediaMeta, 0)));

{
    // —— C1 background 白名单把序号写进候选 info ——
    assert.deepStrictEqual(
        infos.map(info => [info.mediaIndex, info.mediaCount]),
        [[1, 3], [2, 3], [3, 3]],
        "白名单必须把 mediaIndex/mediaCount 写进 info"
    );

    // —— C2 会话快照（boundedMediaSnapshot）按引用保留 item，不重建/丢字段 ——
    const snapshot = CANDIDATE_LOGIC.boundedMediaSnapshot({ 9: infos });
    assert.strictEqual(snapshot[9].length, 3, "快照必须保留全部 3 条候选");
    assert.deepStrictEqual(
        snapshot[9].map(item => [item.mediaIndex, item.mediaCount]),
        [[1, 3], [2, 3], [3, 3]],
        "快照里的候选必须仍带正确序号"
    );
    assert.ok(
        snapshot[9].every(item => hasOwn(item, "mediaIndex") && hasOwn(item, "mediaCount")),
        "快照里的候选必须有自己的 mediaIndex/mediaCount 字段"
    );

    // —— C3 popup 归一化后字段仍在（不丢、不变 NaN）——
    const normalized = snapshot[9].map((item, index) => UI_LOGIC.normalizeCandidate(item, index));
    assert.deepStrictEqual(
        normalized.map(item => [item.mediaIndex, item.mediaCount]),
        [[1, 3], [2, 3], [3, 3]],
        "normalizeCandidate 必须保留 mediaIndex/mediaCount"
    );
    assert.ok(
        normalized.every(item => Number.isFinite(item.mediaIndex) && Number.isFinite(item.mediaCount)),
        "归一化后不得出现 NaN"
    );

    // —— C4 popup 的「帖子内视频」拆分最终仍是 3 条「视频 N/3」——
    const groups = UI_LOGIC.groupCandidates(snapshot[9]);
    assert.strictEqual(groups.length, 1, "同帖 3 个视频应归到同一内容组");
    const entries = UI_LOGIC.groupMediaEntries(groups[0]);
    assert.deepStrictEqual(
        entries.map(entry => [entry.index, entry.total]),
        [[1, 3], [2, 3], [3, 3]],
        "弹窗最终拿到 3 条「视频 N/3」"
    );
    console.log("C1-C4 background 白名单 → 快照 → popup 归一化/拆分保留序号 OK");
}

/* =====================================================================
 * 4. 旧候选（无 mediaIndex/mediaCount）：全程退化 1/1，不报错
 * ===================================================================== */

{
    const legacyMeta = { role: "video", qualitySource: "page_hook", title: "旧候选" };
    const legacyFields = whitelist(legacyMeta);
    assert.strictEqual(hasOwn(legacyFields, "mediaIndex"), false);
    assert.strictEqual(hasOwn(legacyFields, "mediaCount"), false);

    const legacyInfo = Object.assign({
        url: "https://cdn.example.invalid/legacy.mp4",
        requestId: "page-hook-legacy",
        tabId: 9,
        getTime: 1
    }, legacyFields);
    const legacySnapshot = CANDIDATE_LOGIC.boundedMediaSnapshot({ 9: [legacyInfo] });
    const legacyNormalized = UI_LOGIC.normalizeCandidate(legacySnapshot[9][0], 0);
    assert.strictEqual(legacyNormalized.mediaIndex, 1, "旧候选退化成 mediaIndex=1");
    assert.strictEqual(legacyNormalized.mediaCount, 1, "旧候选退化成 mediaCount=1");
    assert.ok(!Number.isNaN(legacyNormalized.mediaIndex), "旧候选不得变成 NaN");
    const legacyEntries = UI_LOGIC.groupMediaEntries(UI_LOGIC.groupCandidates(legacySnapshot[9])[0]);
    assert.deepStrictEqual(
        legacyEntries.map(entry => [entry.index, entry.total]),
        [[1, 1]],
        "旧数据仍是「单视频」界面行为"
    );
    console.log("旧候选无字段时退化 1/1 且不报错 OK");
}

/* =====================================================================
 * 5. 源码契约：两处接线点与快照实现不能被改回单边
 * ===================================================================== */

function functionBody(source, name) {
    const start = source.indexOf(`function ${name}(`);
    assert.ok(start >= 0, `源码里找不到函数 ${name}`);
    let parentheses = 0;
    let open = -1;
    for (let index = start; index < source.length; index += 1) {
        const character = source[index];
        if (character === "(") parentheses += 1;
        else if (character === ")") {
            parentheses -= 1;
            if (parentheses === 0) {
                open = source.indexOf("{", index);
                break;
            }
        }
    }
    assert.ok(open > 0, `函数 ${name} 没有函数体`);
    let depth = 0;
    for (let index = open; index < source.length; index += 1) {
        const character = source[index];
        if (character === "{") depth += 1;
        else if (character === "}") {
            depth -= 1;
            if (depth === 0) return source.slice(open, index + 1);
        }
    }
    throw new Error(`函数 ${name} 的函数体没有闭合`);
}

{
    // content-script：上报路径必须继续透传两个字段（缺失才不写）。
    const reportBody = functionBody(CONTENT_SCRIPT_SOURCE, "reportPageHookCandidates");
    assert.ok(reportBody.includes("candidate.mediaIndex"), "reportPageHookCandidates 必须读 candidate.mediaIndex");
    assert.ok(reportBody.includes("candidate.mediaCount"), "reportPageHookCandidates 必须读 candidate.mediaCount");
    assert.ok(reportBody.includes("mediaMeta.mediaIndex"), "reportPageHookCandidates 必须写 mediaMeta.mediaIndex");
    assert.ok(reportBody.includes("mediaMeta.mediaCount"), "reportPageHookCandidates 必须写 mediaMeta.mediaCount");

    // background：findMedia 必须走白名单函数（只加字段，不绕过校验）。
    const findMediaBody = functionBody(BACKGROUND_SOURCE, "findMedia");
    assert.ok(
        findMediaBody.includes("mediaMetaInfoFields(data.mediaMeta, data.frameId)"),
        "findMedia 必须用 mediaMetaInfoFields 收敛 mediaMeta"
    );
    const whitelistBody = functionBody(BACKGROUND_SOURCE, "mediaMetaInfoFields");
    assert.ok(whitelistBody.includes("MEDIA_META_POSITION_LIMIT"), "白名单必须有 1..100 上限常量");
    assert.ok(whitelistBody.includes("Number.isInteger(mediaIndex)"), "mediaIndex 必须是整数（字符串不算）");
    assert.ok(whitelistBody.includes("Number.isInteger(mediaCount)"), "mediaCount 必须是整数（字符串不算）");
    assert.ok(whitelistBody.includes("mediaIndex <= mediaCount"), "必须校验 mediaIndex <= mediaCount");

    // 候选逻辑快照：boundedMediaSnapshot 必须原样保留 item（不重建成子集对象）。
    const snapshotBody = functionBody(
        fs.readFileSync(LOGIC_PATH, "utf8"),
        "boundedMediaSnapshot"
    );
    assert.ok(snapshotBody.includes(".push(row.item)"), "boundedMediaSnapshot 必须原样保留候选对象");
    console.log("源码契约（content-script / background / 快照）OK");
}

console.log("test_media_index_wire: OK（写名单/快照/归一化/轮播拆分整条线通过）");
// SW 假件带真实定时器（心跳/调度器），事件循环不会自然退出。
process.exit(0);
