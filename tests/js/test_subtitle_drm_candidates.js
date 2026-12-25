"use strict";

// 声明驱动的 DRM 透传（page_api / page_hook）与字幕识别（role / extraExt / 清单字幕轨）
// 的离线测试。
//
// 背景：
//   1) `drmPaths` 原本只在 pageData 通道生效，page_api / page_hook 两个通道只认
//      `context.drm`，声明里写了也不透传；现在两个通道也按声明求值，并叠加数据自带
//      信号（流 / 种子 / 条目上的 `drm` / `pssh` / `keySystem`）。
//   2) `.srt` / `.vtt` / `.ass` / `.ssa` 要能作为字幕流（`role: "subtitle"`）产出候选，
//      扩展名正确；清单里的字幕 rendition 挂到清单候选的新字段 `subtitleTracks`。
//
// 夹具全部是虚构域名/字段，不含任何真实站点名（07 §2 / A-102）。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const logic = require(path.join(__dirname, "..", "..", "extension", "js", "eagle-bridge-candidate-logic.js"));

const PAGE_URL = "https://site.example.invalid/watch/1";
const CDN = "https://cdn.example.invalid";
const RESPONSE_URL = "https://site.example.invalid/api/detail?x=1";

const VIDEO_STREAM = { role: "video", path: "data.files[]", urlPaths: ["url"], idPath: "quality" };

function apiAdapter(request) {
    return { id: "fixture", pageData: { request } };
}

function hookAdapter(hook) {
    return { id: "fixture", pageData: { hooks: [hook] } };
}

// ——— A. page_api：声明的 drmPaths 生效 ———
{
    const candidates = logic.pageDataApiCandidates(
        apiAdapter({
            url: "https://api.example.invalid/play",
            streams: [VIDEO_STREAM],
            drmPaths: ["data.protection.pssh"]
        }),
        { data: { protection: { pssh: "AAAAHGZ0eXA=" }, files: [{ quality: "720p", url: `${CDN}/v.mp4` }] } },
        { pageUrl: PAGE_URL }
    );
    assert.strictEqual(candidates.length, 1, "声明的流目录仍应产出候选");
    assert.strictEqual(candidates[0].drm, true, "声明的 drmPaths 命中即置真");
    console.log("A page_api drmPaths OK");
}

// ——— B. page_api：没有 drmPaths 时行为不变（不报错、候选形状不变）———
{
    const declaration = { url: "https://api.example.invalid/play", streams: [VIDEO_STREAM] };
    const payload = { data: { files: [{ quality: "720p", url: `${CDN}/v.mp4` }] } };
    const candidates = logic.pageDataApiCandidates(apiAdapter(declaration), payload, { pageUrl: PAGE_URL });
    assert.strictEqual(candidates.length, 1, "候选数量不变");
    assert.strictEqual(candidates[0].drm, false, "数据里没有 DRM 信号时保持 false");
    assert.strictEqual(candidates[0].url, `${CDN}/v.mp4`);
    assert.strictEqual(candidates[0].qualitySource, "page_api");
    // 声明里写了非法 drmPaths（非数组 / 路径不合法）同样只是被忽略。
    const broken = logic.pageDataApiCandidates(
        apiAdapter({ ...declaration, drmPaths: ["a..b", 42, null] }),
        payload,
        { pageUrl: PAGE_URL }
    );
    assert.strictEqual(broken.length, 1, "非法 drmPaths 不得让整条通道失效");
    assert.strictEqual(broken[0].drm, false);
    console.log("B page_api 无 drmPaths 行为不变 OK");
}

// ——— C. page_api：数据自带信号（返回体 / 流元素上的 drm / pssh / keySystem）———
{
    const declaration = { url: "https://api.example.invalid/play", streams: [VIDEO_STREAM] };
    for (const [name, payload] of [
        ["返回体上的 drm", { drm: true, data: { files: [{ quality: "720p", url: `${CDN}/v.mp4` }] } }],
        ["返回体上的 pssh", { pssh: "AAAAHGZ0eXA=", data: { files: [{ quality: "720p", url: `${CDN}/v.mp4` }] } }],
        ["返回体上的 keySystem", { keySystem: "com.widevine.alpha", data: { files: [{ quality: "720p", url: `${CDN}/v.mp4` }] } }],
        ["流元素上的 pssh", { data: { files: [{ quality: "720p", url: `${CDN}/v.mp4`, pssh: "AAAA" }] } }],
        ["流元素上的 drm", { data: { files: [{ quality: "720p", url: `${CDN}/v.mp4`, drm: true }] } }]
    ]) {
        const candidates = logic.pageDataApiCandidates(apiAdapter(declaration), payload, { pageUrl: PAGE_URL });
        assert.strictEqual(candidates.length, 1, `${name}：候选数量不变`);
        assert.strictEqual(candidates[0].drm, true, `${name} 应置 drm: true`);
    }
    // 假值不算信号：`drm: false` / 空串 / 0 / null。
    const falsy = logic.pageDataApiCandidates(apiAdapter(declaration), {
        drm: false, pssh: "", keySystem: null,
        data: { files: [{ quality: "720p", url: `${CDN}/v.mp4`, drm: 0 }] }
    }, { pageUrl: PAGE_URL });
    assert.strictEqual(falsy[0].drm, false, "假值不得被当成 DRM 信号");
    // context.drm 仍然生效（旧行为）。
    const forced = logic.pageDataApiCandidates(apiAdapter(declaration), { data: { files: [{ quality: "720p", url: `${CDN}/v.mp4` }] } }, { pageUrl: PAGE_URL, drm: true });
    assert.strictEqual(forced[0].drm, true, "context.drm 仍然生效");
    console.log("C page_api 数据自带信号 OK");
}

// ——— C2. 数据自带信号的真值判据与 pagePathFlag 一致（对象值不算命中）———
{
    const declaration = { url: "https://api.example.invalid/play", streams: [VIDEO_STREAM] };
    const files = () => [{ quality: "720p", url: `${CDN}/v.mp4` }];
    // 非空数组仍算命中（与 pagePathFlag 同一套判据）。
    const arraySignal = logic.pageDataApiCandidates(apiAdapter(declaration),
        { drm: ["widevine"], data: { files: files() } }, { pageUrl: PAGE_URL });
    assert.strictEqual(arraySignal[0].drm, true, "非空数组仍算 DRM 信号");
    // 对象值一律不算命中：`request.drm` 是对象、`request.drm.asset` 是恒存在的字符串。
    for (const [name, payload] of [
        ["drm: {}", { drm: {}, data: { files: files() } }],
        ["drm: { asset }", { drm: { asset: "x" }, data: { files: files() } }],
        ["pssh: {}", { pssh: {}, data: { files: files() } }],
        ["keySystem: null", { keySystem: null, data: { files: files() } }],
        ["流元素上的 drm: {}", { data: { files: [{ quality: "720p", url: `${CDN}/v.mp4`, drm: {} }] } }]
    ]) {
        const candidates = logic.pageDataApiCandidates(apiAdapter(declaration), payload, { pageUrl: PAGE_URL });
        assert.strictEqual(candidates.length, 1, `${name}：候选数量不变`);
        assert.strictEqual(candidates[0].drm, false, `${name} 不得被判为 DRM`);
    }
    console.log("C2 对象值不算 DRM 信号 OK");
}

// ——— D. page_hook：声明的 drmPaths + 数据自带信号 ———
{
    const hook = {
        urlPattern: "api/detail",
        itemsPath: "data.items[]",
        streams: [{ role: "video", path: "files[]", urlPaths: ["url"], idPath: "quality" }]
    };
    const payload = {
        data: {
            items: [
                { code: "A", protection: { pssh: "AAAA" }, files: [{ quality: "720p", url: `${CDN}/a.mp4` }] },
                { code: "B", files: [{ quality: "720p", url: `${CDN}/b.mp4` }] }
            ]
        }
    };
    const declared = logic.pageDataHookCandidates(
        hookAdapter({ ...hook, drmPaths: ["protection.pssh"] }),
        payload,
        { url: RESPONSE_URL, pageUrl: PAGE_URL }
    );
    assert.strictEqual(declared.length, 2);
    assert.strictEqual(declared[0].drm, true, "hook 声明的 drmPaths 对元素求值");
    assert.strictEqual(declared[1].drm, false, "没有信号的元素保持 false");

    // 没声明 drmPaths：候选形状不变；元素自带信号仍然置真。
    const plain = logic.pageDataHookCandidates(hookAdapter(hook), payload, { url: RESPONSE_URL, pageUrl: PAGE_URL });
    assert.deepStrictEqual(plain.map(item => item.url), declared.map(item => item.url), "候选地址不变");
    assert.strictEqual(plain[0].drm, false, "没声明 drmPaths 且元素无信号时保持 false");

    const intrinsic = logic.pageDataHookCandidates(hookAdapter(hook), {
        data: { items: [{ code: "C", files: [{ quality: "720p", url: `${CDN}/c.mp4`, keySystem: "com.widevine.alpha" }] }] }
    }, { url: RESPONSE_URL, pageUrl: PAGE_URL });
    assert.strictEqual(intrinsic.length, 1);
    assert.strictEqual(intrinsic[0].drm, true, "流元素上的 keySystem 应置 drm: true");
    console.log("D page_hook drmPaths + 数据自带信号 OK");
}

// ——— E. 字幕流：role / extraExt / 标签 ———
{
    const hook = {
        urlPattern: "api/detail",
        streams: [
            { role: "video", path: "video", urlPaths: ["url"], ext: "mp4" },
            { role: "subtitle", path: "subs[]", urlPaths: ["url"], idPath: "lang" }
        ]
    };
    const candidates = logic.pageDataHookCandidates(hookAdapter(hook), {
        video: { url: `${CDN}/v.mp4` },
        subs: [
            { lang: "zh", url: `${CDN}/subs/zh.vtt` },
            { lang: "en", url: `${CDN}/subs/en.srt` },
            { lang: "ja", url: `${CDN}/subs/ja.ass` },
            { lang: "ko", url: `${CDN}/subs/ko.ssa` }
        ]
    }, { url: RESPONSE_URL, pageUrl: PAGE_URL });
    const subtitles = candidates.filter(item => item.role === "subtitle");
    assert.strictEqual(subtitles.length, 4, "四条字幕流都应产出候选");
    assert.deepStrictEqual(subtitles.map(item => item.extraExt), ["vtt", "srt", "ass", "ssa"], "字幕扩展名取地址后缀");
    assert.ok(subtitles.every(item => item.label === "字幕"), "没有画质映射时字幕用固定标签");
    assert.strictEqual(candidates.filter(item => item.role === "video").length, 1, "视频候选不受影响");

    // 声明里的 `ext` 优先于地址后缀。
    const declaredExt = logic.pageDataHookCandidates(hookAdapter({
        urlPattern: "api/detail",
        streams: [{ role: "subtitle", path: "subs[]", urlPaths: ["url"], ext: "vtt" }]
    }), { subs: [{ url: `${CDN}/subs/zh.srt` }] }, { url: RESPONSE_URL, pageUrl: PAGE_URL });
    assert.strictEqual(declaredExt[0].extraExt, "vtt", "声明的 ext 优先");

    // 未知角色仍然整条丢弃（不因为字幕支持而放宽）。
    const unknown = logic.pageDataHookCandidates(hookAdapter({
        urlPattern: "api/detail",
        streams: [{ role: "text", path: "subs[]", urlPaths: ["url"] }]
    }), { subs: [{ url: `${CDN}/subs/zh.vtt` }] }, { url: RESPONSE_URL, pageUrl: PAGE_URL });
    assert.deepStrictEqual(unknown, [], "未知角色仍应被丢弃");
    console.log("E 字幕 role / extraExt OK");
}

// ——— F. 清单字幕轨：HLS ———
{
    const hls = [
        "#EXTM3U",
        '#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aud",NAME="English",URI="a.m4a"',
        '#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="中文",LANGUAGE="zh",URI="subs/zh.vtt"',
        '#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="English",LANGUAGE="en",URI="https://cdn.example.invalid/subs/en.srt"',
        '#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="Bad",URI="data:text/vtt;base64,V0VCQg=="',
        "#EXT-X-STREAM-INF:RESOLUTION=1920x1080",
        "v.m3u8"
    ].join("\n");
    const tracks = logic.parseManifestSubtitleTracks(hls, "m3u8", "https://site.example.invalid/watch/master.m3u8");
    assert.strictEqual(tracks.length, 2, "只收 SUBTITLES，且非 http(s) 地址丢弃");
    assert.strictEqual(tracks[0].url, new URL("subs/zh.vtt", "https://site.example.invalid/watch/master.m3u8").href, "相对地址按清单地址解析");
    assert.strictEqual(tracks[0].label, "中文");
    assert.strictEqual(tracks[0].language, "zh");
    assert.strictEqual(tracks[0].ext, "vtt");
    assert.strictEqual(tracks[1].url, `${CDN}/subs/en.srt`);
    assert.strictEqual(tracks[1].ext, "srt");
    console.log("F HLS 字幕 rendition OK");
}

// ——— G. 清单字幕轨：DASH + 挂到清单候选 ———
{
    const manifest = [
        '<?xml version="1.0" encoding="UTF-8"?><MPD><Period>',
        '<AdaptationSet mimeType="video/mp4"><Representation bandwidth="1000">',
        `<BaseURL>${CDN}/v.mp4</BaseURL></Representation></AdaptationSet>`,
        '<AdaptationSet contentType="text" lang="zh">',
        '<Representation mimeType="text/vtt"><BaseURL>subs/zh.vtt</BaseURL></Representation>',
        '<Representation mimeType="application/ttml"><BaseURL>https://cdn.example.invalid/subs/en.ttml</BaseURL></Representation>',
        '</AdaptationSet>',
        '</Period></MPD>'
    ].join("");
    const tracks = logic.parseManifestSubtitleTracks(manifest, "mpd", PAGE_URL);
    assert.strictEqual(tracks.length, 2, "字幕 AdaptationSet 的两条 Representation");
    assert.strictEqual(tracks[0].url, new URL("subs/zh.vtt", PAGE_URL).href);
    assert.strictEqual(tracks[0].language, "zh");
    assert.strictEqual(tracks[0].ext, "vtt");
    assert.strictEqual(tracks[1].url, `${CDN}/subs/en.ttml`);
    assert.strictEqual(tracks[1].ext, "ttml");

    // 清单候选带 subtitleTracks；非清单候选不带（新字段只在清单候选上出现）。
    const candidates = logic.pageDataHookCandidates(hookAdapter({
        urlPattern: "api/detail",
        streams: [
            { role: "video", dashPath: "manifest" },
            { role: "video", path: "files[]", urlPaths: ["url"] }
        ]
    }), {
        manifest,
        files: [{ url: `${CDN}/direct.mp4` }]
    }, { url: RESPONSE_URL, pageUrl: PAGE_URL });
    const fromManifest = candidates.filter(item => item.url === `${CDN}/v.mp4`);
    assert.strictEqual(fromManifest.length, 1);
    assert.strictEqual(fromManifest[0].subtitleTracks.length, 2, "清单候选应带 subtitleTracks");
    assert.deepStrictEqual(Object.keys(fromManifest[0].subtitleTracks[0]).sort(), ["ext", "label", "language", "url"]);
    const direct = candidates.filter(item => item.url === `${CDN}/direct.mp4`);
    assert.strictEqual(direct.length, 1);
    assert.strictEqual(direct[0].subtitleTracks, undefined, "非清单候选不带 subtitleTracks");

    // 既有清单画质解析的返回形状不变。
    const qualities = logic.parseManifestQualities(manifest, "mpd");
    assert.ok(Array.isArray(qualities) && qualities.every(item => typeof item === "string"), "parseManifestQualities 仍返回字符串数组");
    console.log("G DASH 字幕 rendition + 清单候选挂载 OK");
}

// ——— H. 上限 20 条 ———
{
    const lines = ["#EXTM3U"];
    for (let index = 1; index <= 25; index += 1) {
        lines.push(`#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="S${index}",LANGUAGE="l${index}",URI="${CDN}/subs/${index}.vtt"`);
    }
    const tracks = logic.parseManifestSubtitleTracks(lines.join("\n"), "m3u8", PAGE_URL);
    assert.strictEqual(tracks.length, 20, "字幕轨上限 20 条");
    assert.strictEqual(tracks[0].url, `${CDN}/subs/1.vtt`);
    assert.strictEqual(tracks[19].url, `${CDN}/subs/20.vtt`);
    console.log("H 字幕轨上限 OK");
}

// ——— I. content-script 的 upstreamDrmSignal：同一套判据（对象值不算命中）———
{
    const source = fs.readFileSync(path.join(__dirname, "..", "..", "extension", "js", "content-script.js"), "utf8");
    const start = source.indexOf("function upstreamDrmSignal(");
    assert.ok(start >= 0, "content-script.js 里找不到 upstreamDrmSignal");
    const open = source.indexOf("{", start);
    let depth = 0;
    let end = -1;
    for (let index = open; index < source.length; index += 1) {
        if (source[index] === "{") depth += 1;
        else if (source[index] === "}") {
            depth -= 1;
            if (depth === 0) { end = index + 1; break; }
        }
    }
    assert.ok(end > 0, "upstreamDrmSignal 的函数体没有闭合");
    const upstreamDrmSignal = new Function(`${source.slice(start, end)}; return upstreamDrmSignal;`)();

    // og/twitter meta 拼出来的结构化信号没有这三个键：恒 false。
    assert.strictEqual(upstreamDrmSignal({ ogType: "video", twitterCard: "player" }), false, "结构化信号恒 false");
    // 标量 / 非空数组仍算命中。
    assert.strictEqual(upstreamDrmSignal({ drm: true }), true);
    assert.strictEqual(upstreamDrmSignal({ pssh: "AAAA" }), true);
    assert.strictEqual(upstreamDrmSignal({ keySystem: ["com.widevine.alpha"] }), true);
    // 对象值（含空对象）与假值不得判为 DRM。
    assert.strictEqual(upstreamDrmSignal({ drm: {} }), false, "drm: {} 不得判为 DRM");
    assert.strictEqual(upstreamDrmSignal({ drm: { asset: "x" } }), false, "drm: { asset } 不得判为 DRM");
    assert.strictEqual(upstreamDrmSignal({ pssh: {} }), false, "pssh: {} 不得判为 DRM");
    assert.strictEqual(upstreamDrmSignal({ keySystem: null }), false, "keySystem: null 不得判为 DRM");
    assert.strictEqual(upstreamDrmSignal({}, { drm: false }, { drm: "   " }), false, "假值与空白字符串不算命中");
    console.log("I upstreamDrmSignal 对象值不算 DRM 信号 OK");
}

// ——— J. 裸流声明放开 subtitle（与 normalizePageDataStream 同一套判据）———
{
    const adapter = {
        id: "fixture",
        capture: {
            allowUnboundStream: true,
            unboundStreamRoles: [
                { match: "\\.vtt$", role: "subtitle" },
                { match: "media-audio", role: "audio" },
                { match: "media-video", role: "video" }
            ]
        }
    };
    assert.strictEqual(logic.unboundStreamRoleOf(adapter, "https://cdn.example.invalid/subs/zh.vtt"), "subtitle", "声明的字幕规则命中字幕地址");
    assert.strictEqual(logic.unboundStreamRoleOf(adapter, "https://cdn.example.invalid/a/media-audio"), "audio", "音频规则不变");
    assert.strictEqual(logic.unboundStreamRoleOf(adapter, "https://cdn.example.invalid/v/media-video"), "video", "视频规则不变");
    // 宽泛的字幕规则不得把普通视频/音频流误判成字幕（地址后缀不是字幕扩展名）。
    const loose = { id: "fixture", capture: { allowUnboundStream: true, unboundStreamRoles: [{ match: "^/", role: "subtitle" }] } };
    assert.strictEqual(logic.unboundStreamRoleOf(loose, "https://cdn.example.invalid/v.mp4"), "", "普通视频流不得被判成字幕");
    assert.strictEqual(logic.unboundStreamRoleOf(loose, "https://cdn.example.invalid/a.m4a"), "", "普通音频流不得被判成字幕");
    assert.strictEqual(logic.unboundStreamRoleOf(loose, "https://cdn.example.invalid/subs/en.srt"), "subtitle", "字幕扩展名仍命中");
    console.log("J 裸流 subtitle 角色 OK");
}

console.log("test_subtitle_drm_candidates: OK");
