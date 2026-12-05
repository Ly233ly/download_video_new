"use strict";

// 页面 hook 的两层限流 + 轮播父对象继承 + 轮播序号（2026-12-05 真机截断回归）。
//
// 真机根因：`pageDataHookCandidates` 旧实现把 `PAGE_DATA_STREAM_LIMIT`（40）当整次调用
// 上限——Instagram 的 feed 顶层 hook 每条 media 产出 4 视频 + 1 音频，40 / 5 = 8 个帖子后
// 整个函数 return，同一响应里的轮播 / clips hook 永远执行不到。
//
// 这里锁定三件事：
//   1) 单条 hook 到 40 只跳过该 hook；整次调用到 `PAGE_DATA_HOOK_TOTAL_LIMIT` 才结束；
//   2) `itemsPath` 以 `[]` 结尾（carousel_media[]）时，元素上没有的组键 / 标题 / 封面 /
//      时长回退父 media；
//   3) 轮播候选带 `mediaIndex`（1-based 视频序号）/ `mediaCount`（父 media 里的视频总数），
//      非轮播一律 1 / 1。
//
// 夹具按"每条 media 4 视频 + 1 音频"构造（与 Instagram 声明同形状的 DASH 清单），
// 每个元素恰好 5 条候选，正好用 40 / 5 = 8 个帖子验证单 hook 上限。

const assert = require("assert");
const path = require("path");

const logic = require(path.join(__dirname, "..", "..", "extension", "js", "eagle-bridge-candidate-logic.js"));

const STREAM_LIMIT = logic.PAGE_DATA_STREAM_LIMIT;
const TOTAL_LIMIT = logic.PAGE_DATA_HOOK_TOTAL_LIMIT;
const RESPONSE_URL = "https://www.instagram.invalid/graphql/query/?query_hash=abc123";
const PAGE_URL = "https://www.instagram.invalid/";
const CDN = "https://cdn.instagram.invalid";

/** 4 档视频 + 1 条音频的 DASH 清单（Representation 身份 = FBQualityLabel / bandwidth）。 */
function dashManifest(tag, labels, audioBandwidth) {
    const video = labels.map((label, index) => (
        `<Representation mimeType="video/mp4" bandwidth="${(index + 1) * 1000000}" FBQualityLabel="${label}">`
        + `<BaseURL>${CDN}/${tag}/v_${label}.mp4?demo=1&amp;quality=${label}</BaseURL></Representation>`
    )).join("");
    const audio = `<Representation mimeType="audio/mp4" bandwidth="${audioBandwidth}">`
        + `<BaseURL>${CDN}/${tag}/audio.mp4?demo=1</BaseURL></Representation>`;
    return `<?xml version="1.0" encoding="UTF-8"?><MPD><Period>`
        + `<AdaptationSet mimeType="video/mp4">${video}</AdaptationSet>`
        + `<AdaptationSet mimeType="audio/mp4">${audio}</AdaptationSet>`
        + `</Period></MPD>`;
}

const LABELS = ["1080p", "720p", "540p", "360p"];

/** 顶层 feed media：5 条流都来自 video_dash_manifest（4 视频 + 1 音频）。 */
function feedMedia(code, tag) {
    return {
        code,
        pk: `pk-${tag}`,
        caption: { text: `${code} 的标题` },
        video_duration: 12,
        image_versions2: { candidates: [{ url: `${CDN}/${tag}/cover.jpg` }] },
        video_dash_manifest: dashManifest(tag, LABELS, 64000)
    };
}

/** 一条 Instagram 形状的 hook 声明（顶层 / 轮播只差 itemsPath）。 */
function feedHook(itemsPath) {
    return {
        urlPattern: "graphql/query",
        itemsPath,
        titlePaths: ["caption.text"],
        coverPaths: ["image_versions2.candidates[].url"],
        groupKeyPaths: ["code", "pk"],
        durationPaths: ["video_duration"],
        streams: [
            { role: "video", dashPath: "video_dash_manifest", path: "video_versions[]", urlPaths: ["url"], ext: "mp4" },
            { role: "audio", dashPath: "video_dash_manifest", ext: "mp4" }
        ]
    };
}

const FEED_PATH = "data.xdt_api__v1__feed__timeline__connection.edges[].node.media";
const CAROUSEL_PATH = `${FEED_PATH}.carousel_media[]`;

/** 一条流级别断言：一组候选恰好是 4 档视频（360p~1080p）+ 1 条音频。 */
function assertFiveStreams(group, where) {
    const videos = group.filter(item => item.role === "video");
    const audios = group.filter(item => item.role === "audio");
    assert.strictEqual(videos.length, 4, `${where} 应有 4 档视频，实际 ${videos.length}`);
    assert.strictEqual(audios.length, 1, `${where} 应有 1 条音频，实际 ${audios.length}`);
    assert.deepStrictEqual(videos.map(item => item.label).sort(), ["1080p", "360p", "540p", "720p"]);
}

/** 按 groupKey 归组。 */
function byGroup(candidates) {
    const groups = new Map();
    for (const candidate of candidates) {
        const key = String(candidate.groupKey || "");
        if (!groups.has(key)) groups.set(key, []);
        groups.get(key).push(candidate);
    }
    return groups;
}

{
    // —— A. 单 hook 上限只截断自己：feed 顶层吃满 40 条后轮播 hook 仍能执行（真机根因）——
    const edges = [];
    for (let index = 1; index <= 20; index += 1) {
        const code = `POST${String(index).padStart(2, "0")}`;
        edges.push({ node: { media: feedMedia(code, `post-${index}`) } });
    }
    // 3 个轮播帖：父 media 自身没有 DASH 清单（不产候选），carousel_media 里 3 个视频。
    for (let index = 1; index <= 3; index += 1) {
        const carousel = [];
        for (let position = 1; position <= 3; position += 1) {
            const tag = `carousel-${index}-${position}`;
            carousel.push({
                pk: `pk-${tag}`,
                caption: { text: `内层 ${tag}` },
                video_duration: 20,
                image_versions2: { candidates: [{ url: `${CDN}/${tag}/cover.jpg` }] },
                video_dash_manifest: dashManifest(tag, LABELS, 64000)
            });
        }
        edges.push({
            node: {
                media: {
                    code: `CAR${index}`,
                    pk: `pk-carousel-${index}`,
                    caption: { text: `轮播 ${index} 的父标题` },
                    video_duration: 20,
                    image_versions2: { candidates: [{ url: `${CDN}/carousel-${index}/cover.jpg` }] },
                    carousel_media: carousel
                }
            }
        });
    }
    const candidates = logic.pageDataHookCandidates(
        { pageData: { hooks: [feedHook(FEED_PATH), feedHook(CAROUSEL_PATH)] } },
        { data: { xdt_api__v1__feed__timeline__connection: { edges } } },
        { url: RESPONSE_URL, pageUrl: PAGE_URL }
    );

    // 顶层 hook：8 个帖子 × 5 条 = 40 条（单 hook 上限），之后只跳过该 hook。
    const topLevel = candidates.filter(item => String(item.groupKey).startsWith("POST"));
    assert.strictEqual(topLevel.length, STREAM_LIMIT, "顶层 hook 只应产出单 hook 上限 40 条");
    assert.strictEqual(new Set(topLevel.map(item => item.groupKey)).size, STREAM_LIMIT / 5,
        "40 条应恰好来自 8 个帖子（每条 media 5 条流）");
    for (const group of byGroup(topLevel).values()) assertFiveStreams(group, group[0].groupKey);

    // 轮播 hook 在顶层 hook 之后执行（旧实现为 0 条）：3 帖 × 3 视频 × 5 = 45 条，
    // 但它自己也受单 hook 40 条上限约束，于是恰好 8 个视频 × 5 = 40 条。
    const carousel = candidates.filter(item => String(item.groupKey).startsWith("pk-carousel-"));
    assert.strictEqual(carousel.length, STREAM_LIMIT, "轮播 hook 必须能执行（旧实现被顶层 hook 提前 return 掉，为 0 条）");
    assert.strictEqual(new Set(carousel.map(item => item.groupKey)).size, 8, "40 条来自 8 个轮播视频");
    assert.deepStrictEqual(
        [...new Set(carousel.map(item => item.mediaIndex))].sort((a, b) => a - b),
        [1, 2, 3],
        "轮播 hook 内部 mediaIndex 也按父 media 的视频序号生效"
    );
    assert.ok(carousel.every(item => item.mediaCount === 3), "每个父 media 有 3 个视频元素");
    for (const [groupKey, group] of byGroup(carousel)) assertFiveStreams(group, groupKey);

    assert.strictEqual(candidates.length, STREAM_LIMIT + 40, "总候选 = 顶层 40 + 轮播 40");
    assert.ok(candidates.length <= TOTAL_LIMIT, `总候选不得超过 PAGE_DATA_HOOK_TOTAL_LIMIT=${TOTAL_LIMIT}`);
    console.log("A 单 hook 限流不截断后续 hook OK");
}

{
    // —— B. 轮播内层元素回退父 media：组键/标题/封面/时长继承 + mediaIndex/mediaCount ——
    // 内层元素没有 code / pk / caption / 封面 / 时长，全部挂在父 media 上。为了让 3 个视频的
    // streamId（groupKey:role:identity）可区分，给每个视频不同的档位标签集——真实响应里
    // 内层元素靠 pk 区分；这份夹具刻意只留下"父对象回退"这一条路径。
    const labelsByVideo = [
        ["1080p", "720p", "540p", "360p"],
        ["900p", "600p", "480p", "300p"],
        ["800p", "500p", "400p", "200p"]
    ];
    const carousel = [];
    for (let video = 0; video < 3; video += 1) {
        if (video > 0) carousel.push({ image_versions2: { candidates: [{ url: `${CDN}/car/image-${video}.jpg` }] } });
        carousel.push({
            video_dash_manifest: dashManifest(`car-video-${video + 1}`, labelsByVideo[video], 64000 + video * 1000)
        });
    }
    const parent = {
        code: "CARONLY",
        pk: "pk-car-only",
        caption: { text: "父 media 的标题" },
        video_duration: 33,
        image_versions2: { candidates: [{ url: `${CDN}/car/cover.jpg` }] },
        // 轮播数组里夹着图片元素：mediaCount 只数含媒体清单的视频元素。
        carousel_media: carousel
    };
    const candidates = logic.pageDataHookCandidates(
        { pageData: { hooks: [feedHook(CAROUSEL_PATH)] } },
        { data: { xdt_api__v1__feed__timeline__connection: { edges: [{ node: { media: parent } }] } } },
        { url: RESPONSE_URL, pageUrl: PAGE_URL }
    );

    assert.strictEqual(candidates.length, 15, "3 个轮播视频 × (4 视频 + 1 音频) = 15 条候选");
    for (const candidate of candidates) {
        assert.strictEqual(candidate.groupKey, "CARONLY", "组键回退父 media 的 code");
        assert.strictEqual(candidate.title, "父 media 的标题", "标题回退父 media 的 caption.text");
        assert.strictEqual(candidate.thumbnailUrl, `${CDN}/car/cover.jpg`, "封面回退父 media 的封面");
        assert.strictEqual(candidate.duration, 33, "时长回退父 media 的 video_duration");
        assert.strictEqual(candidate.mediaCount, 3, "只数父 media 里含媒体清单的元素（图片不计）");
    }
    assert.deepStrictEqual(
        [...new Set(candidates.map(item => item.mediaIndex))].sort((a, b) => a - b),
        [1, 2, 3],
        "图片夹在中间时，视频序号仍应是 1/2/3"
    );
    for (let mediaIndex = 1; mediaIndex <= 3; mediaIndex += 1) {
        const group = candidates.filter(item => item.mediaIndex === mediaIndex);
        assert.strictEqual(group.length, 5, `mediaIndex=${mediaIndex} 应有 4 视频 + 1 音频`);
        assert.strictEqual(group.filter(item => item.role === "video").length, 4);
        assert.strictEqual(group.filter(item => item.role === "audio").length, 1);
        assert.ok(group.every(item => item.url.includes(`car-video-${mediaIndex}/`)),
            `mediaIndex=${mediaIndex} 的地址应来自第 ${mediaIndex} 个视频`);
    }
    console.log("B 轮播内层继承父对象 + mediaIndex/mediaCount OK");
}

{
    // —— C. 非轮播帖（itemsPath 末尾不是 []）：mediaIndex / mediaCount 一律 1 ——
    const candidates = logic.pageDataHookCandidates(
        { pageData: { hooks: [feedHook(FEED_PATH)] } },
        {
            data: {
                xdt_api__v1__feed__timeline__connection: {
                    edges: [
                        { node: { media: feedMedia("POSTA", "post-a") } },
                        { node: { media: feedMedia("POSTB", "post-b") } }
                    ]
                }
            }
        },
        { url: RESPONSE_URL, pageUrl: PAGE_URL }
    );
    assert.strictEqual(candidates.length, 10, "2 个帖子 × 5 条流");
    for (const candidate of candidates) {
        assert.strictEqual(candidate.mediaIndex, 1, "非轮播帖的 mediaIndex 一律 1");
        assert.strictEqual(candidate.mediaCount, 1, "非轮播帖的 mediaCount 一律 1");
    }
    console.log("C 非轮播帖 mediaIndex/mediaCount = 1 OK");
}

{
    // —— D. 单 hook 超 40 只截断该 hook：同一响应地址的下一个 hook 全部执行 ——
    const heavy = [];
    for (let index = 1; index <= 20; index += 1) heavy.push(feedMedia(`HEAVY${index}`, `heavy-${index}`));
    const extra = [feedMedia("EXTRA1", "extra-1"), feedMedia("EXTRA2", "extra-2")];
    const candidates = logic.pageDataHookCandidates(
        // 两条 hook 用同一个 urlPattern（旧实现第一条到 40 就 return，第二条永远拿不到）。
        { pageData: { hooks: [feedHook("data.heavy.*"), feedHook("data.extra.*")] } },
        { data: { heavy, extra } },
        { url: RESPONSE_URL, pageUrl: PAGE_URL }
    );
    const heavyCandidates = candidates.filter(item => String(item.groupKey).startsWith("HEAVY"));
    const extraCandidates = candidates.filter(item => String(item.groupKey).startsWith("EXTRA"));
    assert.strictEqual(heavyCandidates.length, STREAM_LIMIT, "第一条 hook 到 40 条即截断自己");
    assert.strictEqual(new Set(heavyCandidates.map(item => item.groupKey)).size, 8, "40 条来自 8 个 media");
    assert.strictEqual(extraCandidates.length, 10, "第二条 hook 不受第一条 hook 截断影响");
    assert.strictEqual(new Set(extraCandidates.map(item => item.groupKey)).size, 2);
    assert.strictEqual(candidates.length, STREAM_LIMIT + 10);
    console.log("D 单 hook 截断不影响后续 hook OK");
}

{
    // —— E. 整次调用总上限：5 条 hook 各 40 条 = 200 后结束，第 6 条不再执行 ——
    const hooks = [];
    const data = {};
    for (let hookIndex = 1; hookIndex <= 6; hookIndex += 1) {
        const items = [];
        for (let item = 1; item <= 8; item += 1) {
            items.push(feedMedia(`H${hookIndex}-${item}`, `h${hookIndex}-${item}`));
        }
        data[`hook${hookIndex}`] = items;
        hooks.push(feedHook(`data.hook${hookIndex}.*`));
    }
    const responseUrl = "https://www.instagram.invalid/graphql/query/?"
        + [1, 2, 3, 4, 5, 6].map(index => `hook${index}=${index}`).join("&");
    const candidates = logic.pageDataHookCandidates(
        { pageData: { hooks } },
        { data },
        { url: responseUrl, pageUrl: PAGE_URL }
    );
    assert.strictEqual(candidates.length, TOTAL_LIMIT, "到整次调用总上限就结束");
    for (let hookIndex = 1; hookIndex <= 5; hookIndex += 1) {
        const produced = candidates.filter(item => String(item.groupKey).startsWith(`H${hookIndex}-`));
        assert.strictEqual(produced.length, STREAM_LIMIT, `第 ${hookIndex} 条 hook 应各产出 40 条`);
    }
    assert.strictEqual(candidates.filter(item => String(item.groupKey).startsWith("H6-")).length, 0,
        "总上限到了以后第 6 条 hook 不再执行");
    console.log("E 整次调用总上限 OK");
}

console.log("test_hook_limits.js: ok");
