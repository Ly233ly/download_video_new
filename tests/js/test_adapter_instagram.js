"use strict";

// Instagram 适配器（L1）离线测试 —— [14 §8] 的 A-112/A-113 归位目标。
//
// Instagram 是 **L1 声明式**适配器（[14 §10]）：接口地址、响应字段、清晰度档位全部
// 写在 adapter.json 的 pageData.hooks 里，这里测的是「通用声明式引擎 + Instagram
// 声明」跑出来的结果，不是某个站点的代码。夹具是 2026-12-05 登录态实测响应的
// **脱敏副本**（adapters/instagram/fixtures/，A-107：不含地址参数与账号信息）。
//
// 覆盖点（[14 §8]）：
//   - 流式 feed 里每条 media 各自成组（itemsPath + 元素级 groupKey）；
//   - DASH 清单字符串拆成 video/audio 双轨、清晰度档位来自 FBQualityLabel；
//   - video_dash_manifest 缺失时回退 video_versions[]；
//   - 同一 media 的签名地址变化不产生重复候选（streamId 幂等）；
//   - 轮播 carousel_media[] 的逐元素 itemsPath，内层 code/caption/user 为 null 时
//     组键与标题继承父 media（groupKeyPaths=[code]、titleTemplate 的 owner 回退）；
//   - 夹具不含未脱敏的地址参数 / 会话凭据（Select-String 自查的同款断言）。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapterDir = path.join(repoRoot, "adapters", "instagram");
const fixturesDir = path.join(adapterDir, "fixtures");
const sourcePath = path.join(adapterDir, "adapter.json");
const generatedPath = path.join(repoRoot, "extension", "site-adapters.json");

const source = JSON.parse(fs.readFileSync(sourcePath, "utf8"));
const generated = JSON.parse(fs.readFileSync(generatedPath, "utf8"));
const declared = generated.adapters.find((item) => item.id === "instagram");
const timelineFixture = JSON.parse(fs.readFileSync(path.join(fixturesDir, "feed-timeline.json"), "utf8"));
const clipsFixture = JSON.parse(fs.readFileSync(path.join(fixturesDir, "feed-clips.json"), "utf8"));

const HOME_URL = "https://www.instagram.com/";
const REELS_URL = "https://www.instagram.com/reels/";
const TIMELINE_API = "https://www.instagram.com/graphql/query/?query_hash=abc123&variables=%7B%7D";
const CLIPS_API = "https://www.instagram.com/api/graphql";

/** 按 groupKey 归组，方便断言"每条 media 各自成组"。 */
function byGroup(candidates) {
    const groups = new Map();
    for (const candidate of candidates) {
        const key = String(candidate.groupKey || "");
        if (!groups.has(key)) groups.set(key, []);
        groups.get(key).push(candidate);
    }
    return groups;
}

/** 深拷贝夹具并删掉所有层级的 `video_dash_manifest`（构造"清单缺失"场景）。 */
function withoutManifest(payload) {
    const clone = JSON.parse(JSON.stringify(payload));
    const strip = (media) => {
        if (!media || typeof media !== "object") return;
        delete media.video_dash_manifest;
        if (Array.isArray(media.carousel_media)) media.carousel_media.forEach(strip);
    };
    for (const connection of Object.values(clone.data || {})) {
        for (const edge of connection.edges || []) strip(edge.node && edge.node.media);
    }
    return clone;
}

/** 把夹具里的假域名换成另一个假域名（模拟"签名地址变化"）。 */
function resign(payload) {
    return JSON.parse(
        JSON.stringify(payload).split("example.cdn").join("example2.cdn")
    );
}

/** 一条 media 的候选应恰好是 4 档视频 + 1 条音频，且 label 与地址对得上。 */
function assertVideoAndAudioGroup(groupKey, candidates, expectedDuration, pageUrl) {
    const videos = candidates.filter((item) => item.role === "video");
    const audios = candidates.filter((item) => item.role === "audio");
    assert.strictEqual(videos.length, 4, `groupKey=${groupKey} 应有 4 档视频，实际 ${videos.length}`);
    assert.strictEqual(audios.length, 1, `groupKey=${groupKey} 应有 1 条音频，实际 ${audios.length}`);
    assert.deepStrictEqual(
        videos.map((item) => item.label).sort(),
        ["1080p", "360p", "540p", "720p"],
        `groupKey=${groupKey} 的视频档位标签不对：${JSON.stringify(videos.map((item) => item.label))}`
    );
    for (const video of videos) {
        assert.ok(video.url.startsWith("https://example.cdn/"),
            `视频地址应来自 MPD 的 BaseURL：${video.url}`);
        assert.ok(/_\d+p\.mp4/.test(video.url), `视频地址应指向该档位：${video.url}`);
        // XML 实体必须反转义：`&amp;` 出现在下载地址里会变成非法查询串。
        assert.ok(!video.url.includes("&amp;"), `地址里的 &amp; 必须反转义：${video.url}`);
        assert.ok(video.url.includes("demo=1&quality="), `地址应保留解码后的查询参数：${video.url}`);
        assert.strictEqual(video.duration, expectedDuration, `groupKey=${groupKey} 的时长应取整`);
        assert.ok(video.thumbnailUrl.startsWith("https://example.cdn/v/t2/demo_cover"),
            `封面应来自 image_versions2.candidates[].url：${video.thumbnailUrl}`);
        assert.strictEqual(video.requestHeaders.referer, pageUrl);
        assert.strictEqual(video.qualitySource, "page_hook");
    }
    const audio = audios[0];
    assert.strictEqual(audio.label, "音频", "音频没有 FBQualityLabel，标签兜底为「音频」");
    assert.ok(audio.url.includes("_audio.mp4?"), `音频地址应来自 audio Representation 的 BaseURL：${audio.url}`);
    assert.ok(audio.url.includes("role=audio"), "音频地址应保留解码后的查询参数");
    assert.ok(!audio.url.includes("&amp;"), "音频地址里的 &amp; 必须反转义");
    assert.strictEqual(audio.duration, expectedDuration);
}

{
    // —— A. 声明层：L1、生成物与事实源一致、钩子与流目录形状（A-104/A-105）——
    assert.strictEqual(source.id, path.basename(adapterDir), "id 必须等于目录名（A-114）");
    assert.strictEqual(source.codeReason, undefined, "L1 适配器不得有 codeReason（[14 §10]）");
    assert.strictEqual(fs.existsSync(path.join(adapterDir, "extension.js")), false,
        "L1 适配器不得有 extension.js（A-101：能用 L1 表达就禁止写 L2）");
    assert.strictEqual(generated.generated, true, "生成物必须带 generated 标记（A-105）");
    assert.strictEqual(generated.source, "adapters/", "生成物必须标明来源（A-105）");
    assert.ok(declared, "生成物里必须有 instagram 条目");
    assert.deepStrictEqual(declared.pageData, source.pageData,
        "pageData 必须逐字来自 adapters/instagram/adapter.json（A-104/A-105，禁手改生成物）");

    assert.strictEqual(source.resolve.engine, "yt-dlp", "解析器仍走 yt-dlp（[14 §5]）");
    assert.strictEqual(source.resolve.requiresFreshCookies, true,
        "登录墙站点必须声明 requiresFreshCookies（[14 §5]）");
    assert.strictEqual(source.capture.primarySelection, "current-player");
    assert.strictEqual(source.capture.allowDirectStream, true);
    assert.strictEqual(source.capture.requireBlobSource, false);

    assert.ok(source.pageData && Array.isArray(source.pageData.hooks), "instagram 必须声明 pageData.hooks");
    const hooks = source.pageData.hooks;
    assert.strictEqual(hooks.length, 5, "hooks 应为 5 条（feed/clips × 顶层/轮播）");
    const wantHooks = [
        ["graphql/query", "data.xdt_api__v1__feed__timeline__connection.edges[].node.media"],
        ["api/graphql", "data.xdt_api__v1__feed__timeline__connection.edges[].node.media"],
        ["graphql/query", "data.xdt_api__v1__feed__timeline__connection.edges[].node.media.carousel_media[]"],
        ["api/graphql", "data.xdt_api__v1__clips__home__connection_v2.edges[].node.media"],
        ["api/graphql", "data.xdt_api__v1__clips__home__connection_v2.edges[].node.media.carousel_media[]"]
    ];
    wantHooks.forEach(([urlPattern, itemsPath], index) => {
        const hook = hooks[index];
        assert.strictEqual(hook.urlPattern, urlPattern, `hooks[${index}].urlPattern 不对`);
        assert.strictEqual(hook.itemsPath, itemsPath, `hooks[${index}].itemsPath 不对`);
        assert.deepStrictEqual(hook.titlePaths, ["caption.text"]);
        // 标题模板：`{path}` 元素取不到值时回退父对象（轮播内层用）。
        assert.strictEqual(hook.titleTemplate, "@{user.username} · {caption.text}",
            `hooks[${index}].titleTemplate 应为作者 + 文案模板`);
        assert.deepStrictEqual(hook.coverPaths, ["image_versions2.candidates[].url"]);
        if (itemsPath.endsWith(".carousel_media[]")) {
            // 轮播内层 code/caption/user 均为 null，组键只能声明 code：引擎回退父 media 的 code。
            assert.deepStrictEqual(hook.groupKeyPaths, ["code"],
                `hooks[${index}] 是轮播 hooks，组键继承父 media 的 code`);
        } else {
            assert.deepStrictEqual(hook.groupKeyPaths, ["code", "pk"], "每条 media 的组键：短码 + pk");
        }
        assert.deepStrictEqual(hook.durationPaths, ["video_duration"]);
        assert.deepStrictEqual(hook.streams, [
            { role: "video", dashPath: "video_dash_manifest", path: "video_versions[]", urlPaths: ["url"], ext: "mp4" },
            { role: "audio", dashPath: "video_dash_manifest", ext: "mp4" }
        ], `hooks[${index}].streams 应声明 DASH 双轨（video 带 video_versions 兜底）`);
    });

    // 夹具入库自查（A-107）：不得出现真实 CDN 参数或会话凭据。
    // 任务口径：`oh=` / `_nc_` / `efg=` / sessionid / csrftoken / scontent-lax / cdninstagram.com/o1。
    const forbidden = /oh=|_nc_|efg=|sessionid|csrftoken|scontent-lax|cdninstagram\.com\/o1/i;
    for (const name of fs.readdirSync(fixturesDir)) {
        const text = fs.readFileSync(path.join(fixturesDir, name), "utf8");
        assert.ok(!forbidden.test(text), `夹具 ${name} 含未脱敏内容（A-107）：${text.match(forbidden)}`);
    }
    console.log("A 声明层与夹具脱敏 OK");
}

{
    // —— A2. 身份：identity.json 的地址用例全部按 `identity.urlRules` 解析（A-112）——
    const identityFixture = JSON.parse(fs.readFileSync(path.join(fixturesDir, "identity.json"), "utf8"));
    assert.ok(Array.isArray(identityFixture.cases) && identityFixture.cases.length >= 12,
        "identity 夹具应有足够用例");
    for (const testCase of identityFixture.cases) {
        const got = logic.videoIdFromAdapterSignals(declared, { pageUrl: testCase.url, signals: [] });
        assert.strictEqual(got, testCase.id,
            `身份解析：${testCase.url} → ${got}，期望 ${testCase.id}（${testCase.why}）`);
    }
    assert.strictEqual(logic.adapterRequiresId(declared), false,
        "requireId: false——主页/快照页取不到短码也要允许上报 webRequest 直链");
    assert.strictEqual(
        logic.canonicalPageUrlFromAdapter(declared, "CqLM8bIrQzN", "https://www.instagram.com/reel/CqLM8bIrQzN/"),
        "https://www.instagram.com/p/CqLM8bIrQzN/",
        "/reel/ 与 /tv/ 形态规范化为 /p/<短码>/（短码相同即同一媒体）"
    );
    console.log("A2 身份与 canonical 规范化 OK");
}

{
    // —— B. 首页信息流：一次响应里每条 media 各自成组（itemsPath + 元素级 groupKey）——
    const candidates = logic.pageDataHookCandidates(declared, timelineFixture, {
        url: TIMELINE_API,
        pageUrl: HOME_URL
    });
    assert.strictEqual(candidates.length, 25,
        `timeline 应产出 5 条 media × (4 视频 + 1 音频) = 25 条候选，实际 ${candidates.length}`);

    const groups = byGroup(candidates);
    const timelineMedias = timelineFixture.data.xdt_api__v1__feed__timeline__connection.edges
        .map((edge) => edge.node.media)
        .filter((media) => media && media.code);
    // 顶层 media：3 条直接视频各自成组（DEMOcode03 是轮播容器，自身不产候选）。
    const directVideos = timelineMedias.filter((media) => media.media_type === 2);
    assert.strictEqual(directVideos.length, 3, "夹具应有 3 条直接视频（DEMOcode03 是轮播容器）");
    for (const media of directVideos) {
        const group = groups.get(media.code);
        assert.ok(group, `缺少 ${media.code} 这一组（每条 media 必须自己的 groupKey）`);
        assertVideoAndAudioGroup(media.code, group, 0, HOME_URL);
        // 标题 = 模板渲染：`@{user.username} · {caption.text}`（顶层两项都有值）。
        const expectedTitle = `@${media.user.username} · ${media.caption.text}`;
        assert.ok(group.every((item) => item.title === expectedTitle),
            `${media.code} 的标题应为 ${expectedTitle}，实际 ${JSON.stringify(group.map((item) => item.title))}`);
        assert.ok(group.every((item) => item.mediaIndex === 1 && item.mediaCount === 1),
            "非轮播帖的 mediaIndex/mediaCount 应为 1/1");
    }
    // 轮播：内层 code/caption/user 全为 null（2026-12-05 实测），组键与标题都继承父 media；
    // 两个视频元素共用一个父 code，靠 mediaIndex 并入 streamId 保持流身份唯一。
    const container = timelineMedias.find((media) => Array.isArray(media.carousel_media));
    assert.ok(container, "夹具应有轮播容器 media（media_type=8）");
    assert.ok(container.carousel_media.every((item) => item.code === null && item.caption === null && item.user === null),
        "轮播内层 code/caption/user 必须为 null（真实响应形态，标题与组键只能继承父 media）");
    const carouselGroup = groups.get(container.code);
    assert.ok(carouselGroup, "轮播内层应继承父 media 的 code 成组（groupKeyPaths: [code]）");
    assert.strictEqual(carouselGroup.length, 10,
        `轮播 2 个视频元素 × (4 视频 + 1 音频) = 10 条候选，实际 ${carouselGroup.length}`);
    assert.strictEqual(new Set(carouselGroup.map((item) => item.title)).size, 1, "轮播内层的标题应一致");
    assert.strictEqual(carouselGroup[0].title, `@${container.user.username} · ${container.caption.text}`,
        "轮播内层标题走父 media 继承：作者 + 文案");
    for (const index of [1, 2]) {
        const slice = carouselGroup.filter((item) => item.mediaIndex === index);
        assert.strictEqual(slice.length, 5, `轮播第 ${index} 个视频元素应 5 条候选`);
        assert.ok(slice.every((item) => item.mediaCount === 2), "轮播内层 mediaCount 应为父轮播的视频总数 2");
        assertVideoAndAudioGroup(`${container.code}#${index}`, slice, 0, HOME_URL);
    }
    assert.strictEqual(groups.has(String(container.pk)), false, "轮播容器的 pk 不应成为组键");
    assert.strictEqual(groups.has("900000000000031"), false, "轮播内层 pk 不应成为组键（code 继承父 media）");
    assert.strictEqual(groups.has("900000000000032"), false, "轮播内层 pk 不应成为组键（code 继承父 media）");
    assert.strictEqual(groups.size, 4, `应恰好 4 组（3 直接 + 1 轮播），实际 ${groups.size}`);

    // 同一 media 的多档位共享 groupKey；streamId 全局唯一。
    const streamIds = candidates.map((item) => item.streamId);
    assert.strictEqual(new Set(streamIds).size, streamIds.length, "streamId 必须全局唯一");
    const dedupeKeys = candidates.map((item) => item.dedupeKey);
    assert.strictEqual(new Set(dedupeKeys).size, dedupeKeys.length, "dedupeKey 必须全局唯一");
    assert.ok(candidates.every((item) => item.dedupeKey === `page_hook:${item.streamId}`));
    console.log("B 首页信息流逐条成组 OK");
}

{
    // —— C. Reels 流：同一套声明跑 clips 接口（不同 connections 路径）——
    const candidates = logic.pageDataHookCandidates(declared, clipsFixture, {
        url: CLIPS_API,
        pageUrl: REELS_URL
    });
    assert.strictEqual(candidates.length, 15, `clips 应产出 3 条 media × 5 = 15 条候选，实际 ${candidates.length}`);
    const groups = byGroup(candidates);
    assert.strictEqual(groups.size, 3, `clips 应有 3 组，实际 ${groups.size}`);
    for (const media of clipsFixture.data.xdt_api__v1__clips__home__connection_v2.edges.map((edge) => edge.node.media)) {
        const group = groups.get(media.code);
        assert.ok(group, `缺少 ${media.code} 这一组`);
        assertVideoAndAudioGroup(media.code, group, 0, REELS_URL);
        const expectedTitle = `@${media.user.username} · ${media.caption.text}`;
        assert.ok(group.every((item) => item.title === expectedTitle),
            `${media.code} 的标题应为 ${expectedTitle}`);
        // clips 是通过 `/api/graphql` POST 请求拿到的，与首页 hook 不串台。
        assert.ok(group.every((item) => item.dedupeKey.startsWith("page_hook:DEMOcode")),
            "clips 的候选应来自 clips hook");
    }
    // 首页 hook 不应匹配 clips 响应，反之亦然。
    const feedMatches = logic.pageDataHookCandidates(declared, clipsFixture, { url: TIMELINE_API, pageUrl: HOME_URL });
    assert.strictEqual(feedMatches.length, 0, "clips 响应不应被首页 hook 解析出候选");
    console.log("C Reels 流逐条成组 OK");
}

{
    // —— D. 回退：`video_dash_manifest` 缺失时用 `video_versions[]`（音频轨只有 dashPath → 无候选）——
    const fallbackTimeline = withoutManifest(timelineFixture);
    const candidates = logic.pageDataHookCandidates(declared, fallbackTimeline, {
        url: TIMELINE_API,
        pageUrl: HOME_URL
    });
    assert.strictEqual(candidates.length, 15,
        `清单缺失时应回退到 video_versions：5 条 media × 3 个编码 = 15 条视频候选，实际 ${candidates.length}`);
    assert.ok(candidates.every((item) => item.role === "video"), "回退路径只声明了视频，不应出现音频候选");
    assert.ok(candidates.every((item) => item.label === ""), "video_versions 没有档位标签（同一分辨率不同编码）");
    assert.ok(candidates.every((item) => item.url.includes("_versions_")),
        "回退地址应来自 video_versions[].url");
    // 2026-12-05 实测：真实响应（顶层与轮播内层）都没有 video_duration 字段，
    // durationPaths 声明保留（有值就用），取不到时时长回落 0。
    assert.ok(candidates.every((item) => item.duration === 0), "夹具没有 video_duration，时长回落 0");
    const clipsFallback = logic.pageDataHookCandidates(declared, withoutManifest(clipsFixture), {
        url: CLIPS_API,
        pageUrl: REELS_URL
    });
    assert.strictEqual(clipsFallback.length, 9, `clips 回退应为 3 条 media × 3 = 9 条，实际 ${clipsFallback.length}`);
    console.log("D video_dash_manifest 缺失回退 video_versions OK");
}

{
    // —— E. 幂等：同一 media 重新请求、签名地址变化时不产生重复候选 ——
    const first = logic.pageDataHookCandidates(declared, timelineFixture, { url: TIMELINE_API, pageUrl: HOME_URL });
    const second = logic.pageDataHookCandidates(declared, resign(timelineFixture), { url: TIMELINE_API, pageUrl: HOME_URL });
    assert.strictEqual(second.length, first.length, "签名地址变化不应改变候选数量");
    assert.deepStrictEqual(second.map((item) => item.streamId), first.map((item) => item.streamId),
        "streamId 必须与签名地址无关（groupKey:role:identity 幂等）");
    assert.deepStrictEqual(second.map((item) => item.dedupeKey), first.map((item) => item.dedupeKey),
        "dedupeKey 必须与签名地址无关，重复响应才能被下游按同一键去重");
    assert.notStrictEqual(second[0].url, first[0].url, "夹具副本的地址确实变了（否则这条断言没意义）");
    // 模拟扩展侧把两次响应合并去重：键相同 → 仍然只有 25 条。
    const merged = new Map();
    for (const item of first.concat(second)) merged.set(item.dedupeKey, item);
    assert.strictEqual(merged.size, 25, "重复响应按 dedupeKey 合并后不应增加候选");
    console.log("E 签名地址变化幂等 OK");
}

{
    // —— F. 帖子页（`/p/<短码>/`）：页面是 SSR，数据在整页 HTML 的内联 JSON 里，
    //        hook 抓不到；靠 `pageData.request.html + scriptMarkers` 由后台取整页再抽。
    //        这条通道解决「点进帖子后当前这条抓不到」（用户 2026-12-05 实测反馈）。
    const declaration = logic.pageDataDeclaration(declared);
    const request = declaration && declaration.request;
    assert.ok(request && request.usable, "instagram 必须声明可用的 pageData.request");
    assert.ok(request.url.startsWith("https://www.instagram.com/p/"), "request.url 应指向帖子页");
    assert.ok(request.url.includes("{videoId}"), "request.url 必须用 {videoId} 占位（身份规则解析短码）");
    assert.strictEqual(request.html, true, "帖子页是 HTML，必须声明 html: true");
    assert.deepStrictEqual(request.scriptMarkers, ["xdt_api__v1__media__shortcode__web_info"],
        "要从 SSR 内联 JSON 里抽数据，标记必须是 web_info 键");
    assert.ok(request.titleTemplate.startsWith("@"), "titleTemplate 应以 @作者 开头");

    const postHtml = fs.readFileSync(path.join(fixturesDir, "post-page.html"), "utf8");
    const pageJson = logic.pageDataHtmlMarkerJson(postHtml, request.scriptMarkers);
    assert.ok(pageJson && typeof pageJson === "object", "必须能从夹具 HTML 抽出内联 JSON");
    const postCandidates = logic.pageDataApiCandidates(declaration, pageJson, {
        pageUrl: "https://www.instagram.com/p/DEMOpost01/"
    });
    assert.ok(postCandidates.length >= 2, `帖子页应产出多档视频 + 音频，实际 ${postCandidates.length}`);
    assert.strictEqual(postCandidates.filter(item => item.role === "audio").length, 1,
        "DASH 清单里的音频轨应产出 1 条音频候选");
    assert.ok(postCandidates.some(item => item.role === "video"), "应产出视频候选");
    for (const item of postCandidates) {
        assert.strictEqual(item.groupKey, "DEMOpost01", "帖子页候选的组键应是短码");
        assert.ok(item.title.startsWith("@demo_user · demo caption"),
            `标题应渲染为「@作者 · 文案」，实际 ${item.title}`);
        assert.ok(item.url.startsWith("https://scontent-demo.cdninstagram.com/"), "地址应来自脱敏夹具");
        assert.strictEqual(item.qualitySource, "page_api", "来源标记应为 page_api");
    }
    const videoLabels = postCandidates.filter(item => item.role === "video").map(item => item.label);
    assert.ok(videoLabels.every(label => /^\d{3,4}p$/.test(label)), `视频档位应有清晰度标签，实际 ${videoLabels}`);
    console.log("F 帖子页 SSR 内联 JSON → pageData.request 通道 OK");
}

console.log("Instagram adapter (L1 declarative feed + DASH) OK");
