"use strict";

// 声明式 `pageData` / `metadata` 的引擎门禁（14 §5.5，契约 A-120 / A-121 / A-122）。
//
// 射程：**与浏览器无关**的那一半——页面 JSON 的路径方言、声明整形、流目录 → 候选、
// CDN 地址里的资产身份归一化、封面/标题选择顺序，以及 background.js 里
// `readPageDataInMainWorld` 的"只读采集"边界（源码扫描，不 eval / 不发请求 / 不读 cookie）。
// DOM 采集与 chrome.scripting 注入本身不在本文件射程内（本项目无 jsdom），
// 那部分靠 node --check 与真机复核，见 extension/README.md。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

function sourceOf(relative) {
    return fs.readFileSync(path.join(repoRoot, relative), "utf8");
}

/**
 * 取函数体（用于源码扫描断言，避免命中注释里的字面量）。
 * 逐字符跳过字符串与注释后再配对花括号——函数体里有 `"{"` 这类字面量，
 * 直接数字符会数错。
 */
function bodyOf(source, signature) {
    const start = source.indexOf(signature);
    assert.ok(start >= 0, `源码里应存在 ${signature}`);
    const open = source.indexOf("{", start);
    let depth = 0;
    let quote = "";
    let escaped = false;
    let lineComment = false;
    let blockComment = false;
    for (let index = open; index < source.length; index += 1) {
        const char = source[index];
        const next = source[index + 1];
        if (lineComment) {
            if (char === "\n") lineComment = false;
            continue;
        }
        if (blockComment) {
            if (char === "*" && next === "/") { blockComment = false; index += 1; }
            continue;
        }
        if (quote) {
            if (escaped) escaped = false;
            else if (char === "\\") escaped = true;
            else if (char === quote) quote = "";
            continue;
        }
        if (char === "/" && next === "/") { lineComment = true; index += 1; continue; }
        if (char === "/" && next === "*") { blockComment = true; index += 1; continue; }
        if (char === '"' || char === "'" || char === "`") { quote = char; continue; }
        if (char === "{") depth += 1;
        else if (char === "}") {
            depth -= 1;
            if (depth === 0) return source.slice(open, index + 1);
        }
    }
    throw new Error(`${signature} 的函数体没有闭合`);
}

// ---------------------------------------------------------------- A 路径方言

{
    const each = logic.parsePagePath("data.dash.video[]");
    assert.deepStrictEqual(each, [
        { key: "data", mode: "value", index: -1 },
        { key: "dash", mode: "value", index: -1 },
        { key: "video", mode: "each", index: -1 }
    ]);

    assert.deepStrictEqual(logic.parsePagePath("data.dash.video[0]"), [
        { key: "data", mode: "value", index: -1 },
        { key: "dash", mode: "value", index: -1 },
        { key: "video", mode: "index", index: 0 }
    ]);

    assert.deepStrictEqual(logic.parsePagePath("*"), [{ key: "", mode: "wildcard", index: -1 }]);

    // 非法形态：空段、数字开头、超长、超深。
    assert.strictEqual(logic.parsePagePath("data..video"), null);
    assert.strictEqual(logic.parsePagePath("1bad"), null);
    assert.strictEqual(logic.parsePagePath("a b"), null);
    assert.strictEqual(logic.parsePagePath(""), null);
    assert.strictEqual(logic.parsePagePath("a".repeat(201)), null);
    assert.strictEqual(logic.parsePagePath(Array.from({ length: 13 }, (_, index) => `k${index}`).join(".")), null);

    const root = { data: { bvid: "BV1xx", dash: { video: [{ id: 80 }, { id: 64 }] }, nested: { x: 1, y: 2 } } };
    assert.deepStrictEqual(logic.resolvePagePath(root, "data.bvid"), ["BV1xx"]);
    assert.deepStrictEqual(logic.resolvePagePath(root, logic.parsePagePath("data.bvid")), ["BV1xx"]);
    assert.deepStrictEqual(logic.resolvePagePath(root, "data.dash.video[]"), [{ id: 80 }, { id: 64 }]);
    assert.deepStrictEqual(logic.resolvePagePath(root, "data.dash.video[1]"), [{ id: 64 }]);
    assert.deepStrictEqual(logic.resolvePagePath(root, "data.nested.*"), [1, 2]);
    assert.deepStrictEqual(logic.resolvePagePath(root, "data.dash.video[9]"), []);
    assert.deepStrictEqual(logic.resolvePagePath(root, "data.missing[]"), []);

    // 字符串数组路径必须走 pagePathValues：`resolvePagePath` 把数组当"已编译段"。
    assert.deepStrictEqual(logic.pagePathValues(root, ["data.bvid", "data.dash.video[0].id"]), ["BV1xx", 80]);
    assert.strictEqual(logic.pagePathFirst(root, ["data.missing", "data.bvid"]), "BV1xx");
    assert.strictEqual(logic.pagePathFirst(root, ["data.missing"]), "");
    assert.strictEqual(logic.pagePathFirst({ a: "   " }, "a"), "");
    assert.strictEqual(logic.pagePathFlag(root, ["data.missing", "data.bvid"]), true);
    assert.strictEqual(logic.pagePathFlag({ a: { b: false } }, "a.b"), false);
    assert.strictEqual(logic.pagePathFlag({ a: { b: 0 } }, "a.b"), false);
    assert.strictEqual(logic.pagePathFlag({ a: { b: 1 } }, "a.b"), true);
    assert.strictEqual(logic.pagePathFlag({ a: { b: "" } }, "a.b"), false);
    assert.strictEqual(logic.pagePathFlag({ a: { b: [] } }, "a.b"), false);
    assert.strictEqual(logic.pagePathFlag({ a: { b: ["pssh"] } }, "a.b"), true);
}

// -------------------------------------------------------------- B 声明整形

const FIXTURE_DECLARATION = {
    id: "fixture",
    pageData: {
        globals: ["__playinfo__"],
        scriptMarkers: ["window.__playinfo__="],
        titlePaths: ["data.title"],
        coverPaths: ["data.pic"],
        groupKeyPaths: ["data.bvid"],
        drmPaths: ["data.dash.video[0].contentProtection.pssh"],
        streams: [
            {
                role: "video",
                path: "data.dash.video[]",
                urlPaths: ["baseUrl", "base_url", "backupUrl[0]"],
                idPath: "id",
                qualityMap: { 80: "1080P", 64: "720P", 32: "480P" },
                ext: "m4s"
            },
            {
                role: "audio",
                path: "data.dash.audio[]",
                urlPaths: ["baseUrl", "base_url"],
                idPath: "id",
                qualityMap: { 30280: "192K" },
                ext: "m4s"
            }
        ]
    }
};

{
    assert.strictEqual(logic.pageDataDeclaration(null), null);
    assert.strictEqual(logic.pageDataDeclaration({ id: "x" }), null);
    assert.strictEqual(logic.pageDataDeclaration({ pageData: { globals: [], scriptMarkers: [], streams: [] } }).usable, false);

    // 没有取数入口（globals/scriptMarkers 全空）或没有流目录 → 不可用（A-122 静默降级）。
    const noEntry = logic.pageDataDeclaration({
        pageData: { streams: [{ role: "video", path: "a.b", urlPaths: ["c"] }] }
    });
    assert.strictEqual(noEntry.usable, false);
    const noStreams = logic.pageDataDeclaration({ pageData: { globals: ["X"], streams: [] } });
    assert.strictEqual(noStreams.usable, false);

    // 坏声明被逐个丢掉：role 非法、path 非法、urlPaths 全空、ext 超长。
    const filtered = logic.pageDataDeclaration({
        pageData: {
            globals: ["X"],
            streams: [
                { role: "image", path: "a.b", urlPaths: ["c"] },
                { role: "video", path: "a..b", urlPaths: ["c"] },
                { role: "video", path: "a.b", urlPaths: [] },
                { role: "VIDEO", path: "a.b", urlPaths: ["c"], ext: "M4S", idPath: "id[]", qualityMap: { 1: "A".repeat(80) } }
            ]
        }
    });
    assert.strictEqual(filtered.streams.length, 1, "只有最后一条形状合法");
    assert.strictEqual(filtered.streams[0].role, "video", "role 归一化成小写");
    assert.strictEqual(filtered.streams[0].ext, "m4s", "ext 归一化成小写");
    assert.strictEqual(filtered.streams[0].idPath, "", "idPath 不允许 [] / [N]（A-119）");
    assert.strictEqual(filtered.streams[0].qualityMap["1"].length, 60, "画质标签截到 60 字符");
    assert.strictEqual(filtered.usable, true);
}

// ------------------------------------------------------ C 流目录 → 候选

const PAGE_DATA = {
    __playinfo__: { ignored: true },
    data: {
        bvid: "BV1xx411c7mD",
        title: "【测试】页面内联标题",
        pic: "https://i0.example.invalid/bfs/archive/cover.jpg",
        dash: {
            video: [
                {
                    id: 80,
                    baseUrl: "https://xy1.example.invalid/video/80.m4s?deadline=1",
                    backupUrl: ["https://xy2.example.invalid/video/80-backup.m4s"],
                    contentProtection: { pssh: "AAA" }
                },
                { id: 64, base_url: "https://xy1.example.invalid/video/64.m4s" },
                { id: 32, baseUrl: "https://xy1.example.invalid/video/64.m4s" },
                { id: 16, baseUrl: "blob:https://xy1.example.invalid/not-http" }
            ],
            audio: [{ id: 30280, baseUrl: "https://xy1.example.invalid/audio/30280.m4s" }]
        }
    }
};

{
    const candidates = logic.pageDataStreamCandidates(FIXTURE_DECLARATION, PAGE_DATA, {
        pageUrl: "https://www.example.invalid/video/BV1xx411c7mD"
    });
    assert.strictEqual(candidates.length, 3, "80 / 64 两条视频 + 一条音频；32 与 64 同地址被去重，blob 被丢弃");
    assert.deepStrictEqual(candidates.map(item => item.role), ["video", "video", "audio"]);

    const [first, second, third] = candidates;
    assert.deepStrictEqual(
        [first.role, first.url, first.label, first.extraExt, first.streamId, first.groupKey, first.title, first.thumbnailUrl, first.drm],
        [
            "video",
            "https://xy1.example.invalid/video/80.m4s?deadline=1",
            "1080P",
            "m4s",
            "BV1xx411c7mD:video:80",
            "BV1xx411c7mD",
            "【测试】页面内联标题",
            "https://i0.example.invalid/bfs/archive/cover.jpg",
            true
        ]
    );
    assert.strictEqual(second.label, "720P", "画质码取的是**流元素自己**的 id（修复过：曾按页面根解析）");
    assert.strictEqual(second.streamId, "BV1xx411c7mD:video:64");
    assert.strictEqual(third.role, "audio");
    assert.strictEqual(third.label, "192K");
    assert.strictEqual(third.streamId, "BV1xx411c7mD:audio:30280");
    assert.strictEqual(third.extraExt, "m4s");

    // 去重按 origin+pathname（查询参数不同视为同一份文件）。
    assert.strictEqual(candidates.filter(item => item.url.includes("/video/64.m4s")).length, 1);
    // 非 http(s) 的地址一律丢（blob: 不会被当下载源）。
    assert.strictEqual(candidates.some(item => item.url.startsWith("blob:")), false);
    // `backupUrl[0]` 只在 baseUrl 取不到时才用：80 用 baseUrl，因此没有出现备份地址。
    assert.strictEqual(candidates.some(item => item.url.includes("80-backup")), false);

    // groupKey / context 回落链：声明 → context.groupKey → context.videoId。
    const contextOnly = logic.pageDataStreamCandidates(FIXTURE_DECLARATION, PAGE_DATA, { groupKey: "ctx-key" });
    assert.strictEqual(contextOnly[0].groupKey, "BV1xx411c7mD", "声明里的 groupKeyPaths 优先");
    const noGroupKey = logic.pageDataStreamCandidates(
        { pageData: { ...FIXTURE_DECLARATION.pageData, groupKeyPaths: [] } },
        PAGE_DATA,
        { groupKey: "ctx-key" }
    );
    assert.strictEqual(noGroupKey[0].groupKey, "ctx-key");
    assert.strictEqual(noGroupKey[0].streamId.startsWith("ctx-key:video:"), true);
    const videoIdOnly = logic.pageDataStreamCandidates(
        { pageData: { ...FIXTURE_DECLARATION.pageData, groupKeyPaths: [] } },
        PAGE_DATA,
        { videoId: "vid-9" }
    );
    assert.strictEqual(videoIdOnly[0].groupKey, "vid-9");

    // drm 由声明路径或上下文判定。
    const noDrmPaths = logic.pageDataStreamCandidates(
        { pageData: { ...FIXTURE_DECLARATION.pageData, drmPaths: [] } },
        PAGE_DATA,
        {}
    );
    assert.strictEqual(noDrmPaths.every(item => item.drm === false), true);
    const drmContext = logic.pageDataStreamCandidates(
        { pageData: { ...FIXTURE_DECLARATION.pageData, drmPaths: [] } },
        PAGE_DATA,
        { drm: true }
    );
    assert.strictEqual(drmContext.every(item => item.drm === true), true);

    // 上限 40 条。
    const many = { data: { dash: { video: Array.from({ length: 45 }, (_, index) => ({ id: 80, baseUrl: `https://xy1.example.invalid/v/${index}.m4s` })) } } };
    assert.strictEqual(
        logic.pageDataStreamCandidates(FIXTURE_DECLARATION, many, { groupKey: "g" }).length,
        40
    );

    // A-122：声明不可用 / 页面数据不是对象 → 空数组，且不抛异常。
    assert.deepStrictEqual(logic.pageDataStreamCandidates({ id: "x" }, PAGE_DATA, {}), []);
    assert.deepStrictEqual(logic.pageDataStreamCandidates(FIXTURE_DECLARATION, null, {}), []);
    assert.deepStrictEqual(logic.pageDataStreamCandidates(FIXTURE_DECLARATION, "not-an-object", {}), []);
    assert.deepStrictEqual(
        logic.pageDataStreamCandidates({ pageData: { globals: [], scriptMarkers: [], streams: FIXTURE_DECLARATION.pageData.streams } }, PAGE_DATA, {}),
        []
    );

    // 已整形过的声明（带 streams、没有 pageData 外壳）可以直接复用。
    const preResolved = logic.pageDataDeclaration(FIXTURE_DECLARATION);
    assert.strictEqual(logic.pageDataStreamCandidates(preResolved, PAGE_DATA, {}).length, 3);

    // ext 缺失时从地址后缀取。
    const noExt = logic.pageDataStreamCandidates(
        { pageData: { ...FIXTURE_DECLARATION.pageData, streams: [{ role: "video", path: "data.dash.video[]", urlPaths: ["baseUrl"] }] } },
        PAGE_DATA,
        {}
    );
    assert.strictEqual(noExt[0].extraExt, "m4s", "后缀兜底");
}

// ------------------------------------------ D 资产身份 / 字节区间归一化

{
    const efg = Buffer.from(JSON.stringify({ xpv_asset_id: "123456", vencode_tag: "vp9" }), "utf8").toString("base64");
    const ranged = `https://scontent.example.invalid/v/t50/x.mp4?efg=${encodeURIComponent(efg)}&bytestart=0&byteend=1023&x=1`;

    assert.deepStrictEqual(logic.decodeAssetMetadata(efg), { xpv_asset_id: "123456", vencode_tag: "vp9" });
    assert.deepStrictEqual(logic.decodeAssetMetadata(efg.replace(/\+/g, "-").replace(/\//g, "_")), { xpv_asset_id: "123456", vencode_tag: "vp9" });
    assert.strictEqual(logic.decodeAssetMetadata("not base64 !!"), null);
    assert.strictEqual(logic.decodeAssetMetadata(""), null);

    const identity = logic.assetIdentityFromQuery(ranged);
    assert.deepStrictEqual(identity, {
        groupKey: "123456",
        role: "video",
        quality: "vp9",
        ranged: true,
        start: 0,
        end: 1023
    });

    const normalized = logic.normalizeMediaRequestUrl(ranged);
    assert.strictEqual(normalized.ranged, true);
    assert.strictEqual(/bytestart|byteend/i.test(normalized.url), false, "归一化后不再带字节区间参数");
    assert.strictEqual(normalized.url.includes("x=1"), true, "其它查询参数保留");
    assert.strictEqual(normalized.identity.groupKey, "123456");

    // 只有字节区间、没有 efg：仍给出 ranged 与空身份。
    const rangeOnly = logic.normalizeMediaRequestUrl("https://cdn.example.invalid/a.mp4?bytestart=100&byteend=199");
    assert.strictEqual(rangeOnly.ranged, true);
    assert.strictEqual(rangeOnly.identity.groupKey, "");
    assert.strictEqual(rangeOnly.identity.start, 100);
    assert.strictEqual(rangeOnly.identity.end, 199);

    // 普通地址：原样返回、不判为分片。
    const plain = "https://cdn.example.invalid/a.mp4";
    const plainNormalized = logic.normalizeMediaRequestUrl(plain);
    assert.deepStrictEqual(plainNormalized, { url: plain, ranged: false, identity: null });
    assert.strictEqual(logic.assetIdentityFromQuery(plain), null);
    assert.strictEqual(logic.assetIdentityFromQuery("not a url"), null);

    // 音频标记：`is_audio` 或 vencode_tag 里带 audio。
    const audioEfg = Buffer.from(JSON.stringify({ video_id: "77", is_audio: true, vencode_tag: "audio-128" }), "utf8").toString("base64");
    const audioIdentity = logic.assetIdentityFromQuery(`https://cdn.example.invalid/a.mp4?efg=${encodeURIComponent(audioEfg)}`);
    assert.strictEqual(audioIdentity.role, "audio");
    assert.strictEqual(audioIdentity.groupKey, "77");
    assert.strictEqual(audioIdentity.quality, "audio-128");
    assert.strictEqual(audioIdentity.ranged, false);

    // 反向字节区间不合法 → 不认。
    assert.strictEqual(logic.reconstructByteRangeUrl("https://cdn.example.invalid/a.mp4?bytestart=200&byteend=100"), null);
    assert.strictEqual(logic.reconstructByteRangeUrl("https://cdn.example.invalid/a.mp4?bytestart=x&byteend=100"), null);
}

// ------------------------------------------------------ E 封面 / 标题顺序

{
    const pick = sources => logic.selectThumbnail(sources);
    assert.strictEqual(pick({ declared: ["https://cdn.example.invalid/d.jpg"], exact: ["https://cdn.example.invalid/e.jpg"] }), "https://cdn.example.invalid/d.jpg");
    assert.strictEqual(pick({ exact: ["https://cdn.example.invalid/e.jpg"], metadata: ["https://cdn.example.invalid/m.jpg"] }), "https://cdn.example.invalid/e.jpg");
    assert.strictEqual(pick({ nearby: ["https://cdn.example.invalid/n.jpg"] }), "https://cdn.example.invalid/n.jpg");
    // `data:` / 非 http 一律不选（P-107：列表只用图片 URL）。
    assert.strictEqual(pick({ declared: ["data:image/jpeg;base64,AAAA"] }), "");
    assert.strictEqual(pick({ declared: [""] }), "");
    // metadata 来源跳过站点图标。
    assert.strictEqual(pick({ metadata: ["https://cdn.example.invalid/favicon.png"] }), "");
    assert.strictEqual(pick({ metadata: ["https://cdn.example.invalid/og-cover.png"] }), "https://cdn.example.invalid/og-cover.png");

    // 标题：og:title 优先，占位文本（抖音播放器的"点击按住可拖动视频"）不参与。
    assert.strictEqual(
        logic.selectContentTitle({
            metadataTitle: ["og 标题"],
            imageAlts: ["点击按住可拖动视频"],
            fallback: "文档标题"
        }),
        "og 标题"
    );
    assert.strictEqual(
        logic.selectContentTitle({ imageAlts: ["点击按住可拖动视频"], lines: ["点击按住可拖动视频"], fallback: "文档标题" }),
        "文档标题"
    );
    assert.strictEqual(
        logic.selectContentTitle({ headings: ["真实标题"], imageAlts: ["点击按住可拖动视频"], fallback: "文档标题" }),
        "真实标题"
    );
    assert.strictEqual(logic.selectContentTitle({ fallback: "文档标题" }), "文档标题");
}

// ------------------------------------------------- F 抖音声明（真实数据）

{
    const douyin = JSON.parse(sourceOf(path.join("adapters", "douyin", "adapter.json")));
    assert.deepStrictEqual(logic.adapterMetadataField(douyin, "nickname"), {
        selectors: ["[data-e2e=\"feed-video-nickname\"]"],
        attribute: "text"
    });
    assert.deepStrictEqual(logic.adapterMetadataField(douyin, "description"), {
        selectors: ["[data-e2e=\"video-desc\"]"],
        attribute: "text"
    });
    assert.strictEqual(logic.adapterMetadataField(douyin, "cover"), null, "抖音不声明封面选择器（通用封面链已覆盖）");

    assert.strictEqual(
        logic.adapterCandidateTitle(douyin, { nickname: "大锅饭评房记", description: "有时候风仙郡的克制既是对外的战略需要", videoId: "7412345678901234567" }),
        "大锅饭评房记 - 有时候风仙郡的克制既是对外的战略需要"
    );
    assert.strictEqual(
        logic.adapterCandidateTitle(douyin, { nickname: "", description: "只有描述", videoId: "7412345678901234567" }),
        "只有描述"
    );
    assert.strictEqual(
        logic.adapterCandidateTitle(douyin, { nickname: "", description: "", videoId: "7412345678901234567" }),
        "抖音视频 7412345678901234567"
    );

    // 抖音没有 pageData 声明 → 页面内联数据通道静默降级（A-122）。
    assert.strictEqual(logic.pageDataDeclaration(douyin), null);
    assert.deepStrictEqual(logic.pageDataStreamCandidates(douyin, PAGE_DATA, {}), []);

    // 生成物必须原样带上 `metadata` / `pageData`（build/gen-site-adapters.ps1 的透传白名单）。
    const generated = JSON.parse(sourceOf(path.join("extension", "site-adapters.json")));
    const generatedDouyin = generated.adapters.find(adapter => adapter.id === "douyin");
    assert.ok(generatedDouyin, "生成物里应有 douyin 声明");
    assert.deepStrictEqual(generatedDouyin.metadata, douyin.metadata, "生成物必须透传 metadata");
    const adapterDirs = fs.readdirSync(path.join(repoRoot, "adapters"), { withFileTypes: true })
        .filter(entry => entry.isDirectory())
        .map(entry => entry.name);
    for (const directory of adapterDirs) {
        const file = path.join(repoRoot, "adapters", directory, "adapter.json");
        if (!fs.existsSync(file)) continue;
        const source = JSON.parse(fs.readFileSync(file, "utf8"));
        const entry = generated.adapters.find(adapter => adapter.id === source.id);
        assert.ok(entry, `生成物里应有 ${source.id}`);
        for (const key of ["metadata", "pageData"]) {
            if (source[key] === undefined) {
                assert.strictEqual(entry[key] === undefined || entry[key] === null, true, `${source.id} 不该凭空多出 ${key}`);
            } else {
                assert.deepStrictEqual(entry[key], source[key], `${source.id} 必须逐字透传 ${key}`);
            }
        }
        assert.strictEqual(entry.resolve === undefined, true, "生成物里不应出现 resolve");
        assert.strictEqual(entry.errors === undefined, true, "生成物里不应出现 errors");
    }
}

// ------------------------------- G background 只读采集边界（A-121，源码扫描）

{
    const background = sourceOf(path.join("extension", "js", "background.js"));
    const body = bodyOf(background, "function readPageDataInMainWorld(");
    for (const forbidden of ["eval(", "new Function", "fetch(", "XMLHttpRequest", "document.cookie", "localStorage", "<script"]) {
        assert.strictEqual(body.includes(forbidden), false, `只读采集里不允许出现 ${forbidden}`);
    }
    for (const required of ["JSON.parse", "script:not([src])", "globalThis[", "return { ok: false, reason: \"too_large\" }"]) {
        assert.strictEqual(body.includes(required), true, `只读采集里应保留 ${required}`);
    }

    const collector = bodyOf(background, "async function collectDeclaredPageData(");
    for (const required of ["world: \"MAIN\"", "func: readPageDataInMainWorld", "PAGE_DATA_BYTE_LIMIT", "empty_declaration"]) {
        assert.strictEqual(collector.includes(required), true, `注入函数应保留 ${required}`);
    }
    assert.strictEqual(collector.includes("eval("), false);

    // 通道常量与上限必须与文档一致。
    assert.strictEqual(/const PAGE_DATA_BYTE_LIMIT = 1 << 20;/.test(background), true);
    assert.strictEqual(/const PAGE_DATA_GLOBAL_LIMIT = 8;/.test(background), true);
    assert.strictEqual(/const PAGE_DATA_MARKER_LIMIT = 8;/.test(background), true);

    // 内容脚本一侧：只有拿到 {ok:true,data} 才上报，且按地址去重。
    const content = sourceOf(path.join("extension", "js", "content-script.js"));
    const report = bodyOf(content, "function reportDeclaredPageData(");
    for (const required of ["collectPageData", "pageDataDeclaration", "pageDataStreamCandidates", "addMedia", "qualitySource: \"page_data\""]) {
        assert.strictEqual(report.includes(required), true, `上报函数应保留 ${required}`);
    }
    assert.strictEqual(report.includes("!declaration.usable"), true, "声明不可用时直接返回（A-122）");
}

console.log("Adapter pageData/metadata engine OK");
