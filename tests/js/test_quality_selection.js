"use strict";

/*
 * 清单模式清晰度选择（HLS/DASH）。
 *
 * 需求：清单模式必须从**真实主清单**读出档位，选中的高度作为顶层
 * `qualityLabel` 交给桌面端精确选流（`selectManifestVariant`，按高度匹配、
 * 匹配不到报 manifest_no_matching_stream 且不降级）。本测试纯离线：
 *   - 清单文本用字面量，不联网；
 *   - DASH 用注入的假 DOMParser（生产环境走浏览器自带实现）；
 *   - 读取器用注入的假 fetch 覆盖：成功、拒绝、超时、超量、错误页 HTML。
 *
 * 跑法：node tests\js\test_quality_selection.js
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const root = path.resolve(__dirname, "..", "..");
const logic = require(path.join(root, "extension", "js", "eagle-bridge-ui-logic.js"));

const HLS_URL = "https://cdn.example.com/hls/master.m3u8?token=1";
const DASH_URL = "https://cdn.example.com/dash/manifest.mpd";

// HLS 主清单：3 个高度 + 一个纯音频变体；1080p 出现两次（同高度不同码率）；
// 1080p 变体 URI 前夹一条普通注释行；第三个相对 URI 相对清单地址解析。
const HLS_MASTER = [
    "#EXTM3U",
    "#EXT-X-VERSION:3",
    "#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=1280x720",
    "720p/index.m3u8",
    "#EXT-X-STREAM-INF:BANDWIDTH=5200000,AVERAGE-BANDWIDTH=4800000,RESOLUTION=1920x1080",
    "#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=1000000,RESOLUTION=1920x1080",
    "# 注释行可以夹在 STREAM-INF 与变体 URI 之间",
    "https://cdn.example.com/streams/1080p.m3u8?token=abc",
    "#EXT-X-STREAM-INF:BANDWIDTH=2000000,RESOLUTION=1920x1080",
    "1080p-alt/index.m3u8",
    "#EXT-X-STREAM-INF:BANDWIDTH=400000,RESOLUTION=640x360",
    "360p/index.m3u8",
    // 纯音频变体没有 RESOLUTION：不能进清晰度下拉，否则会选出一个按高度选不到的档位。
    "#EXT-X-STREAM-INF:BANDWIDTH=128000,CODECS=\"mp4a.40.2\"",
    "audio/index.m3u8"
].join("\n");

const DASH_MANIFEST =
    `<?xml version="1.0" encoding="utf-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT1M0S">
    <Period id="p0">
        <AdaptationSet mimeType="video/mp4" segmentAlignment="true">
            <Representation id="v1080" width="1920" height="1080" bandwidth="5200000" codecs="avc1.640028"/>
            <Representation id="v720" width="1280" height="720" bandwidth="2500000" codecs="avc1.4d401f"/>
        </AdaptationSet>
        <AdaptationSet mimeType="audio/mp4" lang="zh">
            <Representation id="a128" bandwidth="128000" audioSamplingRate="48000" codecs="mp4a.40.2"/>
        </AdaptationSet>
        <AdaptationSet mimeType="text/vtt" lang="zh">
            <Representation id="s1" bandwidth="2000"/>
        </AdaptationSet>
    </Period>
</MPD>`;

// DASH 的第二份清单：视频 AdaptationSet 只给 contentType，Representation 只给高度
// （没有 mimeType/width），用来验证"继承 AdaptationSet 属性"的判定路径。
const DASH_CONTENT_TYPE =
    `<MPD type="dynamic"><Period>
        <AdaptationSet contentType="video">
            <Representation id="v900" height="900" bandwidth="1500000"/>
        </AdaptationSet>
        <AdaptationSet contentType="audio">
            <Representation id="a1" height="0" bandwidth="128000"/>
        </AdaptationSet>
    </Period></MPD>`;

// ── 假 DASH DOM ────────────────────────────────────────────────────────────
// 只实现 parseDashVariants 用到的三件事：getAttribute、querySelector、
// querySelectorAll（按标签名匹配后代，与浏览器的选择器语义足够对齐）。

function fakeNode(tagName, attributes = {}, children = []) {
    return {
        tagName,
        attributes,
        children,
        getAttribute(name) {
            return Object.prototype.hasOwnProperty.call(attributes, name) ? String(attributes[name]) : "";
        },
        querySelectorAll(selector) {
            const found = [];
            const walk = node => {
                for (const child of node.children || []) {
                    if (child.tagName === selector) found.push(child);
                    walk(child);
                }
            };
            walk(this);
            return found;
        },
        querySelector(selector) {
            const found = this.querySelectorAll(selector);
            return found.length ? found[0] : null;
        }
    };
}

const dashParserFor = children => class FakeDOMParser {
    parseFromString() {
        return fakeNode("#document", {}, children);
    }
};

const dashVideoDoc = [
    fakeNode("MPD", { type: "static" }, [
        fakeNode("Period", { id: "p0" }, [
            fakeNode("AdaptationSet", { mimeType: "video/mp4" }, [
                fakeNode("Representation", { id: "v1080", width: "1920", height: "1080", bandwidth: "5200000" }),
                fakeNode("Representation", { id: "v720", width: "1280", height: "720", bandwidth: "2500000" })
            ]),
            fakeNode("AdaptationSet", { mimeType: "audio/mp4" }, [
                fakeNode("Representation", { id: "a128", bandwidth: "128000" })
            ]),
            fakeNode("AdaptationSet", { mimeType: "text/vtt" }, [
                fakeNode("Representation", { id: "s1", bandwidth: "2000" })
            ])
        ])
    ])
];

const inheritedDoc = [
    fakeNode("MPD", { type: "dynamic" }, [
        fakeNode("Period", { id: "p0" }, [
            fakeNode("AdaptationSet", { contentType: "video" }, [
                fakeNode("Representation", { id: "v900", height: "900", bandwidth: "1500000" })
            ]),
            fakeNode("AdaptationSet", { contentType: "audio" }, [
                fakeNode("Representation", { id: "a1", bandwidth: "128000" })
            ])
        ])
    ])
];

// ── 假 fetch 响应 ──────────────────────────────────────────────────────────

function responseLike(text, { declaredLength = null } = {}) {
    return {
        ok: true,
        status: 200,
        headers: {
            get(name) {
                return String(name).toLowerCase() === "content-length" && declaredLength != null
                    ? String(declaredLength)
                    : null;
            }
        },
        async text() {
            return text;
        }
    };
}

(async () => {
    // ── 1. 常量契约 ────────────────────────────────────────────────────────
    assert.strictEqual(logic.MANIFEST_VARIANT_READ_LIMIT_BYTES, 256 * 1024,
        "主清单只读前 256 KiB：全量读取大清单会卡住弹窗");
    assert.strictEqual(logic.MANIFEST_VARIANT_TIMEOUT_MS, 3000,
        "主清单读取超时 3 秒后必须静默降级");

    // ── 2. HLS 主清单解析 ──────────────────────────────────────────────────
    {
        const variants = logic.parseHlsVariants(HLS_MASTER, HLS_URL);
        assert.strictEqual(variants.length, 4, "4 个带 RESOLUTION 的变体（纯音频变体必须被跳过）");
        assert.strictEqual(variants.some(variant => variant.url.includes("audio/")), false,
            "没有 RESOLUTION 的纯音频变体不能进清晰度列表");

        const options = logic.manifestQualityOptions(variants);
        assert.deepStrictEqual(options.map(option => option.value), ["1080p", "720p", "360p"],
            "档位按高度去重后从高到低");
        assert.strictEqual(options.length, 3, "两个 1080p 变体必须去重成一档");
        assert.strictEqual(options[0].label, "1080P · 5.2 Mbps", "同高度保留最高带宽，label 带 Mbps");
        assert.strictEqual(options[1].label, "720P · 800 Kbps");
        assert.strictEqual(options[2].label, "360P · 400 Kbps");

        const byHeight = new Map(variants.map(variant => [`${variant.height}/${variant.bandwidth}`, variant]));
        assert.strictEqual(byHeight.get("720/800000").url, "https://cdn.example.com/hls/720p/index.m3u8",
            "相对变体 URI 必须按清单地址解析");
        assert.strictEqual(byHeight.get("360/400000").url, "https://cdn.example.com/hls/360p/index.m3u8");
        assert.strictEqual(byHeight.get("1080/5200000").url, "https://cdn.example.com/streams/1080p.m3u8?token=abc",
            "绝对变体 URI 保持原样");
    }

    // 无带宽时只显示高度；无 RESOLUTION 的行整体跳过。
    {
        const variants = logic.parseHlsVariants([
            "#EXTM3U",
            "#EXT-X-STREAM-INF:RESOLUTION=3840x2160",
            "4k/index.m3u8",
            "",
            "#EXT-X-STREAM-INF:RESOLUTION=1920x1080",
            "#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=1280x720",
            "720p/index.m3u8"
        ].join("\n"), "https://cdn.example.com/master.m3u8");
        const options = logic.manifestQualityOptions(variants);
        assert.deepStrictEqual(options.map(option => option.value), ["2160p", "720p"],
            "缺 URI 的变体（后面紧跟另一条 STREAM-INF）必须被跳过");
        assert.strictEqual(options[0].label, "2160P", "带宽未知时 label 只显示高度");
        assert.strictEqual(options[1].label, "720P · 800 Kbps",
            "小于 1 Mbps 的带宽按 Kbps 显示");

        const averageOnly = logic.parseHlsVariants([
            "#EXTM3U",
            "#EXT-X-STREAM-INF:RESOLUTION=1920x1080,AVERAGE-BANDWIDTH=4800000",
            "1080p/index.m3u8"
        ].join("\n"), "https://cdn.example.com/master.m3u8");
        assert.strictEqual(logic.manifestQualityOptions(averageOnly)[0].label, "1080P · 4.8 Mbps",
            "只有 AVERAGE-BANDWIDTH 时也要接受（BANDWIDTH 优先）");

        const bothPresent = logic.parseHlsVariants([
            "#EXTM3U",
            "#EXT-X-STREAM-INF:AVERAGE-BANDWIDTH=4800000,BANDWIDTH=5200000,RESOLUTION=1920x1080",
            "1080p/index.m3u8"
        ].join("\n"), "https://cdn.example.com/master.m3u8");
        assert.strictEqual(logic.manifestQualityOptions(bothPresent)[0].label, "1080P · 5.2 Mbps",
            "AVERAGE-BANDWIDTH 写在前面时仍必须优先用 BANDWIDTH");
    }

    // ── 3. DASH 只取视频 Representation ───────────────────────────────────
    {
        const variants = logic.parseDashVariants(DASH_MANIFEST, { DOMParser: dashParserFor(dashVideoDoc) });
        assert.strictEqual(variants.length, 2, "音频、字幕 AdaptationSet 的 Representation 不能进清晰度列表");
        const options = logic.manifestQualityOptions(variants);
        assert.deepStrictEqual(options.map(option => option.value), ["1080p", "720p"]);
        assert.strictEqual(options[0].label, "1080P · 5.2 Mbps");
        assert.strictEqual(options[1].label, "720P · 2.5 Mbps");
    }

    // AdaptationSet 的 contentType="video" 与 height 继承。
    {
        const variants = logic.parseDashVariants(DASH_CONTENT_TYPE, { DOMParser: dashParserFor(inheritedDoc) });
        assert.deepStrictEqual(variants.map(variant => variant.height), [900],
            "Representation 只给 height 时也要按 height 收；音频 AdaptationSet 仍排除");
    }

    // 非 MPD 文本 / XML 解析出错：不抛异常，回空档位。
    {
        assert.deepStrictEqual(logic.parseDashVariants("<html><body>login</body></html>", {}), []);
        const brokenDoc = [fakeNode("#document", {}, [fakeNode("parsererror", {}, [])])];
        assert.deepStrictEqual(
            logic.parseDashVariants("<MPD><Period></MPD>", { DOMParser: dashParserFor(brokenDoc) }),
            [],
            "XML 错误（parsererror）时不能猜档位"
        );
        assert.deepStrictEqual(logic.parseDashVariants(DASH_MANIFEST, {}), [],
            "没有 DOMParser 环境时静默回空（不提供假档位）");
    }

    // ── 4. 读取器：成功 / 缓存 / 失败 / 超时 / HTML / 超量 ─────────────────
    {
        let calls = 0;
        let seenInit = null;
        const loader = logic.createManifestVariantLoader({
            fetch: async (_url, init) => {
                calls += 1;
                seenInit = init;
                return responseLike(HLS_MASTER);
            }
        });
        assert.strictEqual(loader.peek(HLS_URL), null, "未读取前 peek 必须返回 null（区别于空列表）");
        const options = await loader.load(HLS_URL, "hls");
        assert.deepStrictEqual(options.map(option => option.value), ["1080p", "720p", "360p"]);
        assert.strictEqual(seenInit.credentials, "include", "读主清单必须带登录态 cookie");
        assert.deepStrictEqual(loader.peek(HLS_URL), options, "读完后 peek 返回缓存");
        await loader.load(HLS_URL, "hls");
        await loader.load(HLS_URL, "hls");
        assert.strictEqual(calls, 1, "同一清单地址只 fetch 一次（弹窗生命周期缓存）");
    }

    // fetch 拒绝：空档位、不抛、且失败也缓存（不重复打网络）。
    {
        let calls = 0;
        const loader = logic.createManifestVariantLoader({
            fetch: async () => {
                calls += 1;
                throw new Error("network down");
            }
        });
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/down.m3u8", "hls"), []);
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/down.m3u8", "hls"), []);
        assert.strictEqual(calls, 1, "失败结果也应缓存，避免反复失败请求");
    }

    // HTTP 404：静默降级。
    {
        const loader = logic.createManifestVariantLoader({ fetch: async () => ({ ok: false, status: 404 }) });
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/missing.m3u8", "hls"), []);
    }

    // 3 秒超时（注入小值模拟）：超时后回空档位，不抛。
    {
        const loader = logic.createManifestVariantLoader({
            fetch: () => new Promise(() => {}),
            timeoutMs: 25
        });
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/slow.m3u8", "hls"), []);
    }

    // 非清单文本（登录页 HTML）：空档位。
    {
        const loader = logic.createManifestVariantLoader({
            fetch: async () => responseLike("<!doctype html><html><body>请登录</body></html>")
        });
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/page.m3u8", "hls"), []);
    }

    // 超过读取上限（注入小上限模拟 256 KiB）：放弃解析，回空档位。
    {
        const loader = logic.createManifestVariantLoader({
            fetch: async () => responseLike("#EXTM3U\n#EXT-X-STREAM-INF:RESOLUTION=1920x1080\n1080p.m3u8\n" + "x".repeat(200)),
            maxBytes: 64
        });
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/large.m3u8", "hls"), []);
    }

    // 流式 body 超限：读到超上限立刻放弃（不等读完）。
    {
        const loader = logic.createManifestVariantLoader({
            fetch: async () => ({
                ok: true,
                headers: { get: () => null },
                body: {
                    getReader() {
                        let sent = 0;
                        return {
                            async read() {
                                if (sent >= 4) return { done: true, value: undefined };
                                sent += 1;
                                return { done: false, value: new Uint8Array(64) };
                            },
                            async cancel() {}
                        };
                    }
                }
            }),
            maxBytes: 32
        });
        assert.deepStrictEqual(await loader.load("https://cdn.example.com/stream.m3u8", "hls"), []);
    }

    // DASH 清单走读取器时按 .mpd 识别：注入全局 DOMParser 模拟浏览器。
    {
        const previousDOMParser = globalThis.DOMParser;
        globalThis.DOMParser = dashParserFor(dashVideoDoc);
        try {
            const loader = logic.createManifestVariantLoader({ fetch: async () => responseLike(DASH_MANIFEST) });
            const options = await loader.load(DASH_URL);
            assert.deepStrictEqual(options.map(option => option.value), ["1080p", "720p"],
                "DASH 地址（.mpd）必须按 DOMParser 解析视频变体");
        } finally {
            if (previousDOMParser === undefined) delete globalThis.DOMParser;
            else globalThis.DOMParser = previousDOMParser;
        }
    }

    // ── 5. selection：默认「自动」、保留已选档位、越界回退 ────────────────
    {
        const group = {
            items: [{ id: "m1" }, { id: "m2" }],
            videos: [],
            audios: [],
            subtitles: [],
            manifests: [
                { id: "m1", url: HLS_URL, kind: "hls" },
                { id: "m2", url: DASH_URL, kind: "dash" }
            ],
            resolvers: [],
            attachments: [],
            availableQualities: ["1080p"]
        };
        const selection = logic.createDefaultSelection(group);
        assert.strictEqual(selection.mode, "manifest");
        assert.strictEqual(selection.quality, "", "清单模式默认「自动（最高画质）」");

        const kept = logic.createDefaultSelection(group, { ...selection, quality: "720p" });
        assert.strictEqual(kept.quality, "720p", "用户选过的高度必须在重绘后保留");
        assert.strictEqual(kept.quality, "720p", "候选标签没有该档位也要保留（真实档位来自清单）");

        assert.strictEqual(logic.allowedManifestQuality("720p", [{ value: "1080p" }, { value: "720p" }]), "720p");
        assert.strictEqual(logic.allowedManifestQuality("2160p", [{ value: "1080p" }, { value: "720p" }]), "",
            "档位不在真实清单里时必须回退「自动」");
        assert.strictEqual(logic.allowedManifestQuality("", [{ value: "1080p" }]), "");

        assert.strictEqual(logic.planQualityLabel("manifest", "720p"), "720p");
        assert.strictEqual(logic.planQualityLabel("manifest", ""), "");
        assert.strictEqual(logic.planQualityLabel("tracks", "720p"), "",
            "tracks 模式没有清单档位语义，提交空串");
    }

    // ── 6. 提交载荷：顶层 qualityLabel ────────────────────────────────────
    {
        const bridgeSource = fs.readFileSync(path.join(root, "extension", "js", "eagle-bridge.js"), "utf8");
        let submitted = null;
        const context = {
            URL,
            URLSearchParams,
            console,
            eagleBridgeApi: async (_url, options) => {
                submitted = JSON.parse(options.body);
                return { id: "test-plan", status: "queued" };
            },
            async eagleBridgeUpdateState() {}
        };
        vm.createContext(context);
        vm.runInContext(
            bridgeSource.slice(
                bridgeSource.indexOf("function eagleBridgeSafeExtension("),
                bridgeSource.indexOf("chrome.alarms.onAlarm.addListener")
            ),
            context
        );
        assert.strictEqual(typeof context.eagleBridgeCreatePlan, "function", "eagle-bridge.js 丢失了建计划入口");

        const manifestItem = {
            url: HLS_URL,
            webUrl: "https://example.com/watch",
            title: "示例视频",
            ext: "m3u8",
            type: "application/vnd.apple.mpegurl",
            role: "video",
            preferredQuality: "1080p",
            tabId: 7
        };

        await context.eagleBridgeCreatePlan([manifestItem], { qualityLabel: "720p" });
        assert.strictEqual(submitted.qualityLabel, "720p", "清单模式选中 720p 必须作为顶层 qualityLabel 提交");
        assert.strictEqual(submitted.streams[0].preferredQuality, "1080p",
            "旧的 preferredQuality 字段与取值语义必须保留（浏览器上传模式可能复用）");

        await context.eagleBridgeCreatePlan([manifestItem], { qualityLabel: "" });
        assert.strictEqual(submitted.qualityLabel, "", "「自动」提交空串");

        await context.eagleBridgeCreatePlan([manifestItem], {});
        assert.strictEqual(submitted.qualityLabel, "", "缺省时也提交空串（不发明档位）");

        await context.eagleBridgeCreatePlan([manifestItem], { qualityLabel: "1080P" });
        assert.strictEqual(submitted.qualityLabel, "1080p", "档位统一小写");

        const trackItem = {
            url: "https://cdn.example.com/video.mp4",
            webUrl: "https://example.com/watch",
            title: "示例视频",
            ext: "mp4",
            type: "video/mp4",
            role: "video",
            tabId: 7
        };
        await context.eagleBridgeCreatePlan([trackItem], { qualityLabel: "" });
        assert.strictEqual(submitted.qualityLabel, "", "tracks 模式不能带清单档位");

        await context.eagleBridgeCreatePlan([trackItem], { qualityLabel: "高清1080" });
        assert.strictEqual(submitted.qualityLabel, "", "非高度文本（UI 标签）不能被当成清单档位");
    }
})()
    .then(() => {
        console.log("Manifest quality selection (HLS/DASH) OK");
    })
    .catch(error => {
        console.error(error && error.stack ? error.stack : error);
        process.exitCode = 1;
    });
