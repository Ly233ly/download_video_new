"use strict";

/**
 * Adobe CCV 播放器站点适配器（L1 声明式）离线测试。
 *
 * 运行：node tests\js\test_adapter_ccv.js（无框架、无依赖、离线）
 *
 * 覆盖：
 *   A 声明装载：adapters/ccv/adapter.json 与生成物 extension/site-adapters.json 一致，capture/title/pageData 字段齐全，主机匹配 `www-ccv.adobe.io`；
 *   B 身份规则：CCV iframe `/v1/player/ccv/<CCV_ID>/embed` → ID、canonical、requireId，以及首页/`/other`/空 ID/含点 ID 等负例；
 *   C pageData 声明形状：globals 里带 `$` 的 `ccv$serverData`、两条流的 path/urlPaths/ext、时长/封面/分组路径；
 *   D pageData 候选：`ccv$serverData` → m3u8 + mp4 两条 video 候选（地址/extraExt/streamId/groupKey/海报/时长），根必须是包装对象；
 *   E 裸流收窄：Behance 适配器已移除 `allowUnboundStream`（源码与生成物都断言），CCV 自己也不声明裸流放行；
 *   F 公共代码不含站点名，声明式适配器不带 extension.js。
 *
 * 所有夹具地址均为 example.invalid 伪造地址，签名/会话参数已删除（docs/14 A-111 红线）。
 */

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const adapterDir = path.join(repoRoot, "adapters", "ccv");
const source = JSON.parse(fs.readFileSync(path.join(adapterDir, "adapter.json"), "utf8"));
const generated = JSON.parse(
  fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"),
);
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapter = generated.adapters.find((item) => item.id === source.id);
const readFixture = (name) =>
  JSON.parse(fs.readFileSync(path.join(adapterDir, "fixtures", name), "utf8"));

function section(title) {
  console.log(`\n=== ${title} ===`);
}

// ---------------------------------------------------------------------------
// A. 声明装载与生成物透传
// ---------------------------------------------------------------------------
section("A 声明装载与生成物透传");

assert(adapter, "extension/site-adapters.json 里应有 ccv 声明（先跑 build\\gen-site-adapters.ps1）");
assert.strictEqual(source.id, "ccv", "声明 ID 必须等于目录名（gen-site-adapters.ps1 的约定）");
assert.strictEqual(source.name, "Adobe CCV");
assert.strictEqual(source.version, 1);
assert.strictEqual(source.updatedFor, "2026-12");
assert.deepStrictEqual(adapter.match, source.match);
assert.strictEqual(adapter.match.priority, 100, "priority 100：与页面站点适配器同级，独占 www-ccv.adobe.io");
assert.deepStrictEqual(adapter.match.hosts, ["www-ccv.adobe.io"], "只声明播放器 iframe 的主机");
assert.deepStrictEqual(adapter.identity, source.identity);
assert.deepStrictEqual(adapter.capture, source.capture);
assert.deepStrictEqual(adapter.title, source.title);
assert.deepStrictEqual(adapter.pageData, source.pageData);
assert.strictEqual(adapter.metadata, undefined, "CCV 不声明 metadata（iframe 里没有稳定的页面元数据）");
assert.strictEqual(adapter.updatedFor, source.updatedFor);
for (const unused of ["resolve", "errors", "codeReason"]) {
  assert.strictEqual(adapter[unused], undefined, `生成物不应携带 ${unused}（由桌面端解释）`);
}
assert.strictEqual(logic.matchAdapter(generated.adapters, "www-ccv.adobe.io").id, "ccv");
assert.strictEqual(logic.matchAdapter(generated.adapters, "ccv.adobe.io").id, "generic", "其它 Adobe 子域不归 CCV");
assert.strictEqual(logic.matchAdapter(generated.adapters, "adobe.io").id, "generic");
console.log("A 段 OK：ccv 声明已进生成物，match/identity/capture/title/pageData 与源文件一致");

// ---------------------------------------------------------------------------
// B. 身份规则与 canonical
// ---------------------------------------------------------------------------
section("B 身份规则与 canonical");

const identityFixture = readFixture("identity.json");
assert.strictEqual(source.identity.urlRules.length, 1, "只声明一条 path 规则");
assert.strictEqual(
  source.identity.urlRules[0].path,
  "^/v1/player/ccv/([A-Za-z0-9_-]+)/embed",
  "识别规则必须是 CCV 播放器 iframe 的路径",
);
assert.strictEqual(source.identity.urlRules[0].id, "$1");
assert.strictEqual(source.identity.canonical, "https://www-ccv.adobe.io/v1/player/ccv/{id}/embed");
assert(source.identity.canonical.includes("{id}"), "canonical 必须含 {id}（A-119）");
assert.strictEqual(source.identity.requireId, false);
assert.strictEqual(logic.adapterRequiresId(adapter), false);
assert.strictEqual(identityFixture.cases.length, 8, "夹具应有 8 个用例（4 正例 + 4 负例）");

for (const testCase of identityFixture.cases) {
  const id = logic.videoIdFromAdapterSignals(adapter, { pageUrl: testCase.url, signals: [] });
  assert.strictEqual(id, testCase.id, `身份用例 ${testCase.url}（${testCase.why}）`);
  const canonicalUrl = logic.canonicalPageUrlFromAdapter(adapter, id, testCase.url);
  assert.strictEqual(canonicalUrl, testCase.canonical, `canonical 用例 ${testCase.url}`);
}
console.log("B 段 OK：embed URL → CCV ID、canonical、负例（首页/other/空 ID/含点 ID）全部符合夹具");

// ---------------------------------------------------------------------------
// C. pageData 声明形状（带 $ 的全局名与两条流）
// ---------------------------------------------------------------------------
section("C pageData 声明形状");

const declaration = logic.pageDataDeclaration(adapter);
assert(declaration, "pageData 声明应可解析");
assert.strictEqual(declaration.usable, true, "有 globals 且 streams>0，usable 必须为 true");
assert.deepStrictEqual(declaration.globals, ["ccv$serverData"], "全局名必须原样带 $");
assert.strictEqual(declaration.scriptMarkers.length, 0, "没有声明 scriptMarkers（JSON 全局实测存在）");
assert.strictEqual(declaration.jsonScripts.length, 0, "没有声明 jsonScripts");
assert.strictEqual(declaration.streams.length, 2);
assert.deepStrictEqual(
  declaration.streams.map((stream) => ({
    role: stream.role,
    path: stream.path,
    urlPaths: stream.urlPaths,
    ext: stream.ext,
  })),
  source.pageData.streams,
  "声明整形不得改写 path/urlPaths/ext（其余空默认值不参与比较）",
);
assert.deepStrictEqual(declaration.durationPaths, ["ccv$serverData.duration"]);
assert.deepStrictEqual(declaration.coverPaths, ["ccv$serverData.posterframe"]);
assert.deepStrictEqual(declaration.groupKeyPaths, ["ccv$serverData.ccvid"]);

for (const stream of declaration.streams) {
  assert.strictEqual(stream.role, "video");
  assert.strictEqual(stream.path, "ccv$serverData", "path 必须指向对象（引擎只对对象展开 urlPaths）");
  assert.deepStrictEqual(stream.urlPaths, [stream.ext === "m3u8" ? "m3u8URL" : "mp4URL"]);
}
assert.deepStrictEqual(
  declaration.streams.map((stream) => stream.ext),
  ["m3u8", "mp4"],
  "先清单、后 MP4（与夹具候选顺序一致）",
);
console.log("C 段 OK：globals 带 $，两条流 path→对象 + urlPaths 取 m3u8URL/mp4URL，时长/封面/分组路径正确");

// ---------------------------------------------------------------------------
// D. pageData 候选（CCV iframe 的 ccv$serverData）
// ---------------------------------------------------------------------------
section("D pageData 候选");

const pageDataFixture = readFixture("page-data.json");
const candidates = logic.pageDataStreamCandidates(declaration, pageDataFixture.root, {
  pageUrl: pageDataFixture.pageUrl,
});
assert.strictEqual(
  candidates.length,
  pageDataFixture.expect.candidates.length,
  "应产出 m3u8 + mp4 两条候选",
);
assert.strictEqual(candidates.length, 2);

pageDataFixture.expect.candidates.forEach((expected, index) => {
  const candidate = candidates[index];
  const label = `候选 #${index}（${expected.url}）`;
  assert.strictEqual(candidate.role, expected.role, `${label} role`);
  assert.strictEqual(candidate.url, expected.url, `${label} url`);
  assert.strictEqual(candidate.extraExt, expected.extraExt, `${label} extraExt`);
  assert.strictEqual(candidate.label, expected.label, `${label} label`);
  assert.strictEqual(candidate.streamId, expected.streamId, `${label} streamId`);
  assert.strictEqual(candidate.groupKey, pageDataFixture.expect.groupKey, `${label} groupKey`);
  assert.strictEqual(candidate.title, pageDataFixture.expect.title, `${label} title（pageData 没有 titlePaths）`);
  assert.strictEqual(candidate.thumbnailUrl, pageDataFixture.expect.thumbnailUrl, `${label} thumbnailUrl`);
  assert.strictEqual(candidate.drm, pageDataFixture.expect.drm, `${label} drm`);
  assert.strictEqual(candidate.duration, pageDataFixture.expect.duration, `${label} duration（15.034 → 15）`);
});

const [m3u8Candidate, mp4Candidate] = candidates;
assert(m3u8Candidate.url.endsWith("master.m3u8"), "第一条应是 HLS 主清单");
assert(mp4Candidate.url.endsWith("_576.mp4"), "第二条应是完整 MP4（不是分片）");
assert(
  candidates.every((candidate) => candidate.url.startsWith("https://cdn.example.invalid/")),
  "候选地址必须是夹具里的脱敏 CDN",
);
assert.strictEqual(
  candidates.some((candidate) => candidate.role === "audio"),
  pageDataFixture.expect.separateAv,
  "适配器只声明 video 流，separateAv = false",
);
assert(
  candidates.every((candidate) => candidate.label === ""),
  "pageData 没有档位路径，候选不带 label",
);
assert.deepStrictEqual(
  logic.pageDataStreamCandidates(declaration, pageDataFixture.root["ccv$serverData"], {
    pageUrl: pageDataFixture.pageUrl,
  }),
  [],
  "根必须是 {ccv$serverData:{...}} 包装对象；拿内层对象直接喂不产出候选",
);
assert.deepStrictEqual(
  logic.pageDataStreamCandidates(declaration, null, { pageUrl: pageDataFixture.pageUrl }),
  [],
);
console.log("D 段 OK：ccv$serverData → m3u8 + mp4 两条 video 候选，地址/extraExt/海报/时长/分组全部正确");

// ---------------------------------------------------------------------------
// E. 裸流收窄：Behance 移除 allowUnboundStream，CCV 不声明裸流
// ---------------------------------------------------------------------------
section("E 裸流收窄");

const behanceSource = JSON.parse(
  fs.readFileSync(path.join(repoRoot, "adapters", "behance", "adapter.json"), "utf8"),
);
const behanceGenerated = generated.adapters.find((item) => item.id === "behance");
assert(behanceGenerated, "生成物里应有 behance 声明");
assert.strictEqual(
  Object.prototype.hasOwnProperty.call(behanceSource.capture, "allowUnboundStream"),
  false,
  "Behance 源码不得再声明 allowUnboundStream（本页裸分片按 B-205 默认隐藏）",
);
assert.strictEqual(
  Object.prototype.hasOwnProperty.call(behanceGenerated.capture, "allowUnboundStream"),
  false,
  "生成物不得携带 allowUnboundStream",
);
assert.deepStrictEqual(
  Object.keys(behanceSource.capture).sort(),
  ["allowDirectStream", "primarySelection", "requireBlobSource"],
  "Behance capture 只保留 allowDirectStream / primarySelection / requireBlobSource",
);
assert.deepStrictEqual(behanceGenerated.capture, behanceSource.capture, "生成物 capture 必须与源文件一致");
assert.strictEqual(behanceSource.version, 2, "移除 allowUnboundStream 时 version 递增到 2");

for (const forbidden of ["allowUnboundStream", "unboundStreamRoles"]) {
  assert.strictEqual(
    Object.prototype.hasOwnProperty.call(source.capture, forbidden),
    false,
    `CCV 不应声明 ${forbidden}：候选来自 pageData，不是网络层裸流`,
  );
}
assert.deepStrictEqual(
  Object.keys(source.capture).sort(),
  ["allowDirectStream", "primarySelection", "requireBlobSource"],
  "CCV capture 只保留最小三项",
);
console.log("E 段 OK：Behance 不再放行裸流（源码与生成物），CCV 也不声明裸流放行");

// ---------------------------------------------------------------------------
// F. 公共代码与站点无关
// ---------------------------------------------------------------------------
section("F 公共代码与站点无关");

for (const rel of [
  path.join("extension", "js", "background.js"),
  path.join("extension", "js", "content-script.js"),
  path.join("extension", "js", "eagle-bridge-candidate-logic.js"),
]) {
  const text = fs.readFileSync(path.join(repoRoot, rel), "utf8");
  assert(!/ccv|adobe\.io|adobe-ccv/i.test(text), `公共代码 ${rel} 不应写死 CCV 站点名`);
}
assert(!fs.existsSync(path.join(adapterDir, "extension.js")), "声明式适配器不应带 extension.js");
assert(fs.existsSync(path.join(adapterDir, "fixtures", "identity.json")), "应有身份夹具");
assert(fs.existsSync(path.join(adapterDir, "fixtures", "page-data.json")), "应有 pageData 夹具");
console.log("F 段 OK：公共代码不含 CCV 站点代码，适配器无 extension.js，夹具齐全");

console.log("\nAdobe CCV adapter (L1 declarative) OK");
