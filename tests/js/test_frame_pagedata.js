"use strict";

/**
 * 帧内 pageData 入口离线测试（`extension/js/content-script.js` 的
 * `startFramePageDataReporting` / `reportFrameDeclaredPageData`）。
 *
 * 背景：页面内联数据（`pageData`）必须**在所有帧**上报。旧版扩展能在播放器 iframe
 * （如 `player.vimeo.com`）里直读 `playerConfig`；新版把 DOM video 扫描 / 结构化页面
 * 解析 / 位置跟踪锁在顶层帧后，子帧里的内联数据曾经没人上报，适配器声明的
 * `pageData.globals` 在子帧内失效。
 *
 * 本测试用 vm 沙箱跑**真实的** content-script.js，用假 window / document / chrome /
 * location 驱动，断言：
 * - 子帧按 启动 → DOMContentLoaded → 250 / 900 / 1800ms 重试，成功一次后停止；
 * - 子帧读到内联数据后产出候选（addMedia），但**不**执行 DOM video 扫描 / 位置跟踪；
 * - 顶层帧两条上报路径（帧内入口 + discoverPageResolvers）都工作，且按地址去重；
 * - 帧不命中适配器、或适配器没声明可用 pageData 时不上报；
 * - 源码/清单层面：顶层门禁保留、pageData 实现没被复制、背景侧仍按 sender.frameId
 *   只采当前帧、没有新增 content_scripts / MAIN world 脚本。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const REPO_ROOT = path.join(__dirname, "..", "..");
const CONTENT_SCRIPT_PATH = path.join(REPO_ROOT, "extension", "js", "content-script.js");
const BACKGROUND_PATH = path.join(REPO_ROOT, "extension", "js", "background.js");
const MANIFEST_PATH = path.join(REPO_ROOT, "extension", "manifest.json");
const LOGIC_PATH = path.join(REPO_ROOT, "extension", "js", "eagle-bridge-candidate-logic.js");

const CONTENT_SCRIPT_SOURCE = fs.readFileSync(CONTENT_SCRIPT_PATH, "utf8");
const BACKGROUND_SOURCE = fs.readFileSync(BACKGROUND_PATH, "utf8");
const MANIFEST = JSON.parse(fs.readFileSync(MANIFEST_PATH, "utf8"));
const LOGIC = require(LOGIC_PATH);

const FAKE_HOST = "fixture.example";
const PAGE_URL = `https://${FAKE_HOST}/watch/1`;

// 页面内联数据的假值：结构与声明路径一一对应（全局名 `__PAGE_DATA__` 是数据键）。
const PAGE_DATA_PAYLOAD = {
    __PAGE_DATA__: {
        id: "vid-1",
        title: "帧内标题",
        cover: "https://cdn.example.invalid/cover.jpg",
        files: [
            { quality: "720p", url: "https://cdn.example.invalid/v/720.mp4" },
            { quality: "360p", url: "https://cdn.example.invalid/v/360.mp4" }
        ]
    }
};

// 假适配器：域名与声明形状都是虚构的（测试里不能出现真实站点名）。
const FAKE_ADAPTER = {
    id: "fixture",
    match: { hosts: [FAKE_HOST], priority: 0 },
    pageData: {
        globals: ["__PAGE_DATA__"],
        titlePaths: ["__PAGE_DATA__.title"],
        coverPaths: ["__PAGE_DATA__.cover"],
        groupKeyPaths: ["__PAGE_DATA__.id"],
        streams: [
            {
                role: "video",
                path: "__PAGE_DATA__.files[]",
                urlPaths: ["url"],
                idPath: "quality",
                ext: "mp4"
            }
        ]
    }
};

/** 跨 realm 的对象不能直接 deepStrictEqual（原型不同），转成本 realm 的纯数据。 */
function plain(value) {
    return JSON.parse(JSON.stringify(value));
}

function functionBody(source, signature) {
    const start = source.indexOf(`function ${signature}(`);
    assert.ok(start >= 0, `源码里找不到函数 ${signature}`);
    // 参数表里可能有默认值对象（`context = {}`），先配对到参数表的 `)`，再找函数体的 `{`。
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
    assert.ok(open > 0, `函数 ${signature} 没有函数体`);
    let depth = 0;
    for (let index = open; index < source.length; index += 1) {
        const character = source[index];
        if (character === "{") depth += 1;
        else if (character === "}") {
            depth -= 1;
            if (depth === 0) return source.slice(open, index + 1);
        }
    }
    throw new Error(`函数 ${signature} 的函数体没有闭合`);
}

/**
 * 建一个假帧环境并加载真实 content-script.js。
 *
 * 沙箱不提供 `module`，content-script.js 会执行完整 IIFE（等价于浏览器注入）；
 * 适配器逻辑用真实的 eagle-bridge-candidate-logic.js（Node require），保证声明
 * 整形 / 候选提取走生产代码。
 */
function createHarness(options = {}) {
    const isTop = options.isTop !== false;
    const hostname = options.hostname || FAKE_HOST;
    const href = options.href || (hostname === FAKE_HOST ? PAGE_URL : `https://${hostname}/embed/1`);
    const readyState = options.readyState || "loading";
    const adapters = options.adapters === undefined ? [FAKE_ADAPTER] : options.adapters;

    const state = {
        adapters,
        sent: [],
        inbox: [],
        docListeners: {},
        timers: new Map(),
        timerSequence: 0,
        intervals: new Map(),
        videoQueries: 0,
        messageListeners: [],
        // 可控时钟：取数闸门的间隔计算靠 `Date.now()`，测试里必须能确定性地推进时间。
        now: 1_700_000_000_000
    };

    const location = {
        href,
        hostname,
        origin: new URL(href).origin,
        protocol: new URL(href).protocol
    };

    const document = {
        readyState,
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
        addEventListener() {},
        postMessage() {},
        top: null
    };
    windowObject.top = isTop ? windowObject : { location: { href: "about:blank" } };

    const setTimeoutImpl = (callback, delay) => {
        state.timerSequence += 1;
        state.timers.set(state.timerSequence, { callback, delay: Number(delay) || 0 });
        return state.timerSequence;
    };
    const clearTimeoutImpl = timer => {
        state.timers.delete(timer);
    };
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
                    // 声明通道：同步回包，模拟"启动时已经拿到"；其余消息留给测试手动响应。
                    if (typeof callback === "function") callback({ ok: true, adapters: state.adapters });
                    return;
                }
                state.inbox.push({
                    message,
                    callback: typeof callback === "function" ? callback : null,
                    done: false
                });
            },
            onMessage: { addListener(listener) { state.messageListeners.push(listener); } },
            connect() {
                return {
                    postMessage() {},
                    onMessage: { addListener() {} },
                    onDisconnect: { addListener() {} }
                };
            }
        }
    };

    // 沙箱里的 `Date`：只有 `now()` 被接管，其余行为保持原生。
    class FakeDate extends Date {
        constructor(...args) {
            if (args.length === 0) super(state.now);
            else super(...args);
        }
        static now() { return state.now; }
    }

    const sandbox = {
        window: windowObject,
        document,
        location,
        Date: FakeDate,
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
        EagleBridgeCandidateLogic: LOGIC
    };
    const context = vm.createContext(sandbox);

    return {
        state,
        document,
        location,
        window: windowObject,
        /** 推进沙箱时钟（毫秒）。 */
        advance(ms) {
            state.now += Number(ms) || 0;
        },
        /** 模拟背景侧向内容脚本发一条消息（如 `discoverPageResolvers`）。 */
        trigger(message) {
            let response = null;
            for (const listener of state.messageListeners) {
                listener(message, { id: "fixture-extension-id" }, value => { response = value; });
            }
            return response;
        },
        run() {
            vm.runInContext(CONTENT_SCRIPT_SOURCE, context, { filename: "content-script.js" });
        },
        dispatch(type) {
            const listeners = (state.docListeners[type] || []).slice();
            state.docListeners[type] = (state.docListeners[type] || []).filter(entry => !entry.once);
            for (const entry of listeners) entry.listener({ type });
            return listeners.length;
        },
        runDelay(delay) {
            const matches = [...state.timers.entries()].filter(([, timer]) => timer.delay === Number(delay));
            for (const [timerId, timer] of matches) {
                state.timers.delete(timerId);
                timer.callback();
            }
            return matches.length;
        },
        sentOf(name) {
            return state.sent.filter(message => message && message.Message === name);
        },
        pending(name) {
            return state.inbox.filter(entry => !entry.done && entry.message && entry.message.Message === name);
        },
        respond(name, index, response) {
            const entries = this.pending(name);
            const entry = entries[index || 0];
            assert.ok(entry, `没有待响应的 ${name} 消息 #${index || 0}（当前 ${entries.length} 条）`);
            entry.done = true;
            if (entry.callback) entry.callback(response);
        }
    };
}

function firstCandidateFields(harness) {
    const list = harness.sentOf("addMedia").map(plain);
    assert.strictEqual(list.length, 2, "读到帧内数据后应上报 2 条候选");
    return list;
}

// ——— 场景 A：子帧按"启动 → DOMContentLoaded → 定时重试"上报，成功后停止 ———
{
    const harness = createHarness({ isTop: false, readyState: "loading" });
    harness.run();

    assert.strictEqual(harness.sentOf("getSiteAdapters").length, 1, "子帧应自己向背景侧要一次适配器声明");
    assert.strictEqual(harness.sentOf("collectPageData").length, 1, "脚本启动应立即尝试一次帧内 pageData 上报");
    const firstReport = plain(harness.sentOf("collectPageData")[0]);
    assert.deepStrictEqual(firstReport.globals, ["__PAGE_DATA__"], "上报必须带上声明里的取数入口");

    // 第一次取不到（内联数据还没写）：不应放弃，但取数请求现在过闸门（同一时刻只允许
    // 一个在飞 + 自适应退避），失败后间隔翻倍（1000 → 2000ms），所以 DOMContentLoaded
    // 与定时重试都只是**排队**，到点才发 —— 绝不超过每秒一次。
    harness.respond("collectPageData", 0, { ok: false, reason: "not_found" });
    assert.ok(harness.dispatch("DOMContentLoaded") >= 1, "应注册 DOMContentLoaded 重试");
    assert.strictEqual(harness.sentOf("collectPageData").length, 1, "未到间隔不得重复发");

    // 250ms 定时重试：这次上报还在排队（帧内入口在飞），重试直接跳过。
    assert.strictEqual(harness.runDelay(250), 1, "应有 250ms 重试定时器");
    assert.strictEqual(harness.sentOf("collectPageData").length, 1, "250ms 重试同样不得抢发");

    // 间隔到了：排队的那次请求发出（失败后间隔 2000ms）。
    assert.strictEqual(harness.runDelay(2000), 1, "闸门应按 2000ms 排期一次延后发送");
    assert.strictEqual(harness.sentOf("collectPageData").length, 2, "到点后发出第二次取数");
    harness.respond("collectPageData", 0, { ok: false, reason: "not_found" });

    // 900ms 重试再次排队（间隔已翻到 4000ms），到点后第三次取数读到数据。
    assert.strictEqual(harness.runDelay(900), 1, "应有 900ms 重试定时器");
    assert.strictEqual(harness.sentOf("collectPageData").length, 2, "900ms 重试不得抢发");
    assert.strictEqual(harness.runDelay(4000), 1, "闸门应按 4000ms 排期");
    assert.strictEqual(harness.sentOf("collectPageData").length, 3, "第三次取数");

    // 第三次读到数据：产出候选后停止重试（有新增候选 → 间隔打回 1000ms）。
    harness.respond("collectPageData", 0, { ok: true, data: PAGE_DATA_PAYLOAD });
    const candidates = firstCandidateFields(harness);
    assert.deepStrictEqual(candidates.map(candidate => candidate.url), [
        "https://cdn.example.invalid/v/720.mp4",
        "https://cdn.example.invalid/v/360.mp4"
    ]);
    assert.strictEqual(candidates[0].requestId, "page-data-vid-1:video:720p");
    assert.strictEqual(candidates[0].href, PAGE_URL);
    assert.strictEqual(candidates[0].mime, "video/mp4");
    assert.strictEqual(candidates[0].requestHeaders.origin, "https://fixture.example");
    assert.strictEqual(candidates[0].mediaMeta.resolver, "page");
    assert.strictEqual(candidates[0].mediaMeta.role, "video");
    assert.strictEqual(candidates[0].mediaMeta.qualitySource, "page_data");
    assert.strictEqual(candidates[0].mediaMeta.title, "帧内标题");
    assert.strictEqual(candidates[0].mediaMeta.groupKey, "vid-1");
    assert.strictEqual(candidates[0].mediaMeta.thumbnailUrl, "https://cdn.example.invalid/cover.jpg");

    // 子帧不执行顶层专属路径：DOM video 扫描、位置跟踪、发现监听器都不该出现。
    assert.strictEqual(harness.state.videoQueries, 0, "子帧不得执行 DOM video 扫描（仍只在顶层）");
    assert.strictEqual(harness.state.intervals.size, 0, "子帧不得启动页面位置跟踪");
    assert.strictEqual(harness.state.docListeners.play, undefined, "子帧不得注册播放器发现监听器");

    assert.strictEqual(harness.runDelay(1800), 0, "成功上报后 1800ms 重试应被取消");
    assert.strictEqual(harness.sentOf("collectPageData").length, 3, "成功上报后不得再发 collectPageData");
    assert.strictEqual(harness.dispatch("DOMContentLoaded"), 0, "DOMContentLoaded 重试监听器应只触发一次");
    assert.strictEqual(harness.sentOf("collectPageData").length, 3);
}

// ——— 场景 B：顶层帧两条路径都上报；同一帧按地址去重 ———
{
    const harness = createHarness({ isTop: true, readyState: "complete" });
    harness.run();

    assert.strictEqual(harness.sentOf("getSiteAdapters").length, 1, "适配器声明只应向背景侧要一次");
    assert.strictEqual(
        harness.sentOf("collectPageData").length,
        1,
        "顶层两路 pageData 上报（帧内入口 + discoverPageResolvers）应被闸门合并成一次发送"
    );
    assert.ok(harness.state.videoQueries >= 1, "顶层仍应执行 DOM video 扫描");
    assert.strictEqual(harness.state.intervals.size, 1, "顶层仍应启动页面位置跟踪");
    assert.ok(harness.state.docListeners.play, "顶层仍应注册播放器发现监听器");

    // 两路上报共用同一次发送的应答：同一批地址只入列一次。
    harness.respond("collectPageData", 0, { ok: true, data: PAGE_DATA_PAYLOAD });
    const pageDataCandidates = plain(harness.sentOf("addMedia"))
        .filter(item => item.mediaMeta && item.mediaMeta.qualitySource === "page_data");
    assert.strictEqual(pageDataCandidates.length, 2, "同一帧两路上报同一批地址只应入列一次");
    assert.strictEqual(new Set(pageDataCandidates.map(item => item.url)).size, 2, "pageData 候选地址不得重复");
}

// ——— 场景 C：帧不命中任何适配器时不上报 ———
{
    const harness = createHarness({
        isTop: false,
        hostname: "other.example",
        href: "https://other.example/embed/1",
        readyState: "loading"
    });
    harness.run();
    harness.dispatch("DOMContentLoaded");
    [250, 900, 1800].forEach(delay => harness.runDelay(delay));

    assert.strictEqual(harness.sentOf("collectPageData").length, 0, "帧 URL 不命中适配器时不得上报 pageData");
    assert.strictEqual(harness.state.videoQueries, 0, "子帧仍不得执行 DOM video 扫描");
}

// ——— 场景 D：命中适配器，但 pageData 声明不可用时不上报 ———
{
    const noPageDataAdapter = {
        ...FAKE_ADAPTER,
        pageData: { hooks: [{ urlPattern: "fixture.example/api", streams: [] }] }
    };
    const harness = createHarness({
        isTop: false,
        adapters: [noPageDataAdapter],
        readyState: "loading"
    });
    harness.run();
    harness.dispatch("DOMContentLoaded");
    [250, 900, 1800].forEach(delay => harness.runDelay(delay));

    assert.strictEqual(harness.sentOf("collectPageData").length, 0, "声明不可用时不得上报 pageData");
}

// ——— 场景 F：取数闸门（在飞唯一 / 自适应退避 / 每秒最多一次）———
{
    const harness = createHarness({ isTop: true, readyState: "complete" });
    harness.run();
    assert.strictEqual(harness.sentOf("collectPageData").length, 1, "启动时只发一次");

    // 在飞：DOM 抖动（重复触发顶层发现）不得再发。
    harness.trigger({ Message: "discoverPageResolvers" });
    harness.trigger({ Message: "discoverPageResolvers" });
    assert.strictEqual(harness.sentOf("collectPageData").length, 1, "未收到应答前不得再发");

    // 失败应答（in_flight / throttled / circuit_open 一律按失败处理，不抛错、不刷日志）：
    // 间隔 ×2（1000 → 2000ms），排队的那次到点才发。
    harness.respond("collectPageData", 0, { ok: false, reason: "in_flight" });
    harness.trigger({ Message: "discoverPageResolvers" });
    assert.strictEqual(harness.sentOf("collectPageData").length, 1, "未到间隔不得再发");
    assert.strictEqual(harness.runDelay(2000), 1, "失败后间隔应为 2000ms");
    let sent = 2;
    assert.strictEqual(harness.sentOf("collectPageData").length, sent, "到点后只发一次");

    // 连续失败：间隔一路翻倍，封顶 30000ms。
    for (const next of [4000, 8000, 16000, 30000, 30000]) {
        harness.respond("collectPageData", 0, { ok: false, reason: "circuit_open" });
        harness.trigger({ Message: "discoverPageResolvers" });
        assert.strictEqual(harness.sentOf("collectPageData").length, sent, `间隔 ${next}ms 未到不得再发`);
        assert.strictEqual(harness.runDelay(next), 1, `应按 ${next}ms 排期`);
        sent += 1;
        assert.strictEqual(harness.sentOf("collectPageData").length, sent, "到点后只发一次");
    }

    // 时钟走过间隔：立即发（不再排期）。
    harness.respond("collectPageData", 0, { ok: false, reason: "throttled" });
    harness.advance(60000);
    harness.trigger({ Message: "discoverPageResolvers" });
    sent += 1;
    assert.strictEqual(harness.sentOf("collectPageData").length, sent, "已过间隔应立即发");

    // 读到数据且有新增候选：间隔打回 1000ms。
    harness.respond("collectPageData", 0, { ok: true, data: PAGE_DATA_PAYLOAD });
    harness.trigger({ Message: "discoverPageResolvers" });
    assert.strictEqual(harness.sentOf("collectPageData").length, sent, "未到 1000ms 不得再发");
    assert.strictEqual(harness.runDelay(1000), 1, "有新增候选后间隔应重置为 1000ms");
    sent += 1;
    assert.strictEqual(harness.sentOf("collectPageData").length, sent);

    // 页面地址变化：间隔打回 1000ms。
    harness.respond("collectPageData", 0, { ok: false, reason: "throttled" });
    harness.trigger({ Message: "discoverPageResolvers" });
    assert.strictEqual(harness.runDelay(2000), 1, "失败后间隔 2000ms");
    sent += 1;
    harness.respond("collectPageData", 0, { ok: false, reason: "throttled" });
    harness.location.href = `${PAGE_URL}?t=2`;
    harness.trigger({ Message: "discoverPageResolvers" });
    assert.strictEqual(harness.runDelay(1000), 1, "页面地址变化后间隔应重置为 1000ms");
    assert.strictEqual(harness.runDelay(4000), 0, "不应再有 4000ms 的旧排期");
    sent += 1;
    assert.strictEqual(harness.sentOf("collectPageData").length, sent);

    // 声明（globals / scriptMarkers / jsonScripts）变化：间隔同样打回 1000ms。
    harness.respond("collectPageData", 0, { ok: false, reason: "throttled" });
    harness.state.adapters[0].pageData.globals = ["__PAGE_DATA__", "__EXTRA__"];
    harness.trigger({ Message: "discoverPageResolvers" });
    assert.strictEqual(harness.runDelay(1000), 1, "声明变化后间隔应重置为 1000ms");
    sent += 1;
    assert.strictEqual(harness.sentOf("collectPageData").length, sent);
}

// ——— 场景 E：源码 / 清单层面的约束 ———
{
    const discoverBody = functionBody(CONTENT_SCRIPT_SOURCE, "discoverPageResolvers");
    assert.ok(
        discoverBody.includes("if (window.top !== window) return;"),
        "discoverPageResolvers 的顶层门禁必须保留"
    );
    assert.ok(discoverBody.includes("discoverStructuredPageResolver(logic);"), "结构化页面解析仍只走顶层");
    assert.ok(discoverBody.includes('document.querySelectorAll("video")'), "DOM video 扫描仍只走顶层");

    for (const name of ["startPageResolverDiscovery", "resetPageDiscovery", "initializePageLocationTracking"]) {
        assert.ok(
            functionBody(CONTENT_SCRIPT_SOURCE, name).includes("window.top !== window"),
            `${name} 的顶层门禁必须保留`
        );
    }

    const frameEntryBody = functionBody(CONTENT_SCRIPT_SOURCE, "reportFrameDeclaredPageData");
    assert.ok(!frameEntryBody.includes("window.top"), "帧内 pageData 入口不得带顶层门禁");
    assert.ok(frameEntryBody.includes("requestSiteAdapters("), "每个帧应各自向背景侧要声明");
    assert.ok(frameEntryBody.includes("adapterForCurrentPage(logic)"), "帧内入口应复用适配器匹配");
    assert.ok(
        frameEntryBody.includes("reportDeclaredPageData(logic, adapter, null"),
        "帧内入口应复用 reportDeclaredPageData，而不是复制一份实现"
    );
    assert.ok(!frameEntryBody.includes('document.querySelectorAll("video")'), "帧内入口不得做 DOM 扫描");

    const startBody = functionBody(CONTENT_SCRIPT_SOURCE, "startFramePageDataReporting");
    assert.ok(startBody.includes("DOMContentLoaded"), "启动时应安排 DOMContentLoaded 重试");
    for (const delay of ["250", "900", "1800"]) {
        assert.ok(startBody.includes(delay), `启动时应安排 ${delay}ms 重试`);
    }
    assert.ok(!startBody.includes("window.top"), "启动入口本身不得带顶层门禁");

    assert.strictEqual(
        (CONTENT_SCRIPT_SOURCE.match(/"collectPageData"/g) || []).length,
        1,
        "collectPageData 消息只应存在一份实现（帧内入口复用同一条通道）"
    );
    assert.strictEqual(
        (CONTENT_SCRIPT_SOURCE.match(/startFramePageDataReporting\(\);/g) || []).length,
        1,
        "帧内入口应在脚本启动时调用一次"
    );
    const callIndex = CONTENT_SCRIPT_SOURCE.lastIndexOf("startFramePageDataReporting();");
    const startupIndex = CONTENT_SCRIPT_SOURCE.lastIndexOf('if (document.readyState === "loading") {');
    assert.ok(callIndex > 0 && callIndex < startupIndex, "帧内入口应在顶层发现启动块之前启动");

    const collectBody = functionBody(BACKGROUND_SOURCE, "collectDeclaredPageData");
    assert.ok(collectBody.includes("target.frameIds = [frameId];"), "背景侧应按 frameId 只采当前帧");
    assert.ok(
        BACKGROUND_SOURCE.includes("collectDeclaredPageData(sender.tab.id, sender.frameId, Message)"),
        "collectPageData 路由应把 sender.frameId 透传下去"
    );

    const contentScriptEntries = (MANIFEST.content_scripts || []).filter(entry =>
        Array.isArray(entry.js) && entry.js.includes("js/content-script.js")
    );
    assert.strictEqual(contentScriptEntries.length, 1, "不得新增注入 content-script.js 的条目");
    assert.strictEqual((MANIFEST.content_scripts || []).length, 2, "不得新增 content_scripts 条目");
    assert.strictEqual(contentScriptEntries[0].all_frames, true, "content-script 必须在所有帧注入");
    assert.strictEqual(contentScriptEntries[0].run_at, "document_start", "content-script 必须在 document_start 注入");
    assert.strictEqual(
        (MANIFEST.content_scripts || []).filter(entry => entry.world === "MAIN").length,
        1,
        "MAIN world 只应有既有的 page-hook 一个入口"
    );
}

console.log("test_frame_pagedata: OK（子帧重试链 / 顶层去重 / 门禁与清单约束全部通过）");
