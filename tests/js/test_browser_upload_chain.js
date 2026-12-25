"use strict";

/*
 * 浏览器中转上传链路的回归（AD-8 / 04 §2.5）。
 *
 * 覆盖 extension/js/eagle-bridge.js 的上传链路：
 * - 分片请求必须带身份头（否则桌面端 originGate 一律 403）；
 * - 续传时源站必须按 Range 续拉；源站忽略 Range（回 200）时丢弃前 received 字节；
 * - 已到齐（416 且声明字节数已收满）时直接收尾；
 * - 失败路径必须落盘**真实**进度与真实错误（不是 ReferenceError）；
 * - 拉源站要带会话凭据（Cookie 靠 credentials，Referer 靠 referrer 选项）；
 * - 轨道键与桌面端 trackRole(kind, multi) 一致（字幕不与音频撞键）；
 * - 请求头白名单与 6 KiB 预算；runtimeHeaders[].extra；版本检查的重载护栏。
 *
 * 被测文件是 Service Worker 脚本（顶层直接挂 chrome 监听），因此用 vm 在假的
 * chrome / fetch 环境里加载，不改动被测源码。
 *
 * 运行：node tests\js\test_browser_upload_chain.js（CommonJS、无框架、无需依赖）。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const root = path.resolve(__dirname, "..", "..");
const authLogic = require(path.join(root, "extension", "js", "eagle-bridge-auth-logic.js"));
const bridgeSource = fs.readFileSync(path.join(root, "extension", "js", "eagle-bridge.js"), "utf8");

// 被测脚本不是 UMD：把需要的符号挂到全局，供断言直接调用。
const EXPORT_SNIPPET = "\n;globalThis.__eagleBridgeTest = { eagleBridgeTrackKeys, eagleBridgePrivateHeaders,"
    + " eagleBridgeCreatePlan, eagleBridgeBeginUpload, eagleBridgePushChunk, eagleBridgeRunUpload,"
    + " eagleBridgeFetchSource, eagleBridgeCheckDesktopVersion, eagleBridgeAllowReload,"
    + " eagleBridgeUploadLoops, eagleBridgeUploadKey };\n";

const DESKTOP_ORIGIN = "http://127.0.0.1:47652";
const CHUNK_BYTES = 1024 * 1024;   // docs/03-DATA.md §4.6
const HEADER_BUDGET_BYTES = 6144;

function jsonResponse(status, payload) {
    return { ok: status >= 200 && status < 300, status, json: () => Promise.resolve(payload) };
}

function healthPayload(version) {
    return {
        ok: true,
        data: {
            service: "liudi-desktop",
            version: version || "1.0.0",
            apiProtocol: 1,
            eagleAvailable: true,
            mediaToolsReady: true
        }
    };
}

function streamResponse(status, chunks) {
    const queue = chunks.map(value => ({ done: false, value }));
    return {
        ok: status >= 200 && status < 300,
        status,
        body: {
            getReader() {
                return {
                    read() {
                        const next = queue.shift();
                        return Promise.resolve(next || { done: true, value: undefined });
                    }
                };
            }
        },
        arrayBuffer() {
            const total = chunks.reduce((sum, chunk) => sum + chunk.length, 0);
            const merged = new Uint8Array(total);
            let cursor = 0;
            for (const chunk of chunks) {
                merged.set(chunk, cursor);
                cursor += chunk.length;
            }
            return Promise.resolve(merged.buffer);
        }
    };
}

function toBytes(body) {
    if (ArrayBuffer.isView(body)) {
        return new Uint8Array(body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength));
    }
    return new Uint8Array(body);
}

function headerValue(headers, name) {
    const target = String(name).toLowerCase();
    for (const [key, value] of Object.entries(headers || {})) {
        if (String(key).toLowerCase() === target) return value;
    }
    return undefined;
}

function createBridge(options = {}) {
    const session = Object.assign({}, options.session || {});
    const local = Object.assign({}, options.local || {});
    const calls = { desktop: [], source: [], reloads: 0 };
    const listeners = { message: [], alarm: [], startup: [], installed: [] };
    let impl = options.fetchImpl || {
        desktop: () => Promise.resolve(jsonResponse(200, healthPayload())),
        source: () => Promise.reject(new Error("unexpected source call"))
    };

    const context = {
        console,
        setTimeout,
        clearTimeout,
        setInterval(...args) {
            const timer = setInterval(...args);
            // 保活心跳不得让测试进程挂住。
            if (timer && typeof timer.unref === "function") timer.unref();
            return timer;
        },
        clearInterval,
        URLSearchParams,
        EagleBridgeAuthLogic: authLogic,
        fetch(url, init) {
            const record = { url: String(url), init: init || {} };
            if (record.url.indexOf(DESKTOP_ORIGIN) === 0) {
                calls.desktop.push(record);
                return impl.desktop(record);
            }
            calls.source.push(record);
            return impl.source(record);
        },
        chrome: {
            storage: {
                ...(options.noSession ? {} : {
                    session: {
                        get(key) { return Promise.resolve({ [key]: session[key] }); },
                        set(values) { Object.assign(session, values); return Promise.resolve(); }
                    }
                }),
                ...(options.noLocal ? {} : {
                    local: {
                        get(key) { return Promise.resolve({ [key]: local[key] }); },
                        set(values) { Object.assign(local, values); return Promise.resolve(); }
                    }
                })
            },
            alarms: { create() {}, onAlarm: { addListener(fn) { listeners.alarm.push(fn); } } },
            runtime: {
                onStartup: { addListener(fn) { listeners.startup.push(fn); } },
                onInstalled: { addListener(fn) { listeners.installed.push(fn); } },
                onMessage: { addListener(fn) { listeners.message.push(fn); } },
                getPlatformInfo(callback) { if (callback) callback({ os: "win" }); },
                getManifest() { return { version: options.manifestVersion || "1.0.0" }; },
                reload() { calls.reloads += 1; }
            },
            tabs: { query() { return Promise.resolve([]); }, get() { return Promise.resolve({}); } },
            cookies: { getAll() { return Promise.resolve([]); } }
        }
    };
    context.globalThis = context;
    vm.createContext(context);
    vm.runInContext(bridgeSource + EXPORT_SNIPPET, context, { filename: "eagle-bridge.js" });
    return {
        api: context.__eagleBridgeTest,
        calls,
        session,
        local,
        listeners,
        setFetch(next) { impl = next; },
        progress(planId, track) {
            const state = session.downloadTransferStation || {};
            return (state.uploads || {})[planId + ":" + track];
        }
    };
}

async function settle(turns = 25) {
    for (let index = 0; index < turns; index += 1) {
        await new Promise(resolve => setImmediate(resolve));
    }
}

/** 等加载期的端口探测 / 版本检查 / 续传恢复跑完，再清空调用记录。 */
async function readyBridge(options) {
    const harness = createBridge(options);
    await settle();
    let previous = -1;
    for (let turn = 0; turn < 50 && harness.calls.desktop.length !== previous; turn += 1) {
        previous = harness.calls.desktop.length;
        await settle(3);
    }
    harness.calls.desktop.length = 0;
    harness.calls.source.length = 0;
    return harness;
}

function uploadImpl(options) {
    const pushes = [];
    const begins = [];
    const finishes = [];
    const sources = [];
    return {
        pushes,
        begins,
        finishes,
        sources,
        impl: {
            desktop(record) {
                const method = String(record.init.method || "GET").toUpperCase();
                const url = record.url;
                if (url.indexOf("/health") >= 0) return Promise.resolve(jsonResponse(200, healthPayload()));
                if (url.indexOf("/api/upload") < 0) throw new Error("unexpected desktop call " + method + " " + url);
                if (method === "PUT") {
                    const body = JSON.parse(record.init.body);
                    begins.push({ body, headers: record.init.headers || {} });
                    return Promise.resolve(jsonResponse(200, {
                        ok: true,
                        data: { file: "f-" + body.track, received: options.beginReceived || 0 }
                    }));
                }
                if (method === "POST") {
                    const query = new URL(url).searchParams;
                    const offset = Number(query.get("offset"));
                    const bytes = toBytes(record.init.body);
                    pushes.push({
                        planId: query.get("planId"),
                        track: query.get("track"),
                        offset,
                        bytes,
                        headers: record.init.headers || {}
                    });
                    if (options.pushFailure) {
                        return Promise.resolve(jsonResponse(409, { ok: false, error: options.pushFailure }));
                    }
                    return Promise.resolve(jsonResponse(200, { ok: true, data: { received: offset + bytes.length } }));
                }
                if (method === "DELETE") {
                    finishes.push(JSON.parse(record.init.body));
                    return Promise.resolve(jsonResponse(200, { ok: true, data: {} }));
                }
                throw new Error("unexpected method " + method);
            },
            source(record) {
                sources.push(record);
                return Promise.resolve(options.source());
            }
        }
    };
}

const failures = [];

async function check(name, fn) {
    try {
        await fn();
        console.log("ok - " + name);
    } catch (error) {
        failures.push(name);
        console.error("FAIL - " + name);
        console.error(error && error.stack ? error.stack : error);
    }
}

async function main() {
    await check("轨道键与桌面端 uploadTrackKeys 对齐（字幕不与音频撞键、多条字幕各占一键）", async () => {
        const harness = await readyBridge();
        const api = harness.api;
        // 单条非字幕 → main；单条字幕仍是 subtitle（桌面端按 Kind 判字幕，键不随条数变化）
        assert.deepStrictEqual(Array.from(api.eagleBridgeTrackKeys([{ role: "video" }])), ["main"]);
        assert.deepStrictEqual(Array.from(api.eagleBridgeTrackKeys([{ role: "subtitle" }])), ["subtitle"]);
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([{ role: "video" }, { role: "Audio" }, { role: " Subtitle " }])),
            ["video", "audio", "subtitle"]
        );
        // 多条字幕按出现顺序编号：第 1 条 subtitle、第 2 条 subtitle2
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([
                { role: "video" },
                { role: "subtitle" },
                { role: "subtitle" },
                { role: "subtitle" }
            ])),
            ["video", "subtitle", "subtitle2", "subtitle3"]
        );
        // 未知 role 一律归 video（与桌面端 api 侧 streamKind 同口径），同类轨按出现顺序编号
        assert.deepStrictEqual(Array.from(api.eagleBridgeTrackKeys([{}, {}])), ["video", "video2"]);
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([{ role: "video" }, { role: "file" }])),
            ["video", "video2"]
        );
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([{ role: "image" }, { role: "image" }])),
            ["video", "video2"]
        );
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([{ role: "audio" }, { role: "audio" }])),
            ["audio", "audio2"]
        );
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([{ role: "video" }, { role: "audio" }, { role: "file" }])),
            ["video", "audio", "video2"]
        );
        // 单条非字幕恒为 main（含单条 audio 与单条未知 role）；单条字幕仍是 subtitle
        assert.deepStrictEqual(Array.from(api.eagleBridgeTrackKeys([{ role: "audio" }])), ["main"]);
        assert.deepStrictEqual(Array.from(api.eagleBridgeTrackKeys([{ role: "hls" }])), ["main"]);
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([{ role: "video" }, { role: "subtitle" }])),
            ["video", "subtitle"]
        );
        assert.deepStrictEqual(
            Array.from(api.eagleBridgeTrackKeys([
                { role: "video" },
                { role: "audio" },
                { role: "subtitle" },
                { role: "subtitle" },
                { role: "subtitle" }
            ])),
            ["video", "audio", "subtitle", "subtitle2", "subtitle3"]
        );
        // 返回值必须与 items 等长、按下标一一对应，且一次调用内两两不同
        const manyItems = [
            { role: "video" },
            { role: "audio" },
            { role: "file" },
            { role: "subtitle" },
            { role: "subtitle" }
        ];
        const manyKeys = Array.from(api.eagleBridgeTrackKeys(manyItems));
        assert.strictEqual(manyKeys.length, manyItems.length, "返回值必须与 items 等长");
        assert.strictEqual(new Set(manyKeys).size, manyKeys.length, "一次调用内轨道键必须两两不同");
        assert.deepStrictEqual(manyKeys, ["video", "audio", "video2", "subtitle", "subtitle2"]);

        const stub = uploadImpl({ beginReceived: 0, source: () => streamResponse(200, [new Uint8Array([1])]) });
        harness.setFetch(stub.impl);
        const begun = await api.eagleBridgeBeginUpload({
            planId: "plan-track",
            track: "subtitle",
            declaredBytes: 1,
            sourceUrl: "https://cdn.example/s.vtt"
        });
        assert.strictEqual(begun.track, "subtitle");
        assert.strictEqual(stub.begins[0].body.track, "subtitle");
        const second = await api.eagleBridgeBeginUpload({
            planId: "plan-track",
            track: "subtitle2",
            declaredBytes: 1,
            sourceUrl: "https://cdn.example/s2.vtt"
        });
        assert.strictEqual(second.track, "subtitle2", "第二条字幕的键必须被接受");
        // 四个基名各自带可选数字后缀都必须被放行（video2 / audio2 / main2 / subtitle3）
        for (const track of ["video2", "audio2", "main2", "subtitle3"]) {
            const view = await api.eagleBridgeBeginUpload({
                planId: "plan-track",
                track,
                declaredBytes: 1,
                sourceUrl: "https://cdn.example/" + track
            });
            assert.strictEqual(view.track, track, "轨道键 " + track + " 必须被接受");
        }

        await assert.rejects(() => api.eagleBridgeBeginUpload({
            planId: "plan-track",
            track: "caption",
            sourceUrl: "https://cdn.example/x"
        }));
        await assert.rejects(() => api.eagleBridgeBeginUpload({
            planId: "plan-track",
            track: "subtitle2x",
            sourceUrl: "https://cdn.example/x"
        }));
        await assert.rejects(() => api.eagleBridgeBeginUpload({
            planId: "plan-track",
            track: "video2x",
            sourceUrl: "https://cdn.example/x"
        }));
    });

    await check("两条字幕：两个不同上传键，第二条不被 reused 短路", async () => {
        const harness = await readyBridge();
        const gates = [];
        const stub = uploadImpl({
            beginReceived: 0,
            source() {
                let release;
                const promise = new Promise(resolve => { release = resolve; });
                gates.push(() => release(streamResponse(200, [new Uint8Array([1, 2, 3])])));
                return promise;
            }
        });
        harness.setFetch(stub.impl);
        const keys = Array.from(harness.api.eagleBridgeTrackKeys([
            { role: "video" },
            { role: "audio" },
            { role: "subtitle" },
            { role: "subtitle" }
        ]));
        assert.deepStrictEqual(keys, ["video", "audio", "subtitle", "subtitle2"]);

        const first = harness.api.eagleBridgeRunUpload({
            planId: "plan-two-subs",
            track: keys[2],
            declaredBytes: 3,
            sourceUrl: "https://cdn.example/s1.vtt"
        });
        const second = harness.api.eagleBridgeRunUpload({
            planId: "plan-two-subs",
            track: keys[3],
            declaredBytes: 3,
            sourceUrl: "https://cdn.example/s2.vtt"
        });
        assert.strictEqual(harness.api.eagleBridgeUploadLoops.size, 2, "两条字幕必须各起一个上传循环");

        await settle();
        assert.deepStrictEqual(stub.begins.map(entry => entry.body.track).sort(), ["subtitle", "subtitle2"]);
        gates.forEach(release => release());
        const results = await Promise.all([first, second]);
        results.forEach(result => assert.ok(!result.reused, "第二条字幕不得被 reused 短路"));
        assert.deepStrictEqual(stub.pushes.map(push => push.track).sort(), ["subtitle", "subtitle2"]);
        assert.strictEqual(stub.finishes.length, 2, "两条字幕都必须各自收尾");
    });

    await check("分片上传带 X-Liudi-Client 身份头", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({ beginReceived: 0, source: () => streamResponse(200, [new Uint8Array([1])]) });
        harness.setFetch(stub.impl);
        const received = await harness.api.eagleBridgePushChunk("plan-h", "main", 0, new Uint8Array([1, 2, 3]));
        assert.strictEqual(received, 3);
        assert.strictEqual(stub.pushes.length, 1);
        assert.strictEqual(headerValue(stub.pushes[0].headers, "X-Liudi-Client"), "1");
        assert.strictEqual(headerValue(stub.pushes[0].headers, "content-type"), "application/octet-stream");
    });

    await check("续传：源站按 Range 回 206 时直接使用", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({
            beginReceived: 5,
            source: () => streamResponse(206, [new Uint8Array([5, 6, 7, 8, 9])])
        });
        harness.setFetch(stub.impl);
        const result = await harness.api.eagleBridgeRunUpload({
            planId: "plan-206",
            track: "main",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        });
        assert.strictEqual(result.received, 10);
        assert.strictEqual(headerValue(stub.sources[0].init.headers, "range"), "bytes=5-");
        assert.strictEqual(stub.pushes.length, 1);
        assert.strictEqual(stub.pushes[0].offset, 5);
        assert.deepStrictEqual(Array.from(stub.pushes[0].bytes), [5, 6, 7, 8, 9]);
        assert.strictEqual(stub.finishes.length, 1);
        assert.strictEqual(harness.progress("plan-206", "main").done, true);
    });

    await check("续传：源站忽略 Range 回 200 时丢弃前 received 字节", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({
            beginReceived: 5,
            source: () => streamResponse(200, [new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 9])])
        });
        harness.setFetch(stub.impl);
        const result = await harness.api.eagleBridgeRunUpload({
            planId: "plan-200",
            track: "video",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        });
        assert.strictEqual(result.received, 10);
        assert.strictEqual(headerValue(stub.sources[0].init.headers, "range"), "bytes=5-");
        assert.strictEqual(stub.pushes.length, 1);
        assert.strictEqual(stub.pushes[0].offset, 5);
        assert.deepStrictEqual(Array.from(stub.pushes[0].bytes), [5, 6, 7, 8, 9]);
    });

    await check("续传：跨分片时不把源站第 0 字节写到 offset > 0", async () => {
        const harness = await readyBridge();
        const total = CHUNK_BYTES + 64;
        const received = 5;
        const full = new Uint8Array(total);
        for (let index = 0; index < total; index += 1) full[index] = index % 251;
        const stub = uploadImpl({
            beginReceived: received,
            source: () => streamResponse(200, [full.subarray(0, 4096), full.subarray(4096)])
        });
        harness.setFetch(stub.impl);
        const result = await harness.api.eagleBridgeRunUpload({
            planId: "plan-big",
            track: "audio",
            declaredBytes: total,
            sourceUrl: "https://cdn.example/big.m4a"
        });
        assert.strictEqual(result.received, total);
        assert.strictEqual(stub.pushes.length, 2);
        assert.strictEqual(stub.pushes[0].offset, received);
        assert.strictEqual(stub.pushes[0].bytes.length, CHUNK_BYTES);
        assert.strictEqual(stub.pushes[1].offset, received + CHUNK_BYTES);
        assert.strictEqual(stub.pushes[1].bytes.length, total - received - CHUNK_BYTES);
        const pushed = new Uint8Array(total - received);
        let cursor = 0;
        for (const push of stub.pushes) {
            pushed.set(push.bytes, cursor);
            cursor += push.bytes.length;
        }
        assert.strictEqual(pushed[0], full[received], "首个上推字节必须是源站第 received 字节");
        assert.deepStrictEqual(
            Array.from(pushed.subarray(0, 16)),
            Array.from(full.subarray(received, received + 16))
        );
    });

    await check("续传：无流降级分支同样丢弃前 received 字节", async () => {
        const harness = await readyBridge();
        const full = new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);
        const stub = uploadImpl({
            beginReceived: 5,
            source: () => ({ ok: true, status: 200, arrayBuffer: () => Promise.resolve(full.buffer.slice(0)) })
        });
        harness.setFetch(stub.impl);
        await harness.api.eagleBridgeRunUpload({
            planId: "plan-nostream",
            track: "main",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        });
        assert.strictEqual(stub.pushes.length, 1);
        assert.strictEqual(stub.pushes[0].offset, 5);
        assert.deepStrictEqual(Array.from(stub.pushes[0].bytes), [5, 6, 7, 8, 9]);
    });

    await check("续传：源站内容比已收字节短时报错，不写坏文件", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({
            beginReceived: 8,
            source: () => streamResponse(200, [new Uint8Array([0, 1, 2])])
        });
        harness.setFetch(stub.impl);
        await assert.rejects(() => harness.api.eagleBridgeRunUpload({
            planId: "plan-short",
            track: "main",
            declaredBytes: 3,
            sourceUrl: "https://cdn.example/a.mp4"
        }));
        assert.strictEqual(stub.pushes.length, 0, "不得把任何字节写到 offset > 0");
        assert.strictEqual(
            stub.finishes.filter(entry => entry.state === "complete").length,
            0,
            "不得收尾（complete）"
        );
        assert.strictEqual(stub.finishes.length, 1, "失败必须向桌面端报告 aborted");
        assert.strictEqual(stub.finishes[0].state, "aborted");
        assert.ok(harness.progress("plan-short", "main").error.indexOf("无法续传") >= 0);
    });

    await check("续传：416 且已到齐时直接收尾", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({ beginReceived: 10, source: () => streamResponse(416, []) });
        harness.setFetch(stub.impl);
        const result = await harness.api.eagleBridgeRunUpload({
            planId: "plan-416",
            track: "main",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        });
        assert.strictEqual(result.received, 10);
        assert.strictEqual(stub.pushes.length, 0);
        assert.strictEqual(stub.finishes.length, 1);
        assert.strictEqual(stub.finishes[0].state, "complete");
        const progress = harness.progress("plan-416", "main");
        assert.strictEqual(progress.done, true);
        assert.strictEqual(progress.received, 10);
    });

    await check("416 但未到齐时报错而不收尾", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({ beginReceived: 4, source: () => streamResponse(416, []) });
        harness.setFetch(stub.impl);
        await assert.rejects(() => harness.api.eagleBridgeRunUpload({
            planId: "plan-416b",
            track: "main",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        }));
        assert.strictEqual(
            stub.finishes.filter(entry => entry.state === "complete").length,
            0,
            "不得收尾（complete）"
        );
        assert.strictEqual(stub.finishes.length, 1, "失败必须向桌面端报告 aborted");
        const progress = harness.progress("plan-416b", "main");
        assert.strictEqual(progress.done, false);
        assert.ok(progress.error.indexOf("416") >= 0, "必须保留真实错误：" + progress.error);
    });

    await check("失败路径落盘真实进度与真实错误（不是 ReferenceError）", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({ beginReceived: 7, source: () => streamResponse(500, []) });
        harness.setFetch(stub.impl);
        await assert.rejects(() => harness.api.eagleBridgeRunUpload({
            planId: "plan-500",
            track: "main",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        }));
        const progress = harness.progress("plan-500", "main");
        assert.strictEqual(progress.done, false);
        assert.strictEqual(progress.received, 7, "失败时必须写出真实进度");
        assert.ok(progress.error.indexOf("500") >= 0, "必须保留真实错误：" + progress.error);
        assert.ok(progress.error.indexOf("offset is not defined") < 0, "不得出现 ReferenceError：" + progress.error);
    });

    await check("upload_offset_mismatch 时记录服务端 received", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({
            beginReceived: 0,
            source: () => streamResponse(200, [new Uint8Array([1, 2, 3, 4])]),
            pushFailure: { code: "upload_offset_mismatch", message: "偏移不匹配", received: 9 }
        });
        harness.setFetch(stub.impl);
        await assert.rejects(() => harness.api.eagleBridgeRunUpload({
            planId: "plan-mismatch",
            track: "main",
            declaredBytes: 4,
            sourceUrl: "https://cdn.example/a.mp4"
        }));
        const progress = harness.progress("plan-mismatch", "main");
        assert.strictEqual(progress.received, 9, "必须记录服务端偏移，便于下次 PUT 续传");
        assert.ok(progress.error.indexOf("偏移不匹配") >= 0);
    });

    await check("拉源站带会话凭据（credentials / referrer / 白名单头）", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({
            beginReceived: 4,
            source: () => streamResponse(206, [new Uint8Array([4, 5, 6, 7, 8, 9])])
        });
        harness.setFetch(stub.impl);
        await harness.api.eagleBridgeRunUpload({
            planId: "plan-cred",
            track: "main",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4",
            requestHeaders: {
                Referer: "https://page.example/watch",
                Authorization: "Bearer token",
                "X-Sign": "sig",
                Cookie: "a=b",
                "User-Agent": "UA/1.0",
                "Sec-Fetch-Site": "same-origin"
            }
        });
        const init = stub.sources[0].init;
        assert.strictEqual(init.credentials, "include");
        assert.strictEqual(init.referrer, "https://page.example/watch");
        assert.strictEqual(init.referrerPolicy, "no-referrer-when-downgrade");
        assert.strictEqual(headerValue(init.headers, "range"), "bytes=4-");
        assert.strictEqual(headerValue(init.headers, "authorization"), "Bearer token");
        assert.strictEqual(headerValue(init.headers, "x-sign"), "sig");
        // fetch 禁止直接设置这些头：必须如实不设置，而不是假装能设。
        assert.strictEqual(headerValue(init.headers, "referer"), undefined);
        assert.strictEqual(headerValue(init.headers, "cookie"), undefined);
        assert.strictEqual(headerValue(init.headers, "user-agent"), undefined);
        assert.strictEqual(headerValue(init.headers, "origin"), undefined);
        assert.strictEqual(headerValue(init.headers, "sec-fetch-site"), undefined);
    });

    await check("请求头白名单放宽与 6 KiB 预算", async () => {
        const harness = await readyBridge();
        const api = harness.api;
        const allowed = api.eagleBridgePrivateHeaders({
            requestHeaders: {
                Referer: "https://page.example/",
                Origin: "https://page.example",
                Authorization: "Bearer t",
                Cookie: "a=b",
                "User-Agent": "UA",
                "X-Custom": "x",
                token: "tk",
                "Api-Key": "k",
                "Access-Token": "at",
                Sign: "s",
                "Client-Id": "cid",
                Accept: "*/*",
                "Accept-Language": "zh-CN",
                "Sec-Fetch-Site": "same-origin",
                "content-type": "video/mp4"
            }
        });
        assert.deepStrictEqual(Object.keys(allowed).sort(), [
            "accept", "accept-language", "access-token", "api-key", "authorization", "client-id",
            "cookie", "origin", "referer", "sign", "token", "user-agent", "x-custom"
        ].sort());

        const budgeted = api.eagleBridgePrivateHeaders({
            requestHeaders: {
                referer: "r",
                "x-a": "A".repeat(4000),
                "x-b": "B".repeat(4000),
                token: "T".repeat(4000)
            }
        });
        let total = 0;
        for (const [name, value] of Object.entries(budgeted)) {
            total += Buffer.byteLength(name + ": " + value + "\r\n", "utf8");
        }
        assert.ok(total <= HEADER_BUDGET_BYTES, "保留头总量必须 ≤ 6144 字节，实际 " + total);
        assert.strictEqual(budgeted.referer, "r", "高优先级头必须保留");
        assert.strictEqual(budgeted["x-a"], "A".repeat(4000));
        assert.strictEqual(budgeted["x-b"], undefined, "超预算的同优先级头按顺序丢弃");
        assert.strictEqual(budgeted.token, undefined, "优先级最低的其余头先被丢弃");
    });

    await check("createPlan 的 runtimeHeaders[].extra", async () => {
        const harness = await readyBridge();
        let planBody = null;
        harness.setFetch({
            desktop(record) {
                if (record.url.indexOf("/health") >= 0) return Promise.resolve(jsonResponse(200, healthPayload()));
                if (record.url.indexOf("/api/plan") >= 0 && String(record.init.method).toUpperCase() === "POST") {
                    planBody = JSON.parse(record.init.body);
                    return Promise.resolve(jsonResponse(200, { ok: true, data: { id: "plan-extra", status: "queued" } }));
                }
                throw new Error("unexpected desktop call " + record.url);
            },
            source() { return Promise.reject(new Error("unexpected source call")); }
        });
        const plan = await harness.api.eagleBridgeCreatePlan([
            {
                url: "https://cdn.example/a.mp4",
                role: "video",
                ext: "mp4",
                type: "video/mp4",
                requestHeaders: { Referer: "https://page.example/1", "X-Sign": "s1", Authorization: "a1" }
            },
            {
                url: "https://cdn.example/a.m4a",
                role: "audio",
                ext: "m4a",
                type: "audio/mp4",
                requestHeaders: { Referer: "https://page.example/2" }
            }
        ], {});
        assert.strictEqual(plan.id, "plan-extra");
        assert.deepStrictEqual(planBody.runtimeHeaders[0].extra, { "x-sign": "s1" });
        assert.strictEqual(planBody.runtimeHeaders[0].referer, "https://page.example/1");
        assert.strictEqual(planBody.runtimeHeaders[0].authorization, "a1");
        assert.strictEqual(
            Object.prototype.hasOwnProperty.call(planBody.runtimeHeaders[1], "extra"),
            false,
            "extra 为空对象时不得发出该字段"
        );
    });

    await check("版本检查读 { ok, data } 包络且重载有 24 小时护栏", async () => {
        const harness = await readyBridge();
        harness.setFetch({
            desktop(record) {
                if (record.url.indexOf("/health") >= 0) return Promise.resolve(jsonResponse(200, healthPayload("9.9.9")));
                throw new Error("unexpected desktop call " + record.url);
            },
            source() { return Promise.reject(new Error("unexpected source call")); }
        });
        await harness.api.eagleBridgeCheckDesktopVersion();
        assert.strictEqual(harness.calls.reloads, 1, "桌面端更新时必须重载一次");
        await harness.api.eagleBridgeCheckDesktopVersion();
        assert.strictEqual(harness.calls.reloads, 1, "同一清单版本 24 小时内不得重复重载");
        harness.local.eagleBridgeReloadGuard = { manifestVersion: "1.0.0", at: Date.now() - 25 * 60 * 60 * 1000 };
        await harness.api.eagleBridgeCheckDesktopVersion();
        assert.strictEqual(harness.calls.reloads, 2, "护栏过期后允许再次重载");

        const legacy = await readyBridge();
        legacy.setFetch({
            desktop: () => Promise.resolve(jsonResponse(200, { ok: true, version: "9.9.9" })),
            source: () => Promise.reject(new Error("unexpected source call"))
        });
        await legacy.api.eagleBridgeCheckDesktopVersion();
        assert.strictEqual(legacy.calls.reloads, 1, "旧壳（version 平铺）也必须识别");

        const noLocal = createBridge({
            noLocal: true,
            fetchImpl: {
                desktop: () => Promise.resolve(jsonResponse(200, healthPayload("9.9.9"))),
                source: () => Promise.reject(new Error("unexpected source call"))
            }
        });
        assert.strictEqual(await noLocal.api.eagleBridgeAllowReload("1.0.0"), false);
        await noLocal.api.eagleBridgeCheckDesktopVersion();
        assert.strictEqual(noLocal.calls.reloads, 0, "storage.local 不可用时不得重载");
    });

    await check("runUpload：弹窗只传 items，SW 算轨道并立即应答", async () => {
        const harness = await readyBridge();
        const gates = [];
        const stub = uploadImpl({
            beginReceived: 0,
            source() {
                let release;
                const promise = new Promise(resolve => { release = resolve; });
                gates.push(() => release(streamResponse(200, [new Uint8Array([1, 2, 3])])));
                return promise;
            }
        });
        harness.setFetch(stub.impl);
        const listener = harness.listeners.message[0];
        assert.strictEqual(typeof listener, "function");

        const response = await new Promise(resolve => {
            listener({
                eagleBridge: "runUpload",
                task: {
                    planId: "plan-items",
                    items: [
                        {
                            url: "https://cdn.example/v.mp4",
                            role: "video",
                            size: 3,
                            type: "video/mp4",
                            requestHeaders: { Referer: "https://page.example/" }
                        },
                        { url: "https://cdn.example/s.vtt", role: "subtitle", size: 3, type: "text/vtt" }
                    ]
                }
            }, {}, resolve);
        });
        // 应答对象来自 vm 上下文（原型不同），先按 JSON 归一再比对。
        assert.deepStrictEqual(JSON.parse(JSON.stringify(response)), { ok: true, data: { ok: true, started: 2 } });
        const loops = Array.from(harness.api.eagleBridgeUploadLoops.values());
        assert.strictEqual(loops.length, 2, "两个上传循环都必须已登记");
        assert.strictEqual(stub.pushes.length, 0, "应答时不得等上传循环跑完");
        assert.strictEqual(stub.finishes.length, 0);

        await settle();
        assert.deepStrictEqual(stub.begins.map(entry => entry.body.track).sort(), ["subtitle", "video"]);
        assert.strictEqual(gates.length, 2, "两个源站请求都在途");
        assert.strictEqual(stub.sources[0].init.referrer || stub.sources[1].init.referrer, "https://page.example/");
        gates.forEach(release => release());
        await Promise.allSettled(loops);
        assert.deepStrictEqual(stub.pushes.map(push => push.track).sort(), ["subtitle", "video"]);
        assert.strictEqual(stub.finishes.length, 2);

        const legacyStub = uploadImpl({
            beginReceived: 0,
            source: () => Promise.resolve(streamResponse(200, [new Uint8Array([7, 7])]))
        });
        harness.setFetch(legacyStub.impl);
        const legacyResponse = await new Promise(resolve => {
            listener({
                eagleBridge: "runUpload",
                task: {
                    planId: "plan-legacy",
                    track: "main",
                    declaredBytes: 2,
                    contentType: "video/mp4",
                    sourceUrl: "https://cdn.example/l.mp4"
                }
            }, {}, resolve);
        });
        assert.deepStrictEqual(JSON.parse(JSON.stringify(legacyResponse)), { ok: true, data: { ok: true, received: 2 } });
    });

    await check("失败必须向桌面端报告 aborted，且原因不含地址与签名参数", async () => {
        const harness = await readyBridge();
        const stub = uploadImpl({
            beginReceived: 0,
            source: () => Promise.reject(new Error("媒体地址返回 403 https://cdn.example/a.mp4?sign=abc"))
        });
        harness.setFetch(stub.impl);
        await assert.rejects(() => harness.api.eagleBridgeRunUpload({
            planId: "plan-abort",
            track: "video",
            declaredBytes: 10,
            sourceUrl: "https://cdn.example/a.mp4"
        }));
        const aborted = stub.finishes.filter(entry => entry.state === "aborted");
        assert.strictEqual(aborted.length, 1, "失败必须报告 aborted，不能让桌面端空等到会话超时");
        const reason = String(aborted[0].reason || "");
        assert.ok(reason.indexOf("403") >= 0, "原因必须保留可诊断的部分：" + reason);
        assert.ok(reason.indexOf("http") < 0, "原因不得带地址：" + reason);
        assert.ok(reason.indexOf("sign=abc") < 0, "原因不得带签名参数：" + reason);

        // 地址已随 Worker 回收丢失：同样必须立刻报告 aborted。
        const lostStub = uploadImpl({ beginReceived: 0, source: () => Promise.reject(new Error("unexpected")) });
        harness.setFetch(lostStub.impl);
        const lost = await harness.api.eagleBridgeRunUpload({ planId: "plan-lost", track: "main", declaredBytes: 1 });
        assert.strictEqual(lost.ok, false);
        assert.strictEqual(lost.code, "upload_source_lost");
        assert.strictEqual(lostStub.finishes.length, 1, "地址丢失也必须报告 aborted");
        assert.strictEqual(lostStub.finishes[0].state, "aborted");
    });

    if (failures.length) {
        console.error("browser upload chain tests failed: " + failures.join(", "));
        process.exitCode = 1;
    } else {
        console.log("browser upload chain tests passed");
    }
}

main().catch(error => {
    console.error(error && error.stack ? error.stack : error);
    process.exitCode = 1;
});
