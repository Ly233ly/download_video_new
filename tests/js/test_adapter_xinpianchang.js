"use strict";

// 新片场适配器（L1）离线测试 —— [14 §8] 的 A-112 落点。
//
// 依据（2026-10-17 调试采集 + 2026-11 现场复测，证据在会话临时目录）：
// 视频页 `https://www.xinpianchang.com/a13825133` 的 `<video src>` 是**真实 MP4 直链**
// （`us-xpc5-l2.xpccdn.com/.../*.mp4?e=…`，响应头 `application/octet-stream`）。
//
// 但新版页面（Next.js）的视频由播放器在客户端渲染，网络层没有独立 mp4 请求可抓；
// 真身在服务端渲染数据 `<script id="__NEXT_DATA__">` 里：`props.pageProps.detail.video`
// 给出 `{vid, appKey}`，据此再请求一次 mod-api 才拿到签名直链（匿名只有 720p/360p
// 有 url，1080p/4K 需登录）。所以本适配器除了 `identity` + `capture`，还声明
// `pageData`（`jsonScripts` 取 `__NEXT_DATA__` + `request` 二次请求 mod-api）；
// 没有 `title`/`metadata`（标题走通用启发式或接口响应）、没有 `resolve`（P4 页面解析
// 在该站不可行）、没有 `unboundStreamRoles`（直链是单文件完整 MP4，拆轨会丢音轨）。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapterDir = path.join(repoRoot, "adapters", "xinpianchang");
const source = JSON.parse(fs.readFileSync(path.join(adapterDir, "adapter.json"), "utf8"));
const generated = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"));
const declared = generated.adapters.find((item) => item.id === "xinpianchang");
const generic = generated.adapters.find((item) => item.id === "generic");

const ID = "13825133";
const PAGE = `https://www.xinpianchang.com/a${ID}`;

{
    // —— 声明层：L1、生成物与唯一事实源一致（A-101/A-104/A-105/A-114）——
    assert.ok(declared, "生成物里必须有 xinpianchang");
    assert.strictEqual(source.id, path.basename(adapterDir), "id 必须等于目录名（A-114）");
    assert.strictEqual(source.codeReason, undefined, "L1 适配器不得有 codeReason");
    assert.strictEqual(fs.existsSync(path.join(adapterDir, "extension.js")), false,
        "L1 适配器不得有 extension.js（A-101：能用 L1 表达就禁止写 L2）");
    for (const field of ["id", "name", "version", "updatedFor", "match", "identity", "capture"]) {
        assert.deepStrictEqual(declared[field], source[field], `生成物的 ${field} 应与 adapter.json 一致`);
    }
    assert.strictEqual(declared.resolve, undefined, "扩展侧不需要 resolve（[14 §4] 的字段分配）");
    assert.strictEqual(declared.errors, undefined, "扩展侧不需要 errors（[14 §4] 的字段分配）");

    // 页面数据声明：只写"读哪个数据块 + 请求哪个接口 + 响应哪个数组"，不含站点判断逻辑。
    assert.deepStrictEqual(declared.pageData, source.pageData, "生成物必须透传 pageData");
    assert.deepStrictEqual(source.pageData.jsonScripts, ["__NEXT_DATA__"],
        "Next.js 的服务端数据块按脚本 id 读取");
    assert.strictEqual(source.pageData.request.url.startsWith("https://mod-api.xinpianchang.com/"), true,
        "二次请求的接口地址只出现在声明里（A-105：代码不写站点名）");
    assert.deepStrictEqual(Object.keys(source.pageData.request.params).sort(), ["appKey", "vid"],
        "接口参数来自页面数据里的 vid/appKey");
    assert.strictEqual(source.pageData.request.streams.length, 1, "mod-api 的 progressive[] 是唯一流目录");
    assert.deepStrictEqual(source.pageData.request.streams[0].urlPaths, ["url"]);
    assert.strictEqual(source.pageData.request.mediaHeaders.referer, "{pageOrigin}/",
        "跨域 CDN 的直链要带站点主页 Referer（实测成功率最高）");

    // 生成器把缺省段写成 `null`（与 `adapter.json` 里"没有这个键"等价），两者都接受。
    assert.ok(declared.title == null, "不声明 title，标题走通用启发式");
    assert.ok(declared.metadata == null, "不声明 metadata");
    console.log("A 声明层 OK");
}

{
    // —— 匹配范围：主域与全部子域（含 edu 编辑器子域），其它落回 generic（[14 §5.3]）——
    for (const host of ["xinpianchang.com", "www.xinpianchang.com", "edu.xinpianchang.com",
        "WWW.XINPIANCHANG.COM", "www.xinpianchang.com:443", "www.xinpianchang.com."]) {
        assert.strictEqual(logic.matchAdapter(generated.adapters, host)?.id, "xinpianchang", `${host} 应命中新片场`);
    }
    for (const host of ["notxinpianchang.com", "xinpianchang.com.evil.test", "example.com"]) {
        assert.strictEqual(logic.matchAdapter(generated.adapters, host)?.id, "generic", `${host} 应落回 generic`);
    }
    console.log("B 匹配 OK");
}

{
    // —— 身份：`/a<数字>` 收敛；首页、短数字、非 a 前缀一律不取（[14 §5.4]）——
    // 用例来自夹具（A-112：适配器必须有 fixtures/ 且测试离线消费它）。
    const fixtures = JSON.parse(fs.readFileSync(path.join(adapterDir, "fixtures", "identity.json"), "utf8"));
    assert.ok(Array.isArray(fixtures.cases) && fixtures.cases.length, "identity 夹具有用例");
    for (const item of fixtures.cases) {
        assert.strictEqual(logic.videoIdFromAdapterSignals(declared, { pageUrl: item.pageUrl, signals: item.signals }), item.id,
            `${item.why}：${item.pageUrl} + ${JSON.stringify(item.signals)} 应得到 ${item.id || "（空）"}`);
    }
    assert.strictEqual(logic.adapterRequiresId(declared), true, "取不到 ID 就必须丢弃候选（requireId）");
    assert.strictEqual(logic.adapterRequiresId(generic), false, "通用路径没有这条约束");
    console.log("C 身份 OK");
}

{
    // —— 规范化：任意入口形态收敛到 www 的规范内容页地址 ——
    assert.strictEqual(logic.canonicalPageUrlFromAdapter(declared, ID, `https://edu.xinpianchang.com/a${ID}`),
        PAGE);
    assert.strictEqual(logic.canonicalPageUrlFromAdapter(declared, "", "https://www.xinpianchang.com/recommend"),
        "https://www.xinpianchang.com/recommend", "没有 ID 时原样退回");
    assert.strictEqual(logic.canonicalPageUrlFromAdapter(declared, ID, PAGE), PAGE, "规范地址是不动点");
    console.log("D 规范化 OK");
}

{
    // —— 抓取栏：直连流必须放行，且不要求 blob 源（[14 §5.2]）——
    assert.strictEqual(source.capture.allowDirectStream, true, "播放器给的是 http 直链");
    assert.strictEqual(source.capture.requireBlobSource, false, "不要求 blob 源");
    assert.strictEqual(source.capture.allowUnboundStream, true, "网络层裸流要进候选");
    assert.strictEqual(source.capture.unboundStreamRoles, undefined,
        "单文件完整 MP4 不得声明裸流分轨（会让 UI 走分轨合并丢音轨）");
    assert.strictEqual(source.capture.primarySelection, "current-player", "页面只有一个主播放器");
    assert.deepStrictEqual(source.capture.containers, ["video"]);

    const direct = { hasDirectSource: true, hasBlobSource: false };
    assert.strictEqual(logic.adapterAllowsCapture(declared, direct), true, "直链必须允许抓取");
    assert.strictEqual(logic.adapterAllowsCapture(declared, { hasDirectSource: false, hasBlobSource: false }), false,
        "没有任何源的容器不得上报");
    assert.strictEqual(logic.adapterAllowsCapture(declared, { hasDirectSource: false, hasBlobSource: true }), true,
        "blob 源同样允许（MSE 播放器不会误伤）");
    assert.strictEqual(logic.adapterAllowsCapture(generic, direct), false,
        "通用路径仍只认 blob 源（本适配器不改变它）");
    console.log("E 抓取栏 OK");
}

{
    // —— 裸流分轨：未声明即不分轨（全走 MIME 推断，单文件场景落为普通文件）——
    assert.strictEqual(logic.unboundStreamRoleOf(declared, "https://cdn.example/video.mp4"), "");
    assert.strictEqual(logic.unboundStreamRoleOf(declared, "https://cdn.example/audio.mp3"), "");
    console.log("F 裸流 OK");
}

// ------------------- G 页面数据 → mod-api 二次请求（真实字段夹具，离线）
// 夹具取自 2026-11 现场探针（`__NEXT_DATA__` 与 mod-api 响应的字段结构逐字保留，
// 只裁掉与声明无关的键；地址/签名是样本，测试不联网）。

const NEXT_DATA = {
    __NEXT_DATA__: {
        props: {
            pageProps: {
                detail: {
                    id: 13867644,
                    title: "贝壳 | 「这帮人 真能帮」Dir",
                    cover: "https://oss-xpc0.xpccdn.com/uploadfile/article/2026/11/7/044ed917814d9499117e2d4903c6e0fe",
                    duration: 331,
                    filesize: 2109591347,
                    resolution_type: "4K",
                    video: {
                        isNewModServer: true,
                        appKey: "61a2f329348b3bf77",
                        type: 1,
                        vid: "O5vZQVaavqR4DEMW",
                        status: 3
                    }
                }
            }
        }
    }
};

const MOD_API = {
    status: 0,
    message: "OK",
    data: {
        mid: "O5vZQVaavqR4DEMW",
        title: "贝壳 | 「这帮人 真能帮」Dir",
        cover: "https://oss-xpc0.xpccdn.com/uploadfile/article/2026/11/7/044ed917814d9499117e2d4903c6e0fe",
        duration: 331,
        resource: {
            progressive: [
                { quality: "4k", filesize: 103639553, url: "", width: 3840, height: 2160 },
                { quality: "1080p", filesize: 43928309, url: "", width: 1920, height: 1080 },
                {
                    quality: "720p", filesize: 23305581, width: 1280, height: 720,
                    url: "https://us-xpc5-l2.xpccdn.com/2e/2e0b9c1e/720.mp4?e=1794298176&j=%7B%22p%22%3A%22x%22%7D&s=abc123&sv=3"
                },
                {
                    quality: "360p", filesize: 6917696, width: 640, height: 360,
                    url: "https://us-xpc5-l2.xpccdn.com/2e/2e0b9c1e/360.mp4?e=1794298176&j=%7B%22p%22%3A%22x%22%7D&s=def456&sv=3"
                }
            ]
        }
    }
};

{
    const declaration = logic.pageDataDeclaration(declared);
    assert.ok(declaration && declaration.usable === true, "声明可被引擎整形并启用");
    assert.ok(declaration.request && declaration.request.usable === true, "request 段可用（占位都有来源）");

    // 声明里的页面路径必须与真实 `__NEXT_DATA__` 结构对得上（改错一个键就静默零候选）。
    for (const [label, expression, expected] of [
        ["vid", source.pageData.request.params.vid, "O5vZQVaavqR4DEMW"],
        ["appKey", source.pageData.request.params.appKey, "61a2f329348b3bf77"],
        ["groupKey", source.pageData.groupKeyPaths[0], "13867644"],
        ["title", source.pageData.titlePaths[0], "贝壳 | 「这帮人 真能帮」Dir"],
        ["duration", source.pageData.durationPaths[0], "331"]
    ]) {
        assert.strictEqual(logic.pagePathFirst(NEXT_DATA, expression), expected, `声明的 ${label} 路径应命中页面数据`);
    }
    // 封面路径同样要能取到（值会被要求是 http(s)，交由候选层再做一次声明 URL 归一）。
    assert.strictEqual(
        logic.declaredMediaUrl(logic.pagePathFirst(NEXT_DATA, source.pageData.coverPaths[0]), PAGE),
        NEXT_DATA.__NEXT_DATA__.props.pageProps.detail.cover
    );

    // 二次请求：页面数据 → 接口地址（参数只来自页面数据）。
    const request = logic.pageDataApiRequest(declaration, NEXT_DATA, { pageUrl: `https://www.xinpianchang.com/a13867644` });
    assert.ok(request, "参数齐全时应渲染出一次请求");
    assert.strictEqual(
        request.url,
        "https://mod-api.xinpianchang.com/mod/api/v2/media/O5vZQVaavqR4DEMW?appKey=61a2f329348b3bf77&extend=userInfo,userStatus"
    );
    assert.deepStrictEqual(request.headers, { accept: "application/json" });

    // 非视频页 / 老页面没有 `detail.video`：静默放弃，不猜参数（A-122）。
    assert.strictEqual(logic.pageDataApiRequest(declaration, { __NEXT_DATA__: { props: { pageProps: { detail: { id: 1 } } } } }, {
        pageUrl: PAGE
    }), null);
    assert.strictEqual(logic.pageDataApiRequest(declaration, {}, { pageUrl: PAGE }), null);

    // 响应 → 候选：只取有 url 的档位（匿名 720p/360p），大小/时长/画质标签/媒体头齐备。
    const candidates = logic.pageDataApiCandidates(declaration, MOD_API, { pageUrl: PAGE });
    assert.strictEqual(candidates.length, 2, "url 为空的 1080p/4K 不产生候选");
    const [hd, sd] = candidates;
    assert.deepStrictEqual(
        [hd.role, hd.label, hd.extraExt, hd.streamId, hd.groupKey, hd.size, hd.duration, hd.qualitySource],
        ["video", "720P", "mp4", "O5vZQVaavqR4DEMW:video:720p", "O5vZQVaavqR4DEMW", 23305581, 331, "page_api"]
    );
    assert.strictEqual(hd.url, MOD_API.data.resource.progressive[2].url);
    assert.deepStrictEqual(hd.requestHeaders, { referer: "https://www.xinpianchang.com/" },
        "媒体请求头按声明渲染成站点主页 Referer（跨域 CDN 靠它过规则引擎）");
    assert.strictEqual(hd.dedupeKey, "page_api:O5vZQVaavqR4DEMW:video:720p");
    assert.strictEqual(sd.label, "360P");
    assert.strictEqual(sd.size, 6917696);
    assert.strictEqual(sd.title, MOD_API.data.title, "标题取接口响应（比页面 og:title 准）");
    assert.strictEqual(sd.thumbnailUrl, MOD_API.data.cover);

    // 重新签名（地址变、quality 不变）→ 候选去重键不变，UI 靠它合并轮换流。
    const resigned = {
        data: {
            ...MOD_API.data,
            resource: {
                progressive: MOD_API.data.resource.progressive.map((item, index) => ({
                    ...item,
                    url: item.url ? item.url.replace(/s=\w+/, `s=resign${index}`) : ""
                }))
            }
        }
    };
    const resignedCandidates = logic.pageDataApiCandidates(declaration, resigned, { pageUrl: PAGE });
    assert.deepStrictEqual(resignedCandidates.map(item => item.dedupeKey), candidates.map(item => item.dedupeKey));
    assert.notStrictEqual(resignedCandidates[0].url, hd.url);

    // 响应里所有档位都没 url（或接口结构变了）：空候选，不抛异常。
    const emptyUrls = {
        data: { ...MOD_API.data, resource: { progressive: MOD_API.data.resource.progressive.map(item => ({ ...item, url: "" })) } }
    };
    assert.deepStrictEqual(logic.pageDataApiCandidates(declaration, emptyUrls, { pageUrl: PAGE }), []);
    assert.deepStrictEqual(logic.pageDataApiCandidates(declaration, { data: {} }, { pageUrl: PAGE }), []);
    console.log("G 页面数据/二次请求 OK");
}

console.log("Xinpianchang adapter logic OK");
