"use strict";

/*
 * 开发者调试模式纯逻辑的回归（07 §8 扩展测试清单）。
 *
 * 调试模式是用户显式开启的排障通道，契约是"完整采集"：
 * - 完整 URL（含签名 query）、请求头/响应头值、Cookie、Authorization、
 *   document.cookie、localStorage/sessionStorage、页面 HTML、video 全字段
 *   都必须原样进入快照；
 * - 保留边界：默认关闭、开关值兼容布尔/对象、快照是合法 JSON 且遵守
 *   960 KB 裁剪预算；
 * - 纯逻辑不碰 chrome.storage——快照只在内存里组装后 POST 给本机桌面端。
 *
 * 运行：node tests\js\test_debug_capture.js（CommonJS、无框架、无需依赖）。
 */

const assert = require("assert");
const path = require("path");

const logic = require(path.resolve(__dirname, "..", "..", "extension", "js", "debug-capture-logic.js"));

function check(name, fn) {
    try {
        fn();
    } catch (error) {
        error.message = `${name}: ${error.message}`;
        throw error;
    }
}

function json(value) {
    return JSON.stringify(value);
}

function bytesOf(text) {
    return Buffer.byteLength(String(text), "utf8");
}

// ---------------------------------------------------------------- 常量与开关

check("常量与扩展/桌面端约定一致", () => {
    assert.strictEqual(logic.SCHEMA_VERSION, 2);
    assert.strictEqual(logic.STORAGE_KEY, "liudiDebugCapture");
    assert.strictEqual(logic.API_PATH, "/api/debug/capture");
    assert.ok(logic.MAX_SNAPSHOT_BYTES >= 900 * 1024, "扩展侧预算应接近 1 MB");
    assert.ok(logic.MAX_SNAPSHOT_BYTES <= 1024 * 1024, "扩展侧预算不能超过桌面端 1 MB 上限");
    assert.strictEqual(logic.MAX_NETWORK_ENTRIES, 60);
    assert.strictEqual(logic.MAX_HTML_CHARS, 256 * 1024);
    assert.ok(logic.MAX_STORAGE_ITEMS >= 200);
    assert.ok(logic.MAX_HEADER_VALUE_LENGTH >= 8 * 1024);
    assert.ok(logic.MAX_META_CONTENT_LENGTH >= 4 * 1024);
    assert.ok(Array.isArray(logic.SENSITIVE_QUERY_TOKENS) && logic.SENSITIVE_QUERY_TOKENS.includes("sign"));
});

check("开关值归一化（默认关闭，兼容布尔/对象）", () => {
    assert.strictEqual(logic.isEnabledValue(undefined), false);
    assert.strictEqual(logic.isEnabledValue(null), false);
    assert.strictEqual(logic.isEnabledValue(false), false);
    assert.strictEqual(logic.isEnabledValue({}), false);
    assert.strictEqual(logic.isEnabledValue({ enabled: false }), false);
    assert.strictEqual(logic.isEnabledValue({ enabled: "true" }), false);
    assert.strictEqual(logic.isEnabledValue({ enabled: 1 }), false);
    assert.strictEqual(logic.isEnabledValue(true), true);
    assert.strictEqual(logic.isEnabledValue({ enabled: true }), true);
    assert.deepStrictEqual(logic.toggleValue(true, 1700000000000), { enabled: true, updatedAt: 1700000000000 });
    assert.deepStrictEqual(logic.toggleValue(false, 42), { enabled: false, updatedAt: 42 });
});

// ------------------------------------------------------------ URL 与请求头/响应头

check("完整 URL：签名/口令/片段原样保留", () => {
    const raw = "https://user:pass@www.example.com/watch?sign=SECRETSIGN&expires=1700000000#t=12";
    assert.strictEqual(logic.fullUrl(raw), raw);
    assert.strictEqual(logic.sanitizeUrl(raw), raw);
    assert.strictEqual(logic.hasSensitiveQuery(raw), true);
    assert.strictEqual(logic.hasSensitiveQuery("https://www.example.com/watch?v=1"), false);
    assert.strictEqual(
        logic.fullUrl("blob:https://www.example.com/123-456"),
        "blob:https://www.example.com/123-456"
    );
    assert.deepStrictEqual(
        logic.describeMediaUrl("blob:https://www.example.com/abc"),
        { kind: "blob", url: "blob:https://www.example.com/abc" }
    );
    assert.deepStrictEqual(
        logic.describeMediaUrl("https://cdn.example.com/v.mp4?sign=SECRETVIDEO"),
        { kind: "http", url: "https://cdn.example.com/v.mp4?sign=SECRETVIDEO" }
    );
});

check("请求头完整记录（Cookie/Authorization/Referer/Origin/UA/Range/Accept）", () => {
    const request = logic.headerRecords([
        { name: "Cookie", value: "SESSDATA=SECRETSESS; bili_jct=SECRETCSRF" },
        { name: "Authorization", value: "Bearer SECRETTOKEN" },
        { name: "Referer", value: "https://www.example.com/prev?token=SECRETREF" },
        { name: "Origin", value: "https://www.example.com" },
        { name: "User-Agent", value: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Test" },
        { name: "Range", value: "bytes=0-1023" },
        { name: "Accept", value: "*/*" }
    ]);
    assert.strictEqual(request.length, 7);
    assert.strictEqual(request[0].name, "Cookie");
    assert.strictEqual(request[0].value, "SESSDATA=SECRETSESS; bili_jct=SECRETCSRF");
    assert.strictEqual(request[1].value, "Bearer SECRETTOKEN");
    assert.strictEqual(request[2].value, "https://www.example.com/prev?token=SECRETREF");
    assert.strictEqual(request[5].value, "bytes=0-1023");

    const response = logic.headerRecords({
        "Content-Type": "video/mp4",
        "Content-Length": "4096",
        "Content-Range": "bytes 0-1023/4096",
        "Set-Cookie": ["SESSDATA=SECRETSETCOOKIE; Path=/", "bili_jct=SECRETSETCOOKIE2"],
        "ETag": "\"SECRETETAG\"",
        "Last-Modified": "Wed, 21 Oct 2026 07:28:00 GMT",
        "Server": "nginx",
        "Access-Control-Allow-Origin": "*"
    });
    const byName = {};
    response.forEach(header => {
        if (!Object.prototype.hasOwnProperty.call(byName, header.name)) {
            byName[header.name] = header.value;
        }
    });
    assert.strictEqual(byName["Content-Range"], "bytes 0-1023/4096");
    assert.deepStrictEqual(
        response.filter(header => header.name === "Set-Cookie").map(header => header.value),
        ["SESSDATA=SECRETSETCOOKIE; Path=/", "bili_jct=SECRETSETCOOKIE2"]
    );
    assert.strictEqual(byName["ETag"], "\"SECRETETAG\"");
    assert.strictEqual(byName["Access-Control-Allow-Origin"], "*");

    assert.deepStrictEqual(logic.headerPresence(request), {
        cookie: true,
        authorization: true,
        referer: true,
        origin: true
    });
});

check("请求体摘要：formData、raw 文本与二进制 base64", () => {
    const form = logic.summarizeRequestBody({
        formData: { token: ["SECRETFORM"], file: ["video.mp4"] }
    });
    assert.deepStrictEqual(form.formData.token, ["SECRETFORM"]);
    assert.deepStrictEqual(form.formData.file, ["video.mp4"]);

    const rawText = "{\"playurl\":\"SECRETBODY\"}";
    const textBytes = new TextEncoder().encode(rawText);
    const raw = logic.summarizeRequestBody({ raw: [{ bytes: textBytes }] });
    assert.strictEqual(raw.rawText, rawText);
    assert.strictEqual(raw.rawBytes, textBytes.length);
    assert.strictEqual(raw.rawTruncated, false);

    const binary = logic.summarizeRequestBody({ raw: [{ bytes: new Uint8Array([255, 254, 253]) }] });
    assert.ok(typeof binary.rawBase64 === "string" && binary.rawBase64.length > 0);
});

// ---------------------------------------------------------------- 页面全字段

check("video 全字段（blob 地址、srcObject、buffered）", () => {
    const video = logic.summarizeVideo({
        currentSrc: "blob:https://www.example.com/stream-1",
        src: "https://cdn.example.com/v.mp4?sign=SECRETVIDEO",
        poster: "https://cdn.example.com/p.jpg?token=SECRETPOSTER",
        readyState: 4,
        duration: 12.5,
        width: 1920,
        height: 1080,
        paused: false,
        muted: true,
        ended: false,
        errorCode: 3,
        errorMessage: "decode failed",
        hasSrcObject: true,
        srcObjectType: "MediaSource",
        currentTime: 3.25,
        networkState: 2,
        playbackRate: 1.5,
        crossOrigin: "anonymous",
        autoplay: true,
        loop: false,
        controls: true,
        buffered: [{ start: 0, end: 2.5 }, { start: 2.5, end: 10 }]
    });
    assert.strictEqual(video.currentSrc.url, "blob:https://www.example.com/stream-1");
    assert.strictEqual(video.src.url, "https://cdn.example.com/v.mp4?sign=SECRETVIDEO");
    assert.strictEqual(video.poster, "https://cdn.example.com/p.jpg?token=SECRETPOSTER");
    assert.strictEqual(video.readyState, 4);
    assert.strictEqual(video.width, 1920);
    assert.strictEqual(video.height, 1080);
    assert.strictEqual(video.errorCode, 3);
    assert.strictEqual(video.errorMessage, "decode failed");
    assert.strictEqual(video.hasSrcObject, true);
    assert.strictEqual(video.srcObjectType, "MediaSource");
    assert.strictEqual(video.currentTime, 3.25);
    assert.strictEqual(video.playbackRate, 1.5);
    assert.strictEqual(video.controls, true);
    assert.deepStrictEqual(video.buffered, [{ start: 0, end: 2.5 }, { start: 2.5, end: 10 }]);
});

check("meta 完整内容（property/name + content）", () => {
    const meta = logic.summarizeMetaTags([
        { property: "og:title", content: "SECRETMETA" },
        { name: "description", content: "desc SECRETMETA2" },
        { property: "og:image", content: "x".repeat(5000), contentLength: 5000 }
    ]);
    assert.strictEqual(meta.total, 3);
    assert.strictEqual(meta.items[0].key, "og:title");
    assert.strictEqual(meta.items[0].content, "SECRETMETA");
    assert.strictEqual(meta.items[0].known, true);
    assert.strictEqual(meta.items[1].content, "desc SECRETMETA2");
    assert.strictEqual(meta.items[1].known, false);
    assert.strictEqual(meta.items[2].content.length, logic.MAX_META_CONTENT_LENGTH);
    assert.strictEqual(meta.items[2].contentLength, 5000);
});

check("localStorage/sessionStorage 全量值 + 截断元数据", () => {
    const storage = logic.summarizeStorage({
        local: [{ key: "token", value: "SECRETLOCAL" }],
        session: [{ key: "draft", value: "SECRETSESSIONSTORAGE" }]
    });
    assert.strictEqual(storage.local.items[0].value, "SECRETLOCAL");
    assert.strictEqual(storage.session.items[0].value, "SECRETSESSIONSTORAGE");

    const clipped = logic.summarizeStorage({
        local: [
            { key: "a", value: "x".repeat(9000), valueLength: 9000 },
            { key: "b", value: "yyyy" },
            { key: "c", value: "z" }
        ]
    }, { maxItems: 2, maxValueChars: 4, maxTotalChars: 5 });
    assert.strictEqual(clipped.local.total, 3);
    assert.strictEqual(clipped.local.truncated, true);
    assert.strictEqual(clipped.local.items.length, 2);
    assert.strictEqual(clipped.local.items[0].value, "xxxx");
    assert.strictEqual(clipped.local.items[0].valueLength, 9000);
    assert.strictEqual(clipped.local.items[0].truncated, true);
    assert.strictEqual(clipped.local.items[1].value, "y");
    assert.strictEqual(clipped.local.items[1].truncated, true);
});

check("performance resource 摘要", () => {
    const perf = logic.summarizePerformance({
        resources: [{
            name: "https://cdn.example.com/a.m3u8?sign=SECRETPERF",
            initiatorType: "fetch",
            transferSize: 1234,
            encodedBodySize: 1000,
            decodedBodySize: 2000,
            duration: 12.5,
            startTime: 3
        }]
    });
    assert.strictEqual(perf.count, 1);
    assert.strictEqual(perf.items[0].name, "https://cdn.example.com/a.m3u8?sign=SECRETPERF");
    assert.strictEqual(perf.items[0].initiatorType, "fetch");
    assert.strictEqual(perf.items[0].transferSize, 1234);
    assert.strictEqual(perf.items[0].encodedBodySize, 1000);
    assert.strictEqual(perf.items[0].decodedBodySize, 2000);
    assert.strictEqual(perf.items[0].duration, 12.5);
});

// ---------------------------------------------------------------- 网络记录

check("网络记录完整字段（状态行/请求头/响应头/请求体/重定向）", () => {
    const url = "https://cdn.example.com/v.mp4?sign=SECRETNET";
    const entry = logic.networkEntry({
        url: url,
        method: "GET",
        type: "media",
        status: 206,
        statusLine: "HTTP/1.1 206 Partial Content",
        fromCache: false,
        requestId: "42",
        timeStamp: 1700000000000,
        initiator: "https://www.example.com",
        frameId: 0,
        requestHeaders: [{ name: "Cookie", value: "SESSDATA=SECRETSESS" }],
        responseHeaders: [
            { name: "Content-Range", value: "bytes 0-1023/4096" },
            { name: "Set-Cookie", value: "SECRETSETCOOKIE" }
        ],
        requestBody: { formData: { token: ["SECRETFORM"] } },
        redirects: [{ url: "https://cdn.example.com/v.mp4?sign=SECRETNET2", statusCode: 302, method: "GET" }]
    }, new Set([url]));
    assert.strictEqual(entry.url, url);
    assert.strictEqual(entry.status, 206);
    assert.strictEqual(entry.statusLine, "HTTP/1.1 206 Partial Content");
    assert.strictEqual(entry.initiator, "https://www.example.com");
    assert.strictEqual(entry.captured, true);
    assert.strictEqual(entry.requestHeaders[0].value, "SESSDATA=SECRETSESS");
    assert.strictEqual(entry.responseHeaders[1].value, "SECRETSETCOOKIE");
    assert.deepStrictEqual(entry.requestBody.formData.token, ["SECRETFORM"]);
    assert.strictEqual(entry.redirects[0].url, "https://cdn.example.com/v.mp4?sign=SECRETNET2");

    // 运行时先摘要一次再进内存环，networkEntry 二次摘要时 rawText 不能丢。
    const rawText = "{\"token\":\"SECRETRAWBODY\"}";
    const summarized = logic.summarizeRequestBody({
        raw: [{ bytes: new TextEncoder().encode(rawText) }]
    });
    const rebuilt = logic.networkEntry({
        url: "https://www.example.com/api/play",
        requestBody: summarized
    });
    assert.strictEqual(rebuilt.requestBody.rawText, rawText);
    assert.strictEqual(rebuilt.requestBody.rawBytes, new TextEncoder().encode(rawText).length);
});

// ---------------------------------------------------------------- 组装与裁剪

function smallSnapshot() {
    return logic.buildSnapshot({
        capturedAt: "2026-10-17T12:00:00.000Z",
        pageUrl: "https://www.example.com/watch?sign=SECRETPAGESIGN&expires=SECRETEXP",
        title: "测试页",
        referrer: "https://www.example.com/prev?token=SECRETREF",
        cookie: "SESSDATA=SECRETSESS; bili_jct=SECRETCSRF",
        readyState: "complete",
        visibilityState: "visible",
        userAgent: "Mozilla/5.0 Test",
        audioCount: 1,
        frameCount: 1,
        html: "<html><body data-secret=\"SECRETHTML\">page</body></html>",
        htmlLength: 64,
        scripts: ["https://www.example.com/app.js?token=SECRETSCRIPT"],
        iframes: ["https://player.example.com/embed?sign=SECRETIFRAME"],
        globals: [{ name: "__PLAYER_CONFIG__", type: "object" }],
        storage: {
            local: [{ key: "token", value: "SECRETLOCAL" }],
            session: [{ key: "draft", value: "SECRETSESSIONSTORAGE" }]
        },
        performance: {
            resources: [{
                name: "https://cdn.example.com/a.m3u8?sign=SECRETPERF",
                initiatorType: "fetch",
                transferSize: 10,
                encodedBodySize: 9,
                decodedBodySize: 8,
                duration: 1,
                startTime: 0
            }]
        },
        videos: [{
            currentSrc: "blob:https://www.example.com/stream-1",
            src: "https://cdn.example.com/v.mp4?sign=SECRETVIDEO",
            readyState: 4
        }],
        metas: [{ property: "og:title", content: "SECRETMETA" }],
        network: [{
            url: "https://cdn.example.com/v.mp4?sign=SECRETNET",
            method: "GET",
            type: "media",
            status: 206,
            requestHeaders: [{ name: "Cookie", value: "SESSDATA=SECRETSESS" }],
            responseHeaders: [{ name: "ETag", value: "\"SECRETETAG\"" }],
            requestBody: { formData: { token: ["SECRETFORM"] } }
        }],
        candidates: [{
            url: "https://cdn.example.com/v.mp4?sign=SECRETCANDIDATE",
            type: "video",
            role: "stream",
            width: 1920,
            height: 1080
        }],
        extensionVersion: "2.0.0",
        tabId: 7
    });
}

check("buildSnapshot 完整采集：敏感值原样保留", () => {
    const snapshot = smallSnapshot();
    const text = json(snapshot);
    const secrets = [
        "SECRETPAGESIGN",
        "SECRETEXP",
        "SECRETREF",
        "SECRETSESS",
        "SECRETCSRF",
        "SECRETHTML",
        "SECRETSCRIPT",
        "SECRETIFRAME",
        "SECRETLOCAL",
        "SECRETSESSIONSTORAGE",
        "SECRETPERF",
        "SECRETVIDEO",
        "SECRETMETA",
        "SECRETNET",
        "SECRETETAG",
        "SECRETFORM",
        "SECRETCANDIDATE"
    ];
    for (const secret of secrets) {
        assert.ok(text.includes(secret), `快照缺少完整采集值 ${secret}`);
    }
    assert.strictEqual(snapshot.schema, 2);
    assert.strictEqual(snapshot.captureMode, "full");
    assert.strictEqual(snapshot.page.url, "https://www.example.com/watch?sign=SECRETPAGESIGN&expires=SECRETEXP");
    assert.strictEqual(snapshot.page.cookie, "SESSDATA=SECRETSESS; bili_jct=SECRETCSRF");
    assert.strictEqual(snapshot.page.urlHasSensitiveQuery, true);
    assert.strictEqual(snapshot.page.html, "<html><body data-secret=\"SECRETHTML\">page</body></html>");
    assert.strictEqual(snapshot.page.storage.local.items[0].value, "SECRETLOCAL");
    assert.strictEqual(snapshot.page.performance.items[0].name, "https://cdn.example.com/a.m3u8?sign=SECRETPERF");
    assert.strictEqual(snapshot.network[0].url, "https://cdn.example.com/v.mp4?sign=SECRETNET");
    assert.strictEqual(snapshot.network[0].requestHeaders[0].value, "SESSDATA=SECRETSESS");
    assert.deepStrictEqual(snapshot.headers, {
        cookie: true,
        authorization: false,
        referer: false,
        origin: false
    });
    assert.strictEqual(snapshot.videos[0].currentSrc.url, "blob:https://www.example.com/stream-1");
    assert.strictEqual(snapshot.meta.items[0].content, "SECRETMETA");
    assert.strictEqual(snapshot.environment.tabId, 7);
});

check("HTML 超过 256 KB 截断并保留原始长度", () => {
    const html = "x".repeat(logic.MAX_HTML_CHARS + 100);
    const snapshot = logic.buildSnapshot({ html: html, htmlLength: html.length, pageUrl: "https://www.example.com/" });
    assert.strictEqual(snapshot.page.html.length, logic.MAX_HTML_CHARS);
    assert.strictEqual(snapshot.page.htmlLength, html.length);
    assert.strictEqual(snapshot.page.htmlTruncated, true);
});

check("纯逻辑不依赖 chrome.storage（快照只在内存中组装）", () => {
    assert.strictEqual(typeof globalThis.chrome, "undefined");
    const snapshot = logic.buildSnapshot({ pageUrl: "https://www.example.com/" });
    assert.strictEqual(snapshot.page.url, "https://www.example.com/");
    assert.ok(json(snapshot).length > 0);
});

check("trimSnapshot 正常内容不降级", () => {
    const trimmed = logic.trimSnapshot(smallSnapshot(), logic.MAX_SNAPSHOT_BYTES);
    assert.strictEqual(trimmed.level, 0);
    assert.strictEqual(trimmed.truncated, false);
    assert.strictEqual(trimmed.bytes, bytesOf(trimmed.json));
    assert.ok(trimmed.bytes <= logic.MAX_SNAPSHOT_BYTES);
    const parsed = JSON.parse(trimmed.json);
    assert.strictEqual(parsed.schema, 2);
    assert.strictEqual(parsed.network.length, 1);
    assert.strictEqual(parsed.page.storage.local.items[0].value, "SECRETLOCAL");
});

check("trimSnapshot 超大内容分级裁剪但仍是合法 JSON", () => {
    const network = [];
    for (let index = 0; index < 60; index += 1) {
        const headers = [];
        for (let headerIndex = 0; headerIndex < 40; headerIndex += 1) {
            headers.push({ name: `X-Debug-${headerIndex}`, value: "h".repeat(1024) });
        }
        network.push({
            url: `https://cdn.example.com/seg-${index}.ts?sign=SECRETTRIM`,
            method: "GET",
            type: "media",
            status: 200,
            requestHeaders: headers,
            responseHeaders: headers,
            requestBody: { raw: [{ bytes: new TextEncoder().encode("b".repeat(8 * 1024)) }] }
        });
    }
    const big = logic.buildSnapshot({
        pageUrl: "https://www.example.com/watch",
        html: "h".repeat(200 * 1024),
        storage: {
            local: [{ key: "big", value: "s".repeat(200 * 1024) }]
        },
        network: network
    });
    const trimmed = logic.trimSnapshot(big, 300 * 1024);
    assert.ok(trimmed.level > 0, "超大快照必须触发降级");
    assert.strictEqual(trimmed.truncated, true);
    assert.ok(trimmed.bytes <= 300 * 1024, `裁剪后仍超限：${trimmed.bytes}`);
    assert.strictEqual(trimmed.bytes, bytesOf(trimmed.json));
    const parsed = JSON.parse(trimmed.json);
    assert.strictEqual(parsed.schema, 2);
    assert.strictEqual(parsed.capturedAt, big.capturedAt);
    assert.ok(parsed.truncated && parsed.truncated.network === 0, "应记录网络条目被裁到 0");
    assert.strictEqual(parsed.page.html, "");
});

check("trimSnapshot 极小预算退化到最小骨架", () => {
    const trimmed = logic.trimSnapshot(smallSnapshot(), 10);
    assert.strictEqual(trimmed.level, 5);
    assert.strictEqual(trimmed.truncated, true);
    const parsed = JSON.parse(trimmed.json);
    assert.strictEqual(parsed.schema, 2);
    assert.strictEqual(parsed.client, "extension");
    assert.strictEqual(parsed.truncated.level, "minimal");
});

process.stdout.write("Developer debug capture logic OK\n");
