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

// --------------------------- B2 页面 API 二次请求声明（`pageData.request`）

const FIXTURE_API_DECLARATION = {
    id: "fixture-api",
    pageData: {
        jsonScripts: ["__NEXT_DATA__"],
        titlePaths: ["__NEXT_DATA__.props.pageProps.detail.title"],
        coverPaths: ["__NEXT_DATA__.props.pageProps.detail.cover"],
        groupKeyPaths: ["__NEXT_DATA__.props.pageProps.detail.id"],
        durationPaths: ["__NEXT_DATA__.props.pageProps.detail.duration"],
        request: {
            url: "https://api.example.invalid/v2/media/{vid}?appKey={appKey}&extend=userInfo",
            params: {
                vid: "__NEXT_DATA__.props.pageProps.detail.video.vid",
                appKey: "__NEXT_DATA__.props.pageProps.detail.video.appKey"
            },
            headers: { accept: "application/json" },
            mediaHeaders: { referer: "{pageOrigin}/" },
            titlePaths: ["data.title"],
            coverPaths: ["data.cover"],
            groupKeyPaths: ["data.mid"],
            durationPaths: ["data.duration"],
            streams: [
                {
                    role: "video",
                    path: "data.resource.progressive[]",
                    urlPaths: ["url"],
                    idPath: "quality",
                    sizePath: "filesize",
                    qualityMap: { "720p": "720P", "360p": "360P" },
                    ext: "mp4"
                }
            ]
        }
    }
};

const PAGE_DATA_NEXT = {
    __NEXT_DATA__: {
        props: {
            pageProps: {
                detail: {
                    id: 13867644,
                    title: "页面标题",
                    cover: "https://cover.example.invalid/c.jpg",
                    duration: 331,
                    video: { vid: "O5vZQVaavqR4DEMW", appKey: "61a2f329348b3bf77" }
                }
            }
        }
    }
};

{
    const declaration = logic.pageDataDeclaration(FIXTURE_API_DECLARATION);
    assert.strictEqual(declaration.usable, true);
    assert.deepStrictEqual(declaration.jsonScripts, ["__NEXT_DATA__"], "jsonScripts 按声明保序");
    assert.strictEqual(declaration.request.usable, true);
    assert.deepStrictEqual(declaration.request.params, {
        vid: "__NEXT_DATA__.props.pageProps.detail.video.vid",
        appKey: "__NEXT_DATA__.props.pageProps.detail.video.appKey"
    });
    assert.deepStrictEqual(declaration.request.mediaHeaders, { referer: "{pageOrigin}/" });

    // 取数入口三选一：只有 jsonScripts + request 也算可用。
    assert.strictEqual(
        logic.pageDataDeclaration({ pageData: { jsonScripts: ["__NEXT_DATA__"], request: FIXTURE_API_DECLARATION.pageData.request } }).usable,
        true
    );
    // 没有取数入口 → 不可用；没有流目录也没有 request → 不可用。
    assert.strictEqual(
        logic.pageDataDeclaration({ pageData: { request: FIXTURE_API_DECLARATION.pageData.request } }).usable,
        false
    );
    assert.strictEqual(
        logic.pageDataDeclaration({ pageData: { jsonScripts: ["__NEXT_DATA__"], request: { ...FIXTURE_API_DECLARATION.pageData.request, streams: [] } } }).usable,
        false
    );

    // 请求地址必须是 http(s)：别把 `javascript:` / 相对地址当接口。
    for (const url of ["", "ftp://api.example.invalid/x", "/relative/path", "javascript:alert(1)"]) {
        const broken = logic.pageDataDeclaration({
            pageData: { jsonScripts: ["__NEXT_DATA__"], request: { ...FIXTURE_API_DECLARATION.pageData.request, url } }
        });
        assert.strictEqual(broken.request === null || broken.request.usable === false, true, `非法接口地址 ${url} 应被拒绝`);
        assert.strictEqual(broken.usable, false);
    }

    // URL 占位符必须有来源（内建页面变量或 params），否则这段声明没意义。
    const unknownPlaceholder = logic.pageDataDeclaration({
        pageData: {
            jsonScripts: ["__NEXT_DATA__"],
            request: { ...FIXTURE_API_DECLARATION.pageData.request, url: "https://api.example.invalid/{token}" }
        }
    });
    assert.strictEqual(unknownPlaceholder.request.usable, false, "无来源占位符 → request 不可用");
    assert.strictEqual(unknownPlaceholder.usable, false);

    // 参数名 / 参数路径非法（标量路径不允许 `[]`）→ 丢掉该参数；占位因此失去来源即不可用。
    const badParams = logic.pageDataDeclaration({
        pageData: {
            jsonScripts: ["__NEXT_DATA__"],
            request: {
                ...FIXTURE_API_DECLARATION.pageData.request,
                params: { vid: "__NEXT_DATA__.props.pageProps.detail.video.vid[]", "bad name": "a.b", appKey: "a.b" }
            }
        }
    });
    assert.strictEqual(badParams.request.params.vid, undefined, "路径带 [] 的参数被剔除");
    assert.strictEqual(badParams.request.params["bad name"], undefined, "非法参数名被剔除");
    assert.strictEqual(badParams.request.usable, false);

    // 请求头：名字归一化、禁换行、禁 forbidden；媒体头只放行下载器认得的白名单。
    const headerShaping = logic.pageDataDeclaration({
        pageData: {
            jsonScripts: ["__NEXT_DATA__"],
            request: {
                ...FIXTURE_API_DECLARATION.pageData.request,
                headers: { Accept: "application/json", "X-Bad Name": "a", host: "evil.invalid", "x-multiline": "a\r\nb" },
                mediaHeaders: { referer: "{pageOrigin}/", "user-agent": "ua", accept: "text/html" }
            }
        }
    });
    assert.deepStrictEqual(headerShaping.request.headers, { accept: "application/json" });
    assert.deepStrictEqual(headerShaping.request.mediaHeaders, { referer: "{pageOrigin}/", "user-agent": "ua" });

    // 声明里没有 request 时，`pageDataApiRequest` 静默返回 null（A-122）。
    assert.strictEqual(logic.pageDataApiRequest(FIXTURE_DECLARATION, PAGE_DATA_NEXT, {}), null);
    assert.strictEqual(logic.pageDataApiRequest(null, PAGE_DATA_NEXT, {}), null);
}

{
    // 接口地址渲染：页面数据 → 模板占位（URL 参数按需编码）+ 请求头。
    const request = logic.pageDataApiRequest(FIXTURE_API_DECLARATION, PAGE_DATA_NEXT, {
        pageUrl: "https://www.example.invalid/a13867644"
    });
    assert.deepStrictEqual(request, {
        url: "https://api.example.invalid/v2/media/O5vZQVaavqR4DEMW?appKey=61a2f329348b3bf77&extend=userInfo",
        headers: { accept: "application/json" }
    });

    // 参数里的特殊字符要 URL 编码（页面数据不能直接拼进查询串）。
    const encoded = logic.pageDataApiRequest(FIXTURE_API_DECLARATION, {
        __NEXT_DATA__: {
            props: {
                pageProps: {
                    detail: {
                        id: 1,
                        video: { vid: "a b#c", appKey: "k&v" }
                    }
                }
            }
        }
    }, { pageUrl: "https://www.example.invalid/a1" });
    assert.strictEqual(encoded.url, "https://api.example.invalid/v2/media/a%20b%23c?appKey=k%26v&extend=userInfo");

    // 内建页面变量可用于请求头模板（跨域媒体下载的 Referer 指回站点主页）。
    // `mediaHeaders` 只放行下载器认得的头（其余在声明整形阶段就丢了）。
    const builtinRequest = logic.pageDataDeclaration(FIXTURE_API_DECLARATION).request;
    assert.deepStrictEqual(
        logic.pageDataApiMediaHeaders(builtinRequest, "https://www.example.invalid/a1"),
        { referer: "https://www.example.invalid/" }
    );
    assert.deepStrictEqual(
        logic.pageDataApiMediaHeaders(undefined, "https://www.example.invalid/a1"),
        {},
        "没声明就没有媒体头"
    );

    // 页面数据缺参数 → 整条请求放弃（不猜一个接口地址出来）。
    assert.strictEqual(logic.pageDataApiRequest(FIXTURE_API_DECLARATION, { __NEXT_DATA__: { props: { pageProps: { detail: { video: { appKey: "k" } } } } } }, {
        pageUrl: "https://www.example.invalid/a1"
    }), null);
    // 页面地址不是 http(s)（扩展内部页 / about:blank）→ 放弃。
    assert.strictEqual(logic.pageDataApiRequest(FIXTURE_API_DECLARATION, PAGE_DATA_NEXT, { pageUrl: "about:blank" }), null);
    assert.strictEqual(logic.pageDataApiRequest(FIXTURE_API_DECLARATION, PAGE_DATA_NEXT, {}), null);
}

// ------------------------------- B3 API 响应 → 候选（按画质去重，不按签名）

const MOD_API_FIXTURE = {
    status: 0,
    message: "OK",
    data: {
        mid: "O5vZQVaavqR4DEMW",
        title: "接口标题",
        cover: "https://cover.example.invalid/api.jpg",
        duration: 331,
        resource: {
            progressive: [
                { quality: "4k", filesize: 103639553, url: "" },
                { quality: "1080p", filesize: 43928309, url: "" },
                { quality: "720p", filesize: 23305581, url: "https://us-xpc5-l2.xpccdn.com/asset/720.m4s?e=1&s=aaa" },
                { quality: "360p", filesize: 6917696, url: "https://us-xpc5-l2.xpccdn.com/asset/360.mp4?e=1&s=bbb" }
            ]
        }
    }
};

{
    const candidates = logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, MOD_API_FIXTURE, {
        pageUrl: "https://www.example.invalid/a13867644"
    });
    assert.strictEqual(candidates.length, 2, "只取 url 非空的档位（匿名拿不到 1080p/4K）");
    const [first, second] = candidates;
    assert.deepStrictEqual(
        [first.role, first.url, first.label, first.extraExt, first.streamId, first.groupKey, first.title, first.thumbnailUrl],
        [
            "video",
            "https://us-xpc5-l2.xpccdn.com/asset/720.m4s?e=1&s=aaa",
            "720P",
            "mp4",
            "O5vZQVaavqR4DEMW:video:720p",
            "O5vZQVaavqR4DEMW",
            "接口标题",
            "https://cover.example.invalid/api.jpg"
        ]
    );
    assert.strictEqual(first.size, 23305581, "文件大小来自声明 sizePath");
    assert.strictEqual(first.duration, 331, "时长来自响应 durationPaths");
    assert.strictEqual(first.qualitySource, "page_api");
    assert.deepStrictEqual(first.requestHeaders, { referer: "https://www.example.invalid/" }, "媒体头用声明渲染（主页 Referer）");
    assert.strictEqual(first.dedupeKey, "page_api:O5vZQVaavqR4DEMW:video:720p");
    assert.strictEqual(second.label, "360P");
    assert.strictEqual(second.streamId, "O5vZQVaavqR4DEMW:video:360p");
    assert.strictEqual(second.size, 6917696);

    // 签名地址每次调用都会变，但 streamId / dedupeKey 必须稳定 —— 这是"按画质去重"的前提。
    const resigned = JSON.parse(JSON.stringify(MOD_API_FIXTURE));
    resigned.data.resource.progressive[2].url = "https://us-xpc5-l2.xpccdn.com/asset/720.m4s?e=2&s=ccc";
    resigned.data.resource.progressive[3].url = "https://us-xpc5-l2.xpccdn.com/asset/360.mp4?e=2&s=ddd";
    const resignedCandidates = logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, resigned, {
        pageUrl: "https://www.example.invalid/a13867644"
    });
    assert.deepStrictEqual(
        resignedCandidates.map(item => [item.streamId, item.dedupeKey]),
        candidates.map(item => [item.streamId, item.dedupeKey]),
        "换签名后同档位的 streamId/dedupeKey 不变"
    );
    assert.notStrictEqual(resignedCandidates[0].url, candidates[0].url, "地址确实换了（所以不能按地址去重）");

    // 同一画质出现多次 → 只保留第一条。
    const duplicated = JSON.parse(JSON.stringify(MOD_API_FIXTURE));
    duplicated.data.resource.progressive.push({ quality: "720p", filesize: 1, url: "https://us-xpc5-l2.xpccdn.com/asset/720-alt.mp4" });
    assert.strictEqual(
        logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, duplicated, {}).filter(item => item.label === "720P").length,
        1
    );

    // 上下文回落：响应没有标题/封面/分组键时用页面侧信息。
    const fallback = logic.pageDataApiCandidates({
        pageData: {
            ...FIXTURE_API_DECLARATION.pageData,
            request: { ...FIXTURE_API_DECLARATION.pageData.request, titlePaths: [], coverPaths: [], groupKeyPaths: [], durationPaths: [] }
        }
    }, { data: { resource: MOD_API_FIXTURE.data.resource } }, {
        pageUrl: "https://www.example.invalid/a1",
        title: "页面标题",
        cover: "https://cover.example.invalid/page.jpg",
        groupKey: "ctx-key",
        duration: 99
    });
    assert.strictEqual(fallback.length, 2);
    assert.strictEqual(fallback[0].title, "页面标题");
    assert.strictEqual(fallback[0].thumbnailUrl, "https://cover.example.invalid/page.jpg");
    assert.strictEqual(fallback[0].groupKey, "ctx-key");
    assert.strictEqual(fallback[0].streamId.startsWith("ctx-key:video:"), true);
    assert.strictEqual(fallback[0].duration, 99);

    // 上限 40 条。
    const many = {
        data: {
            mid: "g",
            resource: {
                progressive: Array.from({ length: 45 }, (_, index) => ({
                    quality: `q${index}`, filesize: 1, url: `https://cdn.example.invalid/${index}.mp4`
                }))
            }
        }
    };
    assert.strictEqual(logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, many, {}).length, 40);

    // A-122：声明不可用 / 响应不是对象 → 空数组，且不抛异常。
    assert.deepStrictEqual(logic.pageDataApiCandidates(FIXTURE_DECLARATION, MOD_API_FIXTURE, {}), []);
    assert.deepStrictEqual(logic.pageDataApiCandidates(null, MOD_API_FIXTURE, {}), []);
    assert.deepStrictEqual(logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, null, {}), []);
    assert.deepStrictEqual(logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, "not-an-object", {}), []);
    assert.deepStrictEqual(logic.pageDataApiCandidates(FIXTURE_API_DECLARATION, {}, {}), []);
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

    // 抖音的 pageData 只声明了页面 hook 通道（`hooks`，见 test_page_hook.js）：
    // 内联数据通道（globals / scriptMarkers / jsonScripts）没有来源，仍按 A-122 降级。
    const douyinPageData = logic.pageDataDeclaration(douyin);
    assert.ok(douyinPageData, "抖音必须有 pageData 声明（页面 hook 通道）");
    assert.strictEqual(douyinPageData.usable, false, "只有 hooks 时内联数据通道不可用");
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
        // `surface: "capture"` 的适配器整个不进生成物（[14 §5.7] 契约 A-123），
        // 因此它没有"源文件 ↔ 生成物"的可比对象：本组跳过它们。视频号那侧由
        // tests/js/test_adapter_wechat_channels.js 反向断言"不在生成物里"。
        if (source.surface === "capture") continue;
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
    for (const required of ["pageDataDeclaration", "pageDataStreamCandidates", "addMedia", "qualitySource: \"page_data\"", "postDeclaredPageApi", "requestPageDataCollect"]) {
        assert.strictEqual(report.includes(required), true, `上报函数应保留 ${required}`);
    }
    assert.strictEqual(report.includes("!declaration.usable"), true, "声明不可用时直接返回（A-122）");
    // 取数请求本身走闸门（同一时刻只允许一个在飞 + 自适应退避）：消息名与字段不变，
    // 只是发送点从上报函数挪进了闸门。
    const gate = bodyOf(content, "function flushPageDataCollect(");
    for (const required of ["collectPageData", "globals", "scriptMarkers", "jsonScripts"]) {
        assert.strictEqual(gate.includes(required), true, `取数闸门应保留 ${required}`);
    }

    // ------------------------------------------------- 二次请求（`pageData.request`）
    // 采集侧：`jsonScripts` 只按 id 取脚本元素文本（Next.js 的 __NEXT_DATA__）。
    assert.strictEqual(body.includes("jsonScripts"), true, "只读采集应支持 jsonScripts");
    assert.strictEqual(body.includes("getElementById"), true, "jsonScripts 按 id 取脚本元素");
    assert.strictEqual(body.includes("SCRIPT"), true, "jsonScripts 只认 script 元素");
    assert.strictEqual(collector.includes("jsonScripts"), true, "采集入口应转交 jsonScripts");

    // 发请求的是 background（扩展上下文，不受页面 CORS 限制）：只读 GET、有超时、
    // 不带 cookie、响应和头都有上限，失败一律 {ok:false} 静默降级。
    const apiCollector = bodyOf(background, "function collectDeclaredPageApi(");
    for (const required of ["fetch(", "AbortController", "PAGE_API_TIMEOUT_MS", "credentials: \"omit\"", "PAGE_API_BYTE_LIMIT", "invalid_json", "PAGE_API_FORBIDDEN_HEADERS"]) {
        assert.strictEqual(apiCollector.includes(required), true, `二次请求应保留 ${required}`);
    }
    assert.strictEqual(apiCollector.includes("eval("), false);
    assert.strictEqual(apiCollector.includes("POST"), false, "页面 API 通道只发只读 GET");
    assert.strictEqual(/if \(Message\.Message == "collectPageApiData"\)/.test(background), true, "message 路由应有 collectPageApiData");
    assert.strictEqual(/const PAGE_DATA_JSON_SCRIPT_LIMIT = 8;/.test(background), true);
    assert.strictEqual(/const PAGE_API_BYTE_LIMIT = 1 << 20;/.test(background), true);
    assert.strictEqual(/const PAGE_API_TIMEOUT_MS = 8000;/.test(background), true);

    // 内容脚本：请求由声明渲染（`pageDataApiRequest`），响应由声明解析
    // （`pageDataApiCandidates`）；按稳定 dedupeKey 去重，且**不能**给这类候选
    // 打 `resolver: "page"`（UI 的页面解析占位过滤会把它隐藏）。
    const apiReport = bodyOf(content, "function postDeclaredPageApi(");
    for (const required of ["collectPageApiData", "pageDataApiRequest", "pageDataApiCandidates", "qualitySource: \"page_api\"", "dedupeKey", "_pageApiAttemptCap", "estimatedSize"]) {
        assert.strictEqual(apiReport.includes(required), true, `二次请求上报函数应保留 ${required}`);
    }
    assert.strictEqual(apiReport.includes("resolver:"), false, "page_api 候选不得带 resolver（会被 UI 当占位隐藏）");
    assert.strictEqual(apiReport.includes("!declaration.request.usable"), true, "没有 request 声明时直接返回（A-122）");
}

// ------------------------- H itemsPath / dashPath（2026-12-04 增补，[14 §5.5]）
//
// `itemsPath`：一次响应里装多条媒体（流式 feed）时先拆元素数组，再对每个元素
// 相对解析标题/封面/组键/时长与 `streams[].path`；每个元素产出自己的 groupKey。
// `dashPath`：页面数据里只有一段 DASH MPD **字符串**时，按 role 拆出视频/音频
// Representation；与 `path` 同时声明时 dash 优先、失败/零候选回退 path。

// 刻意写成各种"不规范"的 XML：属性乱序、单引号、自闭合、Representation 内多个
// BaseURL、相对地址、`&amp;` 实体、只有 AdaptationSet 有 contentType。
const DASH_MANIFEST_FIXTURE = [
    "<?xml version=\"1.0\" encoding=\"UTF-8\"?>",
    "<MPD><Period>",
    "<AdaptationSet contentType=\"video\">",
    "<Representation height=\"720\" FBQualityLabel=\"720p\" mimeType=\"video/mp4\" width=\"720\" bandwidth=\"111\">",
    "<BaseURL>https://cdn.example.invalid/v/720.mp4?q=1&amp;x=2</BaseURL>",
    "</Representation>",
    "<Representation mimeType='video/mp4' width='1080' height='1080'><BaseURL>/root/1080.mp4</BaseURL></Representation>",
    "<Representation mimeType=\"video/mp4\">",
    "<BaseURL>https://cdn.example.invalid/v/first.mp4</BaseURL>",
    "<BaseURL>https://cdn.example.invalid/v/second.mp4</BaseURL>",
    "</Representation>",
    "<Representation mimeType=\"video/mp4\" />",
    "</AdaptationSet>",
    "<AdaptationSet contentType=\"audio\">",
    "<Representation><BaseURL>https://cdn.example.invalid/a/audio.mp4</BaseURL></Representation>",
    "</AdaptationSet>",
    "</Period></MPD>"
].join("");

{
    // H1. 没有 itemsPath 的旧声明：整段响应共用一个 groupKey，行为不变。
    const legacyPageData = {
        globals: ["__X__"],
        groupKeyPaths: ["gid"],
        titlePaths: ["title"],
        streams: [{ role: "video", path: "videos[]", urlPaths: ["url"], idPath: "id", qualityMap: { 1: "1080P" } }]
    };
    const legacy = logic.pageDataDeclaration({ pageData: legacyPageData });
    assert.strictEqual(legacy.itemsPath, "", "未声明 itemsPath 时应为空串（旧行为）");
    const legacyPayload = {
        gid: "G1",
        title: "标题",
        videos: [{ id: 1, url: "https://cdn.example.invalid/a.mp4" }, { id: 2, url: "https://cdn.example.invalid/b.mp4" }]
    };
    const legacyCandidates = logic.pageDataStreamCandidates(legacy, legacyPayload, { pageUrl: "https://page.example.invalid/" });
    assert.strictEqual(legacyCandidates.length, 2);
    assert.ok(legacyCandidates.every(item => item.groupKey === "G1"), "旧行为：整段响应共用一个 groupKey");
    assert.deepStrictEqual(legacyCandidates.map(item => item.streamId), ["G1:video:1", "G1:video:2"]);
    assert.deepStrictEqual(legacyCandidates.map(item => item.label), ["1080P", ""], "idPath + qualityMap 照旧");
    assert.ok(legacyCandidates.every(item => item.title === "标题"));
    // 同一个 payload 上声明 itemsPath 但没有对应数组 → 零候选（不是回退成根对象）。
    assert.deepStrictEqual(
        logic.pageDataStreamCandidates(
            logic.pageDataDeclaration({ pageData: { ...legacyPageData, itemsPath: "data.items[]" } }),
            legacyPayload,
            { pageUrl: "https://page.example.invalid/" }
        ),
        []
    );

    // H2. itemsPath：每个元素相对解析，产出自己的 groupKey。
    const declaration = logic.pageDataDeclaration({
        pageData: {
            globals: ["__X__"],
            itemsPath: "data.items[]",
            groupKeyPaths: ["id"],
            titlePaths: ["title"],
            durationPaths: ["duration"],
            streams: [{ role: "video", path: "versions[]", urlPaths: ["url"] }]
        }
    });
    assert.strictEqual(declaration.itemsPath, "data.items[]");
    const payload = {
        data: {
            items: [
                { id: "A", title: "甲", duration: 10.4, versions: [{ url: "https://cdn.example.invalid/a1.mp4" }] },
                {
                    id: "B",
                    title: "乙",
                    duration: 20,
                    versions: [
                        { url: "https://cdn.example.invalid/b1.mp4" },
                        { url: "https://cdn.example.invalid/b2.mp4" }
                    ]
                }
            ]
        }
    };
    const candidates = logic.pageDataStreamCandidates(declaration, payload, { pageUrl: "https://page.example.invalid/" });
    assert.strictEqual(candidates.length, 3);
    assert.deepStrictEqual(candidates.map(item => item.groupKey), ["A", "B", "B"], "groupKey 必须来自各自元素");
    assert.deepStrictEqual(candidates.map(item => item.title), ["甲", "乙", "乙"]);
    assert.deepStrictEqual(candidates.map(item => item.duration), [10, 20, 20], "时长按元素取整");
    assert.deepStrictEqual(candidates.map(item => item.streamId), ["A:video:1", "B:video:1", "B:video:2"]);
    // 同一元素在数组里重复出现（镜像响应）→ 按 streamId 幂等去重。
    const duplicated = JSON.parse(JSON.stringify(payload));
    duplicated.data.items.push(JSON.parse(JSON.stringify(payload.data.items[0])));
    const deduped = logic.pageDataStreamCandidates(declaration, duplicated, { pageUrl: "https://page.example.invalid/" });
    assert.strictEqual(deduped.length, 3, "声明 itemsPath 时按 streamId 去重，重复元素不重复入列");

    // H3. dashPath：视频/音频按 role 分派；label 来自 FBQualityLabel / 高度；
    //     相对 BaseURL 按页面地址解析；`&amp;` 反转义；多个 BaseURL 只取第一个。
    const dashDeclaration = logic.pageDataDeclaration({
        pageData: {
            globals: ["__X__"],
            titlePaths: ["title"],
            groupKeyPaths: ["gid"],
            streams: [
                { role: "video", dashPath: "manifest", path: "versions[]", urlPaths: ["url"] },
                { role: "audio", dashPath: "manifest" }
            ]
        }
    });
    const dashPayload = {
        gid: "G",
        title: "DASH",
        manifest: DASH_MANIFEST_FIXTURE,
        versions: [{ url: "https://cdn.example.invalid/fallback.mp4" }]
    };
    const dashCandidates = logic.pageDataStreamCandidates(dashDeclaration, dashPayload, {
        pageUrl: "https://page.example.invalid/watch/1"
    });
    const videos = dashCandidates.filter(item => item.role === "video");
    const audios = dashCandidates.filter(item => item.role === "audio");
    assert.strictEqual(videos.length, 3, "只收 video/* 的 Representation（自闭合无 BaseURL 的跳过）");
    assert.deepStrictEqual(videos.map(item => item.label), ["720p", "1080p", ""]);
    assert.deepStrictEqual(videos.map(item => item.url), [
        "https://cdn.example.invalid/v/720.mp4?q=1&x=2",
        "https://page.example.invalid/root/1080.mp4",
        "https://cdn.example.invalid/v/first.mp4"
    ]);
    assert.ok(dashCandidates.every(item => item.groupKey === "G"));
    assert.ok(!dashCandidates.some(item => item.url.includes("fallback")), "dashPath 有候选时不使用 path 兜底");
    assert.strictEqual(audios.length, 1, "audio/* 的 Representation 只进 audio 流（contentType 分派）");
    assert.strictEqual(audios[0].label, "音频", "音频没有 FBQualityLabel/height → 兜底「音频」");
    assert.strictEqual(audios[0].url, "https://cdn.example.invalid/a/audio.mp4");
    assert.deepStrictEqual(streamIdsOf(videos, audios), [
        "G:video:720p", "G:video:1080p", "G:video:3", "G:audio:1"
    ], "Representation 身份与签名地址无关（label > 高度 > 序号）");

    // H4. dashPath 取不到 / 解析不出 / 零候选 → 回退 path。
    for (const [name, broken] of [
        ["清单缺失", undefined],
        ["不是 MPD 字符串", "plain text"],
        ["不是字符串", { xml: DASH_MANIFEST_FIXTURE }],
        ["清单里没有 video Representation", "<MPD><Period><AdaptationSet contentType=\"audio\"><Representation><BaseURL>https://cdn.example.invalid/a.mp4</BaseURL></Representation></AdaptationSet></Period></MPD>"]
    ]) {
        const fallbackCandidates = logic.pageDataStreamCandidates(dashDeclaration, {
            ...dashPayload,
            manifest: broken
        }, { pageUrl: "https://page.example.invalid/watch/1" });
        const fallbackVideos = fallbackCandidates.filter(item => item.role === "video");
        assert.deepStrictEqual(fallbackVideos.map(item => item.url), ["https://cdn.example.invalid/fallback.mp4"],
            `${name} 时应回退到 path 的地址`);
        if (name !== "清单里没有 video Representation") {
            assert.strictEqual(fallbackCandidates.filter(item => item.role === "audio").length, 0,
                `${name} 时音频流没有 path 兜底，应零候选`);
        }
    }

    // H5. hooks 也支持 itemsPath（响应是 feed 容器时逐元素成组）。
    const hookDeclaration = {
        pageData: {
            hooks: [{
                urlPattern: "api/graphql",
                itemsPath: "data.items[]",
                groupKeyPaths: ["pk"],
                titlePaths: ["caption"],
                streams: [{ role: "video", dashPath: "manifest", path: "versions[]", urlPaths: ["url"] }]
            }]
        }
    };
    const hookCandidates = logic.pageDataHookCandidates(hookDeclaration, {
        data: {
            items: [
                { pk: 1, caption: "一", manifest: DASH_MANIFEST_FIXTURE },
                { pk: 2, caption: "二", versions: [{ url: "https://cdn.example.invalid/fallback2.mp4" }] }
            ]
        }
    }, { url: "https://www.instagram.invalid/api/graphql", pageUrl: "https://www.instagram.invalid/" });
    assert.strictEqual(hookCandidates.length, 4, "第 1 个元素 3 档视频，第 2 个元素回退 1 条");
    assert.deepStrictEqual(hookCandidates.map(item => item.groupKey), ["1", "1", "1", "2"]);
    assert.deepStrictEqual(hookCandidates.map(item => item.title), ["一", "一", "一", "二"]);
    assert.strictEqual(hookCandidates[3].url, "https://cdn.example.invalid/fallback2.mp4", "元素级 path 兜底");

    // hooks 的旧行为（无 itemsPath）不变：整段响应共用一个 groupKey。
    const legacyHook = {
        pageData: {
            hooks: [{
                urlPattern: "detail",
                groupKeyPaths: ["gid"],
                streams: [{ role: "video", path: "videos[]", urlPaths: ["url"] }]
            }]
        }
    };
    const legacyHookCandidates = logic.pageDataHookCandidates(legacyHook, {
        gid: "H1",
        videos: [
            { url: "https://cdn.example.invalid/x.mp4" },
            { url: "https://cdn.example.invalid/y.mp4" }
        ]
    }, { url: "https://example.invalid/detail", pageUrl: "https://example.invalid/" });
    assert.strictEqual(legacyHookCandidates.length, 2);
    assert.ok(legacyHookCandidates.every(item => item.groupKey === "H1"));
    assert.deepStrictEqual(legacyHookCandidates.map(item => item.streamId), ["H1:video:1", "H1:video:2"]);
}

/** H3 用：按"视频在前、音频在后"的顺序取 streamId。 */
function streamIdsOf(videos, audios) {
    return videos.map(item => item.streamId).concat(audios.map(item => item.streamId));
}

console.log("Adapter pageData/metadata engine OK");
