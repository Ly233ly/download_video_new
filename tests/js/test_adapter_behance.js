"use strict";

/*
 * Behance 适配器的离线门禁（[14 §8]，契约 A-112）。
 *
 * 本文件只测 **L1 声明 + 通用引擎** 能覆盖的部分：声明装载、身份规则与 canonical、
 * capture 字段（多视频全量、直链、裸流不再放行）、标题模板与元数据来源。
 * 真实页面里 Behance 的作品视频是内嵌的 Vimeo / Adobe CCV 播放器帧（不是 Behance 原生
 * `<video>`），播放器自己的清单/标题由帧内适配器的 `pageData` 负责；本文件不模拟那个通道。
 *
 * 依据（2026-12-04 用 headless Chromium 取回的真实作品页存档核对，见 README）：
 *   - 页面里 `.mp4` 0 次、`<video>` 播放器 0 个（只有 2 处自定义标签 `<videoCopy>`），
 *     所以不声明 `capture.containers`，也不声明 `pageData`（`__INITIAL_STATE__` 0 次）；
 *   - `og:title` / `og:image` / `twitter:title` / `twitter:image` 各 1 次，
 *     `og:description` 0 次（故 metadata 不声明 description 的 og:description 选择器）；
 *   - 两个视频帧 `player.vimeo.com/video/1125905459`、`/1133527558`；2026-12-05 起内嵌
 *     CCV 帧（`www-ccv.adobe.io`）也归 `adapters/ccv/`，本页裸分片按 B-205 默认隐藏。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapterDir = path.join(repoRoot, "adapters", "behance");
const source = JSON.parse(fs.readFileSync(path.join(adapterDir, "adapter.json"), "utf8"));
const generated = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"));
const adapter = generated.adapters.find(item => item.id === "behance");

const readFixture = name => JSON.parse(fs.readFileSync(path.join(adapterDir, "fixtures", name), "utf8"));

// ---------------------------------------------------------------------------
// A 声明装载：生成物与源文件一致，且只带扩展需要的字段
// ---------------------------------------------------------------------------
{
    assert.ok(adapter, "生成物 extension/site-adapters.json 里应有 behance 声明（先跑 build/gen-site-adapters.ps1）");
    assert.deepStrictEqual(adapter.metadata, source.metadata, "metadata 应逐字透传");
    assert.strictEqual(adapter.pageData, undefined, "Behance 没有可解析的内联 JSON，不应凭空多出 pageData");
    for (const desktopOnly of ["resolve", "errors", "codeReason"]) {
        assert.ok(!(desktopOnly in adapter), `${desktopOnly} 只给桌面端，不应出现在扩展产物里`);
    }
    assert.strictEqual(adapter.updatedFor, source.updatedFor, "updatedFor 随声明一起进产物");
    assert.strictEqual(adapter.match.priority, 100, "站点适配器优先级应高于 generic");
    assert.deepStrictEqual(source.match.hosts, ["behance.net", "www.behance.net"],
        "hosts 只覆盖裸域与 www 两个主机（不写协议/路径）");
    for (const host of ["www.behance.net", "behance.net", "WWW.BEHANCE.NET",
        "www.behance.net:443", "www.behance.net."]) {
        assert.strictEqual(logic.matchAdapter(generated.adapters, host)?.id, "behance", `${host} 应命中 Behance`);
    }
    for (const host of ["notbehance.net", "behance.net.evil.test", "www.behance.net.evil.test"]) {
        assert.notStrictEqual(logic.matchAdapter(generated.adapters, host)?.id, "behance", `${host} 不应命中 Behance`);
    }
    assert.strictEqual(
        Object.prototype.hasOwnProperty.call(adapter.capture, "allowUnboundStream"), false,
        "2026-12-05 起不再放行网络层裸流：内嵌帧清单由子帧 pageData 采集，本页裸分片按 B-205 默认隐藏",
    );
    assert.deepStrictEqual(Object.keys(adapter.capture).sort(),
        ["allowDirectStream", "primarySelection", "requireBlobSource"],
        "capture 只保留直链/主选择/非 blob-only 三项，裸流字段已移除");
    console.log("A 段 OK：behance 声明已进入扩展产物且字段一一对应（无 allowUnboundStream）");
}

// ---------------------------------------------------------------------------
// B 身份：作品页地址 → 作品 ID + canonical 规范化
// ---------------------------------------------------------------------------
{
    const fixture = readFixture("identity.json");
    assert.ok(Array.isArray(fixture.cases) && fixture.cases.length >= 10, "身份夹具应有足够用例（含负例）");
    for (const testCase of fixture.cases) {
        const got = logic.videoIdFromAdapterSignals(adapter, { pageUrl: testCase.url, signals: [] });
        assert.strictEqual(got, testCase.id,
            `身份解析：${testCase.url} → ${got}，期望 ${testCase.id}（${testCase.why}）`);
    }
    assert.strictEqual(
        logic.canonicalPageUrlFromAdapter(adapter, "238756213", "https://www.behance.net/gallery/238756213/Figure-F03"),
        "https://www.behance.net/gallery/238756213/",
        "canonical 应把 {id} 换成解析出的作品 ID，并带尾斜杠"
    );
    assert.strictEqual(
        logic.canonicalPageUrlFromAdapter(adapter, "", "https://www.behance.net/search"),
        "https://www.behance.net/search",
        "没有 ID 时原样退回页面地址"
    );
    assert.strictEqual(logic.adapterRequiresId(adapter), false,
        "requireId 为假：取不到作品 ID 的页面仍可产出通用候选（内嵌帧清单靠子帧 pageData）");
    console.log("B 段 OK：身份规则、canonical 与 requireId");
}

// ---------------------------------------------------------------------------
// C capture：同页多视频全量保留、直链放宽、不再放行裸流（[14 §5.1、§5.6]）
// ---------------------------------------------------------------------------
{
    assert.deepStrictEqual(adapter.capture, source.capture, "capture 应逐字透传");
    assert.strictEqual(adapter.capture.primarySelection, "all",
        "同一作品页可能有多个视频，不能只取\"当前播放器\"一个（primarySelection 非法值会回退 all）");
    assert.strictEqual(logic.adapterPrimarySelection(adapter), "all");
    const videos = [
        { index: 0, readyState: 4, duration: 91, currentTime: 1, paused: false, rect: { width: 960, height: 540, left: 0, top: 0 }, viewport: { width: 1440, height: 900 } },
        { index: 1, readyState: 4, duration: 42, currentTime: 0, paused: true, rect: { width: 960, height: 540, left: 0, top: 0 }, viewport: { width: 1440, height: 900 } }
    ];
    assert.strictEqual(logic.selectPrimaryVideoIndex(adapter, videos), -1,
        "primarySelection=all 时不做主播放器过滤（-1 表示不按 primary 选）");

    assert.strictEqual(logic.adapterAllowsCapture(adapter, { hasBlobSource: false, hasDirectSource: true }), true,
        "allowDirectStream：http(s) 直链媒体应被接受（Behance 不是 blob-only 站点）");
    assert.strictEqual(logic.adapterAllowsCapture(adapter, { hasBlobSource: true, hasDirectSource: false }), true,
        "requireBlobSource=false：blob 源同样接受");
    assert.strictEqual(logic.adapterAllowsCapture(adapter, { hasBlobSource: false, hasDirectSource: false }), false,
        "两个源都没有时不产生候选");

    assert.strictEqual(
        Object.prototype.hasOwnProperty.call(source.capture, "allowUnboundStream"), false,
        "源码不得再声明 allowUnboundStream：内嵌帧清单由子帧 pageData 采集，本页裸分片按 B-205 默认隐藏");
    assert.strictEqual(
        Object.prototype.hasOwnProperty.call(adapter.capture, "allowUnboundStream"), false,
        "生成物同样不得携带裸流放行字段");
    // 内嵌帧里的媒体请求没有页面元数据可依；裸流不再放行后 role/groupKey 也不再由
    // `network:<tabId>:<hostname>` 补齐（background.js 仍按 B-205 隐藏），声明层不需要
    // unboundStreamRoles。
    assert.strictEqual(adapter.capture.unboundStreamRoles, undefined,
        "没有核对过 Vimeo/CCV CDN 的轨道命名规则，且裸流已不放行，不声明裸流分轨");
    console.log("C 段 OK：多视频全量、直链放宽，裸流字段已移除（默认隐藏、不可提交）");
}

// ---------------------------------------------------------------------------
// D 标题与元数据：og:title / og:image 来源，og:description 不存在故不声明
// ---------------------------------------------------------------------------
{
    assert.ok(adapter.metadata && adapter.metadata.description, "metadata.description 应声明标题来源");
    assert.ok(adapter.metadata.description.selectors.join(" ").includes("og:title"),
        "标题来源应含 og:title（真实存档里 content=\"Figure | F.03\"）");
    assert.strictEqual(adapter.metadata.description.attribute, "content", "og:title 取 content 属性");
    assert.ok(adapter.metadata.cover, "metadata.cover 应声明封面来源");
    assert.ok(adapter.metadata.cover.selectors.join(" ").includes("og:image"),
        "封面来源应含 og:image（真实存档里是 mir-s3-cdn-cf.behance.net 的 PNG）");
    assert.strictEqual(adapter.metadata.cover.attribute, "content");
    assert.ok(!JSON.stringify(adapter.metadata).includes("og:description"),
        "og:description 在真实页面出现 0 次，按“找不到就不要声明”不写");

    assert.strictEqual(
        logic.adapterCandidateTitle(adapter, { description: "Figure | F.03", videoId: "238756213" }),
        "Figure | F.03", "标题按 {description} 模板渲染");
    const fallbackTitle = logic.adapterCandidateTitle(adapter, { videoId: "238756213" });
    assert.ok(fallbackTitle.includes("238756213"), `取不到 og:title 时用 fallback 文案（实际 ${fallbackTitle}）`);
    console.log("D 段 OK：标题模板与 og 元数据来源");
}

// ---------------------------------------------------------------------------
// E 与通用路径的差异：直链放宽、裸流不再放行，且不把站点知识写进公共代码（A-102）
// ---------------------------------------------------------------------------
{
    const generic = generated.adapters.find(item => item.id === "generic");
    assert.strictEqual(generic.capture.allowUnboundStream, undefined, "generic 仍是 blob-only 兜底（[14 §5.6] 不许放宽）");
    assert.strictEqual(generic.capture.allowDirectStream, false);
    assert.strictEqual(generic.capture.requireBlobSource, true);
    assert.strictEqual(
        Object.prototype.hasOwnProperty.call(adapter.capture, "allowUnboundStream"), false,
        "Behance 与 generic 的“裸流不算正式候选”口径一致，不再往放宽方向走");

    for (const relative of ["extension/js/content-script.js", "extension/js/background.js",
        "extension/js/eagle-bridge-candidate-logic.js"]) {
        const code = fs.readFileSync(path.join(repoRoot, relative), "utf8").toLowerCase();
        assert.ok(!code.includes("behance"), `${relative} 里不应出现站点名「behance」（A-102）`);
    }
    assert.ok(!fs.existsSync(path.join(repoRoot, "extension", "catch-script", "behance.js")),
        "站点逻辑只能待在 adapters/behance/，不许新增 catch-script");
    console.log("E 段 OK：与通用路径的差异都在声明里，公共代码无站点名");
}

console.log("Behance adapter (L1 declarative) OK");
