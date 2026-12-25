"use strict";

/*
 * 弹窗 ↔ Service Worker 的**候选权威快照通道**契约（B-201 / T-EXT-01）。
 *
 * 阶段 3 收尾实测的真缺陷：弹窗用 `ask()`（要求 `{ ok, data }` 外壳）去读
 * `getAllData`，而 SW 的传统监听器回的是**原始** `cacheData`
 * （`{ "<tabId>": [候选…] }`）。`ask()` 必抛、被 `.catch(() => null)` 吞掉，
 * 于是弹窗永远显示「已捕获 0 个内容」而右上角照样「已连接」。
 *
 * 本测试把两侧钉在一起（不引入 jsdom：SW 用假 `chrome.*` 起真身）：
 *   1. 请求构造与快照解析是同一份定义（`EagleBridgeUILogic`）；
 *   2. 用共享构造器发出的消息，SW 回的是**原始快照**（有 `resp["9"]`、无 `ok`）；
 *   3. 源码扫描守住弹窗不会再把它交回 `ask()`、SW 也不会再写死通道名。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const EXTENSION_ROOT = path.resolve(__dirname, "..", "..", "extension");
const logic = require(path.join(EXTENSION_ROOT, "js", "eagle-bridge-ui-logic.js"));

const CANDIDATE = {
    requestId: "request-1",
    tabId: 9,
    url: "https://upload.wikimedia.org/wikipedia/commons/c/c0/Big_Buck_Bunny_medium.ogv",
    ext: "ogv",
    type: "video/ogg",
    role: "video",
    label: "原画",
    size: 24852110,
    getTime: 1
};

/* ---------- 1. 请求形状与快照解析（一处定义） ---------- */

assert.strictEqual(logic.CANDIDATE_SNAPSHOT_MESSAGE, "getAllData", "通道名与 SW 侧必须一致");
assert.deepStrictEqual(logic.candidateSnapshotRequest(), { Message: "getAllData" });
assert.strictEqual(
    logic.candidateSnapshotRequest().Message,
    logic.CANDIDATE_SNAPSHOT_MESSAGE,
    "请求必须由共享常量构造"
);

const rawSnapshot = { 9: [CANDIDATE], init: undefined };
assert.deepStrictEqual(
    logic.candidateItemsFromSnapshot(rawSnapshot, 9).map(item => item.url),
    [CANDIDATE.url],
    "原始快照按标签取条目"
);
assert.deepStrictEqual(logic.candidateItemsFromSnapshot(rawSnapshot, "9").length, 1, "标签 ID 允许字符串");
assert.deepStrictEqual(logic.candidateItemsFromSnapshot(rawSnapshot, 7), [], "别的标签不串味");
// 外壳（`eagleBridge` 通道的形状）绝不能被当候选渲染：宁可显示「暂未发现媒体」。
assert.deepStrictEqual(logic.candidateItemsFromSnapshot({ ok: true, data: { 9: [CANDIDATE] } }, 9), []);
assert.deepStrictEqual(logic.candidateItemsFromSnapshot({ init: true }, 9), [], "冷启动占位快照视为空");
assert.deepStrictEqual(logic.candidateItemsFromSnapshot({ 9: "oops" }, 9), [], "非数组回空");
assert.deepStrictEqual(logic.candidateItemsFromSnapshot(null, 9), []);
assert.deepStrictEqual(logic.candidateItemsFromSnapshot([CANDIDATE], 9), []);

/* ---------- 2. Service Worker 侧：真身 + 假 chrome ---------- */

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

// 未知属性一律给出"既能调用又像命名空间"的占位，避免 SW 因缺 API 直接崩掉；
// 真正参与断言的几个 API 由 tests 覆写。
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

function loadServiceWorker(sessionSeed = {}) {
    const runtimeOnMessage = event();
    const sessionStore = { ...sessionSeed };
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
        clear(callback) { Object.keys(store).forEach(key => { delete store[key]; }); if (typeof callback === "function") callback(); }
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

    return { sandbox, runtimeOnMessage, sessionStore };
}

// 模拟 Chrome 的分发：逐个监听器调用，谁先 sendResponse 谁算数；
// 返回 false/undefined 的监听器不占用响应通道。
function askServiceWorker(runtimeOnMessage, message, sender = { tab: { id: 9, url: "https://example.test/" } }) {
    return new Promise((resolve, reject) => {
        let settled = false;
        const sendResponse = response => {
            if (settled) return;
            settled = true;
            resolve(response);
        };
        for (const listener of runtimeOnMessage.listeners) {
            if (settled) break;
            try {
                listener(message, sender, sendResponse);
            } catch (error) {
                reject(error);
                return;
            }
        }
        setTimeout(() => {
            if (!settled) reject(new Error("SW 没有对候选快照请求作出应答"));
        }, 2000);
    });
}

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

(async () => {
    // 会话快照必须在 SW 冷启动**之前**就在位：B-209 要求弹窗读权威快照之前
    // 已经完成冲洗，测试要复现的正是"恢复后读得到"这一条。
    const worker = loadServiceWorker({ MediaData: { 9: [CANDIDATE] } });

    // 等冷启动的存储回调跑完（B-209：弹窗读权威快照之前必须完成冲洗）。
    for (let attempt = 0; attempt < 40; attempt += 1) {
        if (worker.sandbox.G?.initSyncComplete && worker.sandbox.G?.initMediaComplete) break;
        await sleep(25);
    }
    assert.strictEqual(worker.sandbox.G?.initSyncComplete, true, "选项同步必须完成");
    assert.strictEqual(worker.sandbox.G?.initMediaComplete, true, "会话媒体快照必须恢复");
    assert.deepStrictEqual(Object.keys(worker.sandbox.cacheData).filter(key => key !== "init"), ["9"]);

    // 用**共享构造器**发出的消息，SW 必须回原始快照。
    const response = await askServiceWorker(worker.runtimeOnMessage, logic.candidateSnapshotRequest());
    assert.ok(response && typeof response === "object", "必须应答一个对象");
    assert.strictEqual(response.ok, undefined, "传统通道不应答 { ok } 外壳（弹窗必须用 send 而非 ask）");
    assert.strictEqual(response.data, undefined, "传统通道不应答 data 字段");
    assert.ok(Array.isArray(response["9"]), "应答必须是按标签分桶的原始快照");
    assert.strictEqual(response["9"][0].url, CANDIDATE.url);
    // 两侧合起来要能把候选交到弹窗手里——这条就是 T-EXT-01 的最小闭环。
    assert.deepStrictEqual(
        logic.candidateItemsFromSnapshot(response, 9).map(item => item.url),
        [CANDIDATE.url],
        "共享解析器必须能读懂 SW 的应答"
    );

    /* ---------- 3. 源码扫描：守住"不许再走错通道" ---------- */

    const backgroundSource = fs.readFileSync(path.join(EXTENSION_ROOT, "js", "background.js"), "utf8");
    assert.ok(
        !/"getAllData"|'getAllData'/.test(backgroundSource),
        "SW 侧不得写死通道名，必须用 EagleBridgeUILogic.CANDIDATE_SNAPSHOT_MESSAGE"
    );
    assert.ok(
        backgroundSource.includes("CANDIDATE_SNAPSHOT_MESSAGE"),
        "SW 侧必须引用共享常量"
    );

    const popupSource = fs.readFileSync(path.join(EXTENSION_ROOT, "js", "eagle-bridge-ui.js"), "utf8");
    const refresh = popupSource.match(/async function refreshCandidates\(\)\s*\{[\s\S]*?\n {4}\}/);
    assert.ok(refresh, "找不到 refreshCandidates，源码扫描需要更新");
    assert.ok(
        refresh[0].includes("candidateSnapshotRequest"),
        "refreshCandidates 必须用共享构造器请求候选快照"
    );
    assert.ok(
        !/ask\(\s*\{\s*Message:/.test(refresh[0]),
        "候选快照是原始通道，不得交给 ask()（{ ok, data } 外壳）"
    );
    assert.ok(
        /send\(/.test(refresh[0]),
        "候选快照必须用 send() 读原始应答"
    );

    /* ---------- 4. 源码扫描：连接状态变化后详情面板必须重绘 ---------- */

    // 真机缺陷（2026-12-24）：候选快照先到 → 详情面板按「桌面端未连接」渲染一次；连接探针
    // 回来后 refreshConnection() 只重绘头部 / 设置 / 底栏 / 任务头，漏了详情面板，于是
    // 「已连接」与「请先启动留底桌面端」长期同屏（全新打开弹窗也复现）。
    const connection = popupSource.match(/async function refreshConnection\(\)\s*\{[\s\S]*?\n {4}\}/);
    assert.ok(connection, "找不到 refreshConnection，源码扫描需要更新");
    assert.ok(
        connection[0].includes("renderInspector()"),
        "连接状态变化后必须重绘详情面板，否则「已连接」与「请先启动留底桌面端」会长期同屏"
    );
    const inspector = popupSource.match(/function renderInspector\(\)\s*\{[\s\S]*?\n {4}\}/);
    assert.ok(inspector, "找不到 renderInspector，源码扫描需要更新");
    assert.ok(
        inspector[0].includes('state.connection !== "checking"'),
        "探测未完成时详情面板不得断言「桌面端未连接」（否则每次开弹窗都闪一次错误框）"
    );
    const footer = popupSource.match(/function renderCandidateFooter\(\)\s*\{[\s\S]*?\n {4}\}/);
    assert.ok(footer, "找不到 renderCandidateFooter，源码扫描需要更新");
    assert.ok(
        footer[0].includes('state.connection !== "checking"'),
        "探测未完成时底栏不得显示「请先启动留底桌面端」"
    );

    console.log("test_candidate_snapshot_channel: OK");
    // SW 自己带 25s 心跳与调度器，事件循环不会自然退出。
    process.exit(0);
})().catch(error => {
    console.error("test_candidate_snapshot_channel: FAIL");
    console.error(error && error.stack ? error.stack : error);
    process.exit(1);
});
