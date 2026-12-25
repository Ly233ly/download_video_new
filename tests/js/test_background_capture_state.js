"use strict";

/*
 * Service Worker 侧的捕获状态契约（关标签落盘 / 去重 LRU / 开关持久化 /
 * 清空重置去重 / pageData 主世界注入限流 / 清单 DRM 识别）。
 *
 * 用假 `chrome.*` 起真身 background.js（与 test_candidate_snapshot_channel.js 同一套
 * 装填方式），因此这里断言的是**运行时行为**，不是源码形状。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const EXTENSION_ROOT = path.resolve(__dirname, "..", "..", "extension");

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

// 可控时钟：限流与熔断都按 `Date.now()` 判定，测试里直接拨表，不真等 1s / 30s。
const RealDate = Date;
let clockOffset = 0;
const FakeDate = new Proxy(RealDate, {
    get(target, property) {
        if (property === "now") return () => RealDate.now() + clockOffset;
        return Reflect.get(target, property);
    }
});
const advanceClock = ms => { clockOffset += ms; };

function loadServiceWorker(sessionSeed = {}, localSeed = {}) {
    const runtimeOnMessage = event();
    const sessionStore = { ...sessionSeed };
    const localStore = { captureOptions: { ...localSeed } };
    const storageChanged = event();
    const panelBehaviors = [];
    const injected = [];
    let openTabs = [];
    let executeScript = () => Promise.resolve([{ result: { ok: true, data: {} } }]);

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
        Date: FakeDate,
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
                query: (info, callback) => callback && callback(openTabs),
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
            alarms: {
                onAlarm: event(),
                create: () => undefined,
                clear: () => undefined,
                clearAll: () => undefined,
                get: (name, callback) => callback && callback(undefined)
            },
            action: {
                setIcon: () => undefined,
                setBadgeText: () => undefined,
                setBadgeBackgroundColor: () => undefined,
                setTitle: () => undefined,
                onClicked: event()
            },
            windows: { onFocusChanged: event(), WINDOW_ID_NONE: -1, getAll: (info, callback) => callback && callback([]) },
            sidePanel: {
                setPanelBehavior: options => { panelBehaviors.push(options); return Promise.resolve(); },
                setOptions: () => undefined
            },
            scripting: {
                executeScript: options => {
                    injected.push(options);
                    return executeScript(options);
                }
            },
            i18n: { getMessage: key => String(key || "") },
            permissions: placeholder("permissions")
        },
        sessionStore,
        localStore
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

    return {
        sandbox,
        runtimeOnMessage,
        storageChanged,
        sessionStore,
        localStore,
        panelBehaviors,
        injected,
        setExecuteScript(fn) { executeScript = fn; },
        setOpenTabs(list) { openTabs = list; }
    };
}

// 模拟 Chrome 的分发：逐个监听器调用，谁先 sendResponse 谁算数。
function send(worker, message, sender = { tab: { id: 9, url: "https://example.test/" }, frameId: 0 }) {
    return new Promise((resolve, reject) => {
        let settled = false;
        const sendResponse = response => {
            if (settled) return;
            settled = true;
            resolve(response);
        };
        for (const listener of worker.runtimeOnMessage.listeners) {
            if (settled) break;
            try {
                listener(message, sender, sendResponse);
            } catch (error) {
                reject(error);
                return;
            }
        }
        setTimeout(() => {
            if (!settled) reject(new Error(`SW 没有对 ${JSON.stringify(message)} 作出应答`));
        }, 2000);
    });
}

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

// SW 跑在独立的 vm realm 里：跨 realm 的 instanceof / deepStrictEqual 不成立
// （内建原型不同），统一先拷成宿主 realm 的普通对象再比较。
const plain = value => JSON.parse(JSON.stringify(value === undefined ? null : value));
const isMap = value => Object.prototype.toString.call(value) === "[object Map]";

async function ready(worker) {
    for (let attempt = 0; attempt < 40; attempt += 1) {
        if (worker.sandbox.G?.initSyncComplete && worker.sandbox.G?.initMediaComplete) return;
        await sleep(25);
    }
    throw new Error("SW 冷启动没有完成");
}

function pageDataMessage() {
    return { Message: "collectPageData", globals: ["__playinfo__"], scriptMarkers: [], jsonScripts: [] };
}

(async () => {
    /* ---------- 1. 关标签：内存清完立刻落盘 ---------- */

    const CANDIDATE = { requestId: "r1", tabId: 9, url: "https://example.test/a.mp4", ext: "mp4" };
    const closing = loadServiceWorker({ MediaData: { 9: [CANDIDATE] } });
    await ready(closing);
    assert.deepStrictEqual(Object.keys(closing.sandbox.cacheData).filter(key => key !== "init"), ["9"]);

    closing.sandbox.chrome.tabs.onRemoved.listeners.forEach(listener => listener(9));
    // 同步断言：onRemoved 返回时 session 快照里已经没有这个标签（不依赖 alarm / clearRedundant）。
    assert.strictEqual(closing.sessionStore.MediaData[9], undefined, "关标签后 session 快照必须立刻不含该标签");
    assert.strictEqual(
        fs.readFileSync(path.join(EXTENSION_ROOT, "js", "background.js"), "utf8").includes("chrome.storage.sync.set"),
        false,
        "开关不得再写 storage.sync"
    );

    /* ---------- 2. 去重：始终生效 + 有上限的 LRU ---------- */

    const dedupe = loadServiceWorker({ MediaData: {} });
    await ready(dedupe);
    assert.strictEqual(dedupe.sandbox.isDuplicateMediaUrl(9, "u1"), false, "首次出现不算重复");
    assert.strictEqual(dedupe.sandbox.isDuplicateMediaUrl(9, "u1"), true, "同一地址第二次算重复");
    assert.ok(isMap(dedupe.sandbox.G.urlMap.get(9)), "指纹集合是 Map（插入序即 LRU 序）");

    // 命中刷新顺序：u1 被再次访问后不应作为最旧项被淘汰。
    for (let index = 2; index <= 5000; index += 1) {
        dedupe.sandbox.isDuplicateMediaUrl(9, `u${index}`);
    }
    assert.strictEqual(dedupe.sandbox.G.urlMap.get(9).size, 5000, "上限 5000");
    assert.strictEqual(dedupe.sandbox.isDuplicateMediaUrl(9, "u1"), true, "仍在集合内");
    assert.strictEqual(dedupe.sandbox.isDuplicateMediaUrl(9, "u5001"), false, "新地址入列");
    assert.strictEqual(dedupe.sandbox.G.urlMap.get(9).size, 5000, "超出上限不得增长");
    assert.strictEqual(dedupe.sandbox.G.urlMap.get(9).has("u1"), true, "被刷新过的最旧项不该被淘汰");
    assert.strictEqual(dedupe.sandbox.G.urlMap.get(9).has("u2"), false, "真正的最旧项被淘汰");

    // 候选条数超过 500 时查重仍然生效（旧实现会在 >500 时整个关掉）。
    dedupe.sandbox.cacheData[9] = new Array(600).fill(CANDIDATE);
    dedupe.sandbox.G.checkDuplicates = true;
    assert.strictEqual(dedupe.sandbox.isDuplicateMediaUrl(9, "u3"), true, "候选再多也照常查重");

    // invalidateCapturedTabContext(tabId, true) 的删除语义不变。
    dedupe.sandbox.invalidateCapturedTabContext(9, true);
    assert.strictEqual(dedupe.sandbox.G.urlMap.has(9), false, "重置去重会删掉整条标签指纹");

    /* ---------- 3. 捕获开关 / 侧边栏开关：只写 local.captureOptions ---------- */

    const options = loadServiceWorker({ MediaData: {} }, {
        enable: true,
        sidePanel: false,
        Ext: [{ ext: "mp4", size: 0, operator: ">=", unit: "KB", state: true }],
        Regex: [],
        blockUrl: [{ url: "*.example.test/*", state: true }]
    });
    await ready(options);
    const captureOptions = () => options.localStore.captureOptions;

    assert.strictEqual(await send(options, { Message: "enable" }), false, "enable 仍回当前布尔值（切换后）");
    assert.strictEqual(captureOptions().enable, false, "切换写回 local.captureOptions");
    assert.strictEqual(captureOptions().sidePanel, false, "不得覆盖 sidePanel");
    assert.strictEqual(captureOptions().Ext.length, 1, "不得覆盖 Ext");
    assert.strictEqual(captureOptions().blockUrl.length, 1, "不得覆盖 blockUrl");
    assert.strictEqual(options.sandbox.G.enable, false, "G.enable 同步");

    const explicit = await send(options, { Message: "setCaptureEnabled", enabled: true });
    assert.deepStrictEqual(plain(explicit), { ok: true, enable: true }, "setCaptureEnabled 回 { ok, enable }");
    assert.strictEqual(captureOptions().enable, true);
    assert.strictEqual(options.sandbox.G.enable, true);
    assert.deepStrictEqual(
        plain(await send(options, { Message: "setCaptureEnabled", enabled: "yes" })),
        { ok: false, reason: "bad_request" },
        "非布尔值不写盘"
    );
    assert.strictEqual(captureOptions().enable, true, "非法请求不得改写已有值");

    const panel = await send(options, { Message: "setSidePanel", enabled: true });
    assert.deepStrictEqual(plain(panel), { ok: true, sidePanel: true }, "setSidePanel 回 { ok, sidePanel }");
    assert.strictEqual(captureOptions().sidePanel, true);
    assert.strictEqual(captureOptions().enable, true, "不得覆盖 enable");

    const state = await send(options, { Message: "getButtonState" });
    assert.deepStrictEqual(plain(state), { enable: true, sidePanel: true }, "getButtonState 回两个开关");

    // init.js 的 storage.onChanged：enable 走通用回写，sidePanel 走面板行为 + 当前值。
    options.storageChanged.listeners.forEach(listener => listener({
        captureOptions: { newValue: { enable: false, sidePanel: false } }
    }));
    assert.strictEqual(options.sandbox.G.enable, false, "onChanged 必须把 enable 应用到 G");
    assert.strictEqual(options.sandbox.G.sidePanel, false, "onChanged 必须更新当前 sidePanel 值");
    assert.deepStrictEqual(
        plain(options.panelBehaviors[options.panelBehaviors.length - 1]),
        { openPanelOnActionClick: false },
        "onChanged 仍调用 setPanelBehavior"
    );

    /* ---------- 4. 清空当前页要重置去重（其它标签不变） ---------- */

    const clearing = loadServiceWorker({ MediaData: { 9: [CANDIDATE], 10: [CANDIDATE] } });
    await ready(clearing);
    // clearData 会顺带跑 clearRedundant()，它按"仍然打开的标签"裁剪，所以两个标签都得在。
    clearing.setOpenTabs([{ id: 9 }, { id: 10 }]);
    clearing.sandbox.G.urlMap.set(9, new Map([["https://example.test/a.mp4", true]]));
    clearing.sandbox.G.urlMap.set(10, new Map([["https://example.test/b.mp4", true]]));

    assert.strictEqual(await send(clearing, { Message: "clearData", type: true, tabId: 9 }), "OK");
    assert.strictEqual(clearing.sandbox.G.urlMap.has(9), false, "显式清空当前页必须重置去重");
    assert.strictEqual(clearing.sandbox.cacheData[9], undefined);

    assert.strictEqual(await send(clearing, { Message: "clearData", tabId: 9 }), "OK");
    assert.strictEqual(clearing.sandbox.G.urlMap.has(10), true, "其它标签分支不重置去重");

    /* ---------- 5. pageData 主世界注入限流 ---------- */

    const page = loadServiceWorker({ MediaData: {} });
    await ready(page);

    // 5.1 在飞：第一次请求挂起时，第二次直接被拒。
    let release = null;
    page.setExecuteScript(() => new Promise(resolve => { release = resolve; }));
    const first = send(page, pageDataMessage());
    await sleep(10);
    assert.deepStrictEqual(plain(await send(page, pageDataMessage())), { ok: false, reason: "in_flight" }, "在飞时不再注入");
    release([{ result: { ok: true, data: { __playinfo__: { a: 1 } } } }]);
    const firstResult = await first;
    assert.strictEqual(firstResult.ok, true, "在飞请求照常返回");
    assert.strictEqual(page.injected.length, 1, "只注入了一次");

    // 5.2 最小间隔：距上次注入不足 1000ms 直接拒绝。
    assert.deepStrictEqual(plain(await send(page, pageDataMessage())), { ok: false, reason: "throttled" }, "不足 1s 不再注入");
    assert.strictEqual(page.injected.length, 1);
    advanceClock(1000);
    page.setExecuteScript(() => Promise.resolve([{ result: { ok: true, data: {} } }]));
    assert.strictEqual((await send(page, pageDataMessage())).ok, true, "满 1s 后放行");
    assert.strictEqual(page.injected.length, 2);

    // 5.3 连续失败 3 次熔断 30 秒，成功一次清零。
    page.setExecuteScript(() => Promise.resolve([{ result: { ok: false, reason: "no_result" } }]));
    for (let attempt = 0; attempt < 3; attempt += 1) {
        advanceClock(1000);
        const failed = await send(page, pageDataMessage());
        assert.strictEqual(failed.ok, false);
    }
    advanceClock(1000);
    const injectedBeforeCircuit = page.injected.length;
    assert.deepStrictEqual(plain(await send(page, pageDataMessage())), { ok: false, reason: "circuit_open" }, "熔断期内不注入");
    assert.strictEqual(page.injected.length, injectedBeforeCircuit, "熔断期内不得注入");

    advanceClock(30 * 1000);
    page.setExecuteScript(() => Promise.resolve([{ result: { ok: true, data: {} } }]));
    assert.strictEqual((await send(page, pageDataMessage())).ok, true, "熔断期结束后放行");
    advanceClock(1000);
    page.setExecuteScript(() => Promise.resolve([{ result: { ok: false, reason: "no_result" } }]));
    assert.strictEqual((await send(page, pageDataMessage())).reason, "no_result", "成功一次后失败计数清零（未立刻熔断）");

    // 5.4 标签关闭清掉限流状态：不会因为残留的节流而卡住新页面。
    // 关标签前刚注入过一次（1s 内）且有过失败；关标签必须把限流状态一并清掉。
    page.sandbox.chrome.tabs.onRemoved.listeners.forEach(listener => listener(9));
    const afterClose = await send(page, pageDataMessage());
    assert.strictEqual(afterClose.reason, "no_result", "关标签后不得残留 throttled / circuit_open（应重新放行）");

    /* ---------- 6. 清单 DRM 识别 ---------- */

    const drm = loadServiceWorker({ MediaData: {} });
    await ready(drm);
    const declares = drm.sandbox.manifestDeclaresDrm;

    assert.strictEqual(
        declares('#EXTM3U\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI="skd://x",KEYFORMAT="com.apple.streamingkeydelivery"'),
        true,
        "SAMPLE-AES 是 DRM"
    );
    assert.strictEqual(
        declares('#EXT-X-KEY:METHOD=AES-128,URI="https://example.test/key.bin",IV=0x0'),
        false,
        "普通 AES-128 不算 DRM"
    );
    assert.strictEqual(
        declares('#EXT-X-KEY:METHOD=AES-128,KEYFORMAT="com.widevine"'),
        true,
        "KEYFORMAT 指向 Widevine 算 DRM"
    );
    assert.strictEqual(
        declares('#EXT-X-KEY:METHOD=AES-128,KEYFORMAT="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"'),
        true,
        "PlayReady scheme 算 DRM"
    );
    assert.strictEqual(
        declares('<MPD><Period><AdaptationSet><ContentProtection schemeIdUri="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"><cenc:pssh>AAAA</cenc:pssh></ContentProtection></AdaptationSet></Period></MPD>'),
        true,
        "DASH ContentProtection + cenc:pssh 算 DRM"
    );
    assert.strictEqual(declares("#EXTM3U\n#EXTINF:10,\na.ts"), false, "普通清单不算 DRM");
    assert.strictEqual(declares(""), false, "空文本不算 DRM");

    console.log("test_background_capture_state: OK");
    process.exit(0);
})().catch(error => {
    console.error("test_background_capture_state: FAIL");
    console.error(error && error.stack ? error.stack : error);
    process.exit(1);
});
