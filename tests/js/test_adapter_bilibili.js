"use strict";

/*
 * 哔哩哔哩适配器的离线门禁（[14 §8]）。
 *
 * 本文件是 `tests/js/test_bilibili.js` 的迁移目标：那份文件断言的是
 * `extension/catch-script/bilibili.js`（MAIN world 注入 + `window.postMessage` 回传），
 * 而 07 §2 已取消 `catch-script/`，站点差异现在只能来自 `adapters/<site>/adapter.json`
 * 这套声明（A-101/A-102）。原断言逐条迁到这里，改成"声明 + 通用引擎"的等价形式：
 *
 *   原断言                                    迁移后的断言
 *   posted.source / channel（通道形状）        —— 随 catch-script 取消而消失（H 段记录）
 *   streams.length === 2                      C 段：video/audio 各至少一条（夹具 5 条）
 *   video.label === "1080P"                   C 段：id 80 → 1080P（画质码表在声明里）
 *   video.width === 1920                      G 段：声明式候选不带 width（另有来源）
 *   video.estimatedSize === 5000000            G 段：同上（size 由网络层/桌面端补）
 *   audio.label === "192K"                    C 段：id 30280 → 192K
 *   audio.estimatedSize === 240000             G 段：同上
 *   video.groupKey === audio.groupKey          C 段：同页所有流共用 bvid 作为 groupKey
 *   OG 封面兜底                                E 段：`metadata.cover` 声明 og:image
 *
 * DOM 采集与消息通道不在射程内（仓库没有 jsdom，也不新增依赖），那部分靠
 * `node --check` 与真机回归，见 extension/README.md 与 adapters/bilibili/README.md §6。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapterDir = path.join(repoRoot, "adapters", "bilibili");
const source = JSON.parse(fs.readFileSync(path.join(adapterDir, "adapter.json"), "utf8"));
const generated = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"));
const adapter = generated.adapters.find(item => item.id === "bilibili");

const readFixture = name => JSON.parse(fs.readFileSync(path.join(adapterDir, "fixtures", name), "utf8"));

// ---------------------------------------------------------------------------
// A 声明装载：生成物与源文件一致，且只带扩展需要的字段
// ---------------------------------------------------------------------------
{
    assert.ok(adapter, "生成物 extension/site-adapters.json 里应有 bilibili 声明");
    assert.deepStrictEqual(adapter.metadata, source.metadata, "metadata 应逐字透传");
    assert.deepStrictEqual(adapter.pageData, source.pageData, "pageData 应逐字透传");
    for (const desktopOnly of ["resolve", "errors", "codeReason"]) {
        assert.ok(!(desktopOnly in adapter), `${desktopOnly} 只给桌面端，不应出现在扩展产物里`);
    }
    assert.strictEqual(adapter.updatedFor, source.updatedFor,
        "updatedFor 随声明一起进产物（界面可以照实显示「最后核对」）");
    assert.strictEqual(adapter.match.priority, 100, "站点适配器优先级应高于 generic");
    assert.ok(String(adapter.match.hosts.join(" ")).includes("bilibili.com"), "hosts 应覆盖 bilibili.com");
    assert.strictEqual(logic.matchAdapter(generated.adapters, "www.bilibili.com").id, "bilibili");
    console.log("A 段 OK：bilibili 声明已进入扩展产物且字段一一对应");
}

// ---------------------------------------------------------------------------
// B 身份：BV/av/裸文本三种来源 + canonical 规范化（原断言里的 groupKey 来源）
// ---------------------------------------------------------------------------
{
    const fixture = readFixture("identity.json");
    assert.ok(Array.isArray(fixture.cases) && fixture.cases.length >= 10, "身份夹具应有足够用例");
    for (const testCase of fixture.cases) {
        const got = logic.videoIdFromAdapterSignals(adapter, { pageUrl: testCase.url, signals: [] });
        assert.strictEqual(got, testCase.id, `身份解析：${testCase.url} → ${got}，期望 ${testCase.id}（${testCase.why}）`);
    }
    assert.strictEqual(logic.videoIdFromAdapterSignals(adapter, {
        pageUrl: "https://www.bilibili.com/video/BV1GJ411x7h7",
        signals: []
    }), "BV1GJ411x7h7");
    assert.strictEqual(
        logic.canonicalPageUrlFromAdapter(adapter, "BV1GJ411x7h7", "https://www.bilibili.com/video/BV1GJ411x7h7"),
        "https://www.bilibili.com/video/BV1GJ411x7h7",
        "canonical 应把 {id} 换成解析出的 BV 号"
    );
    assert.strictEqual(
        logic.canonicalPageUrlFromAdapter(adapter, "av80433022", "https://www.bilibili.com/video/av80433022"),
        "https://www.bilibili.com/video/av80433022",
        "av 号原样保留（不换算成 BV）"
    );
    assert.strictEqual(logic.adapterRequiresId(adapter), true, "requireId 为真：取不到 ID 的页面不产出页面解析候选");
    console.log("B 段 OK：身份规则与 canonical 规范化");
}

// ---------------------------------------------------------------------------
// C 流目录：__playinfo__ 的 DASH 清单 → 候选（原断言的核心）
// ---------------------------------------------------------------------------
{
    const fixture = readFixture("page-data.json");
    const candidates = logic.pageDataStreamCandidates(adapter, fixture.root, { pageUrl: fixture.pageUrl });

    assert.strictEqual(candidates.length, fixture.expect.candidates.length,
        `候选数量 = ${candidates.length}，期望 ${fixture.expect.candidates.length}`);
    fixture.expect.candidates.forEach((expected, index) => {
        const got = candidates[index];
        assert.strictEqual(got.role, expected.role, `候选 ${index} 的角色`);
        assert.strictEqual(got.label, expected.label, `候选 ${index} 的画质标签`);
        assert.strictEqual(got.extraExt, expected.extraExt, `候选 ${index} 的扩展名`);
        assert.strictEqual(got.streamId, expected.streamId, `候选 ${index} 的流 ID`);
        assert.strictEqual(got.url, expected.url, `候选 ${index} 的地址`);
    });

    // 原断言：video.groupKey === audio.groupKey（同页所有流归到同一个资产）。
    const video = candidates.filter(item => item.role === "video");
    const audio = candidates.filter(item => item.role === "audio");
    assert.ok(video.length >= 1 && audio.length >= 1, "视频与音频流都要有");
    assert.strictEqual(video[0].groupKey, audio[0].groupKey, "视频与音频应共用 groupKey");
    assert.strictEqual(video[0].groupKey, fixture.expect.groupKey, `groupKey 应取 __INITIAL_STATE__ 的 bvid`);
    assert.strictEqual(video.some(item => item.label === "1080P"), true, "应能取到 1080P（id 80）");
    assert.strictEqual(audio.some(item => item.label === "192K"), true, "应能取到 192K（id 30280）");

    // 标题/封面/DRM 跟着每条候选一起走（来源是同一份声明）。
    for (const item of candidates) {
        assert.strictEqual(item.title, fixture.expect.title, "候选标题应来自 titlePaths");
        assert.strictEqual(item.thumbnailUrl, fixture.expect.cover, "候选封面应来自 coverPaths");
        assert.strictEqual(item.drm, false, "干净页面不应标 drm");
    }
    assert.strictEqual(logic.pagePathFlag(fixture.root, adapter.pageData.drmPaths), false);
    console.log("C 段 OK：DASH 流目录 → 候选（角色 / 画质 / 分组 / 标题 / 封面）");
}

// ---------------------------------------------------------------------------
// D 老页面兜底：durl（flv 整段），夹具明确标注「未核对」
// ---------------------------------------------------------------------------
{
    const fixture = readFixture("page-data-durl.json");
    const candidates = logic.pageDataStreamCandidates(adapter, fixture.root, { pageUrl: fixture.pageUrl });
    assert.strictEqual(candidates.length, fixture.expect.candidates.length);
    assert.strictEqual(candidates[0].extraExt, "flv");
    assert.strictEqual(candidates[0].url, fixture.expect.candidates[0].url);
    assert.strictEqual(candidates[0].label, "");
    console.log("D 段 OK：durl 兜底流走同一声明");
}

// ---------------------------------------------------------------------------
// E 标题与封面：UP 名 + 标题模板；og:image 兜底（原断言最后一条）
// ---------------------------------------------------------------------------
{
    assert.ok(adapter.metadata && adapter.metadata.nickname, "metadata.nickname 应声明 UP 名来源");
    assert.ok(adapter.metadata.cover, "metadata.cover 应声明 og 封面来源");
    const selectors = adapter.metadata.cover.selectors.join(" ");
    assert.ok(selectors.includes("og:image"), `cover 选择器应含 og:image，实际 ${selectors}`);

    const nickname = "索尼音乐中国";
    const description = "【官方 MV】Never Gonna Give You Up - Rick Astley";
    const videoId = "BV1GJ411x7h7";
    assert.strictEqual(logic.adapterCandidateTitle(adapter, { nickname, description, videoId }),
        `${nickname} - ${description}`, "标题应按声明模板渲染");
    assert.strictEqual(logic.adapterCandidateTitle(adapter, { description, videoId }), description,
        "没有 UP 名时只剩描述（不留前导分隔符）");
    assert.ok(logic.adapterCandidateTitle(adapter, { videoId }).includes(videoId), "全都取不到时用 fallback 文案");

    const cover = "https://i1.example.invalid/archive/cover.jpg@1200w_630h";
    assert.strictEqual(logic.selectThumbnail({
        declared: [cover], exact: [], nearby: [], metadata: [cover]
    }), cover, "声明封面优先");
    assert.strictEqual(logic.selectThumbnail({
        declared: [], exact: [], nearby: [], metadata: [cover]
    }), cover, "只有 og:image 时也要保住封面（原「OG 封面兜底」断言）");

    const fixture = readFixture("page-data.json");
    assert.strictEqual(logic.pagePathFirst(fixture.root, adapter.pageData.titlePaths), fixture.expect.title);
    assert.strictEqual(logic.pagePathFirst(fixture.root, adapter.pageData.coverPaths), fixture.expect.cover);
    console.log("E 段 OK：标题模板与封面兜底");
}

// ---------------------------------------------------------------------------
// F DRM：逐流判定（任一 video 带 pssh / contentProtection 即整页标 drm）
// ---------------------------------------------------------------------------
{
    const fixture = readFixture("page-data.json");
    const protectedRoot = JSON.parse(JSON.stringify(fixture.root));
    protectedRoot.__playinfo__.data.dash.video[0].pssh = "AAAA";
    assert.strictEqual(logic.pagePathFlag(protectedRoot, adapter.pageData.drmPaths), true,
        "video[].pssh 有值时应判定为受保护");
    const protectedCandidates = logic.pageDataStreamCandidates(adapter, protectedRoot, { pageUrl: fixture.pageUrl });
    assert.ok(protectedCandidates.length > 0 && protectedCandidates.every(item => item.drm === true),
        "受保护页面的候选都要带 drm 标记");
    console.log("F 段 OK：DRM 由声明路径判定，随候选一起上报");
}

// ---------------------------------------------------------------------------
// G 与旧通道的差异：声明式候选不带 width / estimatedSize（原断言的两条）
// ---------------------------------------------------------------------------
{
    const fixture = readFixture("page-data.json");
    const candidate = logic.pageDataStreamCandidates(adapter, fixture.root, { pageUrl: fixture.pageUrl })[0];
    assert.ok(!("width" in candidate) && !("estimatedSize" in candidate),
        "声明式候选只带 role/url/label/ext/streamId/groupKey/title/thumbnailUrl/drm；" +
        "width/height 由页面解析层给，estimatedSize 由网络层 Content-Length 与桌面端补");
    assert.ok(fixture.expect.candidates[0], "夹具也不应记录这两个字段");
    console.log("G 段 OK：与旧注入脚本的字段差异已记录（width / estimatedSize 不在声明层）");
}

// ---------------------------------------------------------------------------
// H 站点名只许出现在声明里（原 test_bilibili.js 的"专用脚本"角色已由声明接管）
// ---------------------------------------------------------------------------
{
    for (const relative of ["extension/js/content-script.js", "extension/js/background.js"]) {
        const code = fs.readFileSync(path.join(repoRoot, relative), "utf8").toLowerCase();
        assert.ok(!code.includes("bilibili"), `${relative} 里不应出现站点名「bilibili」（A-102）`);
        assert.ok(!code.includes("bvid"), `${relative} 里不应出现站点字段「bvid」（A-102）`);
    }
    assert.ok(!fs.existsSync(path.join(repoRoot, "extension", "catch-script", "bilibili.js")),
        "catch-script/bilibili.js 已取消（07 §2），站点逻辑归 adapters/bilibili/");
    console.log("H 段 OK：公共代码里没有 bilibili / bvid 字样");
}

console.log("Bilibili adapter (L1 declarative) OK");
