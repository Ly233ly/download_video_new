"use strict";

// 页面 hook 通道（[14 §5.5] 的扩展）离线测试。
//
// 两段被测对象：
//   1) extension/js/page-hook.js（MAIN world）：拦截页面 XHR/fetch 的 JSON 响应并
//      postMessage 给内容脚本。默认 patterns=[]；配置由内容脚本下发。浏览器 API 用
//      最小假件（vm + FakeXHR + fake fetch）模拟，不联网、不启动浏览器。
//   2) eagle-bridge-candidate-logic.js 的 pageDataHookConfig / pageDataHookCandidates：
//      配置整形 + 按 adapters/douyin/adapter.json 的 hooks 声明从真实响应取候选。
//
// 夹具 tests/js/fixtures/douyin-aweme-detail.json 来自 2026-12-01 playwright 抓到的
// 真实 `aweme/v1/web/aweme/detail` 响应（只裁掉与本通道无关的字段，字段路径与值保持
// 真实：aweme_detail/video/play_addr/url_list、data_size、height、duration 毫秒等）。

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("node:vm");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));
const hookSource = fs.readFileSync(path.join(repoRoot, "extension", "js", "page-hook.js"), "utf8");
const contentSource = fs.readFileSync(path.join(repoRoot, "extension", "js", "content-script.js"), "utf8");
const douyin = JSON.parse(fs.readFileSync(path.join(repoRoot, "adapters", "douyin", "adapter.json"), "utf8"));
const fixture = JSON.parse(fs.readFileSync(path.join(__dirname, "fixtures", "douyin-aweme-detail.json"), "utf8"));

const PAGE_URL = "https://www.douyin.com/video/7710942662261493007";
const RESPONSE_URL = "https://www.douyin.com/aweme/v1/web/aweme/detail/?aweme_id=7710942662261493007&a_bogus=test-signature";
const READY = "liudi-page-hook-ready";
const CONFIG = "liudi-page-hook-config";
const DATA = "liudi-page-hook-data";

/** 两个签名之间的源码片段（用来只扫描某个函数体，避免误伤同名的其他字段）。 */
function sectionOf(text, startSignature, endSignature) {
    const start = text.indexOf(startSignature);
    assert.ok(start >= 0, `源码里找不到 ${startSignature}`);
    const end = text.indexOf(endSignature, start + startSignature.length);
    assert.ok(end > start, `源码里找不到 ${startSignature} 之后的 ${endSignature}`);
    return text.slice(start, end);
}

/** 去掉注释后的源码（站点名扫描用；字符串里的站点名仍会被抓到，这是有意的）。 */
function stripComments(text) {
    return text
        .replace(/\/\*[\s\S]*?\*\//g, "")
        .replace(/(^|[^:])\/\/[^\n]*/g, "$1");
}

/**
 * 最小页面环境：window + FakeXHR + fake fetch。vm 保证 page-hook.js 在一个独立
 * 全局里运行（和真实 MAIN world 一样，拿不到内容脚本的变量）。
 */
function createHarness() {
    const messages = [];
    const listeners = [];
    const state = { fetchImpl: null, fetchCalls: [] };

    class FakeXhr {
        constructor() {
            this._listeners = {};
            this.responseType = "";
            this.responseText = "";
            this.responseURL = "";
            this._url = "";
            this._sent = false;
        }

        open(_method, url) {
            this._url = String(url);
        }

        send() {
            this._sent = true;
        }

        addEventListener(type, listener) {
            (this._listeners[type] = this._listeners[type] || []).push(listener);
        }

        fire(type) {
            for (const listener of this._listeners[type] || []) listener();
        }
    }

    const window = {
        XMLHttpRequest: FakeXhr,
        fetch(input, init) {
            state.fetchCalls.push(typeof input === "string" ? input : String((input && input.url) || ""));
            if (!state.fetchImpl) return Promise.reject(new Error("fetch 未打桩"));
            return state.fetchImpl(input, init);
        },
        postMessage(message) {
            messages.push(message);
            // 真实 window.postMessage 的等价物：同窗口的 message 监听器会收到这条消息
            // （page-hook.js 自己就是靠这个监听器接收配置）。
            for (const listener of listeners) listener({ source: window, data: message });
        },
        addEventListener(type, listener) {
            if (type === "message") listeners.push(listener);
        }
    };
    window.top = window;

    const context = vm.createContext({ window });
    return {
        window,
        messages,
        state,
        FakeXhr,
        run() {
            vm.runInContext(hookSource, context, { filename: "page-hook.js" });
        }
    };
}

/** 模拟一次 XHR 完成：open → send → 设响应 → fire load。 */
function sendXhr(harness, url, bodyText, responseURL) {
    const xhr = new harness.FakeXhr();
    xhr.open("GET", url);
    xhr.send();
    xhr.responseURL = responseURL === undefined ? String(url) : responseURL;
    xhr.responseText = bodyText;
    xhr.fire("load");
    return xhr;
}

/** fetch 的 Response 假件。 */
function responseLike(url, text, contentType = "application/json; charset=utf-8") {
    const state = { clones: 0 };
    const response = {
        state,
        ok: true,
        url,
        headers: { get: name => (String(name).toLowerCase() === "content-type" ? contentType : null) },
        clone() {
            state.clones += 1;
            return { text: () => Promise.resolve(text) };
        }
    };
    return response;
}

/** 等两轮微任务 + 一轮宏任务：page-hook 的 fetch 分支是异步读响应体的。 */
function settle() {
    return new Promise(resolve => setTimeout(resolve, 20));
}

(async () => {
    // ------------------------------- A 配置整形（纯函数）

    {
        // 2026-12-31：新增 `multi/aweme/detail`（聊天界面上下滑动时的批量接口），
        // 声明排在数组头部；`web/module/feed` 两条形态去重后只留一条。
        assert.deepStrictEqual(logic.pageDataHookConfig(douyin), {
            patterns: [
                "aweme/v1/web/multi/aweme/detail",
                "aweme/v1/web/aweme/detail",
                "web/module/feed",
                "aweme/v1/web/tab/feed",
                "aweme/v1/web/aweme/post",
                "aweme/v1/web/general/search/single"
            ]
        });
        assert.strictEqual(logic.pageDataHookConfig(null), null, "没有适配器时返回 null");
        assert.strictEqual(logic.pageDataHookConfig({ id: "no-hooks" }), null, "没有 pageData 时返回 null");
        assert.strictEqual(logic.pageDataHookConfig({ pageData: { hooks: [] } }), null, "hooks 为空时返回 null");
        // 坏声明逐条丢弃：缺匹配串、缺流目录都不该产生拦截配置。
        assert.strictEqual(logic.pageDataHookConfig({
            pageData: {
                hooks: [
                    { urlPattern: "  ", streams: [{ role: "video", path: "a", urlPaths: ["b"] }] },
                    { urlPattern: "detail", streams: [] }
                ]
            }
        }), null);
        console.log("A pageDataHookConfig OK");
    }

    // ------------------------------- B 响应 → 候选（真实响应夹具）

    {
        const context = { url: RESPONSE_URL, pageUrl: PAGE_URL };
        const candidates = logic.pageDataHookCandidates(douyin, fixture, context);
        const detail = fixture.aweme_detail;
        assert.strictEqual(candidates.length, 3,
            "真实响应应产出 1 条视频 + 2 条音频候选（音视频分轨必须一起交给合并下载）");
        const candidate = candidates[0];
        assert.strictEqual(candidate.role, "video");
        assert.strictEqual(candidate.url, detail.video.play_addr.url_list[0]);
        assert.strictEqual(candidate.extraExt, "mp4");
        assert.strictEqual(candidate.label, "1080P", "height 1080 按声明映射成 1080P");
        assert.strictEqual(candidate.streamId, `${detail.aweme_id}:video:1080`);
        assert.strictEqual(candidate.groupKey, detail.aweme_id);
        assert.strictEqual(candidate.title, detail.desc);
        assert.strictEqual(candidate.thumbnailUrl, detail.video.cover.url_list[0]);
        assert.strictEqual(candidate.drm, false);
        assert.strictEqual(candidate.size, detail.video.play_addr.data_size);
        assert.strictEqual(candidate.duration, Math.round(detail.video.duration / 1000), "毫秒按 durationDivisor=1000 换算成秒");
        assert.deepStrictEqual(candidate.requestHeaders, { referer: PAGE_URL }, "hook 直链下载必须带页面 Referer");
        assert.strictEqual(candidate.qualitySource, "page_hook");
        assert.strictEqual(candidate.dedupeKey, `page_hook:${candidate.streamId}`);

        // 音频分轨：抖音的 play_addr 只有视频轨，声音在 bit_rate_audio 里。
        // 只声明视频轨会让合并下载拿不到声音（2026-12-01 真机回归 T14）。
        const audio = candidates.find(item => item.role === "audio");
        assert.ok(audio, "必须声明音频轨，否则视频只有画面没有声音");
        const audioMeta = detail.video.bit_rate_audio[0].audio_meta;
        assert.strictEqual(audio.url, audioMeta.url_list.main_url, "音频取 main_url，缺失时回退 backup_url");
        assert.strictEqual(audio.extraExt, "m4a");
        assert.strictEqual(audio.label, "音频", "音频轨没有画质映射时用固定标签");
        assert.strictEqual(audio.size, audioMeta.size);
        assert.strictEqual(audio.streamId, `${detail.aweme_id}:audio:${audioMeta.bitrate}`, "音频按码率区分档位");
        assert.strictEqual(audio.qualitySource, "page_hook");
        assert.strictEqual(audio.duration, candidate.duration, "音频与视频共用同一条响应里的时长");

        // 响应地址不命中声明匹配串 / 没有地址：一律不产出（页面同站其他接口不能被误解析）。
        assert.deepStrictEqual(logic.pageDataHookCandidates(douyin, fixture, { url: "https://www.douyin.com/aweme/v1/web/other/", pageUrl: PAGE_URL }), []);
        assert.deepStrictEqual(logic.pageDataHookCandidates(douyin, fixture, { url: "", pageUrl: PAGE_URL }), []);
        // 没有声明 / 响应不是对象。
        assert.deepStrictEqual(logic.pageDataHookCandidates({ id: "no-hooks" }, fixture, context), []);
        assert.deepStrictEqual(logic.pageDataHookCandidates(douyin, null, context), []);
        assert.deepStrictEqual(logic.pageDataHookCandidates(douyin, "not-json", context), []);

        // 同一响应里重复声明同一个档位：按 dedupeKey 去重，只产出 1 视频 + 2 音频。
        // 按 URLPattern 取详情 hook，不靠下标（hooks[0] 现在是 multi 批量接口）。
        const detailHook = douyin.pageData.hooks.find(hook => hook.urlPattern === "aweme/v1/web/aweme/detail");
        assert.ok(detailHook, "抖音声明里必须有 aweme/v1/web/aweme/detail 这条 hook");
        assert.strictEqual(logic.pageDataHookCandidates({
            pageData: { hooks: [detailHook, detailHook] }
        }, fixture, context).length, 3);

        // 缺省单位/缺省画质：durationDivisor 不写按秒算；idPath 不写时 streamId 用位置。
        const custom = {
            pageData: {
                hooks: [{
                    urlPattern: "detail",
                    durationPaths: ["meta.seconds"],
                    streams: [{ role: "video", path: "media", urlPaths: ["url"], ext: "mp4" }]
                }]
            }
        };
        const customCandidates = logic.pageDataHookCandidates(custom, {
            meta: { seconds: 90 },
            media: { url: "https://example.com/v.mp4" }
        }, { url: "https://example.com/aweme/detail", pageUrl: "https://example.com/watch" });
        assert.strictEqual(customCandidates.length, 1);
        assert.strictEqual(customCandidates[0].duration, 90, "没有 durationDivisor 时按秒");
        assert.strictEqual(customCandidates[0].size, 0, "没有 sizePath 时大小未知");
        assert.strictEqual(customCandidates[0].streamId, "video:1", "没有组归属时 streamId 不留前导冒号");
        assert.deepStrictEqual(customCandidates[0].requestHeaders, { referer: "https://example.com/watch" });
        console.log("B pageDataHookCandidates OK");
    }

    // ------------------------------- B2 multi/aweme/detail（聊天界面批量接口）

    {
        // 2026-12-31：聊天界面上下滑动时页面只发 `multi/aweme/detail`，一次返回多条，
        // 条目在 `aweme_details` 里。夹具是**合成**的最小形状（只保留声明用到的键，
        // 地址用 example.com——真实响应里的地址都带签名，不进仓库）。
        const multiPayload = {
            aweme_details: [
                {
                    aweme_id: "7000000000000000001",
                    desc: "真视频",
                    video: {
                        duration: 43000,
                        cover: { url_list: ["https://example.com/cover-1.jpg"] },
                        play_addr_h264: {
                            height: 1080,
                            data_size: 12345678,
                            url_list: ["https://example.com/h264-1.mp4", "https://example.com/h264-1-backup.mp4"]
                        },
                        bit_rate_audio: [
                            {
                                audio_meta: {
                                    bitrate: 128000,
                                    size: 987654,
                                    url_list: {
                                        main_url: "https://example.com/audio-1.m4a",
                                        backup_url: "https://example.com/audio-1-backup.m4a"
                                    }
                                }
                            }
                        ]
                    }
                },
                {
                    // 图文作品（aweme_type 68）：没有 `play_addr_h264`，`play_addr` 指向
                    // 背景音乐 mp3 —— 声明按 `play_addr` 写就会把 mp3 当成视频候选。
                    aweme_id: "7000000000000000002",
                    aweme_type: 68,
                    desc: "图文作品",
                    video: {
                        duration: 0,
                        play_addr: { height: 720, data_size: 111, url_list: ["https://example.com/music.mp3"] }
                    }
                }
            ]
        };
        const multiContext = {
            url: "https://www.douyin.com/aweme/v1/web/multi/aweme/detail/?aweme_ids=7000000000000000001",
            pageUrl: "https://www.douyin.com/chat"
        };
        const multiCandidates = logic.pageDataHookCandidates(douyin, multiPayload, multiContext);
        assert.strictEqual(multiCandidates.length, 2,
            "真视频出 1 条视频 + 1 条音频；图文作品不产出任何候选（声明取 play_addr_h264 的原因）");

        const video = multiCandidates.find(item => item.role === "video");
        assert.strictEqual(video.url, "https://example.com/h264-1.mp4");
        assert.strictEqual(video.extraExt, "mp4");
        assert.strictEqual(video.label, "1080P", "height 1080 按 qualityMap 映射成 1080P");
        assert.strictEqual(video.streamId, "7000000000000000001:video:1080",
            "wildcard（*）声明不带轮播序号：streamId 与既有 feed hook 同形，同一视频不会出两张卡");
        assert.strictEqual(video.groupKey, "7000000000000000001");
        assert.strictEqual(video.title, "真视频");
        assert.strictEqual(video.duration, 43, "毫秒按 durationDivisor=1000 换算成秒");
        assert.strictEqual(video.mediaCount, 1, "wildcard 不是轮播：mediaCount 恒为 1");
        assert.strictEqual(video.qualitySource, "page_hook");
        assert.deepStrictEqual(video.requestHeaders, { referer: "https://www.douyin.com/chat" },
            "hook 直链下载必须带页面 Referer");

        const audio = multiCandidates.find(item => item.role === "audio");
        assert.strictEqual(audio.url, "https://example.com/audio-1.m4a");
        assert.strictEqual(audio.extraExt, "m4a");
        assert.strictEqual(audio.label, "音频", "音频轨没有画质映射时用固定标签");
        assert.strictEqual(audio.streamId, "7000000000000000001:audio:128000", "音频按码率区分档位");

        // 两个接口互不误伤：详情地址不命中 multi 声明，multi 地址不命中详情声明。
        assert.deepStrictEqual(logic.pageDataHookCandidates(douyin, multiPayload, { url: RESPONSE_URL, pageUrl: PAGE_URL }), [],
            "详情接口地址不得命中 multi 声明（响应里也没有 aweme_detail）");
        console.log("B2 multi/aweme/detail OK");
    }

    // ------------------------------- C page-hook.js 浏览器行为

    {
        // C1：默认 patterns=[] —— 未下发配置前，任何响应都不发布。
        const harness = createHarness();
        harness.run();
        assert.strictEqual(harness.messages.filter(message => message && message.type === READY).length, 1,
            "初始化后应通知内容脚本 ready");
        harness.window.addEventListener("message", () => {});
        sendXhr(harness, "/aweme/v1/web/aweme/detail/?x=1", JSON.stringify(fixture));
        assert.strictEqual(harness.messages.filter(message => message && message.type === DATA).length, 0,
            "配置下发前 patterns 为空，不得拦截/发布响应");
        console.log("C1 默认 patterns=[] OK");
    }

    {
        // C2：下发配置后，命中的 XHR JSON 响应被发布（用 responseURL，而不是相对地址）。
        const harness = createHarness();
        harness.run();
        harness.window.postMessage({ type: CONFIG, patterns: ["aweme/v1/web/aweme/detail"] });
        sendXhr(harness, "/aweme/v1/web/aweme/detail/?aweme_id=1", JSON.stringify(fixture),
            "https://www.douyin.com/aweme/v1/web/aweme/detail/?aweme_id=1&a_bogus=x");
        const published = harness.messages.filter(message => message && message.type === DATA);
        assert.strictEqual(published.length, 1, "命中配置的 JSON 响应应发布一次");
        assert.strictEqual(published[0].url, "https://www.douyin.com/aweme/v1/web/aweme/detail/?aweme_id=1&a_bogus=x",
            "发布时应使用 responseURL（绝对地址）");
        assert.deepStrictEqual(JSON.parse(JSON.stringify(published[0].payload)), fixture,
            "payload 应是解析后的 JSON 对象");
        console.log("C2 XHR 命中发布 OK");
    }

    {
        // C3：未命中地址、非 JSON、responseType 非文本、读取响应抛错 —— 全部静默。
        const harness = createHarness();
        harness.run();
        harness.window.postMessage({ type: CONFIG, patterns: ["aweme/v1/web/aweme/detail"] });

        sendXhr(harness, "/aweme/v1/web/other/", JSON.stringify(fixture));
        sendXhr(harness, "/aweme/v1/web/aweme/detail/?x=1", "<html>not json</html>");
        sendXhr(harness, "/aweme/v1/web/aweme/detail/?x=2", JSON.stringify({ hello: "world" }));
        let published = harness.messages.filter(message => message && message.type === DATA);
        assert.strictEqual(published.length, 1, "只有命中地址且是 JSON 对象的响应才发布");
        assert.deepStrictEqual(JSON.parse(JSON.stringify(published[0].payload)), { hello: "world" });

        // responseType=blob 时 responseText 不可读：放弃，不向页面抛错。
        const blobXhr = new harness.FakeXhr();
        blobXhr.open("GET", "/aweme/v1/web/aweme/detail/?blob=1");
        blobXhr.responseType = "blob";
        blobXhr.send();
        blobXhr.responseText = JSON.stringify(fixture);
        blobXhr.fire("load");
        assert.strictEqual(harness.messages.filter(message => message && message.type === DATA).length, 1,
            "非文本 responseType 不发布");

        // 读取响应本身抛错：hook 静默，副作用不外泄。
        const brokenXhr = new harness.FakeXhr();
        brokenXhr.open("GET", "/aweme/v1/web/aweme/detail/?broken=1");
        brokenXhr.send();
        Object.defineProperty(brokenXhr, "responseText", { get() { throw new Error("boom"); } });
        brokenXhr.fire("load");
        assert.strictEqual(harness.messages.filter(message => message && message.type === DATA).length, 1,
            "读取响应抛错时静默丢弃");
        console.log("C3 XHR 静默降级 OK");
    }

    {
        // C4：fetch 通道 —— 命中配置才读响应体；返回给页面的 promise 原样透传。
        const harness = createHarness();
        harness.run();
        harness.window.postMessage({ type: CONFIG, patterns: ["aweme/v1/web/aweme/detail"] });

        const hit = responseLike("https://www.douyin.com/aweme/v1/web/aweme/detail/?fetch=1", JSON.stringify(fixture));
        harness.state.fetchImpl = () => Promise.resolve(hit);
        const pending = harness.window.fetch("/aweme/v1/web/aweme/detail/?fetch=1");
        assert.ok(pending && typeof pending.then === "function", "fetch 必须把原 promise 交还页面");
        await settle();
        let published = harness.messages.filter(message => message && message.type === DATA);
        assert.strictEqual(published.length, 1, "fetch 命中的 JSON 响应应发布");
        assert.strictEqual(published[0].url, hit.url, "发布地址用 response.url");
        assert.strictEqual(hit.state.clones, 1, "响应体只能 clone 一次");

        // 未命中地址：不读响应体。
        const miss = responseLike("https://www.douyin.com/other", JSON.stringify(fixture));
        harness.state.fetchImpl = () => Promise.resolve(miss);
        await harness.window.fetch("/other");
        await settle();
        assert.strictEqual(miss.state.clones, 0, "未命中的 fetch 不得读响应体");

        // 命中但 content-type 不是 JSON：不发布。
        const html = responseLike("https://www.douyin.com/aweme/v1/web/aweme/detail/?html=1", "<html></html>", "text/html");
        harness.state.fetchImpl = () => Promise.resolve(html);
        await harness.window.fetch("/aweme/v1/web/aweme/detail/?html=1");
        await settle();
        assert.strictEqual(harness.messages.filter(message => message && message.type === DATA).length, 1,
            "非 JSON content-type 不发布");

        // fetch 失败：不产生发布，且页面侧仍然能收到 rejection（hook 不吞异常）。
        harness.state.fetchImpl = () => Promise.reject(new Error("network down"));
        let rejected = "";
        await harness.window.fetch("/aweme/v1/web/aweme/detail/?fail=1").catch(error => { rejected = error.message; });
        await settle();
        assert.strictEqual(rejected, "network down", "hook 不得改写 fetch 的失败语义");
        assert.strictEqual(harness.messages.filter(message => message && message.type === DATA).length, 1);
        console.log("C4 fetch 通道 OK");
    }

    {
        // C5：重复注入幂等（同一页面执行两次不会重复包装/重复 ready）。
        const harness = createHarness();
        harness.run();
        const firstOpen = harness.FakeXhr.prototype.open;
        harness.run();
        assert.strictEqual(harness.FakeXhr.prototype.open, firstOpen, "重复注入不得再次包装 XHR");
        assert.strictEqual(harness.messages.filter(message => message && message.type === READY).length, 1,
            "重复注入只通知一次 ready");
        console.log("C5 重复注入幂等 OK");
    }

    // ------------------------------- D manifest 登记

    {
        const manifest = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "manifest.json"), "utf8"));
        const entries = Array.isArray(manifest.content_scripts) ? manifest.content_scripts : [];
        const hookEntry = entries.find(entry => Array.isArray(entry.js) && entry.js.includes("js/page-hook.js"));
        assert.ok(hookEntry, "manifest 必须登记 js/page-hook.js");
        assert.strictEqual(hookEntry.world, "MAIN", "页面 hook 必须在 MAIN world（页面自己请求的响应只有主世界能拦）");
        assert.strictEqual(hookEntry.run_at, "document_start", "必须 document_start（首屏请求不能漏）");
        assert.strictEqual(hookEntry.all_frames, true, "所有帧都要注入（iframe 里的页面也可能自己发接口）");
        assert.deepStrictEqual(hookEntry.matches, ["https://*/*", "http://*/*"]);
        assert.strictEqual(entries[0], hookEntry, "页面 hook 应第一个注入（先于内容脚本，避免漏掉首屏请求）");
        assert.ok(Number.parseInt(manifest.minimum_chrome_version, 10) >= 111,
            "content_scripts.world 需要 Chrome 111+（当前 minimum_chrome_version）");
        console.log("D manifest OK");
    }

    // ------------------------------- E 扩展侧契约（消息名 / 上报字段 / 声明透传）

    {
        for (const messageType of [READY, CONFIG, DATA]) {
            assert.ok(hookSource.includes(`"${messageType}"`), `page-hook.js 应定义消息类型 ${messageType}`);
            assert.ok(contentSource.includes(`"${messageType}"`), `content-script.js 应定义消息类型 ${messageType}`);
        }
        const configure = sectionOf(contentSource, "function configurePageHook(", "function reportPageHookCandidates(");
        for (const required of ["pageDataHookConfig", "PAGE_HOOK_CONFIG_MESSAGE", "window.postMessage", "requestSiteAdapters"]) {
            assert.ok(configure.includes(required), `configurePageHook 应保留 ${required}`);
        }
        const report = sectionOf(contentSource, "function reportPageHookCandidates(", "function handlePageHookMessage(");
        for (const required of ["pageDataHookCandidates", "qualitySource: \"page_hook\"", "_pageHookSent", "page-hook-", "estimatedSize", "addMedia"]) {
            assert.ok(report.includes(required), `reportPageHookCandidates 应保留 ${required}`);
        }
        assert.strictEqual(report.includes("resolver:"), false,
            "page_hook 候选不得带 resolver（会被 UI 当页面解析占位隐藏）");
        const handler = sectionOf(contentSource, "function handlePageHookMessage(", "function schedulePageResolverDiscovery(");
        for (const required of ["PAGE_HOOK_READY_MESSAGE", "PAGE_HOOK_DATA_MESSAGE", "event.source !== window"]) {
            assert.ok(handler.includes(required), `handlePageHookMessage 应保留 ${required}`);
        }
        const logicExports = sectionOf(
            fs.readFileSync(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"), "utf8"),
            "pageDataHookConfig,",
            "pageDataMarkerKey"
        );
        for (const required of ["pageDataHookConfig", "pageDataHookCandidates"]) {
            assert.ok(logicExports.includes(required), `candidate-logic 应导出 ${required}`);
        }

        // 生成物必须逐字透传 pageData.hooks（build/gen-site-adapters.ps1 的白名单）。
        const generated = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"));
        const entry = generated.adapters.find(adapter => adapter.id === "douyin");
        assert.deepStrictEqual(entry.pageData.hooks, douyin.pageData.hooks, "生成物必须透传 pageData.hooks");
        console.log("E 扩展侧契约 OK");
    }

    // ------------------------------- F 公共代码里不得出现站点名（A-102）

    {
        for (const file of ["page-hook.js", "content-script.js", "eagle-bridge-candidate-logic.js"]) {
            const text = stripComments(fs.readFileSync(path.join(repoRoot, "extension", "js", file), "utf8"));
            for (const site of ["douyin", "bilibili", "youtube", "vimeo", "instagram", "xinpianchang"]) {
                assert.strictEqual(new RegExp(site, "i").test(text), false,
                    `${file} 里不得出现站点名 ${site}（站点判定只能待在适配器目录，A-102）`);
            }
        }
        console.log("F 公共代码整洁 OK");
    }

    console.log("Page hook channel OK");
})().catch(error => {
    console.error(error && error.stack ? error.stack : error);
    process.exitCode = 1;
});
