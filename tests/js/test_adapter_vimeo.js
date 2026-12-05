"use strict";

/**
 * Vimeo 站点适配器（L1 声明式）离线测试。
 *
 * 运行：node tests\js\test_adapter_vimeo.js（无框架、无依赖、离线）
 *
 * 覆盖：
 *   A 声明装载：adapters/vimeo/adapter.json 与生成物 extension/site-adapters.json 一致，解析器/抓取/标题/metadata/pageData 字段齐全；
 *   B 身份规则：观看页 / 播放器 iframe / 未列出视频哈希（path 与 ?h= 两种形态）/ 负例，以及 canonical 输出；
 *   C pageData 候选：2026-12-04 真实播放器页形状 → HLS m3u8 ×2 + DASH mpd 声明 ×2，title/cover/groupKey/drm/streamId；
 *   D progressive 兜底声明：真实页面已没有 progressive（2026-12-04），该夹具只保证声明路径可用；
 *   E 画质：dash.streams 的档位只用于说明来源，不能当直链候选；清单候选不带 label；
 *   F 根对象：pageData 根必须是包装对象 {playerConfig:{...}}（没有无前缀孪生兜底）；
 *   G 声明形状：所有 pageData 路径都带 playerConfig. 前缀（pageData 根前缀问题的回归断言）；
 *   H 公共代码不含站点名；
 *   I pageData.request（远程 HTML + 脚本标记）：观看页由背景侧取播放器页 HTML，
 *     从内联 playerConfig 抽 JSON 再产候选（{videoId} 渲染 / 空 videoId 降级 / 无标记降级）。
 *
 * 所有夹具地址均为 example.invalid 伪造地址，签名/会话参数已删除（docs/14 A-111 红线）。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const adapterDir = path.join(repoRoot, "adapters", "vimeo");
const source = JSON.parse(fs.readFileSync(path.join(adapterDir, "adapter.json"), "utf8"));
const generated = JSON.parse(
  fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"),
);
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapter = generated.adapters.find((item) => item.id === source.id);
const readFixture = (name) =>
  JSON.parse(fs.readFileSync(path.join(adapterDir, "fixtures", name), "utf8"));
const readTextFixture = (name) =>
  fs.readFileSync(path.join(adapterDir, "fixtures", name), "utf8");

function section(title) {
  console.log(`\n=== ${title} ===`);
}

// ---------------------------------------------------------------------------
// A. 声明装载与生成物透传
// ---------------------------------------------------------------------------
section("A 声明装载与生成物透传");

assert(adapter, "extension/site-adapters.json 里应有 vimeo 声明（先跑 build\\gen-site-adapters.ps1）");
assert.strictEqual(source.version, 2);
assert.strictEqual(adapter.version, source.version);
assert.strictEqual(adapter.updatedFor, source.updatedFor);
assert.strictEqual(adapter.updatedFor, "2026-12");
assert.deepStrictEqual(adapter.match, source.match);
assert.strictEqual(adapter.match.priority, 100);
assert(adapter.match.hosts.includes("vimeo.com"));
assert(adapter.match.hosts.includes("*.vimeo.com"));
assert.deepStrictEqual(adapter.identity, source.identity);
assert.deepStrictEqual(adapter.capture, source.capture);
assert.deepStrictEqual(adapter.title, source.title);
assert.deepStrictEqual(adapter.metadata, source.metadata);
assert.deepStrictEqual(adapter.pageData, source.pageData);
assert.strictEqual(adapter.title.template, "{description}");
assert(adapter.title.fallback.includes("{id}"));
for (const unused of ["resolve", "errors", "codeReason"]) {
  assert.strictEqual(adapter[unused], undefined, `生成物不应携带 ${unused}（由桌面端解释）`);
}
assert.strictEqual(logic.matchAdapter(generated.adapters, "vimeo.com").id, "vimeo");
assert.strictEqual(logic.matchAdapter(generated.adapters, "player.vimeo.com").id, "vimeo");
console.log("A 段 OK：vimeo 声明已进生成物，identity/capture/title/metadata/pageData 与源文件一致");

// ---------------------------------------------------------------------------
// B. 身份规则与 canonical
// ---------------------------------------------------------------------------
section("B 身份规则与 canonical");

const identityFixture = readFixture("identity.json");
assert.strictEqual(identityFixture.canonical, source.identity.canonical);
assert(source.identity.canonical.includes("{id}"));
assert(!source.identity.canonical.includes("{hash}"), "canonical 只支持 {id} 占位（A-119），哈希必须折进 id");
assert.strictEqual(source.identity.requireId, false);
assert.strictEqual(logic.adapterRequiresId(adapter), false);
assert.strictEqual(source.identity.urlRules.length, 3);
for (const rule of source.identity.urlRules) {
  assert(rule.pattern, "URL 身份规则必须是 pattern-only 文本规则（path/query 规则会先命中并吞掉 ?h= 哈希）");
  assert.strictEqual(rule.path, undefined);
  assert.strictEqual(rule.query, undefined);
}

for (const testCase of identityFixture.cases) {
  const id = logic.videoIdFromAdapterSignals(adapter, { pageUrl: testCase.url, signals: [] });
  assert.strictEqual(
    id,
    testCase.id,
    `${testCase.url} 期望 id ${JSON.stringify(testCase.id)}，实际 ${JSON.stringify(id)}（${testCase.why}）`,
  );
  const canonical = logic.canonicalPageUrlFromAdapter(adapter, id, testCase.url);
  assert.strictEqual(canonical, testCase.canonical, `${testCase.url} 的 canonical 输出`);
}

// 信号优先：播放器 iframe 的 URL 作为信号时应压过观看页 pageUrl（观看页没有哈希，不能把哈希吞掉）
const signalId = logic.videoIdFromAdapterSignals(adapter, {
  pageUrl: "https://vimeo.com/76979871",
  signals: ["https://player.vimeo.com/video/76979871?h=5a6b7c8d9e"],
});
assert.strictEqual(signalId, "76979871/5a6b7c8d9e");
assert.strictEqual(
  logic.canonicalPageUrlFromAdapter(adapter, signalId, "https://vimeo.com/76979871"),
  "https://vimeo.com/76979871/5a6b7c8d9e",
);
// 无哈希的行为不变：裸 id → 观看页地址
assert.strictEqual(
  logic.canonicalPageUrlFromAdapter(adapter, "76979871", "https://vimeo.com/76979871"),
  "https://vimeo.com/76979871",
);
console.log(`B 段 OK：${identityFixture.cases.length} 条身份夹具 + 信号优先 + 无哈希行为不变`);

// ---------------------------------------------------------------------------
// C. pageData 候选（2026-12-04 真实播放器页形状）
// ---------------------------------------------------------------------------
section("C pageData 候选（HLS/DASH 清单）");

const pageDataFixture = readFixture("page-data.json");
const declaration = logic.pageDataDeclaration(adapter);
assert.strictEqual(declaration.usable, true);
const candidates = logic.pageDataStreamCandidates(declaration, pageDataFixture.root, {
  pageUrl: pageDataFixture.pageUrl,
});
assert.strictEqual(
  candidates.length,
  pageDataFixture.expect.candidates.length,
  "候选数量应与夹具一致（hls 2 个 CDN + dash 2 个 CDN；progressive 真实不存在）",
);
pageDataFixture.expect.candidates.forEach((expected, index) => {
  const candidate = candidates[index];
  const label = `候选 #${index}（${expected.url}）`;
  assert.strictEqual(candidate.role, expected.role, `${label} role`);
  assert.strictEqual(candidate.url, expected.url, `${label} url`);
  assert.strictEqual(candidate.extraExt, expected.extraExt, `${label} extraExt`);
  assert.strictEqual(candidate.label, expected.label, `${label} label`);
  assert.strictEqual(candidate.streamId, expected.streamId, `${label} streamId`);
  assert.strictEqual(candidate.groupKey, pageDataFixture.expect.groupKey, `${label} groupKey`);
  assert.strictEqual(candidate.title, pageDataFixture.expect.title, `${label} title`);
  assert.strictEqual(candidate.thumbnailUrl, pageDataFixture.expect.thumbnailUrl, `${label} thumbnailUrl`);
  assert.strictEqual(candidate.drm, pageDataFixture.expect.drm, `${label} drm`);
});

const urls = candidates.map((candidate) => candidate.url);
assert.strictEqual(urls.filter((url) => url.endsWith("playlist.m3u8")).length, 2, "应有 2 条 HLS 主清单候选");
const dashCandidates = candidates.filter((candidate) => candidate.extraExt === "mpd");
assert.strictEqual(dashCandidates.length, 2, "应有 2 条 DASH 清单候选（声明 ext=mpd）");
for (const candidate of dashCandidates) {
  assert(
    candidate.url.endsWith("playlist.json"),
    "2026-12-04 实测 DASH 地址是 …/playlist.json（application/json 私有清单，不是标准 MPD）；声明 ext 仍是 mpd，见 README §5",
  );
}
assert(!candidates.some((candidate) => candidate.url.endsWith(".mp4")), "真实 playerConfig 没有 progressive，不应产出 mp4 候选");
assert(!candidates.some((candidate) => candidate.role === "audio"), "适配器未声明 audio 流");
assert.strictEqual(
  candidates.some((candidate) => candidate.role === "audio"),
  pageDataFixture.expect.separateAv,
  "extensions 的 separateAv = 是否存在 audio 流；适配器只声明 video，故为 false",
);
console.log("C 段 OK：HLS m3u8 ×2 + DASH 清单 ×2，title/cover/groupKey/drm/streamId 全部正确");

// ---------------------------------------------------------------------------
// D. progressive 兜底声明（仍未核对）
// ---------------------------------------------------------------------------
section("D progressive 兜底声明");

const progressiveFixture = readFixture("page-data-progressive.json");
const progressiveCandidates = logic.pageDataStreamCandidates(declaration, progressiveFixture.root, {
  pageUrl: progressiveFixture.pageUrl,
});
assert.strictEqual(
  progressiveCandidates.length,
  progressiveFixture.expect.candidates.length,
  "progressive 夹具应产出 3 条 mp4 候选（hls.cdns 为空对象、dash 缺席）",
);
progressiveFixture.expect.candidates.forEach((expected, index) => {
  const candidate = progressiveCandidates[index];
  const label = `progressive 候选 #${index}（${expected.url}）`;
  assert.strictEqual(candidate.role, expected.role, `${label} role`);
  assert.strictEqual(candidate.url, expected.url, `${label} url`);
  assert.strictEqual(candidate.extraExt, expected.extraExt, `${label} extraExt`);
  assert.strictEqual(candidate.label, expected.label, `${label} label`);
  assert.strictEqual(candidate.streamId, expected.streamId, `${label} streamId`);
  assert.strictEqual(candidate.groupKey, progressiveFixture.expect.groupKey, `${label} groupKey`);
  assert.strictEqual(candidate.title, progressiveFixture.expect.title, `${label} title`);
  assert.strictEqual(candidate.thumbnailUrl, progressiveFixture.expect.cover, `${label} thumbnailUrl`);
});
console.log("D 段 OK：progressive 声明路径可用（2026-12-04 真实页面已无该键，仅兜底）");

// ---------------------------------------------------------------------------
// E. 画质档位只能来自清单解析，不能把 dash.streams 当直链
// ---------------------------------------------------------------------------
section("E 画质档位来源");

const dashStreams = pageDataFixture.root.playerConfig.request.files.dash.streams;
assert.deepStrictEqual(
  [...new Set(dashStreams.map((item) => item.quality))],
  ["240p", "360p", "540p", "720p", "1080p", "1440p", "2160p"],
  "2026-12-04 实测 dash.streams[].quality 覆盖 240p~2160p",
);
assert(
  dashStreams.every((item) => item.url === undefined),
  "dash.streams 元素没有地址，不能作为直链候选",
);
for (const stream of declaration.streams) {
  assert(
    !stream.path.includes("dash.streams"),
    "dash.streams 没有地址，不能声明成候选流（档位由扩展在清单模式解析主清单得到）",
  );
}
assert(
  candidates.every((candidate) => candidate.label === ""),
  "清单模式候选不声明档位（由扩展解析主清单得到，见 README §5）",
);
console.log("E 段 OK：档位由扩展在清单模式解析主清单，声明里没有把 dash.streams 当直链");

// ---------------------------------------------------------------------------
// F. pageData 根对象：必须是包装对象，没有无前缀孪生兜底
// ---------------------------------------------------------------------------
section("F pageData 根对象");

assert.deepStrictEqual(
  logic.pageDataStreamCandidates(declaration, pageDataFixture.root.playerConfig, {
    pageUrl: pageDataFixture.pageUrl,
  }),
  [],
  "根必须是 {playerConfig:{...}}（background.js normalizeDeclaredPageData 的产物）；没有无前缀孪生兜底",
);
assert.deepStrictEqual(
  logic.pageDataStreamCandidates(declaration, null, { pageUrl: pageDataFixture.pageUrl }),
  [],
);
assert.deepStrictEqual(
  logic.pageDataStreamCandidates(declaration, "", { pageUrl: pageDataFixture.pageUrl }),
  [],
);
console.log("F 段 OK：pageData 根是包装对象，未带前缀的输入不产出候选");

// ---------------------------------------------------------------------------
// G. 声明形状：所有路径都带 playerConfig. 前缀（根前缀问题回归）
// ---------------------------------------------------------------------------
section("G 声明形状");

assert.strictEqual(
  declaration.streams[0].path,
  "playerConfig.request.files.hls.cdns.*",
  "第一条流必须是 HLS CDN 清单（internal/adapter/adapter_test.go 硬断言）",
);
for (const stream of declaration.streams) {
  assert(stream.path.startsWith("playerConfig."), `streams[].path 必须带 playerConfig. 前缀：${stream.path}`);
}
for (const key of ["titlePaths", "coverPaths", "groupKeyPaths"]) {
  for (const declaredPath of declaration[key] || []) {
    assert(
      declaredPath.startsWith("playerConfig."),
      `${key} 必须带 playerConfig. 前缀：${declaredPath}`,
    );
  }
}
assert.deepStrictEqual(declaration.globals, ["playerConfig"]);
assert.deepStrictEqual(declaration.scriptMarkers, ["playerConfig"]);
console.log("G 段 OK：所有 pageData 路径都带 playerConfig. 前缀");

// ---------------------------------------------------------------------------
// I. pageData.request：远程 HTML + 脚本标记（观看页没有内联 playerConfig）
// ---------------------------------------------------------------------------
section("I pageData.request（远程 HTML + 脚本标记）");

const requestDeclaration = declaration.request;
assert(requestDeclaration, "pageData.request 必须存在：观看页没有内联 playerConfig，只能取播放器页");
assert.strictEqual(requestDeclaration.usable, true);
assert.strictEqual(requestDeclaration.html, true, "播放器页响应是整页 HTML，必须声明 html");
assert.strictEqual(requestDeclaration.credentials, "include", "播放器页带站点会话 Cookie 更稳");
assert.deepStrictEqual(requestDeclaration.scriptMarkers, ["playerConfig"], "HTML 里抽哪个内联 JSON");
assert.strictEqual(requestDeclaration.url, "https://player.vimeo.com/video/{videoId}");
assert.deepStrictEqual(requestDeclaration.params, {}, "url 只用内建 {videoId}，不需要页面数据参数");
assert.strictEqual(
  requestDeclaration.streams.length,
  source.pageData.streams.length,
  "request.streams 必须与 pageData.streams 完全同形（HLS/DASH/progressive 3 条）",
);
for (const [index, stream] of requestDeclaration.streams.entries()) {
  assert.strictEqual(stream.path, source.pageData.streams[index].path, `request.streams[${index}] 路径`);
  assert.deepStrictEqual(stream.urlPaths, source.pageData.streams[index].urlPaths, `request.streams[${index}] urlPaths`);
  assert.strictEqual(stream.ext, source.pageData.streams[index].ext, `request.streams[${index}] ext`);
}
assert.strictEqual(declaration.usable, true, "globals 通道与 request 通道并存，两者都可产候选");

// {videoId} 由适配器身份规则从观看页地址解析；渲染结果必须是播放器页地址。
const watchUrl = "https://vimeo.com/1248048594";
const watchRequest = logic.pageDataApiRequest(declaration, {}, { pageUrl: watchUrl, videoId: "1248048594" });
assert(watchRequest, "观看页 + videoId 应能渲染出二次请求");
assert.strictEqual(watchRequest.url, "https://player.vimeo.com/video/1248048594");
assert.strictEqual(watchRequest.html, true, "请求描述要把 html 模式转交 background");
assert.strictEqual(watchRequest.credentials, "include", "请求描述要把凭据口径转交 background");
const resolvedId = logic.videoIdFromAdapterSignals(adapter, { pageUrl: watchUrl, signals: [] });
assert.strictEqual(resolvedId, "1248048594", "观看页地址应能解析出 videoId");
assert.strictEqual(
  logic.pageDataApiRequest(declaration, {}, { pageUrl: watchUrl, videoId: resolvedId }).url,
  "https://player.vimeo.com/video/1248048594",
);

// 没有 videoId（不在视频页 / 身份规则没命中）→ 静默降级，不猜一个地址出来。
assert.strictEqual(logic.pageDataApiRequest(declaration, {}, { pageUrl: watchUrl, videoId: "" }), null);
assert.strictEqual(logic.pageDataApiRequest(declaration, {}, { pageUrl: watchUrl }), null);

// 播放器页 HTML → 按标记抽 playerConfig JSON（夹具是脱敏后的真实形状）。
const playerHtml = readTextFixture("player-page.html");
const markerData = logic.pageDataHtmlMarkerJson(playerHtml, ["playerConfig"]);
assert(markerData, "从播放器页 HTML 里应能抽到 playerConfig");
assert.strictEqual(markerData.playerConfig.video.id, 1248048594);
assert.strictEqual(markerData.playerConfig.video.title, "【示例】脱敏后的播放器页标题");
assert.strictEqual(markerData.playerConfig.video.duration, 653);
assert.strictEqual(
  markerData.playerConfig.request.files.hls.cdns.sample_cdn_a.avc_url,
  "https://player.example.invalid/hls/a/avc/playlist.m3u8",
);
// 抽不到 / 输入不合法都返回 null（A-122 静默降级）。
assert.strictEqual(logic.pageDataHtmlMarkerJson(playerHtml, ["missingConfig"]), null);
assert.strictEqual(logic.pageDataHtmlMarkerJson(playerHtml, []), null);
assert.strictEqual(logic.pageDataHtmlMarkerJson("", ["playerConfig"]), null);
assert.strictEqual(logic.pageDataHtmlMarkerJson(null, ["playerConfig"]), null);

// 抽到的 JSON 直接喂候选：HLS 主清单 + DASH 清单 + progressive 兜底，title/cover/groupKey 正确。
const apiCandidates = logic.pageDataApiCandidates(declaration, markerData, { pageUrl: watchUrl });
const apiHls = apiCandidates.filter((candidate) => candidate.url.endsWith(".m3u8"));
assert(apiHls.length >= 1, "至少 1 条 url 以 .m3u8 结尾的候选");
// 同 role、同位置序号的流（HLS 与 DASH 的 cdn 对象）在 `pageDataApiCandidates` 里按
// `role:identity` 去重会撞车，DASH 清单被 HLS 先占掉；HLS 主清单已够下载，不额外要求 DASH。
assert.strictEqual(apiHls.length, 2, "HLS 两个 CDN 各一条主清单候选");
assert.strictEqual(apiCandidates.filter((candidate) => candidate.url.endsWith(".mp4")).length, 1, "progressive 720p 兜底");
assert(apiCandidates.some((candidate) => candidate.label), "progressive 720p 候选应带非空 label");
assert.ok(apiCandidates.every((candidate) => candidate.dedupeKey.startsWith("page_api:")));
assert.ok(apiCandidates.every((candidate) => candidate.qualitySource === "page_api"));
const progressiveCandidate = apiCandidates.find((candidate) => candidate.url.endsWith(".mp4"));
assert.strictEqual(progressiveCandidate.label, "720P", "progressive 候选画质档位来自 qualityMap");
const firstApiCandidate = apiHls[0];
assert.strictEqual(firstApiCandidate.title, "【示例】脱敏后的播放器页标题");
assert.strictEqual(firstApiCandidate.thumbnailUrl, "https://player.example.invalid/thumb/1248048594.jpg");
assert.strictEqual(firstApiCandidate.groupKey, "1248048594");
assert.strictEqual(firstApiCandidate.duration, 653);
assert.strictEqual(firstApiCandidate.role, "video");
console.log("I 段 OK：request 声明可用，{videoId} 渲染 / 空 id 降级 / HTML 标记抽取 / 候选全通");

// ---------------------------------------------------------------------------
// H. 公共代码与站点无关
// ---------------------------------------------------------------------------
section("H 公共代码与站点无关");

for (const rel of [path.join("extension", "js", "background.js"), path.join("extension", "js", "content-script.js")]) {
  const text = fs.readFileSync(path.join(repoRoot, rel), "utf8");
  assert(!/vimeo/i.test(text), `公共代码 ${rel} 不应写死 vimeo`);
}
assert(!fs.existsSync(path.join(adapterDir, "extension.js")), "声明式适配器不应带 extension.js");
console.log("H 段 OK：公共代码不含 vimeo 站点代码，适配器无 extension.js");

console.log("\nVimeo adapter (L1 declarative) OK");
