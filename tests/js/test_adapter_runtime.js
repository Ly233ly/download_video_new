"use strict";

// 声明式站点适配器的运行时门禁（14 §5 / §5.3 / §5.4）。
//
// 这里只判定"声明 → 行为"里**与浏览器无关**的那一半：把生成物
// `extension/site-adapters.json` 里的真实声明交给通用引擎和 content-script.js 的
// 纯函数层，检查选容器、取身份、定主播放器、放开直连流、拼标题的结果。
// DOM 采集与消息通道（chrome.runtime）不在本文件的射程内——本项目没有 jsdom、
// 也不新增依赖；那部分靠 `node --check` 与手工回归，见 extension/README.md。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));
const runtime = require(path.join(repoRoot, "extension", "js", "content-script.js"));

const generated = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"));
const adapters = generated.adapters;

// 两份真实声明：严格的（要求 ID、有 urlRules/canonical、允许直连流、选当前播放器）
// 与兜底的（不要求 ID、没有 urlRules/canonical、只认 blob 源、全部上报）。
//
// 选"严格"的那份时按**形状**而不是目录顺序挑：阶段 3 起生成物里不止一份
// `requireId: true` 的声明（bilibili 也是），但本文件的 D/F/G/H 段要的是
// 「有 DOM 身份信号 + 多个候选容器 + 放开直连流」的完整形态（当前只有 douyin）。
const strictAdapter = adapters.find(adapter =>
    adapter.identity?.requireId === true &&
    Array.isArray(adapter.identity?.urlRules) &&
    Array.isArray(adapter.identity?.domSignals) && adapter.identity.domSignals.length > 0 &&
    adapter.capture?.allowDirectStream === true &&
    adapter.capture?.requireBlobSource === false &&
    Array.isArray(adapter.capture?.containers) && adapter.capture.containers.length >= 3);
// 兜底声明同样按形状挑：只认 blob 源、全部上报、不要求 ID。
const looseAdapter = adapters.find(adapter => adapter !== strictAdapter &&
    adapter.identity?.requireId !== true &&
    adapter.capture?.requireBlobSource === true &&
    adapter.capture?.primarySelection === "all");
assert.ok(strictAdapter, "生成物里应有一份「要求 ID + 有 DOM 信号 + 放开直连流」的声明");
assert.ok(looseAdapter, "生成物里应有一份 requireId 不为真、只认 blob 源的兜底声明");

const strictHost = String(strictAdapter.match.hosts[0]).replace("*.", "www.");
const looseHost = "example.invalid";

/** 播放器快照工厂：字段与 content-script.js 交给 planAdapterDiscovery 的形状一致。 */
function player(overrides = {}) {
    return Object.assign({
        index: 0,
        sources: ["blob:https://example.invalid/6f3d"],
        readyState: 4,
        duration: 60,
        currentTime: 0,
        paused: true,
        ended: false,
        rect: { left: 0, top: 0, width: 720, height: 1280 },
        viewport: { width: 1280, height: 800 }
    }, overrides);
}

function planFor(adapter, input) {
    return runtime.planAdapterDiscovery(logic, adapter, Object.assign({
        pageUrl: `https://${strictHost}/`,
        videos: [player()],
        signals: [],
        fallbackTitles: {}
    }, input));
}

{
    // 声明选择器：只从声明里取，顺序就是数组顺序；没有声明（降级）时为空。
    assert.strictEqual(logic.matchAdapter(adapters, strictHost).id, strictAdapter.id);
    assert.strictEqual(logic.matchAdapter(adapters, looseHost).id, looseAdapter.id);
    assert.deepStrictEqual(runtime.adapterCaptureSelectors(strictAdapter), strictAdapter.capture.containers);
    assert.deepStrictEqual(runtime.adapterSignalSelectors(strictAdapter), strictAdapter.identity.domSignals);
    assert.deepStrictEqual(runtime.adapterCaptureSelectors(null), []);
    assert.deepStrictEqual(runtime.adapterSignalSelectors(undefined), []);

    // 生成物里应当有多个站点声明（阶段 3 起是 douyin + bilibili + vimeo + instagram + generic）。
    assert.ok(adapters.length >= 5, `生成物里的声明数量 = ${adapters.length}，期望至少 5`);
    // 没声明 `identity.domSignals` 的站点（bilibili / vimeo / instagram 这类靠
    // pageData + metadata 的 L1）要返回**空数组**而不是 undefined，调用方才敢直接遍历。
    for (const site of adapters.filter(adapter => !Array.isArray(adapter.identity?.domSignals))) {
        assert.deepStrictEqual(runtime.adapterSignalSelectors(site), [],
            `${site.id} 没有 domSignals 声明时，身份信号选择器应为空数组`);
    }
    console.log("A 段 OK：容器 / 身份信号选择器只来自声明");
}

{
    const declared = runtime.adapterCaptureSelectors(strictAdapter);
    assert.ok(declared.length >= 3, "严格声明应给出多个候选容器");
    const first = { name: "first" };
    const third = { name: "third" };

    // 声明里第 1 个命中就用第 1 个，哪怕更靠后的也命中。
    assert.strictEqual(runtime.pickAdapterContainer(strictAdapter, [
        { selector: declared[2], container: third },
        { selector: declared[0], container: first }
    ]).container, first);

    // 靠前的都没命中时，取声明顺序里最靠前的命中项。
    assert.strictEqual(runtime.pickAdapterContainer(strictAdapter, [
        { selector: declared[0], container: null },
        { selector: declared[1], container: null },
        { selector: declared[2], container: third }
    ]).selector, declared[2]);

    // 一个都没命中、或压根没有声明 → null，调用方退回通用容器策略。
    assert.strictEqual(runtime.pickAdapterContainer(strictAdapter, []), null);
    assert.strictEqual(runtime.pickAdapterContainer(strictAdapter, [{ selector: declared[0], container: null }]), null);
    assert.strictEqual(runtime.pickAdapterContainer(null, [{ selector: declared[0], container: first }]), null);

    // 没被声明的选择器即使命中也不算数。
    assert.strictEqual(runtime.pickAdapterContainer(strictAdapter, [{ selector: "video", container: first }]), null);
    console.log("B 段 OK：容器按声明顺序取第一个命中项");
}

{
    const signals = [{ index: 0, values: ["ignored"] }, { index: 1, values: ["a", "b"] }];
    assert.deepStrictEqual(runtime.adapterSignalValues(signals, 1), ["a", "b"]);
    assert.deepStrictEqual(runtime.adapterSignalValues(signals, 9), []);
    assert.deepStrictEqual(runtime.adapterSignalValues(undefined, 0), []);
    assert.deepStrictEqual(runtime.adapterSignalValues([{ index: 0 }], 0), []);
    console.log("C 段 OK：身份信号按播放器下标取用");
}

{
    // 页面上取不到 ID（地址不是内容页，也没有 DOM 信号）→ 丢弃，不上报。
    assert.strictEqual(strictAdapter.identity.requireId, true);
    assert.deepStrictEqual(planFor(strictAdapter, {
        pageUrl: `https://${strictHost}/discover`,
        signals: [{ index: 0, values: [] }]
    }), []);

    // 地址里带 ID → 上报规范化后的内容页地址（不是当前地址）。
    const source = `https://${strictHost}/?modal_id=7300000000000000000`;
    const fromUrl = planFor(strictAdapter, { pageUrl: source });
    assert.strictEqual(fromUrl.length, 1);
    assert.ok(fromUrl[0].videoId);
    assert.strictEqual(fromUrl[0].pageUrl, strictAdapter.identity.canonical.replace("{id}", fromUrl[0].videoId));
    assert.notStrictEqual(fromUrl[0].pageUrl, source);

    // 地址不是内容页，但 DOM 信号里有 ID → 同样上报规范化地址（14 §5.4：先 DOM 信号）。
    const fromSignal = planFor(strictAdapter, { signals: [{ index: 0, values: ["ignored", `video_7300000000000000001`] }] });
    assert.strictEqual(fromSignal.length, 1);
    assert.strictEqual(fromSignal[0].videoId, "7300000000000000001");
    assert.strictEqual(fromSignal[0].pageUrl, strictAdapter.identity.canonical.replace("{id}", "7300000000000000001"));
    console.log("D 段 OK：严格声明下无 ID 丢弃候选、有 ID 规范化页面地址");
}

{
    // 兜底声明不要求 ID：取不到也照报，地址保持原样（没有 canonical 规则）。
    const loose = planFor(looseAdapter, { pageUrl: `https://${looseHost}/watch` });
    assert.strictEqual(loose.length, 1);
    assert.strictEqual(loose[0].videoId, "");
    assert.strictEqual(loose[0].pageUrl, `https://${looseHost}/watch`);

    // 兜底声明只认 blob 源：直连流不给候选。
    const directOnly = planFor(looseAdapter, {
        pageUrl: `https://${looseHost}/watch`,
        videos: [player({ sources: [`https://cdn.${looseHost}/v.mp4`] })]
    });
    assert.deepStrictEqual(directOnly, []);
    console.log("E 段 OK：兜底声明不丢弃无 ID 候选、不认直连流");
}

{
    // 严格声明允许直连流：只有 http(s) 源也算候选。
    assert.strictEqual(strictAdapter.capture.allowDirectStream, true);
    assert.strictEqual(strictAdapter.capture.requireBlobSource, false);
    const direct = planFor(strictAdapter, {
        videos: [player({ sources: ["https://cdn.example.invalid/v.mp4"] })],
        signals: [{ index: 0, values: ["video_7300000000000000002"] }]
    });
    assert.strictEqual(direct.length, 1);
    assert.strictEqual(direct[0].hasDirectSource, true);
    assert.strictEqual(direct[0].hasBlobSource, false);

    // 没有声明（通道不可用时的降级路径）等价于"只认 blob 源"。
    const degraded = planFor(null, {
        videos: [player({ sources: ["https://cdn.example.invalid/v.mp4"] })],
        signals: [{ index: 0, values: ["video_7300000000000000002"] }]
    });
    assert.deepStrictEqual(degraded, []);
    console.log("F 段 OK：直连流候选只由声明放开");
}

{
    // current-player：两个播放器里只报正在播的那个。
    // 2026-12-05：抖音改成信息流列表（`capture.catalog`）后不再按主播放器过滤，
    // 这里用"同一声明、关掉 catalog"的副本覆盖 current-player 语义本身。
    const singleAdapter = Object.assign({}, strictAdapter, {
        capture: Object.assign({}, strictAdapter.capture, { catalog: false })
    });
    assert.strictEqual(strictAdapter.capture.primarySelection, "current-player");
    const pausedSmall = player({ index: 0, paused: true, rect: { left: 0, top: 0, width: 100, height: 100 } });
    const playing = player({ index: 1, paused: false, currentTime: 12, rect: { left: 0, top: 0, width: 360, height: 640 } });
    const signals = [
        { index: 0, values: ["video_7000000000000000000"] },
        { index: 1, values: ["video_7000000000000000001"] }
    ];
    const primary = planFor(singleAdapter, { videos: [pausedSmall, playing], signals });
    assert.strictEqual(primary.length, 1);
    assert.strictEqual(primary[0].index, 1);
    assert.strictEqual(primary[0].videoId, "7000000000000000001");

    // all：每个播放器各自成为独立候选（维持既有行为）。
    assert.strictEqual(looseAdapter.capture.primarySelection, "all");
    const all = planFor(looseAdapter, {
        pageUrl: `https://${looseHost}/watch`,
        videos: [player({ index: 0 }), player({ index: 1 })]
    });
    assert.strictEqual(all.length, 2);
    assert.deepStrictEqual(all.map(item => item.index), [0, 1]);
    console.log("G 段 OK：current-player 只报正在播的那个，all 全部上报");
}

{
    // 信息流列表（`capture.catalog`，2026-12-05 为抖音精选增补）：卡片容器内每个播放器
    // 都是独立内容，不按主播放器过滤；容器约束由 content-script 采集侧执行。
    assert.strictEqual(logic.adapterCatalog(strictAdapter), true);
    assert.strictEqual(logic.adapterCatalog(looseAdapter), false);
    assert.strictEqual(logic.adapterCatalogContainer(strictAdapter), strictAdapter.capture.catalogContainer);
    assert.strictEqual(logic.adapterCatalogContainer(looseAdapter), "");
    const catalogSignals = [
        { index: 0, values: ["video_7000000000000000010"] },
        { index: 1, values: ["video_7000000000000000011"] },
        { index: 2, values: ["video_7000000000000000012"] }
    ];
    const catalogPlans = planFor(strictAdapter, {
        videos: [
            player({ index: 0 }),
            player({ index: 1, paused: false, currentTime: 30 }),
            player({ index: 2 })
        ],
        signals: catalogSignals
    });
    assert.strictEqual(catalogPlans.length, 3);
    assert.deepStrictEqual(catalogPlans.map(item => item.index), [0, 1, 2]);
    console.log("H 段 OK：信息流列表逐卡上报（catalog 不受 current-player 影响）");

    // 详情页回退（2026-12-05 实测）：`/video/<id>` 的播放器不在卡片容器里，
    // 采集侧传 `catalog: false` 时这里必须回到主播放器语义，否则正在看的视频会丢。
    const detailPlans = planFor(strictAdapter, {
        catalog: false,
        videos: [
            player({ index: 0 }),
            player({ index: 1, paused: false, currentTime: 30 })
        ],
        signals: [
            { index: 0, values: ["video_7000000000000000020"] },
            { index: 1, values: ["video_7000000000000000021"] }
        ]
    });
    assert.strictEqual(detailPlans.length, 1);
    assert.strictEqual(detailPlans[0].index, 1);
    console.log("H 段 OK：详情页回退到主播放器（catalog:false 覆盖声明）");
}

{
    // 有 title 声明时标题由模板渲染；没有 title 声明时保持"从页面取标题"的行为。
    const declared = planFor(strictAdapter, {
        signals: [{ index: 0, values: ["video_7300000000000000003"] }],
        fallbackTitles: { 0: "页面启发式标题" }
    });
    assert.strictEqual(declared.length, 1);
    assert.strictEqual(declared[0].title, logic.adapterCandidateTitle(strictAdapter, {
        description: "页面启发式标题",
        videoId: declared[0].videoId
    }));
    assert.ok(declared[0].title.length > 0);

    const fallbackOnly = planFor(looseAdapter, {
        pageUrl: `https://${looseHost}/watch`,
        fallbackTitles: { 0: "页面启发式标题" }
    });
    assert.strictEqual(fallbackOnly[0].title, "页面启发式标题");

    // 模板渲染为空时退回声明里的兜底文案（由数据渲染，不在代码里写死站点名）。
    const emptyTitle = logic.adapterCandidateTitle(strictAdapter, { videoId: "" });
    assert.strictEqual(emptyTitle, String(strictAdapter.title.fallback).replace("{id}", "").trim());
    console.log("H 段 OK：标题走声明模板，没有声明时用页面标题");
}

{
    // 声明是站点差异的唯一来源：公共代码里不允许出现任何适配器 id。
    const stripComments = text => text.replace(/\/\*[\s\S]*?\*\//g, "").replace(/(^|[^:])\/\/[^\n]*/g, "$1");
    const ids = adapters.map(adapter => String(adapter.id || "")).filter(Boolean);
    assert.ok(ids.length >= 2, "生成物里应有多份声明");
    for (const relative of ["extension/js/content-script.js", "extension/js/background.js"]) {
        const code = stripComments(fs.readFileSync(path.join(repoRoot, relative), "utf8"));
        for (const id of ids) {
            assert.ok(!code.includes(id), `${relative} 里不应出现站点名「${id}」`);
        }
    }
    console.log("I 段 OK：公共代码里没有任何站点名");
}

{
    // 降级路径：声明不可用时 matchAdapter 给 null，通用行为照跑（14 §5.3）。
    const input = {
        pageUrl: `https://${strictHost}/?modal_id=7300000000000000004`,
        videos: [player()],
        signals: [],
        fallbackTitles: {}
    };
    assert.strictEqual(logic.matchAdapter([], strictHost), null);
    assert.strictEqual(logic.matchAdapter(null, strictHost), null);
    const degraded = planFor(null, input);
    assert.strictEqual(degraded.length, 1);
    assert.strictEqual(degraded[0].videoId, "");
    assert.strictEqual(degraded[0].pageUrl, input.pageUrl);
    assert.strictEqual(degraded[0].title, "");

    // 引擎缺少必需能力时宁可什么都不报，也不半途抛错。
    assert.deepStrictEqual(runtime.planAdapterDiscovery(null, strictAdapter, input), []);
    assert.deepStrictEqual(runtime.planAdapterDiscovery({}, strictAdapter, input), []);
    console.log("J 段 OK：声明缺失 / 引擎不完整时按通用行为降级");
}

{
    // 裸流分轨声明（[14 §5.6]）：B 站 PCDN 把音频轨也回成 video/mp4，
    // 只看 MIME 会把音频当视频提交（`output_no_video` 的根因）。
    // 声明按 pathname 匹配 q 码：`-302xx.m4s` 音频、`-300xx` / `-1xxxxx.m4s` 视频。
    const bilibiliAdapter = adapters.find(adapter => adapter.id === "bilibili");
    assert.ok(bilibiliAdapter, "生成物里应有 bilibili 声明");
    assert.strictEqual(bilibiliAdapter.capture?.allowUnboundStream, true, "bilibili 应声明 allowUnboundStream");
    const unboundRoles = bilibiliAdapter.capture?.unboundStreamRoles;
    assert.ok(Array.isArray(unboundRoles) && unboundRoles.length === 2, "bilibili 应声明两条裸流分轨规则");

    const roleCases = [
        ["https://xy180x163x133x118xy.mcdn.bilivideo.cn:8082/upgcxcode/99/91/137649199/137649199_da2-1-30216.m4s?e=1", "audio"],
        ["https://xy180x163x133x118xy.mcdn.bilivideo.cn:8082/upgcxcode/99/91/137649199/137649199_da2-1-30280.m4s", "audio"],
        ["https://xy180x163x133x118xy.mcdn.bilivideo.cn:8082/upgcxcode/99/91/137649199/137649199_da2-1-30016.m4s", "video"],
        ["https://xy180x163x133x118xy.mcdn.bilivideo.cn:8082/upgcxcode/99/91/137649199/137649199_da2x1-1-100110.m4s", "video"]
    ];
    for (const [url, want] of roleCases) {
        assert.strictEqual(logic.unboundStreamRoleOf(bilibiliAdapter, url), want, `裸流分轨：${url} 期望 ${want}`);
    }
    // 未命中返回空串：调用方回退 MIME 推断；未声明该段的适配器同样返回空串。
    assert.strictEqual(logic.unboundStreamRoleOf(bilibiliAdapter, "https://example.invalid/a.mp4"), "");
    assert.strictEqual(logic.unboundStreamRoleOf(looseAdapter, roleCases[0][0]), "");
    // 坏正则不命中也不抛错（桌面端加载期已拦，扩展侧仍防御）。
    assert.strictEqual(logic.unboundStreamRoleOf(
        { capture: { allowUnboundStream: true, unboundStreamRoles: [{ match: "^/(x", role: "audio" }] } },
        "https://example.invalid/x.m4s"
    ), "");
    console.log("K 段 OK：裸流分轨走声明正则，未命中回退 MIME 推断");
}

console.log("Site adapter runtime (declaration-driven discovery) OK");
